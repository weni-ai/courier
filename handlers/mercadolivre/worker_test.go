package mercadolivre

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// workerHarness is a test server with workers disabled, the ML stub and captured logs; items are processed by
// calling processNext directly
type workerHarness struct {
	t       *testing.T
	backend *faultyBackend
	server  courier.Server
	h       *handler
	stub    *mlStub
	logs    *handlers.LogCaptureHook
	conn    redis.Conn
}

func newWorkerHarness(t *testing.T, channel courier.Channel, configure func(*faultyBackend)) *workerHarness {
	stub := newMLStub(t)
	backend := newFaultyBackend()
	if configure != nil {
		configure(backend)
	}
	s, h := newTestServerWithChannel(t, backend, channel)
	conn := backend.MockBackend.RedisPool().Get()
	t.Cleanup(func() { conn.Close() })
	return &workerHarness{t: t, backend: backend, server: s, h: h, stub: stub, logs: handlers.CaptureLogs(t), conn: conn}
}

// post sends a notification through the router and returns the ID of the item it queued
func (w *workerHarness) post(body string) string {
	before := w.itemIDs()
	resp := postNotification(w.t, w.server, body)
	require.Equal(w.t, http.StatusOK, resp.Code, resp.Body.String())
	for _, id := range w.itemIDs() {
		if !contains(before, id) {
			return id
		}
	}
	require.FailNow(w.t, "notification was not queued", resp.Body.String())
	return ""
}

func (w *workerHarness) itemIDs() []string {
	ids, err := redis.Strings(w.conn.Do("HKEYS", itemsKey))
	require.NoError(w.t, err)
	return ids
}

func (w *workerHarness) process(now time.Time) bool {
	processed, err := w.h.processNext(context.Background(), now)
	require.NoError(w.t, err)
	return processed
}

// outcomeEntry is the last log entry that reports the outcome of the item
func (w *workerHarness) outcomeEntry(itemID string) *logrus.Entry {
	var found *logrus.Entry
	for _, entry := range w.logs.Entries() {
		if entry.Data["item_id"] == itemID && entry.Data["outcome"] != nil {
			found = entry
		}
	}
	require.NotNil(w.t, found, "no outcome logged for item %s", itemID)
	return found
}

func (w *workerHarness) assertOutcome(itemID, outcome, reason string, level logrus.Level) *logrus.Entry {
	entry := w.outcomeEntry(itemID)
	assert.Equal(w.t, outcome, entry.Data["outcome"], "outcome")
	assert.Equal(w.t, reason, entry.Data["reason"], "reason")
	assert.Equal(w.t, level, entry.Level, "level")
	return entry
}

func (w *workerHarness) assertRescheduled(itemID string, attempts int, now time.Time) {
	envelope := storedEnvelope(w.t, w.conn, itemID)
	assert.EqualValues(w.t, attempts, envelope["attempts"])
	assert.Equal(w.t, "", envelope["lease"])
	assert.Greater(w.t, pendingScore(w.t, w.conn, itemID), millis(now))
}

func (w *workerHarness) reservationKeys() []string {
	keys, err := redis.Strings(w.conn.Do("KEYS", "ml:"+testChannelUUID+":*"))
	require.NoError(w.t, err)
	return keys
}

// assertNoPII checks that no log entry carries the buyer, the token or a message text
func (w *workerHarness) assertNoPII() {
	for _, line := range w.logs.Lines(w.t) {
		assert.NotContains(w.t, line, testBuyerID)
		assert.NotContains(w.t, line, testNickname)
		assert.NotContains(w.t, line, testAccessToken)
		assert.NotContains(w.t, line, "quando meu pedido")
		assert.NotContains(w.t, line, "Tem na cor azul")
	}
}

func messageReservationKey() string {
	return "ml:" + testChannelUUID + ":m:" + testMessageID
}

func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

func TestWorkerNothingDue(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(nil), nil)
	assert.False(t, w.process(time.Now()))
}

