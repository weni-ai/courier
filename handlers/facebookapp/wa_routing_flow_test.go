package facebookapp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	wacRoutingContactURN = "whatsapp:5678"
	wacRouting131070Body = `{"error":{"code":131070,"message":"x"}}`
)

func newWACRoutingHarness(t *testing.T, standbyFlag, blockFlag bool, channels ...courier.Channel) (*courier.MockBackend, courier.Server, courier.ChannelHandler) {
	t.Helper()
	mb := courier.NewMockBackend()
	s := handlers.NewTestServer(mb)
	s.Config().EnableWACStandbyContext = standbyFlag
	s.Config().EnableWACSendOwnershipBlock = blockFlag
	for _, channel := range channels {
		mb.AddChannel(channel)
	}
	handler := newHandler("WAC", "Cloud API WhatsApp", false)
	handler.Initialize(s)
	return mb, s, handler
}

// postWACRouting posts a signed fixture pointed at the channel's address and returns the response body.
func postWACRouting(t *testing.T, s courier.Server, channel courier.Channel, fixture string, status int, response string) string {
	t.Helper()
	var expected *string
	if response != "" {
		expected = &response
	}
	return handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacFixtureFor(fixture, string(channel.ChannelAddress())), nil, status, expected, addValidSignatureWAC)
}

// sendWACRouting sends one message through the handler against a Graph stub and returns its status and the stub hits.
func sendWACRouting(t *testing.T, mb *courier.MockBackend, handler courier.ChannelHandler, channel courier.Channel, urn string, graphStatus int, graphBody string) (courier.MsgStatus, int) {
	t.Helper()
	if graphStatus == 0 {
		graphStatus = 201
	}
	if graphBody == "" {
		graphBody = `{ "messages": [{"id": "157b5e14568e8"}] }`
	}
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(graphStatus)
		w.Write([]byte(graphBody))
	}))
	t.Cleanup(server.Close)
	prevGraph := graphURL
	graphURL = server.URL
	t.Cleanup(func() { graphURL = prevGraph })

	msg := mb.NewOutgoingMsg(channel, courier.NewMsgID(10), urns.URN(urn), "Simple Message", false, nil, "", 0, "", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := handler.SendMsg(ctx, msg)
	require.NoError(t, err)
	return status, hits
}

func wacRoutingRedisKeys(t *testing.T, mb *courier.MockBackend, pattern string) []string {
	t.Helper()
	rc := mb.RedisPool().Get()
	defer rc.Close()
	keys, err := redis.Strings(rc.Do("KEYS", pattern))
	require.NoError(t, err)
	return keys
}

func wacOwnerKeys(t *testing.T, mb *courier.MockBackend, channel courier.Channel) []string {
	t.Helper()
	return wacRoutingRedisKeys(t, mb, fmt.Sprintf("%s:%s:*", wacThreadOwnerKeyPrefix, channel.UUID()))
}

