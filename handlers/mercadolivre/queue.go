package mercadolivre

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/gocommon/uuids"
)

const (
	pendingKey = "ml:inbound:pending"
	itemsKey   = "ml:inbound:items"
	deadKey    = "ml:inbound:dead"

	reasonAttemptsExhausted = "attempts_exhausted"

	claimReplyClaimed        = "claimed"
	claimReplyDead           = "dead"
	claimReplyUnknownVersion = "unknown_version"
	claimReplyMissing        = "missing"

	noScriptErrorPrefix = "NOSCRIPT "
)

var (
	errQueueFull = errors.New("inbound queue is full")
	errLeaseLost = errors.New("item lease lost")
)

type claimStatus int

const (
	claimNone claimStatus = iota
	claimOK
	claimDead
	claimUnknownVersion
	claimMissing
)

// queueItem is the envelope stored in ml:inbound:items for each notification delivery
type queueItem struct {
	Version    int    `json:"v"`
	ID         string `json:"id"`
	Body       string `json:"body"`
	ReceivedOn string `json:"received_on"`
	Attempts   int    `json:"attempts"`
	Lease      string `json:"lease"`
}

type inboundQueue struct {
	pool *redis.Pool
}

type luaScript struct {
	keyCount int
	src      string
	hash     string
}

func newLuaScript(keyCount int, src string) *luaScript {
	return &luaScript{keyCount: keyCount, src: src, hash: redis.NewScript(keyCount, src).Hash()}
}

// runScript does what redis.Script.Do does, with a timeout on each call (redis.Script.Do has none)
func runScript(conn redis.Conn, timeout time.Duration, script *luaScript, keysAndArgs ...interface{}) (interface{}, error) {
	args := make([]interface{}, 0, len(keysAndArgs)+2)
	args = append(args, script.hash, script.keyCount)
	args = append(args, keysAndArgs...)

	reply, err := redis.DoWithTimeout(conn, timeout, "EVALSHA", args...)
	if redisErr, isRedisErr := err.(redis.Error); isRedisErr && strings.HasPrefix(string(redisErr), noScriptErrorPrefix) {
		args[0] = script.src
		reply, err = redis.DoWithTimeout(conn, timeout, "EVAL", args...)
	}
	return reply, err
}

// KEYS: pending, items. ARGV: item_id, envelope, now_ms, max_pending
var enqueueScript = newLuaScript(2, `
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[4]) then
  return 0
end
redis.call('HSET', KEYS[2], ARGV[1], ARGV[2])
redis.call('ZADD', KEYS[1], ARGV[3], ARGV[1])
return 1
`)

// KEYS: pending, items, dead. ARGV: now_ms, lease, lease_ms, max_attempts, dead_max_length, envelope_version, dead_on, exhausted_reason
var claimScript = newLuaScript(3, `
local ids = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', ARGV[1], 'LIMIT', 0, 1)
if #ids == 0 then
  return false
end
local id = ids[1]
local leaseUntil = tonumber(ARGV[1]) + tonumber(ARGV[3])

local raw = redis.call('HGET', KEYS[2], id)
if not raw then
  redis.call('ZREM', KEYS[1], id)
  return {'`+claimReplyMissing+`', id}
end

local decoded, item = pcall(cjson.decode, raw)
if not decoded or type(item) ~= 'table' or item['v'] ~= tonumber(ARGV[6]) then
  redis.call('ZADD', KEYS[1], leaseUntil, id)
  return {'`+claimReplyUnknownVersion+`', id}
end

if item['attempts'] >= tonumber(ARGV[4]) then
  item['last_reason'] = ARGV[8]
  item['dead_on'] = ARGV[7]
  local dead = cjson.encode(item)
  redis.call('LPUSH', KEYS[3], dead)
  redis.call('LTRIM', KEYS[3], 0, tonumber(ARGV[5]) - 1)
  redis.call('ZREM', KEYS[1], id)
  redis.call('HDEL', KEYS[2], id)
  return {'`+claimReplyDead+`', dead}
end

item['attempts'] = item['attempts'] + 1
item['lease'] = ARGV[2]
local updated = cjson.encode(item)
redis.call('HSET', KEYS[2], id, updated)
redis.call('ZADD', KEYS[1], leaseUntil, id)
return {'`+claimReplyClaimed+`', updated}
`)

// leaseGuard loads the item into "item" and returns 0 unless it still carries the caller's lease (ARGV[2])
const leaseGuard = `
local raw = redis.call('HGET', KEYS[2], ARGV[1])
if not raw then
  return 0
end
local item = cjson.decode(raw)
if item['lease'] ~= ARGV[2] then
  return 0
end
`

// KEYS: pending, items. ARGV: item_id, lease
var completeScript = newLuaScript(2, leaseGuard+`
redis.call('ZREM', KEYS[1], ARGV[1])
redis.call('HDEL', KEYS[2], ARGV[1])
return 1
`)