func TestWorkerChannelChecks(t *testing.T) {
	tcs := []struct {
		label        string
		channel      courier.Channel
		configure    func(*faultyBackend)
		notification string
		reason       string
	}{
		{
			label:        "unknown seller",
			notification: notificationMessagesFile,
			reason:       reasonChannelNotFound,
		},
		{
			label:        "oauth needs reconnect",
			channel:      newMLChannel(map[string]interface{}{configOAuthStatus: "needs_reconnect"}),
			notification: notificationMessagesFile,
			reason:       "oauth_status_needs_reconnect",
		},
		{
			label:        "post-sale off",
			channel:      newMLChannel(map[string]interface{}{configPostSaleEnabled: false}),
			notification: notificationMessagesFile,
			reason:       reasonPostSaleDisabled,
		},
		{
			label:        "pre-sale off",
			channel:      newMLChannel(map[string]interface{}{configPreSaleEnabled: false}),
			notification: notificationQuestionsFile,
			reason:       reasonPreSaleDisabled,
		},
		{
			label:   "wrong channel type",
			channel: newMLChannel(nil),
			configure: func(b *faultyBackend) {
				b.getChannelByAddress = func(context.Context, courier.ChannelType, courier.ChannelAddress) (courier.Channel, error) {
					return nil, courier.ErrChannelWrongType
				}
			},
			notification: notificationMessagesFile,
			reason:       reasonChannelNotFound,
		},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, tc.channel, tc.configure)
			id := w.post(fixture(t, tc.notification))

			assert.True(t, w.process(time.Now()))
			w.assertOutcome(id, outcomeDiscarded, tc.reason, logrus.InfoLevel)
			assertItemGone(t, w.conn, id)
			assert.Empty(t, w.reservationKeys())
			assert.Zero(t, w.stub.requestCount())
			w.assertNoPII()
		})
	}

	t.Run("lookup error", func(t *testing.T) {
		w := newWorkerHarness(t, newMLChannel(nil), func(b *faultyBackend) {
			b.getChannelByAddress = func(context.Context, courier.ChannelType, courier.ChannelAddress) (courier.Channel, error) {
				return nil, errors.New("connection reset by peer")
			}
		})
		id := w.post(fixture(t, notificationMessagesFile))

		now := time.Now()
		assert.True(t, w.process(now))
		w.assertOutcome(id, outcomeRetry, reasonChannelLookupFailed, logrus.WarnLevel)
		w.assertRescheduled(id, 1, now)
		assert.Zero(t, w.stub.requestCount())
	})
}

func TestWorkerTokenChecks(t *testing.T) {
	tcs := []struct {
		label     string
		overrides map[string]interface{}
		reason    string
		level     logrus.Level
	}{
		{"empty token", map[string]interface{}{configAccessToken: nil}, reasonConfigInvalid, logrus.ErrorLevel},
		{"unparseable expiry", map[string]interface{}{configExpiresAt: "not-a-date"}, reasonConfigInvalid, logrus.ErrorLevel},
		{"expiry inside margin", map[string]interface{}{configExpiresAt: time.Now().Add(time.Minute).UTC().Format(time.RFC3339)}, reasonTokenExpired, logrus.WarnLevel},
		{"expired", map[string]interface{}{configExpiresAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}, reasonTokenExpired, logrus.WarnLevel},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, newMLChannel(tc.overrides), nil)
			id := w.post(fixture(t, notificationMessagesFile))

			now := time.Now()
			assert.True(t, w.process(now))
			w.assertOutcome(id, outcomeRetry, tc.reason, tc.level)
			w.assertRescheduled(id, 1, now)
			assert.Empty(t, w.reservationKeys(), "the reservation must be released")
			assert.Zero(t, w.stub.requestCount())
			w.assertNoPII()
		})
	}
}

