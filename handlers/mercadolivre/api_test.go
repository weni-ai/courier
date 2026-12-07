package mercadolivre

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/nyaruka/courier/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyStatus(t *testing.T) {
	transportErr := errors.New("dial tcp: connection refused")

	tcs := []struct {
		label    string
		rr       *utils.RequestResponse
		err      error
		expected fetchStatus
	}{
		{"200", &utils.RequestResponse{StatusCode: 200}, nil, fetchOK},
		{"206 without missing content", &utils.RequestResponse{StatusCode: 206}, nil, fetchOK},
		{"401", &utils.RequestResponse{StatusCode: 401}, transportErr, fetchRetry},
		{"429", &utils.RequestResponse{StatusCode: 429}, transportErr, fetchRetry},
		{"500", &utils.RequestResponse{StatusCode: 500}, transportErr, fetchRetry},
		{"503", &utils.RequestResponse{StatusCode: 503}, transportErr, fetchRetry},
		{"transport error", &utils.RequestResponse{Status: utils.RRConnectionFailure}, transportErr, fetchRetry},
		{"context deadline", &utils.RequestResponse{Status: utils.RRConnectionFailure}, context.DeadlineExceeded, fetchRetry},
		{"no response", nil, transportErr, fetchRetry},
		{"404", &utils.RequestResponse{StatusCode: 404}, transportErr, fetchNotFound},
		{"400", &utils.RequestResponse{StatusCode: 400}, transportErr, fetchRejected},
		{"403", &utils.RequestResponse{StatusCode: 403}, transportErr, fetchRejected},
	}

	for _, tc := range tcs {
		assert.Equal(t, tc.expected, classifyStatus(tc.rr, tc.err), tc.label)
	}
}

func TestFetch(t *testing.T) {
	stub := newMLStub(t)
	h := newTestHandler()
	channel := newMLChannel(nil)
	query := url.Values{"tag": []string{"post_sale"}, "mark_as_read": []string{"false"}}

	rr, log, status, err := h.fetch(context.Background(), channel, testAccessToken, "/messages/"+testMessageID, query)
	require.NoError(t, err)
	assert.Equal(t, fetchOK, status)
	assert.Equal(t, http.StatusOK, rr.StatusCode)

	requests := stub.recorded()
	require.Len(t, requests, 1)
	assert.Equal(t, http.MethodGet, requests[0].method)
	assert.Equal(t, "Bearer "+testAccessToken, requests[0].header.Get("Authorization"))
	assert.Equal(t, utils.HTTPUserAgent, requests[0].header.Get("User-Agent"))
	assert.Equal(t, query, requests[0].query)

	require.NotNil(t, log)
	assert.Equal(t, fetchLogDescription, log.Description)
	assert.Equal(t, channel, log.Channel)
	assert.Empty(t, log.Error)
	assert.Contains(t, log.Request, "Authorization: "+redactedHeaderValue)
	assert.NotContains(t, log.Request, testAccessToken)

	t.Run("server error", func(t *testing.T) {
		stub.set("/orders/1", stubResponse{status: http.StatusInternalServerError, body: `{"error":"internal"}`})
		_, log, status, err := h.fetch(context.Background(), channel, testAccessToken, "/orders/1", nil)
		assert.Error(t, err)
		assert.Equal(t, fetchRetry, status)
		assert.Equal(t, fetchLogErrorDescription, log.Description)
		assert.NotEmpty(t, log.Error)
		assert.NotContains(t, log.Request, testAccessToken)
	})

	t.Run("not found", func(t *testing.T) {
		_, _, status, _ := h.fetch(context.Background(), channel, testAccessToken, "/orders/404", nil)
		assert.Equal(t, fetchNotFound, status)
	})

	t.Run("caller deadline", func(t *testing.T) {
		stub.set("/orders/2", stubResponse{file: "order.json", delay: 2 * time.Second})
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, log, status, err := h.fetch(ctx, channel, testAccessToken, "/orders/2", nil)
		assert.Error(t, err)
		assert.Equal(t, fetchRetry, status)
		assert.Less(t, int64(time.Since(start)), int64(time.Second))
		assert.Equal(t, fetchLogErrorDescription, log.Description)
		assert.NotContains(t, log.Request, testAccessToken)
	})
}

func TestFetchContentMissing(t *testing.T) {
	stub := newMLStub(t)
	stub.set("/orders/"+testPackID, stubResponse{status: http.StatusPartialContent, file: "order_partial.json", headers: map[string]string{headerContentMissing: "buyer,shipping"}})

	rr, _, status, err := newTestHandler().fetch(context.Background(), newMLChannel(nil), testAccessToken, "/orders/"+testPackID, nil)
	require.NoError(t, err)
	assert.Equal(t, fetchOK, status)
	assert.Equal(t, http.StatusPartialContent, rr.StatusCode)
	assert.Equal(t, "buyer,shipping", responseHeader(rr, headerContentMissing))
	assert.Equal(t, "", responseHeader(rr, "X-Not-There"))
	assert.Equal(t, "", responseHeader(&utils.RequestResponse{}, headerContentMissing))
}

func TestRedactAuthorization(t *testing.T) {
	original := &utils.RequestResponse{
		Method:     http.MethodGet,
		URL:        "https://api.mercadolibre.com/orders/1",
		StatusCode: 200,
		Request:    "GET /orders/1 HTTP/1.1\r\nHost: api.mercadolibre.com\r\nAuthorization: Bearer secret-token\r\nuser-agent: Courier/vDev\r\n\r\n",
		Response:   "HTTP/1.1 200 OK\r\n\r\n{}",
	}

	redacted := redactAuthorization(original)
	assert.Contains(t, redacted.Request, "Authorization: "+redactedHeaderValue+"\r\n")
	assert.NotContains(t, redacted.Request, "secret-token")
	assert.Contains(t, redacted.Request, "user-agent: Courier/vDev")
	assert.Equal(t, original.Response, redacted.Response)
	assert.Equal(t, original.URL, redacted.URL)

	assert.Contains(t, original.Request, "Bearer secret-token", "the original must not change")

	lower := redactAuthorization(&utils.RequestResponse{Request: "GET / HTTP/1.1\r\nauthorization: Bearer secret-token\r\n\r\n"})
	assert.NotContains(t, lower.Request, "secret-token")
}
