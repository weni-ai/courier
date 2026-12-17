package facebookapp

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const wacRoutingMockProjectUUID = "9bab7353-561c-42f7-860e-e24c86cfb8e6"

func wacRoutingOwnerURN(i int) string {
	return fmt.Sprintf("whatsapp:5500%07d", i)
}

// seedWACRoutingState seeds owners not_owner keys and pending rows for the channel.
func seedWACRoutingState(t *testing.T, mb *courier.MockBackend, channel courier.Channel, owners, pending int) {
	t.Helper()
	rc := mb.RedisPool().Get()
	defer rc.Close()
	for i := 0; i < owners; i++ {
		key := wacThreadOwnerKey(channel.UUID(), urns.URN(wacRoutingOwnerURN(i)))
		require.NoError(t, rc.Send("HSET", key, "state", wacThreadOwnerStateNone))
		require.NoError(t, rc.Send("HSET", key, "ts", "1"))
		require.NoError(t, rc.Send("EXPIRE", key, 86400))
	}
	require.NoError(t, rc.Flush())
	for i := 0; i < owners*3; i++ {
		_, err := rc.Receive()
		require.NoError(t, err)
	}
	for i := 0; i < pending; i++ {
		mb.SeedPendingWAConversationHandover(channel.UUID(), urns.URN(wacRoutingOwnerURN(i)))
	}
}

func assertWACRoutingPending(t *testing.T, mb *courier.MockBackend, channel courier.Channel, pending int, want bool) {
	t.Helper()
	for i := 0; i < pending; i++ {
		assert.Equal(t, want, mb.PendingWAHandover(channel.UUID(), urns.URN(wacRoutingOwnerURN(i))), "pending row %d of %s", i, channel.UUID())
	}
}

func countCalls(calls []string, name string) int {
	count := 0
	for _, call := range calls {
		if call == name {
			count++
		}
	}
	return count
}

func indexOfCall(calls []string, name string) int {
	for i, call := range calls {
		if call == name {
			return i
		}
	}
	return -1
}

func stubWACRoutingSeam[T any](t *testing.T, seam *T, stub T) {
	t.Helper()
	prev := *seam
	*seam = stub
	t.Cleanup(func() { *seam = prev })
}

func newWACRoutingTestHandler(t *testing.T, channels ...courier.Channel) (*courier.MockBackend, *handler) {
	t.Helper()
	mb := courier.NewMockBackend()
	s := handlers.NewTestServer(mb)
	for _, channel := range channels {
		mb.AddChannel(channel)
	}
	h := newHandler("WAC", "Cloud API WhatsApp", false).(*handler)
	require.NoError(t, h.Initialize(s))
	return mb, h
}

func wacRoutingEntries(entries []*logrus.Entry, event string) []*logrus.Entry {
	var found []*logrus.Entry
	for _, entry := range entries {
		if entry.Data["event"] == event {
			found = append(found, entry)
		}
	}
	return found
}

func TestWACRoutingGate(t *testing.T) {
	ctx := context.Background()

	t.Run("non WAC channel is never enabled and reads nothing", func(t *testing.T) {
		mb, h := newWACRoutingTestHandler(t, testChannelsFBA[0])
		assert.False(t, newWACRoutingGate(h, testChannelsFBA[0]).enabled(ctx, wacRoutingPathMessages, nil))
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})

	t.Run("channel without the key reads nothing", func(t *testing.T) {
		mb, h := newWACRoutingTestHandler(t, testChannelWACNotEnabled)
		assert.False(t, newWACRoutingGate(h, testChannelWACNotEnabled).enabled(ctx, wacRoutingPathMessages, nil))
		assert.Equal(t, 0, mb.WACRoutingReadCalls())
	})

	t.Run("enabled channel reads once per gate", func(t *testing.T) {
		mb, h := newWACRoutingTestHandler(t, testChannelsWAC[0])
		gate := newWACRoutingGate(h, testChannelsWAC[0])
		assert.True(t, gate.enabled(ctx, wacRoutingPathMessages, nil))
		assert.Equal(t, 1, mb.WACRoutingReadCalls())
		assert.True(t, gate.enabled(ctx, wacRoutingPathStandby, nil))
		assert.Equal(t, 1, mb.WACRoutingReadCalls())
	})

	t.Run("read error is not enabled and does not clean up", func(t *testing.T) {
		mb, h := newWACRoutingTestHandler(t, testChannelsWAC[0])
		mb.SetErrorOnWACRoutingRead(true)
		hook := handlers.CaptureLogs(t)
		assert.False(t, newWACRoutingGate(h, testChannelsWAC[0]).enabled(ctx, wacRoutingPathSend, logrus.Fields{"msg_uuid": "d7b2c1a0-0000-4000-8000-000000000001"}))
		assert.Equal(t, 1, mb.WACRoutingReadCalls())
		assert.NotContains(t, mb.BackendCalls(), "wa_handover_delete")

		failed := wacRoutingEntries(hook.Entries(), wacRoutingEventReadFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, logrus.WarnLevel, failed[0].Level)
		assert.Equal(t, testChannelsWAC[0].UUID(), failed[0].Data["channel_uuid"])
		assert.Equal(t, wacRoutingPathSend, failed[0].Data["path"])
		assert.Equal(t, "d7b2c1a0-0000-4000-8000-000000000001", failed[0].Data["msg_uuid"])
		assert.NotNil(t, failed[0].Data[logrus.ErrorKey])
		assert.Empty(t, wacRoutingEntries(hook.Entries(), wacRoutingEventDisableDetected))
	})

	t.Run("fresh false is a detected disable", func(t *testing.T) {
		mb, h := newWACRoutingTestHandler(t, testChannelsWAC[0])
		mb.SetWACRoutingFresh(testChannelsWAC[0].UUID(), false)
		hook := handlers.CaptureLogs(t)
		assert.False(t, newWACRoutingGate(h, testChannelsWAC[0]).enabled(ctx, wacRoutingPathMessages, nil))

		detected := wacRoutingEntries(hook.Entries(), wacRoutingEventDisableDetected)
		require.Len(t, detected, 1)
		assert.Equal(t, logrus.InfoLevel, detected[0].Level)
		assert.Equal(t, testChannelsWAC[0].UUID(), detected[0].Data["channel_uuid"])
		assert.Equal(t, wacRoutingPathMessages, detected[0].Data["path"])
	})
}

