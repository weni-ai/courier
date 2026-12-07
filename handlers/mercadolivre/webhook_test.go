package mercadolivre

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebhookAccepted(t *testing.T) {
	stub := newMLStub(t)
	h := newTestHandler()

	messages := fixture(t, notificationMessagesFile)
	questions := fixture(t, notificationQuestionsFile)

	handlers.RunChannelTestCases(t, []courier.Channel{newMLChannel(nil)}, h, []handlers.ChannelHandleTestCase{
		{Label: "post-sale notification", URL: receiveURL, Data: messages, Status: 200, Response: `"message":"Accepted"`, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
		{Label: "pre-sale notification", URL: receiveURL, Data: questions, Status: 200, Response: `"info":"queued"`},
	})

	assert.ElementsMatch(t, []string{messages, questions}, queuedBodies(t, h.queue.pool))
	assert.Equal(t, 0, stub.requestCount(), "the webhook must not call the ML API")
}

func TestWebhookIgnored(t *testing.T) {
	stub := newMLStub(t)
	h := newTestHandler()

	ignored := func(label, body, details string) handlers.ChannelHandleTestCase {
		return handlers.ChannelHandleTestCase{
			Label: label, URL: receiveURL, Data: body, Status: 200, Response: `"message":"Ignored","data":[{"type":"info","info":"` + details + `"}]`,
			NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		}
	}

	handlers.RunChannelTestCases(t, []courier.Channel{newMLChannel(nil)}, h, []handlers.ChannelHandleTestCase{
		ignored("read action", notificationWith(t, notificationMessagesFile, map[string]interface{}{"actions": []string{"read"}}), "action not created"),
		ignored("no actions", notificationWith(t, notificationMessagesFile, map[string]interface{}{"actions": nil}), "action not created"),
		ignored("orders_v2 topic", notificationWith(t, notificationMessagesFile, map[string]interface{}{"topic": "orders_v2"}), "topic out of scope"),
		ignored("items topic", notificationWith(t, notificationMessagesFile, map[string]interface{}{"topic": "items"}), "topic out of scope"),
		ignored("vis_leads topic", notificationWith(t, notificationMessagesFile, map[string]interface{}{"topic": "vis_leads"}), "topic out of scope"),
		ignored("application mismatch", notificationWith(t, notificationMessagesFile, map[string]interface{}{"application_id": 1111}), "application mismatch"),
		ignored("application missing", notificationWith(t, notificationQuestionsFile, map[string]interface{}{"application_id": nil}), "application mismatch"),
		ignored("bad message resource", notificationWith(t, notificationMessagesFile, map[string]interface{}{"resource": "../x"}), "invalid resource"),
		ignored("bad question resource", notificationWith(t, notificationQuestionsFile, map[string]interface{}{"resource": "/questions/abc"}), "invalid resource"),
	})

	assert.Empty(t, queuedBodies(t, h.queue.pool))
	assert.Equal(t, 0, stub.requestCount())
}

func TestWebhookInvalid(t *testing.T) {
	backend := newFaultyBackend()
	s, h := newTestServerWithChannel(t, backend, newMLChannel(nil))

	tcs := []struct {
		label string
		body  string
		error string
	}{
		{"invalid JSON", `{"resource":`, "JSON object"},
		{"missing topic", notificationWith(t, notificationMessagesFile, map[string]interface{}{"topic": nil}), "topic"},
		{"user_id with a letter", notificationWith(t, notificationMessagesFile, map[string]interface{}{"user_id": "12a"}), "user_id"},
		{"body over the cap", notificationWith(t, notificationMessagesFile, map[string]interface{}{"resource": strings.Repeat("a", maxNotificationBodyBytes)}), "body too large"},
	}
	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			response := postNotification(t, s, tc.body)
			assert.Equal(t, http.StatusBadRequest, response.Code)
			assert.Contains(t, response.Body.String(), tc.error)
		})
	}

	assert.Empty(t, queuedBodies(t, h.queue.pool))
}

func TestWebhookAppIDUnset(t *testing.T) {
	backend := newFaultyBackend()
	backend.AddChannel(newMLChannel(nil))
	s := handlers.NewTestServer(backend)
	s.Config().MercadolivreAppID = ""
	h := newTestHandler()
	require.NoError(t, h.Initialize(s))

	response := postNotification(t, s, fixture(t, notificationMessagesFile))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), "service unavailable")
	assert.Empty(t, queuedBodies(t, backend.MockBackend.RedisPool()))
}

func TestWebhookEnqueueFailure(t *testing.T) {
	backend := newFaultyBackend()
	backend.redisPool = &redis.Pool{
		Dial: func() (redis.Conn, error) { return redis.Dial("tcp", "127.0.0.1:1") },
	}
	s, _ := newTestServerWithChannel(t, backend, newMLChannel(nil))

	response := postNotification(t, s, fixture(t, notificationMessagesFile))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), "service unavailable")
}

func TestWebhookQueueFull(t *testing.T) {
	defer func(previous int) { maxPendingItems = previous }(maxPendingItems)
	maxPendingItems = 1

	backend := newFaultyBackend()
	s, h := newTestServerWithChannel(t, backend, newMLChannel(nil))

	assert.Equal(t, http.StatusOK, postNotification(t, s, fixture(t, notificationMessagesFile)).Code)
	response := postNotification(t, s, fixture(t, notificationQuestionsFile))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), "service unavailable")
	assert.Len(t, queuedBodies(t, h.queue.pool), 1)
}

// TestWebhookLatency guards against blocking work in the request path; it is not a load test.
func TestWebhookLatency(t *testing.T) {
	stub := newMLStub(t)
	backend := newFaultyBackend()
	s, _ := newTestServerWithChannel(t, backend, newMLChannel(nil))
	body := fixture(t, notificationMessagesFile)

	for i := 0; i < 200; i++ {
		start := time.Now()
		response := postNotification(t, s, body)
		elapsed := time.Since(start)
		require.Equal(t, http.StatusOK, response.Code)
		require.Less(t, int64(elapsed), int64(500*time.Millisecond), "request %d took %s", i, elapsed)
	}
	assert.Equal(t, 0, stub.requestCount())
}

func TestWebhookMethods(t *testing.T) {
	backend := newFaultyBackend()
	s, h := newTestServerWithChannel(t, backend, newMLChannel(nil))

	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			req := httptest.NewRequest(method, "https://"+s.Config().Domain+receiveURL, strings.NewReader(fixture(t, notificationMessagesFile)))
			req.Header.Set("Content-Type", "application/json")
			recorder := httptest.NewRecorder()
			s.Router().ServeHTTP(recorder, req)

			assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
		})
	}

	assert.Empty(t, queuedBodies(t, h.queue.pool), "a valid notification sent with another verb must not be queued")
}
