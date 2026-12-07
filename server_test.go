package courier

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/nyaruka/courier/billing"
	"github.com/nyaruka/courier/templates"
	"github.com/nyaruka/courier/utils"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
)

func TestServer(t *testing.T) {
	logger := logrus.New()
	config := NewConfig()
	config.StatusUsername = "admin"
	config.StatusPassword = "password123"
	config.EnablePprof = false

	server := NewServerWithLogger(config, NewMockBackend(), logger)
	server.Start()
	defer server.Stop()

	billingClient, err := billing.NewRMQBillingResilientClient(
		"amqp://"+envOr("RABBITMQ_HOST", "localhost")+":5672/",
		config.RabbitmqRetryPubAttempts,
		config.RabbitmqRetryPubDelay,
		config.BillingExchangeName,
	)
	if err != nil {
		logrus.Fatalf("Error creating billing RabbitMQ client: %v", err)
	}
	server.SetBilling(billingClient)

	templatesClient, err := templates.NewRMQTemplateClient(
		"amqp://"+envOr("RABBITMQ_HOST", "localhost")+":5672/",
		config.RabbitmqRetryPubAttempts,
		config.RabbitmqRetryPubDelay,
		config.TemplatesExchangeName,
	)
	if err != nil {
		logrus.Fatalf("Error creating templates RabbitMQ client: %v", err)
	}
	server.SetTemplates(templatesClient)

	// wait for server to come up
	time.Sleep(100 * time.Millisecond)

	// hit our main pages, this is admitedly mostly in the name of coverage
	req, _ := http.NewRequest("GET", "http://localhost:8080/", nil)
	rr, err := utils.MakeHTTPRequest(req)
	assert.NoError(t, err)
	assert.Contains(t, string(rr.Body), "courier")

	// status page without auth
	req, _ = http.NewRequest("GET", "http://localhost:8080/status", nil)
	rr, err = utils.MakeHTTPRequest(req)
	assert.Error(t, err)
	assert.Equal(t, 401, rr.StatusCode)

	// status page with auth
	req, _ = http.NewRequest("GET", "http://localhost:8080/status", nil)
	req.SetBasicAuth("admin", "password123")
	rr, err = utils.MakeHTTPRequest(req)
	assert.NoError(t, err)
	assert.Contains(t, string(rr.Body), "courier")

	// hit an invalid path
	req, _ = http.NewRequest("GET", "http://localhost:8080/notthere", nil)
	rr, err = utils.MakeHTTPRequest(req)
	assert.Error(t, err)
	assert.Contains(t, string(rr.Body), "not found")

	// invalid method
	req, _ = http.NewRequest("POST", "http://localhost:8080/", nil)
	rr, err = utils.MakeHTTPRequest(req)
	assert.Error(t, err)
	assert.Contains(t, string(rr.Body), "method not allowed")

	// health check
	req, _ = http.NewRequest("GET", "http://localhost:8080/c/health", nil)
	rr, err = utils.MakeHTTPRequest(req)
	assert.NoError(t, err)
	assert.Equal(t, 200, rr.StatusCode)
}

func TestServerDoesNotCompressResponses(t *testing.T) {
	server := NewServerWithLogger(NewConfig(), NewMockBackend(), logrus.New())

	req := httptest.NewRequest(http.MethodGet, "/not-a-route", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rr := httptest.NewRecorder()

	server.Router().ServeHTTP(rr, req)

	assert.Equal(t, http.StatusNotFound, rr.Code)
	assert.Empty(t, rr.Header().Get("Content-Encoding"))
	assert.Contains(t, rr.Body.String(), "not found")
}

func TestSanitizeBody(t *testing.T) {
	tcs := []struct {
		Label  string
		Body   string
		Result string
	}{
		{
			"empty",
			"",
			"",
		},
		{
			"valid",
			"POST /v1/messages HTTP/1.1\r\nContent-Length: 125\r\n\r\nBody",
			"POST /v1/messages HTTP/1.1\r\nContent-Length: 125\r\n\r\nBody",
		},
		{
			"application/octet-stream",
			"POST /v1/messages HTTP/1.1\r\nContent-Length: 125\r\n\r\nJFIF``C",
			"POST /v1/messages HTTP/1.1\r\nContent-Length: 125\r\n\r\nOmitting non text body of type: application/octet-stream",
		},
	}

	for _, tc := range tcs {
		result := sanitizeBody(tc.Body)
		assert.Equal(t, tc.Result, result, "%s: unexpected result", tc.Label)
	}
}

type billingCall struct {
	msg        billing.Message
	routingKey string
}

type fakeBillingClient struct {
	mu    sync.Mutex
	calls []billingCall
}

func (c *fakeBillingClient) Send(msg billing.Message, routingKey string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, billingCall{msg, routingKey})
	return nil
}

func (c *fakeBillingClient) SendAsync(msg billing.Message, routingKey string, pre func(), post func()) {
	c.Send(msg, routingKey)
}

func TestHandleReceivedMsgBilling(t *testing.T) {
	backend := NewMockBackend()
	s := NewServer(NewConfig(), backend)
	fake := &fakeBillingClient{}
	s.SetBilling(fake)

	channel := NewMockChannel("dbc126ed-66bc-4e28-b67b-81dc3327c95d", "ML", "123456789", "", nil)
	msg := backend.NewIncomingMsg(channel, urns.URN("tel:+12065551212"), "hello").WithExternalID("ext-1")

	assert.NoError(t, HandleReceivedMsgBilling(s, msg))

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if assert.Len(t, fake.calls, 1) {
		call := fake.calls[0]
		assert.Equal(t, billing.RoutingKeyCreate, call.routingKey)
		assert.Equal(t, "dbc126ed-66bc-4e28-b67b-81dc3327c95d", call.msg.ChannelUUID)
		assert.Equal(t, "ML", call.msg.ChannelType)
		assert.Equal(t, "ext-1", call.msg.MessageID)
		assert.Equal(t, "I", call.msg.Direction)
	}
}