func TestWorkerReservationOutcomes(t *testing.T) {
	t.Run("already written", func(t *testing.T) {
		w := newWorkerHarness(t, newMLChannel(nil), nil)
		_, err := w.conn.Do("SET", messageReservationKey(), reservationDone, "PX", 60000)
		require.NoError(t, err)
		id := w.post(fixture(t, notificationMessagesFile))

		assert.True(t, w.process(time.Now()))
		w.assertOutcome(id, outcomeDiscarded, reasonDuplicate, logrus.InfoLevel)
		assertItemGone(t, w.conn, id)
		value, _ := reservationState(t, w.conn, messageReservationKey())
		assert.Equal(t, reservationDone, value)
		assert.Zero(t, w.stub.requestCount())
	})

	t.Run("held by another item", func(t *testing.T) {
		w := newWorkerHarness(t, newMLChannel(nil), nil)
		other := reservationValue("another-item", "another-lease")
		_, err := w.conn.Do("SET", messageReservationKey(), other, "PX", 60000)
		require.NoError(t, err)
		id := w.post(fixture(t, notificationMessagesFile))

		now := time.Now()
		assert.True(t, w.process(now))
		w.assertOutcome(id, outcomeRetry, reasonBusy, logrus.WarnLevel)
		assert.Equal(t, millis(now.Add(reservationBusyRetryDelay)), pendingScore(t, w.conn, id))
		value, _ := reservationState(t, w.conn, messageReservationKey())
		assert.Equal(t, other, value, "another item's reservation must not be released")
		assert.Zero(t, w.stub.requestCount())
	})
}

func TestWorkerDeadLetter(t *testing.T) {
	soon := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)
	w := newWorkerHarness(t, newMLChannel(map[string]interface{}{configExpiresAt: soon}), nil)
	id := w.post(fixture(t, notificationMessagesFile))

	now := time.Now()
	for attempt := 1; attempt < maxItemAttempts; attempt++ {
		require.True(t, w.process(now), "attempt %d", attempt)
		w.assertRescheduled(id, attempt, now)
		now = time.Unix(0, pendingScore(t, w.conn, id)*int64(time.Millisecond))
	}

	require.True(t, w.process(now))
	assertItemGone(t, w.conn, id)
	dead := deadEntries(t, w.conn)
	require.Len(t, dead, 1)
	assert.Equal(t, id, dead[0]["id"])
	assert.Equal(t, reasonTokenExpired, dead[0]["last_reason"])

	entry := w.assertOutcome(id, outcomeDeadLetter, reasonTokenExpired, logrus.ErrorLevel)
	assert.Equal(t, testMessageID, entry.Data["ml_resource"])
	assert.Equal(t, topicMessages, entry.Data["topic"])
	assert.Equal(t, testSellerID, entry.Data["ml_user_id"])
	assert.Equal(t, maxItemAttempts, entry.Data["attempts"])
	assert.Equal(t, testChannelUUID, entry.Data["channel_uuid"])
	assert.Zero(t, w.stub.requestCount())
	w.assertNoPII()
}

func TestWorkerExhaustedAtClaim(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(nil), nil)
	id := w.post(fixture(t, notificationMessagesFile))
	_, err := w.conn.Do("HSET", itemsKey, id, fmt.Sprintf(`{"v":%d,"id":"%s","body":%q,"received_on":"2026-12-04T13:44:33Z","attempts":%d,"lease":""}`,
		envelopeVersion, id, fixture(t, notificationMessagesFile), maxItemAttempts))
	require.NoError(t, err)

	assert.True(t, w.process(time.Now()))
	assertItemGone(t, w.conn, id)
	require.Len(t, deadEntries(t, w.conn), 1)
	entry := w.assertOutcome(id, outcomeDeadLetter, reasonAttemptsExhausted, logrus.ErrorLevel)
	assert.Equal(t, testMessageID, entry.Data["ml_resource"])
	assert.Zero(t, w.stub.requestCount())
}

