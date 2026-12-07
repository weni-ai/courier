package mercadolivre

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var queueTestNow = time.Date(2026, 12, 4, 13, 0, 0, 0, time.UTC)

const queueTestBody = `{"resource":"0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b","user_id":123456789,"topic":"messages","attempts":1}`

func newTestQueue(t *testing.T) (*inboundQueue, redis.Conn) {
	pool := courier.NewMockBackend().RedisPool()
	conn := pool.Get()
	t.Cleanup(func() { conn.Close() })
	return &inboundQueue{pool: pool}, conn
}

func storedEnvelope(t *testing.T, conn redis.Conn, id string) map[string]interface{} {
	raw, err := redis.String(conn.Do("HGET", itemsKey, id))
	require.NoError(t, err)
	envelope := map[string]interface{}{}
	require.NoError(t, json.Unmarshal([]byte(raw), &envelope))
	return envelope
}

func pendingScore(t *testing.T, conn redis.Conn, id string) int64 {
	score, err := redis.Int64(conn.Do("ZSCORE", pendingKey, id))
	require.NoError(t, err)
	return score
}

func assertItemGone(t *testing.T, conn redis.Conn, id string) {
	exists, err := redis.Bool(conn.Do("HEXISTS", itemsKey, id))
	require.NoError(t, err)
	assert.False(t, exists, "item still in %s", itemsKey)
	_, err = redis.Int64(conn.Do("ZSCORE", pendingKey, id))
	assert.Equal(t, redis.ErrNil, err, "item still in %s", pendingKey)
}

func deadEntries(t *testing.T, conn redis.Conn) []map[string]interface{} {
	raws, err := redis.Strings(conn.Do("LRANGE", deadKey, 0, -1))
	require.NoError(t, err)
	entries := make([]map[string]interface{}, 0, len(raws))
	for _, raw := range raws {
		entry := map[string]interface{}{}
		require.NoError(t, json.Unmarshal([]byte(raw), &entry))
		entries = append(entries, entry)
	}
	return entries
}

func millis(t time.Time) int64 { return t.UnixNano() / int64(time.Millisecond) }

func TestQueueEnqueueClaimComplete(t *testing.T) {
	q, conn := newTestQueue(t)

	id, err := q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)
	require.NotEmpty(t, id)

	envelope := storedEnvelope(t, conn, id)
	assert.Equal(t, float64(envelopeVersion), envelope["v"])
	assert.Equal(t, id, envelope["id"])
	assert.Equal(t, queueTestBody, envelope["body"])
	assert.Equal(t, "2026-12-04T13:00:00Z", envelope["received_on"])
	assert.Equal(t, float64(0), envelope["attempts"])
	assert.Equal(t, "", envelope["lease"])
	assert.Equal(t, millis(queueTestNow), pendingScore(t, conn, id))

	item, status, err := q.claim(queueTestNow)
	require.NoError(t, err)
	require.Equal(t, claimOK, status)
	assert.Equal(t, id, item.ID)
	assert.Equal(t, envelopeVersion, item.Version)
	assert.Equal(t, queueTestBody, item.Body)
	assert.Equal(t, 1, item.Attempts)
	assert.NotEmpty(t, item.Lease)
	assert.Equal(t, millis(queueTestNow.Add(itemLeaseDuration)), pendingScore(t, conn, id))
	assert.Equal(t, item.Lease, storedEnvelope(t, conn, id)["lease"])

	again, status, err := q.claim(queueTestNow)
	require.NoError(t, err)
	assert.Equal(t, claimNone, status)
	assert.Nil(t, again)

	require.NoError(t, q.complete(item))
	assertItemGone(t, conn, id)
}

func TestQueueClaimOrder(t *testing.T) {
	q, _ := newTestQueue(t)

	later, err := q.enqueue([]byte(queueTestBody), queueTestNow.Add(2*time.Second))
	require.NoError(t, err)
	first, err := q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)

	item, status, err := q.claim(queueTestNow.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, claimOK, status)
	assert.Equal(t, first, item.ID)

	_, status, err = q.claim(queueTestNow.Add(time.Second))
	require.NoError(t, err)
	assert.Equal(t, claimNone, status)

	item, status, err = q.claim(queueTestNow.Add(3 * time.Second))
	require.NoError(t, err)
	require.Equal(t, claimOK, status)
	assert.Equal(t, later, item.ID)
}

