package facebookapp

import (
	"context"
	"testing"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