func TestWorkerEnvelopeVersion(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(nil), nil)
	const id = "4c6f1d2e-8b7a-4e5f-9a0b-1c2d3e4f5a6b"
	raw := fmt.Sprintf(`{"v":2,"id":"%s","body":"{}","received_on":"2026-12-04T13:44:33Z","attempts":0,"lease":""}`, id)
	now := time.Now()
	_, err := w.conn.Do("HSET", itemsKey, id, raw)
	require.NoError(t, err)
	_, err = w.conn.Do("ZADD", pendingKey, millis(now)-1, id)
	require.NoError(t, err)

	assert.True(t, w.process(now))

	stored, err := redis.String(w.conn.Do("HGET", itemsKey, id))
	require.NoError(t, err)
	assert.Equal(t, raw, stored, "an unknown envelope version must be left untouched")

	var logged *logrus.Entry
	for _, entry := range w.logs.Entries() {
		if entry.Data["item_id"] == id {
			logged = entry
		}
	}
	require.NotNil(t, logged)
	assert.Equal(t, logrus.ErrorLevel, logged.Level)
	assert.Equal(t, reasonUnknownVersion, logged.Data["reason"])
}

func TestWorkerPanic(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(nil), func(b *faultyBackend) {
		b.getChannelByAddress = func(context.Context, courier.ChannelType, courier.ChannelAddress) (courier.Channel, error) {
			panic("boom")
		}
	})
	id := w.post(fixture(t, notificationMessagesFile))

	now := time.Now()
	assert.NotPanics(t, func() { assert.True(t, w.process(now)) })
	w.assertOutcome(id, outcomeRetry, reasonPanic, logrus.WarnLevel)
	w.assertRescheduled(id, 1, now)
}

func TestWorkerLoop(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(nil), nil)
	id := w.post(fixture(t, notificationMessagesFile))

	var gaugeCalls int32
	defer func(previous func(float64)) { setPendingGauge = previous }(setPendingGauge)
	setPendingGauge = func(float64) { atomic.AddInt32(&gaugeCalls, 1) }

	wg := w.server.WaitGroup()
	wg.Add(2)
	go w.h.workerLoop(0)
	go w.h.workerLoop(1)

	require.Eventually(t, func() bool {
		for _, entry := range w.logs.Entries() {
			if entry.Data["item_id"] == id && entry.Data["outcome"] != nil {
				return true
			}
		}
		return false
	}, 3*time.Second, 20*time.Millisecond, "the loop did not process the queued item")

	close(w.server.StopChan())
	stopped := make(chan struct{})
	go func() {
		wg.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		require.FailNow(t, "worker loops did not exit after the stop signal")
	}

	assert.Equal(t, int32(1), atomic.LoadInt32(&gaugeCalls), "only loop 0 samples the pending gauge")
}

func TestInitializeStartsWorkers(t *testing.T) {
	start := func(t *testing.T, appID string) *handler {
		newMLStub(t)
		backend := newFaultyBackend()
		backend.AddChannel(newMLChannel(nil))
		s := handlers.NewTestServer(backend)
		s.Config().MercadolivreAppID = appID

		h := newTestHandler()
		h.workersEnabled = true
		require.NoError(t, h.Initialize(s))
		t.Cleanup(func() {
			close(s.StopChan())
			s.WaitGroup().Wait()
		})
		return h
	}

	// attempts is -1 once the item is gone. A read error fails the test (assert, since assert.Eventually runs the
	// condition in another goroutine) instead of passing for "no attempt".
	attempts := func(t *testing.T, h *handler, id string) int {
		conn := h.queue.pool.Get()
		defer conn.Close()
		raw, err := redis.Bytes(conn.Do("HGET", itemsKey, id))
		if err == redis.ErrNil {
			return -1
		}
		item := queueItem{}
		if !assert.NoError(t, err) || !assert.NoError(t, json.Unmarshal(raw, &item)) {
			return -1
		}
		return item.Attempts
	}

	t.Run("app ID set", func(t *testing.T) {
		h := start(t, testAppID)
		id, err := h.queue.enqueue([]byte(fixture(t, notificationMessagesFile)), time.Now())
		require.NoError(t, err)

		assert.Eventually(t, func() bool { return attempts(t, h, id) != 0 }, 3*time.Second, 50*time.Millisecond)
	})

	t.Run("app ID empty", func(t *testing.T) {
		h := start(t, "")
		id, err := h.queue.enqueue([]byte(fixture(t, notificationMessagesFile)), time.Now())
		require.NoError(t, err)

		time.Sleep(3 * time.Second)
		assert.Equal(t, 0, attempts(t, h, id), "no claim may run without the app ID")
	})
}