// KEYS: pending, items. ARGV: item_id, lease, due_ms
var rescheduleScript = newLuaScript(2, leaseGuard+`
item['lease'] = ''
redis.call('HSET', KEYS[2], ARGV[1], cjson.encode(item))
redis.call('ZADD', KEYS[1], ARGV[3], ARGV[1])
return 1
`)

// KEYS: pending, items, dead. ARGV: item_id, lease, last_reason, dead_on, dead_max_length
var deadLetterScript = newLuaScript(3, leaseGuard+`
item['last_reason'] = ARGV[3]
item['dead_on'] = ARGV[4]
redis.call('LPUSH', KEYS[3], cjson.encode(item))
redis.call('LTRIM', KEYS[3], 0, tonumber(ARGV[5]) - 1)
redis.call('ZREM', KEYS[1], ARGV[1])
redis.call('HDEL', KEYS[2], ARGV[1])
return 1
`)

// enqueue stores the raw notification as a new item due now
func (q *inboundQueue) enqueue(body []byte, now time.Time) (string, error) {
	id := string(uuids.New())
	envelope, err := json.Marshal(&queueItem{
		Version:    envelopeVersion,
		ID:         id,
		Body:       string(body),
		ReceivedOn: formatTime(now),
	})
	if err != nil {
		return "", err
	}

	conn := q.pool.Get()
	defer conn.Close()

	queued, err := redis.Int(runScript(conn, enqueueRedisTimeout, enqueueScript, pendingKey, itemsKey, id, envelope, toMillis(now), maxPendingItems))
	if err != nil {
		return "", err
	}
	if queued == 0 {
		return "", errQueueFull
	}
	return id, nil
}

// claim leases the next due item. For claimDead the item was already moved to the dead-letter list; for
// claimUnknownVersion and claimMissing only the item ID is known.
func (q *inboundQueue) claim(now time.Time) (*queueItem, claimStatus, error) {
	conn := q.pool.Get()
	defer conn.Close()

	reply, err := redis.Values(runScript(conn, workerRedisTimeout, claimScript, pendingKey, itemsKey, deadKey,
		toMillis(now), string(uuids.New()), itemLeaseDuration.Milliseconds(), maxItemAttempts, deadLetterMaxLength,
		envelopeVersion, formatTime(now), reasonAttemptsExhausted))
	if err == redis.ErrNil {
		return nil, claimNone, nil
	}
	if err != nil {
		return nil, claimNone, err
	}

	var kind, payload string
	if _, err := redis.Scan(reply, &kind, &payload); err != nil {
		return nil, claimNone, err
	}

	switch kind {
	case claimReplyUnknownVersion:
		return &queueItem{ID: payload}, claimUnknownVersion, nil
	case claimReplyMissing:
		return &queueItem{ID: payload}, claimMissing, nil
	}

	item := &queueItem{}
	if err := json.Unmarshal([]byte(payload), item); err != nil {
		return nil, claimNone, err
	}
	if kind == claimReplyDead {
		return item, claimDead, nil
	}
	return item, claimOK, nil
}

// complete removes the item, as long as it still carries this worker's lease
func (q *inboundQueue) complete(item *queueItem) error {
	return q.runLeased(completeScript, pendingKey, itemsKey, item.ID, item.Lease)
}

// reschedule makes the item due again at the given time and clears its lease
func (q *inboundQueue) reschedule(item *queueItem, due time.Time) error {
	return q.runLeased(rescheduleScript, pendingKey, itemsKey, item.ID, item.Lease, toMillis(due))
}

// deadLetter moves the item to the dead-letter list with the reason of its last failure
func (q *inboundQueue) deadLetter(item *queueItem, reason string, now time.Time) error {
	return q.runLeased(deadLetterScript, pendingKey, itemsKey, deadKey, item.ID, item.Lease, reason, formatTime(now), deadLetterMaxLength)
}

func (q *inboundQueue) runLeased(script *luaScript, keysAndArgs ...interface{}) error {
	conn := q.pool.Get()
	defer conn.Close()

	done, err := redis.Int(runScript(conn, workerRedisTimeout, script, keysAndArgs...))
	if err != nil {
		return err
	}
	if done == 0 {
		return errLeaseLost
	}
	return nil
}

// pendingCount returns how many items are queued, leased ones included
func (q *inboundQueue) pendingCount() (int, error) {
	conn := q.pool.Get()
	defer conn.Close()

	return redis.Int(redis.DoWithTimeout(conn, workerRedisTimeout, "ZCARD", pendingKey))
}

// retryDelay is the exponential backoff for the given attempt, capped at retryMaxBackoff. Half of it is fixed and
// the other half is scaled by jitter, which must be in [0, 1).
func retryDelay(attempts int, jitter float64) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	delay := retryMaxBackoff
	if shift := uint(attempts - 1); shift < 32 && retryBaseBackoff<<shift < retryMaxBackoff {
		delay = retryBaseBackoff << shift
	}
	half := delay / 2
	return half + time.Duration(jitter*float64(delay-half))
}

func toMillis(t time.Time) int64 {
	return t.UnixNano() / int64(time.Millisecond)
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