func TestQueueFull(t *testing.T) {
	q, _ := newTestQueue(t)
	defer func(previous int) { maxPendingItems = previous }(maxPendingItems)
	maxPendingItems = 1

	_, err := q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)

	_, err = q.enqueue([]byte(queueTestBody), queueTestNow)
	assert.Equal(t, errQueueFull, err)

	count, err := q.pendingCount()
	require.NoError(t, err)
	assert.Equal(t, 1, count)
}

func TestQueueLeaseGuard(t *testing.T) {
	q, conn := newTestQueue(t)

	id, err := q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)
	item, _, err := q.claim(queueTestNow)
	require.NoError(t, err)

	before := storedEnvelope(t, conn, id)
	scoreBefore := pendingScore(t, conn, id)

	stale := *item
	stale.Lease = "another-lease"
	assert.Equal(t, errLeaseLost, q.complete(&stale))
	assert.Equal(t, errLeaseLost, q.reschedule(&stale, queueTestNow.Add(time.Minute)))
	assert.Equal(t, errLeaseLost, q.deadLetter(&stale, "token_expired", queueTestNow))

	assert.Equal(t, before, storedEnvelope(t, conn, id))
	assert.Equal(t, scoreBefore, pendingScore(t, conn, id))
	assert.Empty(t, deadEntries(t, conn))
}

func TestQueueReschedule(t *testing.T) {
	q, conn := newTestQueue(t)

	id, err := q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)
	item, _, err := q.claim(queueTestNow)
	require.NoError(t, err)

	due := queueTestNow.Add(30 * time.Second)
	require.NoError(t, q.reschedule(item, due))
	assert.Equal(t, millis(due), pendingScore(t, conn, id))
	envelope := storedEnvelope(t, conn, id)
	assert.Equal(t, "", envelope["lease"])
	assert.Equal(t, float64(1), envelope["attempts"])

	_, status, err := q.claim(due.Add(-time.Second))
	require.NoError(t, err)
	assert.Equal(t, claimNone, status)

	item, status, err = q.claim(due)
	require.NoError(t, err)
	require.Equal(t, claimOK, status)
	assert.Equal(t, 2, item.Attempts)
}

func TestQueueDeadLetter(t *testing.T) {
	q, conn := newTestQueue(t)
	defer func(previous int) { deadLetterMaxLength = previous }(deadLetterMaxLength)
	deadLetterMaxLength = 2

	id, err := q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)
	item, _, err := q.claim(queueTestNow)
	require.NoError(t, err)

	require.NoError(t, q.deadLetter(item, "token_expired", queueTestNow))
	assertItemGone(t, conn, id)

	entries := deadEntries(t, conn)
	require.Len(t, entries, 1)
	assert.Equal(t, id, entries[0]["id"])
	assert.Equal(t, queueTestBody, entries[0]["body"])
	assert.Equal(t, "token_expired", entries[0]["last_reason"])
	assert.Equal(t, "2026-12-04T13:00:00Z", entries[0]["dead_on"])

	for i := 0; i < 2; i++ {
		_, err := q.enqueue([]byte(queueTestBody), queueTestNow)
		require.NoError(t, err)
		item, _, err := q.claim(queueTestNow)
		require.NoError(t, err)
		require.NoError(t, q.deadLetter(item, fmt.Sprintf("reason_%d", i), queueTestNow))
	}
	entries = deadEntries(t, conn)
	require.Len(t, entries, 2)
	assert.Equal(t, "reason_1", entries[0]["last_reason"])
}

