package facebookapp

import (
	"context"

	"github.com/nyaruka/courier"
	"github.com/sirupsen/logrus"
)

const (
	wacRoutingPathMessages  = "messages"
	wacRoutingPathStandby   = "standby"
	wacRoutingPathHandovers = "messaging_handovers"
	wacRoutingPathSend      = "send"

	wacRoutingEventNotEnabled      = "wac_routing_not_enabled"
	wacRoutingEventReadFailed      = "wac_routing_read_failed"
	wacRoutingEventDisableDetected = "wac_routing_disable_detected"
	wacRoutingEventCleanup         = "wac_routing_cleanup"
	wacRoutingEventCleanupSkipped  = "wac_routing_cleanup_skipped"
	wacRoutingEventCleanupFailed   = "wac_routing_cleanup_failed"
)

// wacRoutingGate resolves, at most once per request, whether wa_conversation_routing_enabled is on for a channel.
type wacRoutingGate struct {
	h        *handler
	channel  courier.Channel
	resolved bool
	value    bool
}

func newWACRoutingGate(h *handler, channel courier.Channel) *wacRoutingGate {
	return &wacRoutingGate{h: h, channel: channel}
}

// enabled reports whether conversation routing is on for the gate's channel. correlation carries the request's
// message identifier, when it has one, and is added to every line the gate logs.
func (g *wacRoutingGate) enabled(ctx context.Context, path string, correlation logrus.Fields) bool {
	if g.resolved {
		return g.value
	}
	g.value = g.resolve(ctx, path, correlation)
	g.resolved = true
	return g.value
}

func (g *wacRoutingGate) resolve(ctx context.Context, path string, correlation logrus.Fields) bool {
	if g.channel.ChannelType() != "WAC" {
		return false
	}
	if !g.channel.BoolConfigForKey(courier.ConfigWAConversationRoutingEnabled, false) {
		return false
	}

	enabled, err := g.h.Backend().RefreshWACRoutingEnabled(ctx, g.channel)
	if err != nil {
		// a failed read is not a disable: it must never trigger the cleanup
		g.log(path, correlation).WithError(err).WithField("event", wacRoutingEventReadFailed).Warn("wac routing read failed")
		return false
	}
	if enabled {
		return true
	}

	g.log(path, correlation).WithField("event", wacRoutingEventDisableDetected).Info("wac routing disable detected")
	return false
}

func (g *wacRoutingGate) log(path string, correlation logrus.Fields) *logrus.Entry {
	return logrus.WithFields(correlation).WithFields(logrus.Fields{
		"channel_uuid": g.channel.UUID(),
		"path":         path,
	})
}

// logWACRoutingNotEnabled records that a spec 006 point was skipped because routing is off for the channel.
func logWACRoutingNotEnabled(channel courier.Channel, path string, extra logrus.Fields) {
	log := logrus.WithFields(extra).WithFields(logrus.Fields{
		"event":        wacRoutingEventNotEnabled,
		"channel_uuid": channel.UUID(),
		"path":         path,
	})
	if path == wacRoutingPathMessages || path == wacRoutingPathSend {
		log.Debug("wac routing not enabled")
		return
	}
	log.Info("wac routing not enabled")
}
