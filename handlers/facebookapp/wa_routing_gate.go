package facebookapp

import (
	"context"
	"fmt"
	"time"

	"github.com/gomodule/redigo/redis"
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

	wacRoutingCleanupLockPrefix    = "wac:routing_cleanup"
	wacRoutingCleanupLockTTL       = 60 * time.Second
	wacRoutingCleanupTimeout       = 10 * time.Second
	wacRoutingCleanupScanCount     = 1000
	wacRoutingProjectLookupTimeout = 2 * time.Second

	wacRoutingCleanupStepLock  = "lock"
	wacRoutingCleanupStepDB    = "db"
	wacRoutingCleanupStepRedis = "redis"
)

// test seams for the cleanup steps
var (
	wacRoutingCleanupLock         = acquireWACRoutingCleanupLock
	wacRoutingDeleteOwnerKeys     = deleteWACThreadOwnerKeys
	wacRoutingDeleteOwnerKeyBatch = deleteWACThreadOwnerKeyBatch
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
	g.cleanup(ctx, path, correlation)
	return false
}

// cleanup discards the channel's spec 006 state. A failed step does not stop the steps that don't depend on it.
func (g *wacRoutingGate) cleanup(ctx context.Context, path string, correlation logrus.Fields) {
	start := time.Now()
	cleanupCtx, cancel := context.WithTimeout(ctx, wacRoutingCleanupTimeout)
	defer cancel()

	pool := g.h.Backend().RedisPool()
	channelUUID := g.channel.UUID()
	var project logrus.Fields
	fail := func(step string, err error) {
		if project == nil {
			project = g.lookupProject(ctx)
		}
		g.log(path, correlation).WithFields(project).WithError(err).WithFields(logrus.Fields{
			"event": wacRoutingEventCleanupFailed,
			"step":  step,
		}).Error("wac routing cleanup failed")
	}

	acquired, err := wacRoutingCleanupLock(cleanupCtx, pool, channelUUID)
	if err != nil {
		fail(wacRoutingCleanupStepLock, err)
	} else if !acquired {
		g.log(path, correlation).WithFields(logrus.Fields{
			"event":  wacRoutingEventCleanupSkipped,
			"reason": "locked",
		}).Info("wac routing cleanup skipped")
		return
	}

	// pending rows go first: Mailroom consumes them whatever courier's gate says
	rowsDeleted, dbErr := g.h.Backend().DeletePendingWAConversationHandovers(cleanupCtx, channelUUID)
	if dbErr != nil {
		fail(wacRoutingCleanupStepDB, dbErr)
	}

	keysDeleted, redisErr := wacRoutingDeleteOwnerKeys(cleanupCtx, pool, channelUUID)
	if redisErr != nil {
		fail(wacRoutingCleanupStepRedis, redisErr)
	}

	if dbErr != nil || redisErr != nil {
		return
	}
	g.log(path, correlation).WithFields(logrus.Fields{
		"event":                wacRoutingEventCleanup,
		"owner_keys_deleted":   keysDeleted,
		"pending_rows_deleted": rowsDeleted,
		"duration_ms":          time.Since(start).Milliseconds(),
	}).Info("wac routing cleanup")
}

func (g *wacRoutingGate) lookupProject(ctx context.Context) logrus.Fields {
	lookupCtx, cancel := context.WithTimeout(ctx, wacRoutingProjectLookupTimeout)
	defer cancel()
	projectUUID, err := g.h.Backend().GetProjectUUIDFromChannelUUID(lookupCtx, g.channel.UUID())
	if err != nil {
		return logrus.Fields{"project_lookup_error": err.Error()}
	}
	return logrus.Fields{"project_uuid": projectUUID}
}

// wacRoutingRedisDo runs a command bounded by what is left of ctx.
func wacRoutingRedisDo(ctx context.Context, conn redis.Conn, cmd string, args ...interface{}) (interface{}, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return conn.Do(cmd, args...)
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return nil, context.DeadlineExceeded
	}
	return redis.DoWithTimeout(conn, remaining, cmd, args...)
}

// acquireWACRoutingCleanupLock is never released: it expires so that close disables don't repeat the cleanup.
func acquireWACRoutingCleanupLock(ctx context.Context, pool *redis.Pool, channelUUID courier.ChannelUUID) (bool, error) {
	conn, err := pool.GetContext(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()

	key := fmt.Sprintf("%s:%s", wacRoutingCleanupLockPrefix, channelUUID)
	reply, err := wacRoutingRedisDo(ctx, conn, "SET", key, "1", "NX", "EX", int(wacRoutingCleanupLockTTL.Seconds()))
	if err != nil {
		return false, err
	}
	return reply != nil, nil
}

// deleteWACThreadOwnerKeys scans and deletes the channel's owner keys. A failed DEL batch is recorded and the scan
// goes on; a failed SCAN or connection ends it. It returns the first error.
func deleteWACThreadOwnerKeys(ctx context.Context, pool *redis.Pool, channelUUID courier.ChannelUUID) (int, error) {
	pattern := fmt.Sprintf("%s:%s:*", wacThreadOwnerKeyPrefix, channelUUID)
	cursor := "0"
	deleted := 0
	var firstErr error
	stop := func(err error) (int, error) {
		if firstErr != nil {
			return deleted, firstErr
		}
		return deleted, err
	}

	for {
		conn, err := pool.GetContext(ctx)
		if err != nil {
			return stop(err)
		}
		next, keys, err := scanWACThreadOwnerKeys(ctx, conn, cursor, pattern)
		if err != nil {
			conn.Close()
			return stop(err)
		}
		if len(keys) > 0 {
			n, err := wacRoutingDeleteOwnerKeyBatch(ctx, conn, keys)
			deleted += n
			if err != nil && firstErr == nil {
				firstErr = err
			}
		}
		conn.Close()

		if next == "0" {
			return deleted, firstErr
		}
		cursor = next
	}
}

func scanWACThreadOwnerKeys(ctx context.Context, conn redis.Conn, cursor, pattern string) (string, []interface{}, error) {
	values, err := redis.Values(wacRoutingRedisDo(ctx, conn, "SCAN", cursor, "MATCH", pattern, "COUNT", wacRoutingCleanupScanCount))
	if err != nil {
		return "", nil, err
	}
	if len(values) != 2 {
		return "", nil, fmt.Errorf("unexpected SCAN reply with %d elements", len(values))
	}
	next, err := redis.String(values[0], nil)
	if err != nil {
		return "", nil, err
	}
	keys, err := redis.Values(values[1], nil)
	if err != nil {
		return "", nil, err
	}
	return next, keys, nil
}

func deleteWACThreadOwnerKeyBatch(ctx context.Context, conn redis.Conn, keys []interface{}) (int, error) {
	return redis.Int(wacRoutingRedisDo(ctx, conn, "DEL", keys...))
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