func TestWACRoutingNotEnabled(t *testing.T) {
	channel := testChannelWACNotEnabled
	prev := logrus.GetLevel()
	logrus.SetLevel(logrus.DebugLevel)
	t.Cleanup(func() { logrus.SetLevel(prev) })
	hook := handlers.CaptureLogs(t)
	t.Cleanup(func() { assertWACRoutingNotEnabledLogs(t, hook.Entries()) })

	t.Run("messages write the msg without owner update or summary", func(t *testing.T) {
		mb, s, _ := newWACRoutingHarness(t, true, true, channel)
		seedThreadOwner(t, mb, channel, wacRoutingContactURN, wacThreadOwnerStateNone, "1")
		postWACRouting(t, s, channel, "./testdata/wac/messagesContextSummaryWAC.json", 200, "Handled")
		assert.Contains(t, mb.BackendCalls(), "msg")
		assert.Empty(t, mb.WAHandoverEvents())
		got := threadOwnerHash(t, mb, channel, wacRoutingContactURN)
		assert.Equal(t, wacThreadOwnerStateNone, got["state"])
		assert.Equal(t, "1", got["ts"])
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})

	t.Run("standby is ignored", func(t *testing.T) {
		mb, s, _ := newWACRoutingHarness(t, true, true, channel)
		postWACRouting(t, s, channel, "./testdata/wac/handoverStandbyContextWAC.json", 200, "ignoring standby webhook")
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		assert.Empty(t, mb.WAHandoverEvents())
		assert.Empty(t, wacOwnerKeys(t, mb, channel))
		assertStandbyBodyOmitted(t, mb, "Standby summary of the conversation.")
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})

	t.Run("control_passed with summary stores the summary only", func(t *testing.T) {
		mb, s, _ := newWACRoutingHarness(t, true, true, channel)
		postWACRouting(t, s, channel, "./testdata/wac/handoverSummaryWAC.json", 200, "wa conversation handover persisted")
		require.Len(t, mb.WAHandoverEvents(), 1)
		assert.Equal(t, channel.UUID(), mb.WAHandoverEvents()[0].ChannelUUID)
		assert.Empty(t, wacOwnerKeys(t, mb, channel))
		assert.Empty(t, wacRoutingRedisKeys(t, mb, wacHandoverSeenKeyPrefix+":*"))
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})

	t.Run("control_passed without summary writes nothing", func(t *testing.T) {
		mb, s, _ := newWACRoutingHarness(t, true, true, channel)
		postWACRouting(t, s, channel, "./testdata/wac/handoverNoContextWAC.json", 200, "control_passed without conversation context")
		assert.Empty(t, mb.WAHandoverEvents())
		assert.Empty(t, wacOwnerKeys(t, mb, channel))
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})

	t.Run("control_taken writes no owner", func(t *testing.T) {
		mb, s, _ := newWACRoutingHarness(t, true, true, channel)
		postWACRouting(t, s, channel, "./testdata/wac/handoverTakenWAC.json", 200, "control_taken recorded")
		assert.Empty(t, wacOwnerKeys(t, mb, channel))
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})

	t.Run("send to a not_owner contact goes out", func(t *testing.T) {
		mb, _, handler := newWACRoutingHarness(t, true, true, channel)
		seedThreadOwner(t, mb, channel, wacRoutingContactURN, wacThreadOwnerStateNone, "1")
		status, hits := sendWACRouting(t, mb, handler, channel, wacRoutingContactURN, 0, "")
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgWired, status.Status())
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})

	t.Run("131070 stays errored", func(t *testing.T) {
		mb, _, handler := newWACRoutingHarness(t, true, true, channel)
		seedThreadOwner(t, mb, channel, wacRoutingContactURN, wacThreadOwnerStateOwner, "1")
		status, hits := sendWACRouting(t, mb, handler, channel, wacRoutingContactURN, 400, wacRouting131070Body)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgErrored, status.Status())
		assert.NotEqual(t, courier.FailedReasonOtherOwner, status.FailedReason())
		got := threadOwnerHash(t, mb, channel, wacRoutingContactURN)
		assert.Equal(t, wacThreadOwnerStateOwner, got["state"])
		assert.Equal(t, "1", got["ts"])
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})
}

func assertWACRoutingNotEnabledLogs(t *testing.T, entries []*logrus.Entry) {
	t.Helper()
	assertNoWACOwnershipPII(t, entries)
	byPath := map[string][]*logrus.Entry{}
	for _, entry := range wacRoutingEntries(entries, wacRoutingEventNotEnabled) {
		path, _ := entry.Data["path"].(string)
		byPath[path] = append(byPath[path], entry)
	}

	require.Len(t, byPath[wacRoutingPathMessages], 1)
	assert.Equal(t, logrus.DebugLevel, byPath[wacRoutingPathMessages][0].Level)
	require.Len(t, byPath[wacRoutingPathSend], 2)
	for _, entry := range byPath[wacRoutingPathSend] {
		assert.Equal(t, logrus.DebugLevel, entry.Level)
		assert.NotEmpty(t, entry.Data["msg_uuid"])
	}
	require.Len(t, byPath[wacRoutingPathStandby], 1)
	assert.Equal(t, logrus.InfoLevel, byPath[wacRoutingPathStandby][0].Level)
	require.Len(t, byPath[wacRoutingPathHandovers], 3)
	for _, entry := range byPath[wacRoutingPathHandovers] {
		assert.Equal(t, logrus.InfoLevel, entry.Level)
		assert.NotEmpty(t, entry.Data["handover_type"])
	}
}