func TestWorkerRetries(t *testing.T) {
	messagePath := "/messages/" + testMessageID
	ordersPath := "/orders/" + testPackID
	failingLookup := func(context.Context, courier.Channel, string) (courier.Msg, error) {
		return nil, errors.New("connection reset by peer")
	}

	tcs := []struct {
		label   string
		reason  string
		timeout time.Duration
		fail    func(w *workerHarness)
		fix     func(w *workerHarness)
	}{
		{label: "messages 500", reason: "provider_status_500", fail: func(w *workerHarness) {
			w.stub.set(messagePath, stubResponse{status: http.StatusInternalServerError, body: `{}`})
		}},
		{label: "messages 503", reason: "provider_status_503", fail: func(w *workerHarness) {
			w.stub.set(messagePath, stubResponse{status: http.StatusServiceUnavailable, body: `{}`})
		}},
		{label: "messages 429", reason: "provider_status_429", fail: func(w *workerHarness) {
			w.stub.set(messagePath, stubResponse{status: http.StatusTooManyRequests, body: `{}`})
		}},
		{label: "messages 401", reason: "provider_status_401", fail: func(w *workerHarness) {
			w.stub.set(messagePath, stubResponse{status: http.StatusUnauthorized, body: `{}`})
		}},
		{label: "partial order", reason: reasonOrderPartial, fail: func(w *workerHarness) {
			w.stub.set(ordersPath, stubResponse{status: http.StatusPartialContent, file: "order_partial.json", headers: map[string]string{headerContentMissing: "buyer"}})
		}},
		{label: "deadline", reason: reasonProviderUnreachable, timeout: 100 * time.Millisecond, fail: func(w *workerHarness) {
			w.stub.set(messagePath, stubResponse{file: "message_current.json", delay: 2 * time.Second})
		}},
		{label: "write error", reason: reasonWriteFailed, fail: func(w *workerHarness) {
			w.backend.SetErrorOnQueue(true)
		}, fix: func(w *workerHarness) {
			w.backend.SetErrorOnQueue(false)
		}},
		{label: "attachment download error", reason: reasonWriteFailed, fail: func(w *workerHarness) {
			w.stub.set(messagePath, stubResponse{file: "message_attachments.json"})
			w.backend.writeMsg = func(ctx context.Context, msg courier.Msg) error {
				if len(msg.Attachments()) > 0 {
					return errors.New("unable to download attachment: connection reset by peer")
				}
				return w.backend.MockBackend.WriteMsg(ctx, msg)
			}
		}, fix: func(w *workerHarness) {
			w.backend.writeMsg = nil
		}},
		{label: "lookup error", reason: reasonLookupFailed, fail: func(w *workerHarness) {
			w.backend.lookupMsgByExternalID = failingLookup
		}, fix: func(w *workerHarness) {
			w.backend.lookupMsgByExternalID = nil
		}},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, newMLChannel(nil), nil)
			tc.fail(w)
			id := w.post(fixture(t, notificationMessagesFile))

			ctx := context.Background()
			if tc.timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.timeout)
				defer cancel()
			}
			now := time.Now()
			processed, err := w.h.processNext(ctx, now)
			require.NoError(t, err)
			assert.True(t, processed)

			w.assertOutcome(id, outcomeRetry, tc.reason, logrus.WarnLevel)
			assert.Zero(t, w.backend.LenQueuedMsgs())
			w.assertRescheduled(id, 1, now)
			assert.Empty(t, w.reservationKeys(), "the reservation must be released")
			w.assertNoPII()

			if tc.fix != nil {
				tc.fix(w)
			} else {
				w.stub.set(messagePath, stubResponse{file: "message_current.json"})
				w.stub.set(ordersPath, stubResponse{file: "order.json"})
			}
			due := time.Unix(0, pendingScore(t, w.conn, id)*int64(time.Millisecond))
			assert.True(t, w.process(due))
			w.assertOutcome(id, outcomeWritten, "", logrus.InfoLevel)
			assert.Equal(t, 1, w.backend.LenQueuedMsgs())
			assert.Empty(t, w.itemIDs())
		})
	}
}