func TestWACRoutingCleanup(t *testing.T) {
	ctx := context.Background()
	disabled, other := testChannelsWAC[0], testChannelWACEnabledOther
	const owners, pending = 1500, 3
	allLogs := handlers.CaptureLogs(t)
	t.Cleanup(func() { assertNoWACOwnershipPII(t, allLogs.Entries()) })

	newDisabled := func(t *testing.T) (*courier.MockBackend, *handler) {
		t.Helper()
		mb, h := newWACRoutingTestHandler(t, disabled, other)
		seedWACRoutingState(t, mb, disabled, owners, pending)
		seedWACRoutingState(t, mb, other, 2, pending)
		mb.SetWACRoutingFresh(disabled.UUID(), false)
		return mb, h
	}

	assertOtherUntouched := func(t *testing.T, mb *courier.MockBackend) {
		t.Helper()
		assert.Len(t, wacOwnerKeys(t, mb, other), 2)
		assertWACRoutingPending(t, mb, other, pending, true)
	}

	t.Run("discards the channel's owner keys and pending rows", func(t *testing.T) {
		mb, h := newDisabled(t)
		hook := handlers.CaptureLogs(t)
		assert.False(t, newWACRoutingGate(h, disabled).enabled(ctx, wacRoutingPathMessages, nil))

		assert.Empty(t, wacOwnerKeys(t, mb, disabled))
		assertWACRoutingPending(t, mb, disabled, pending, false)
		assertOtherUntouched(t, mb)
		calls := mb.BackendCalls()
		assert.Less(t, indexOfCall(calls, "wac_routing_read"), indexOfCall(calls, "wa_handover_delete"))

		summary := wacRoutingEntries(hook.Entries(), wacRoutingEventCleanup)
		require.Len(t, summary, 1)
		assert.EqualValues(t, owners, summary[0].Data["owner_keys_deleted"])
		assert.EqualValues(t, pending, summary[0].Data["pending_rows_deleted"])
		assert.Contains(t, summary[0].Data, "duration_ms")
		for _, entry := range hook.Entries() {
			assert.NotContains(t, entry.Data, "project_uuid")
		}

		ttl := redisDoInt(t, mb, "TTL", fmt.Sprintf("%s:%s", wacRoutingCleanupLockPrefix, disabled.UUID()))
		assert.Greater(t, ttl, 0)
		assert.LessOrEqual(t, ttl, 60)

		hook = handlers.CaptureLogs(t)
		assert.False(t, newWACRoutingGate(h, disabled).enabled(ctx, wacRoutingPathMessages, nil))
		skipped := wacRoutingEntries(hook.Entries(), wacRoutingEventCleanupSkipped)
		require.Len(t, skipped, 1)
		assert.Equal(t, "locked", skipped[0].Data["reason"])
		assert.Equal(t, 1, countCalls(mb.BackendCalls(), "wa_handover_delete"))
	})

	t.Run("lock error still cleans up", func(t *testing.T) {
		mb, h := newDisabled(t)
		stubWACRoutingSeam(t, &wacRoutingCleanupLock, func(context.Context, *redis.Pool, courier.ChannelUUID) (bool, error) {
			return false, errors.New("lock unavailable")
		})
		hook := handlers.CaptureLogs(t)
		assert.False(t, newWACRoutingGate(h, disabled).enabled(ctx, wacRoutingPathMessages, nil))

		failed := wacRoutingEntries(hook.Entries(), wacRoutingEventCleanupFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, logrus.ErrorLevel, failed[0].Level)
		assert.Equal(t, "lock", failed[0].Data["step"])
		assert.Equal(t, wacRoutingMockProjectUUID, failed[0].Data["project_uuid"])
		assert.Empty(t, wacOwnerKeys(t, mb, disabled))
		assertWACRoutingPending(t, mb, disabled, pending, false)
		assertOtherUntouched(t, mb)
	})

	t.Run("delete error still discards owner keys", func(t *testing.T) {
		mb, h := newDisabled(t)
		mb.SetErrorOnWAPendingDelete(true)
		hook := handlers.CaptureLogs(t)
		assert.False(t, newWACRoutingGate(h, disabled).enabled(ctx, wacRoutingPathSend, logrus.Fields{"msg_uuid": "d7b2c1a0-0000-4000-8000-000000000002"}))

		failed := wacRoutingEntries(hook.Entries(), wacRoutingEventCleanupFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, "db", failed[0].Data["step"])
		assert.Equal(t, wacRoutingMockProjectUUID, failed[0].Data["project_uuid"])
		assert.Equal(t, disabled.UUID(), failed[0].Data["channel_uuid"])
		assert.Equal(t, "d7b2c1a0-0000-4000-8000-000000000002", failed[0].Data["msg_uuid"])
		assert.NotNil(t, failed[0].Data[logrus.ErrorKey])
		assert.Empty(t, wacOwnerKeys(t, mb, disabled))
		assert.Empty(t, wacRoutingEntries(hook.Entries(), wacRoutingEventCleanup))
	})

	t.Run("owner key failure is logged", func(t *testing.T) {
		mb, h := newDisabled(t)
		stubWACRoutingSeam(t, &wacRoutingDeleteOwnerKeys, func(context.Context, *redis.Pool, courier.ChannelUUID) (int, error) {
			return 0, errors.New("scan failed")
		})
		hook := handlers.CaptureLogs(t)
		assert.False(t, newWACRoutingGate(h, disabled).enabled(ctx, wacRoutingPathMessages, nil))

		failed := wacRoutingEntries(hook.Entries(), wacRoutingEventCleanupFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, "redis", failed[0].Data["step"])
		assertWACRoutingPending(t, mb, disabled, pending, false)
		assert.Empty(t, wacRoutingEntries(hook.Entries(), wacRoutingEventCleanup))
	})

	t.Run("a failed DEL batch does not stop the scan", func(t *testing.T) {
		mb, h := newDisabled(t)
		var failedBatch []string
		calls := 0
		stubWACRoutingSeam(t, &wacRoutingDeleteOwnerKeyBatch, func(ctx context.Context, conn redis.Conn, keys []interface{}) (int, error) {
			calls++
			if calls == 1 {
				failedBatch, _ = redis.Strings(keys, nil)
				return 0, errors.New("del failed")
			}
			return deleteWACThreadOwnerKeyBatch(ctx, conn, keys)
		})
		hook := handlers.CaptureLogs(t)
		assert.False(t, newWACRoutingGate(h, disabled).enabled(ctx, wacRoutingPathMessages, nil))

		require.NotEmpty(t, failedBatch)
		require.Greater(t, calls, 1)
		inFailedBatch := make(map[string]bool, len(failedBatch))
		for _, key := range failedBatch {
			inFailedBatch[key] = true
		}
		for _, key := range wacOwnerKeys(t, mb, disabled) {
			assert.True(t, inFailedBatch[key], "key %s outside the failed batch was not deleted", key)
		}

		failed := wacRoutingEntries(hook.Entries(), wacRoutingEventCleanupFailed)
		require.Len(t, failed, 1)
		assert.Equal(t, "redis", failed[0].Data["step"])
		assert.Empty(t, wacRoutingEntries(hook.Entries(), wacRoutingEventCleanup))
	})

	t.Run("read error leaves the state untouched", func(t *testing.T) {
		mb, h := newDisabled(t)
		mb.SetErrorOnWACRoutingRead(true)
		assert.False(t, newWACRoutingGate(h, disabled).enabled(ctx, wacRoutingPathMessages, nil))
		assert.NotContains(t, mb.BackendCalls(), "wa_handover_delete")
		assert.Len(t, wacOwnerKeys(t, mb, disabled), owners)
		assertWACRoutingPending(t, mb, disabled, pending, true)
	})
}