func TestWACRoutingFlagMatrix(t *testing.T) {
	for _, flag := range []bool{true, false} {
		for _, channel := range []courier.Channel{testChannelsWAC[0], testChannelWACNotEnabled} {
			enabled := channel == testChannelsWAC[0]
			spec006 := flag && enabled
			label := fmt.Sprintf("flag %t, key %t", flag, enabled)

			t.Run("standby "+label, func(t *testing.T) {
				mb, s, _ := newWACRoutingHarness(t, flag, false, channel)
				if spec006 {
					postWACRouting(t, s, channel, "./testdata/wac/handoverStandbyContextWAC.json", 200, "wa conversation handover persisted")
					require.Len(t, mb.WAHandoverEvents(), 1)
					assert.Equal(t, wacThreadOwnerStateNone, threadOwnerHash(t, mb, channel, wacRoutingContactURN)["state"])
				} else {
					postWACRouting(t, s, channel, "./testdata/wac/handoverStandbyContextWAC.json", 200, "ignoring standby webhook")
					assert.Empty(t, mb.WAHandoverEvents())
					assert.Empty(t, wacOwnerKeys(t, mb, channel))
				}
				if !flag {
					assert.Equal(t, 0, mb.WACRoutingReadCalls())
				}
			})

			t.Run("send to not_owner "+label, func(t *testing.T) {
				mb, _, handler := newWACRoutingHarness(t, false, flag, channel)
				seedThreadOwner(t, mb, channel, wacRoutingContactURN, wacThreadOwnerStateNone, "1")
				status, hits := sendWACRouting(t, mb, handler, channel, wacRoutingContactURN, 0, "")
				if spec006 {
					assert.Equal(t, 0, hits)
					assert.Equal(t, courier.MsgFailed, status.Status())
					assert.Equal(t, courier.FailedReasonOtherOwner, status.FailedReason())
				} else {
					assert.Equal(t, 1, hits)
					assert.Equal(t, courier.MsgWired, status.Status())
				}
				if !flag {
					assert.Equal(t, 0, mb.WACRoutingReadCalls())
				}
			})

			t.Run("131070 "+label, func(t *testing.T) {
				mb, _, handler := newWACRoutingHarness(t, false, flag, channel)
				status, hits := sendWACRouting(t, mb, handler, channel, wacRoutingContactURN, 400, wacRouting131070Body)
				assert.Equal(t, 1, hits)
				if spec006 {
					assert.Equal(t, courier.MsgFailed, status.Status())
					assert.Equal(t, courier.FailedReasonOtherOwner, status.FailedReason())
					assert.Equal(t, wacThreadOwnerStateNone, threadOwnerHash(t, mb, channel, wacRoutingContactURN)["state"])
				} else {
					assert.Equal(t, courier.MsgErrored, status.Status())
					assert.Empty(t, wacOwnerKeys(t, mb, channel))
				}
				if !flag {
					assert.Equal(t, 0, mb.WACRoutingReadCalls())
				}
			})
		}
	}
}

func TestWACRoutingTwoChannels(t *testing.T) {
	enabled, other := testChannelsWAC[0], testChannelWACNotEnabled
	mb, s, handler := newWACRoutingHarness(t, true, true, enabled, other)

	for _, channel := range []courier.Channel{enabled, other} {
		postWACRouting(t, s, channel, "./testdata/wac/handoverTakenWAC.json", 200, "control_taken recorded")
	}
	postWACRouting(t, s, enabled, "./testdata/wac/standbyShopperTextWAC.json", 200, "")
	postWACRouting(t, s, other, "./testdata/wac/standbyShopperTextWAC.json", 200, "ignoring standby webhook")

	assert.Equal(t, wacThreadOwnerStateNone, threadOwnerHash(t, mb, enabled, wacRoutingContactURN)["state"])
	assert.Empty(t, wacOwnerKeys(t, mb, other))
	for _, event := range mb.WAHandoverEvents() {
		assert.Equal(t, enabled.UUID(), event.ChannelUUID)
	}

	status, hits := sendWACRouting(t, mb, handler, enabled, wacRoutingContactURN, 0, "")
	assert.Equal(t, 0, hits)
	assert.Equal(t, courier.FailedReasonOtherOwner, status.FailedReason())

	status, hits = sendWACRouting(t, mb, handler, other, wacRoutingContactURN, 0, "")
	assert.Equal(t, 1, hits)
	assert.Equal(t, courier.MsgWired, status.Status())
}