func TestWorkerConfirmFailure(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(nil), nil)
	w.backend.writeMsg = func(ctx context.Context, msg courier.Msg) error {
		if err := w.backend.MockBackend.WriteMsg(ctx, msg); err != nil {
			return err
		}
		w.backend.AddMsgByExternalID(msg)
		_, err := w.conn.Do("SET", messageReservationKey(), reservationValue("another-item", "another-lease"), "PX", 60000)
		return err
	}
	id := w.post(fixture(t, notificationMessagesFile))

	assert.True(t, w.process(time.Now()))
	w.assertOutcome(id, outcomeWritten, "", logrus.InfoLevel)
	assert.Equal(t, 1, w.backend.LenQueuedMsgs())
	assertItemGone(t, w.conn, id)

	warned := false
	for _, entry := range w.logs.Entries() {
		if entry.Data["item_id"] == id && entry.Data["reason"] == reasonConfirmFailed && entry.Level == logrus.WarnLevel {
			warned = true
		}
	}
	assert.True(t, warned, "a failed confirm must be logged as a warning")

	_, err := w.conn.Do("DEL", messageReservationKey())
	require.NoError(t, err)
	w.backend.writeMsg = nil
	again := w.post(redelivery(t, notificationMessagesFile, 2))

	assert.True(t, w.process(time.Now()))
	w.assertOutcome(again, outcomeDiscarded, reasonDuplicate, logrus.InfoLevel)
	assert.Equal(t, 1, w.backend.LenQueuedMsgs())
}

func TestWorkerLeaseExpiry(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(nil), nil)
	id := w.post(fixture(t, notificationMessagesFile))

	now := time.Now()
	item, status, err := w.h.queue.claim(now)
	require.NoError(t, err)
	require.Equal(t, claimOK, status)
	require.Equal(t, id, item.ID)

	conn := w.h.queue.pool.Get()
	result, err := reserve(conn, messageReservationKey(), item.ID, item.Lease)
	conn.Close()
	require.NoError(t, err)
	require.Equal(t, reserveOK, result)

	// the worker crashes here: the item is neither finished nor its reservation released

	assert.True(t, w.process(now.Add(itemLeaseDuration+time.Second)))
	entry := w.assertOutcome(id, outcomeWritten, "", logrus.InfoLevel)
	assert.Equal(t, 2, entry.Data["attempts"])
	assert.Equal(t, 1, w.backend.LenQueuedMsgs())
	assert.Empty(t, w.itemIDs())
	value, _ := reservationState(t, w.conn, messageReservationKey())
	assert.Equal(t, reservationDone, value)
}

func TestWorkerLogsNoPII(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(map[string]interface{}{configExpiresAt: "not-a-date"}), nil)
	w.post(fixture(t, notificationMessagesFile))
	w.post(fixture(t, notificationQuestionsFile))
	w.post(notificationWith(t, notificationMessagesFile, map[string]interface{}{"user_id": "987654321"}))

	now := time.Now()
	for w.process(now) {
	}

	lines := w.logs.Lines(t)
	assert.NotEmpty(t, lines)
	for _, line := range lines {
		assert.False(t, strings.Contains(line, "msg_urn") || strings.Contains(line, "msg_text"), line)
	}
	w.assertNoPII()
}