func TestQueueClaimExhausted(t *testing.T) {
	q, conn := newTestQueue(t)

	id, err := q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)

	envelope := storedEnvelope(t, conn, id)
	envelope["attempts"] = maxItemAttempts
	raw, err := json.Marshal(envelope)
	require.NoError(t, err)
	_, err = conn.Do("HSET", itemsKey, id, raw)
	require.NoError(t, err)

	item, status, err := q.claim(queueTestNow)
	require.NoError(t, err)
	require.Equal(t, claimDead, status)
	assert.Equal(t, id, item.ID)
	assert.Equal(t, maxItemAttempts, item.Attempts)
	assertItemGone(t, conn, id)

	entries := deadEntries(t, conn)
	require.Len(t, entries, 1)
	assert.Equal(t, id, entries[0]["id"])
	assert.Equal(t, reasonAttemptsExhausted, entries[0]["last_reason"])
}

func TestQueueUnknownVersion(t *testing.T) {
	q, conn := newTestQueue(t)

	const id = "6b1b2f0e-9a51-4a0e-8f1e-1c2d3e4f5a6b"
	raw := `{"v":2,"id":"6b1b2f0e-9a51-4a0e-8f1e-1c2d3e4f5a6b","payload":"x","attempts":0}`
	_, err := conn.Do("HSET", itemsKey, id, raw)
	require.NoError(t, err)
	_, err = conn.Do("ZADD", pendingKey, millis(queueTestNow), id)
	require.NoError(t, err)

	item, status, err := q.claim(queueTestNow)
	require.NoError(t, err)
	require.Equal(t, claimUnknownVersion, status)
	assert.Equal(t, id, item.ID)

	stored, err := redis.String(conn.Do("HGET", itemsKey, id))
	require.NoError(t, err)
	assert.Equal(t, raw, stored)
	assert.Equal(t, millis(queueTestNow.Add(itemLeaseDuration)), pendingScore(t, conn, id))
}

func TestQueueLeaseExpiry(t *testing.T) {
	q, _ := newTestQueue(t)

	id, err := q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)
	first, _, err := q.claim(queueTestNow)
	require.NoError(t, err)

	second, status, err := q.claim(queueTestNow.Add(itemLeaseDuration + time.Second))
	require.NoError(t, err)
	require.Equal(t, claimOK, status)
	assert.Equal(t, id, second.ID)
	assert.Equal(t, 2, second.Attempts)
	assert.NotEqual(t, first.Lease, second.Lease)

	assert.Equal(t, errLeaseLost, q.complete(first))
	assert.NoError(t, q.complete(second))
}

func TestRunScriptNoScript(t *testing.T) {
	q, conn := newTestQueue(t)

	echo := newLuaScript(1, `return {KEYS[1], ARGV[1]}`)
	reply, err := redis.Strings(runScript(conn, workerRedisTimeout, echo, "key", "value"))
	require.NoError(t, err)
	assert.Equal(t, []string{"key", "value"}, reply)

	_, err = conn.Do("SCRIPT", "FLUSH")
	require.NoError(t, err)

	reply, err = redis.Strings(runScript(conn, workerRedisTimeout, echo, "key", "again"))
	require.NoError(t, err)
	assert.Equal(t, []string{"key", "again"}, reply)

	_, err = q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)
	_, err = conn.Do("SCRIPT", "FLUSH")
	require.NoError(t, err)
	_, err = q.enqueue([]byte(queueTestBody), queueTestNow)
	require.NoError(t, err)
}

func TestRetryDelay(t *testing.T) {
	tcs := []struct {
		attempts int
		full     time.Duration
	}{
		{0, 5 * time.Second},
		{1, 5 * time.Second},
		{2, 10 * time.Second},
		{3, 20 * time.Second},
		{9, 1280 * time.Second},
		{10, retryMaxBackoff},
		{12, retryMaxBackoff},
		{100, retryMaxBackoff},
	}

	for _, tc := range tcs {
		assert.Equal(t, tc.full/2, retryDelay(tc.attempts, 0), "attempts %d, jitter 0", tc.attempts)
		withJitter := retryDelay(tc.attempts, 0.999)
		assert.GreaterOrEqual(t, int64(withJitter), int64(tc.full/2), "attempts %d", tc.attempts)
		assert.LessOrEqual(t, int64(withJitter), int64(tc.full), "attempts %d", tc.attempts)
	}
}