func TestWACRoutingDisable(t *testing.T) {
	disabled, other := testChannelsWAC[0], testChannelWACEnabledOther
	const owners, pending = 3, 3
	hook := handlers.CaptureLogs(t)
	t.Cleanup(func() { assertNoWACOwnershipPII(t, hook.Entries()) })

	newDisabled := func(t *testing.T) (*courier.MockBackend, courier.Server, courier.ChannelHandler) {
		t.Helper()
		mb, s, handler := newWACRoutingHarness(t, true, true, disabled, other)
		seedWACRoutingState(t, mb, disabled, owners, pending)
		seedWACRoutingState(t, mb, other, owners, pending)
		seedThreadOwner(t, mb, disabled, wacRoutingContactURN, wacThreadOwnerStateNone, "1")
		mb.SetWACRoutingFresh(disabled.UUID(), false)
		return mb, s, handler
	}

	assertDiscarded := func(t *testing.T, mb *courier.MockBackend) {
		t.Helper()
		assert.Empty(t, wacOwnerKeys(t, mb, disabled))
		assertWACRoutingPending(t, mb, disabled, pending, false)
		assert.Len(t, wacOwnerKeys(t, mb, other), owners)
		assertWACRoutingPending(t, mb, other, pending, true)
	}

	t.Run("first messages webhook discards the state before writing the msg", func(t *testing.T) {
		mb, s, _ := newDisabled(t)
		postWACRouting(t, s, disabled, "./testdata/wac/helloWAC.json", 200, "Handled")
		calls := mb.BackendCalls()
		read, del, msg := indexOfCall(calls, "wac_routing_read"), indexOfCall(calls, "wa_handover_delete"), indexOfCall(calls, "msg")
		require.True(t, read >= 0 && del >= 0 && msg >= 0, "calls: %v", calls)
		assert.Less(t, read, del)
		assert.Less(t, del, msg)
		assertDiscarded(t, mb)
	})

	t.Run("first standby webhook discards the state", func(t *testing.T) {
		mb, s, _ := newDisabled(t)
		postWACRouting(t, s, disabled, "./testdata/wac/handoverStandbyContextWAC.json", 200, "ignoring standby webhook")
		assertDiscarded(t, mb)
		assert.Empty(t, mb.WAHandoverEvents())
	})

	t.Run("first control_passed discards the state and keeps the summary", func(t *testing.T) {
		mb, s, _ := newDisabled(t)
		postWACRouting(t, s, disabled, "./testdata/wac/handoverSummaryWAC.json", 200, "wa conversation handover persisted")
		assertDiscarded(t, mb)
		require.Len(t, mb.WAHandoverEvents(), 1)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
	})

	t.Run("first send discards the state and goes out", func(t *testing.T) {
		mb, _, handler := newDisabled(t)
		status, hits := sendWACRouting(t, mb, handler, disabled, wacRoutingContactURN, 0, "")
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgWired, status.Status())
		assertDiscarded(t, mb)
	})

	t.Run("delete failure still writes the msg", func(t *testing.T) {
		mb, s, _ := newDisabled(t)
		mb.SetErrorOnWAPendingDelete(true)
		hook := handlers.CaptureLogs(t)
		postWACRouting(t, s, disabled, "./testdata/wac/helloWAC.json", 200, "Handled")
		assert.Contains(t, mb.BackendCalls(), "msg")
		assert.Empty(t, wacOwnerKeys(t, mb, disabled))

		failed := wacRoutingEntries(hook.Entries(), wacRoutingEventCleanupFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, "db", failed[0].Data["step"])
		assert.Equal(t, wacRoutingMockProjectUUID, failed[0].Data["project_uuid"])
		assert.Equal(t, "external_id", failed[0].Data["external_id"])
	})

	t.Run("owner key failure still writes the msg", func(t *testing.T) {
		mb, s, _ := newDisabled(t)
		stubWACRoutingSeam(t, &wacRoutingDeleteOwnerKeys, func(context.Context, *redis.Pool, courier.ChannelUUID) (int, error) {
			return 0, fmt.Errorf("scan failed")
		})
		hook := handlers.CaptureLogs(t)
		postWACRouting(t, s, disabled, "./testdata/wac/helloWAC.json", 200, "Handled")
		assert.Contains(t, mb.BackendCalls(), "msg")
		assertWACRoutingPending(t, mb, disabled, pending, false)

		failed := wacRoutingEntries(hook.Entries(), wacRoutingEventCleanupFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, "redis", failed[0].Data["step"])
		assert.Equal(t, "external_id", failed[0].Data["external_id"])
		assert.Empty(t, wacRoutingEntries(hook.Entries(), wacRoutingEventCleanup))
	})

	t.Run("re-enabling starts from a clean state", func(t *testing.T) {
		mb, s, handler := newDisabled(t)
		postWACRouting(t, s, disabled, "./testdata/wac/helloWAC.json", 200, "Handled")
		assertDiscarded(t, mb)

		mb.SetWACRoutingFresh(disabled.UUID(), true)
		status, hits := sendWACRouting(t, mb, handler, disabled, wacRoutingContactURN, 0, "")
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgWired, status.Status())

		postWACRouting(t, s, disabled, "./testdata/wac/handoverTakenWAC.json", 200, "control_taken recorded")
		assert.Equal(t, wacThreadOwnerStateNone, threadOwnerHash(t, mb, disabled, wacRoutingContactURN)["state"])
		status, hits = sendWACRouting(t, mb, handler, disabled, wacRoutingContactURN, 0, "")
		assert.Equal(t, 0, hits)
		assert.Equal(t, courier.FailedReasonOtherOwner, status.FailedReason())
	})

	t.Run("an invalid signature is refused before the gate", func(t *testing.T) {
		mb, s, _ := newDisabled(t)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacFixtureFor("./testdata/wac/helloWAC.json", string(disabled.ChannelAddress())), nil, 400, nil, addInvalidSignature)
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
		assert.NotContains(t, mb.BackendCalls(), "wa_handover_delete")
		assert.NotContains(t, mb.BackendCalls(), "msg")
		assert.Len(t, wacOwnerKeys(t, mb, disabled), owners+1)
		assertWACRoutingPending(t, mb, disabled, pending, true)
	})
}

