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