func TestWACRoutingReadCounts(t *testing.T) {
	webhooks := []struct {
		label   string
		fixture string
		reads   int
	}{
		{"messages", "./testdata/wac/helloWAC.json", 1},
		{"two messages in one webhook", "./testdata/wac/messagesContextSummaryTwoWAC.json", 1},
		{"standby", "./testdata/wac/handoverStandbyContextWAC.json", 1},
		{"control_passed", "./testdata/wac/handoverSummaryWAC.json", 1},
		{"statuses only", "./testdata/wac/validStatusWAC.json", 0},
	}
	for _, tc := range webhooks {
		t.Run(tc.label, func(t *testing.T) {
			mb, s, _ := newWACRoutingHarness(t, true, true, testChannelsWAC[0])
			postWACRouting(t, s, testChannelsWAC[0], tc.fixture, 200, "")
			assert.Equal(t, tc.reads, mb.WACRoutingReadCalls())

			mb, s, _ = newWACRoutingHarness(t, true, true, testChannelWACNotEnabled)
			postWACRouting(t, s, testChannelWACNotEnabled, tc.fixture, 200, "")
			assert.Equal(t, 0, mb.WACRoutingReadCalls())
		})
	}

	sends := []struct {
		label     string
		graphCode int
		graphBody string
	}{
		{"send", 0, ""},
		{"send with a 131070 response", 400, wacRouting131070Body},
	}
	for _, tc := range sends {
		t.Run(tc.label, func(t *testing.T) {
			mb, _, handler := newWACRoutingHarness(t, false, true, testChannelsWAC[0])
			sendWACRouting(t, mb, handler, testChannelsWAC[0], wacRoutingContactURN, tc.graphCode, tc.graphBody)
			assert.Equal(t, 1, mb.WACRoutingReadCalls())

			mb, _, handler = newWACRoutingHarness(t, false, true, testChannelWACNotEnabled)
			sendWACRouting(t, mb, handler, testChannelWACNotEnabled, wacRoutingContactURN, tc.graphCode, tc.graphBody)
			assert.Equal(t, 0, mb.WACRoutingReadCalls())
		})
	}
}
