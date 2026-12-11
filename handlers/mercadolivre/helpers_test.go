package mercadolivre

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/gocommon/uuids"
	"github.com/stretchr/testify/require"
)

const (
	testChannelUUID = "8eb23e93-5ecb-45ba-b726-3b064e0c56ab"
	testSellerID    = "123456789"
	testBuyerID     = "555666777"
	testAgentID     = "3037675074"
	testAppID       = "2069392825111111"
	testAccessToken = "test-ml-access-token"
	testItemID      = "MLB1234567890"
	testQuestionID  = "13000000000"
	testPackID      = "2000000000000001"
	testMessageID   = "0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b"
	testNickname    = "COMPRADOR_TESTE"

	testStorageSignature = "X-Amz-Signature=storage-signature"

	receiveURL = "/c/ml/receive"

	notificationMessagesFile  = "notification_messages.json"
	notificationQuestionsFile = "notification_questions.json"
)

func newTestHandler() *handler {
	return &handler{BaseHandler: handlers.NewBaseHandlerWithParams(channelType, channelName, false)}
}

// newMLChannel builds an active ML channel with both switches on; a nil override removes the key
func newMLChannel(overrides map[string]interface{}) *courier.MockChannel {
	config := map[string]interface{}{
		configAccessToken:     testAccessToken,
		configExpiresAt:       time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		configOAuthStatus:     oauthStatusActive,
		configPostSaleEnabled: true,
		configPreSaleEnabled:  true,
	}
	for key, value := range overrides {
		if value == nil {
			delete(config, key)
		} else {
			config[key] = value
		}
	}
	return courier.NewMockChannel(testChannelUUID, string(channelType), testSellerID, "BR", config)
}

func fixture(t testing.TB, name string) string {
	content, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	return string(content)
}

// notificationWith returns a fixture notification with some fields changed; a nil value removes the field
func notificationWith(t testing.TB, name string, changes map[string]interface{}) string {
	decoder := json.NewDecoder(strings.NewReader(fixture(t, name)))
	decoder.UseNumber()
	body := map[string]interface{}{}
	require.NoError(t, decoder.Decode(&body))
	for key, value := range changes {
		if value == nil {
			delete(body, key)
		} else {
			body[key] = value
		}
	}
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	return string(encoded)
}

// redelivery is the fixture as ML sends it again: a new notification id and another attempt number
func redelivery(t testing.TB, name string, attempts int) string {
	return notificationWith(t, name, map[string]interface{}{"_id": string(uuids.New()), "attempts": attempts})
}

type stubResponse struct {
	status  int
	file    string
	body    string
	headers map[string]string
	delay   time.Duration
	chunked bool
}

type recordedRequest struct {
	method string
	path   string
	query  url.Values
	header http.Header
	body   []byte
}

// mlStub serves the ML API from testdata and fails the test on a read that could mark a conversation as read or a
// write without the post-sale tag (AC-07). Paths under /storage/ stand in for Courier's attachment storage.
type mlStub struct {
	t      testing.TB
	server *httptest.Server

	mu        sync.Mutex
	routes    map[string]stubResponse
	sequences map[string][]stubResponse
	requests  []recordedRequest
}

func newMLStub(t testing.TB) *mlStub {
	stub := &mlStub{
		t: t,
		routes: map[string]stubResponse{
			"/messages/" + testMessageID:   {file: "message_current.json"},
			"/packs/" + testPackID:         {file: "pack.json"},
			"/orders/" + testPackID:        {file: "order.json"},
			"/questions/" + testQuestionID: {file: "question_unanswered.json"},
			"/users/" + testBuyerID:        {file: "user.json"},
		},
		sequences: map[string][]stubResponse{},
	}
	stub.server = httptest.NewServer(http.HandlerFunc(stub.serve))

	previous := apiBaseURL
	apiBaseURL = stub.server.URL
	t.Cleanup(func() {
		apiBaseURL = previous
		stub.server.Close()
	})
	return stub
}

// set serves a GET route by path
func (s *mlStub) set(path string, response stubResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[path] = response
}

// setSequence serves the responses in order for a method and path, repeating the last one; it takes precedence over
// the GET routes
func (s *mlStub) setSequence(method, path string, responses ...stubResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sequences[method+" "+path] = responses
}

func (s *mlStub) next(method, path string) (stubResponse, bool) {
	key := method + " " + path
	if sequence := s.sequences[key]; len(sequence) > 0 {
		if len(sequence) > 1 {
			s.sequences[key] = sequence[1:]
		}
		return sequence[0], true
	}
	if method == http.MethodGet {
		route, found := s.routes[path]
		return route, found
	}
	return stubResponse{}, false
}

func (s *mlStub) requestsTo(method, path string) []recordedRequest {
	matching := []recordedRequest{}
	for _, r := range s.recorded() {
		if r.method == method && r.path == path {
			matching = append(matching, r)
		}
	}
	return matching
}

// storageURL is the URL of a file the stub serves as Courier's storage, with a query standing in for its signature
func (s *mlStub) storageURL(name string) string {
	return s.server.URL + "/storage/" + name + "?" + testStorageSignature
}

func (s *mlStub) recorded() []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recordedRequest(nil), s.requests...)
}

func (s *mlStub) requestCount() int {
	return len(s.recorded())
}

func (s *mlStub) requestPaths() []string {
	paths := []string{}
	for _, r := range s.recorded() {
		paths = append(paths, r.path)
	}
	return paths
}

func (s *mlStub) serve(w http.ResponseWriter, r *http.Request) {
	requestBody, _ := io.ReadAll(r.Body)

	s.mu.Lock()
	s.requests = append(s.requests, recordedRequest{method: r.Method, path: r.URL.Path, query: r.URL.Query(), header: r.Header.Clone(), body: requestBody})
	route, found := s.next(r.Method, r.URL.Path)
	s.mu.Unlock()

	s.checkParameters(r)

	if !found {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"message":"resource not found","error":"not_found","status":404}`))
		return
	}

	if route.delay > 0 {
		select {
		case <-time.After(route.delay):
		case <-r.Context().Done():
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	for key, value := range route.headers {
		w.Header().Set(key, value)
	}
	status := route.status
	if status == 0 {
		status = http.StatusOK
	}
	body := route.body
	if route.file != "" {
		content, err := os.ReadFile(filepath.Join("testdata", route.file))
		if err != nil {
			s.t.Errorf("missing fixture %s: %v", route.file, err)
		}
		body = string(content)
	}
	w.WriteHeader(status)
	if route.chunked {
		w.(http.Flusher).Flush()
	}
	w.Write([]byte(body))
}

func (s *mlStub) checkParameters(r *http.Request) {
	query := r.URL.Query()
	if r.Method != http.MethodGet {
		if strings.HasPrefix(r.URL.Path, "/messages/") && query.Get("tag") != "post_sale" {
			s.t.Errorf("message write without tag=post_sale: %s %s", r.Method, r.URL.String())
		}
		if r.URL.Path == "/messages/attachments" && query.Get("site_id") == "" {
			s.t.Errorf("attachment upload without site_id: %s", r.URL.String())
		}
		return
	}

	switch {
	case strings.HasPrefix(r.URL.Path, "/messages/attachments/"):
		if query.Get("tag") != "post_sale" || query.Get("site_id") == "" {
			s.t.Errorf("attachment read without tag=post_sale and site_id: %s", r.URL.String())
		}
	case strings.HasPrefix(r.URL.Path, "/messages/"):
		if query.Get("tag") != "post_sale" || query.Get("mark_as_read") != "false" {
			s.t.Errorf("message read without tag=post_sale and mark_as_read=false: %s", r.URL.String())
		}
	case strings.HasPrefix(r.URL.Path, "/questions/"):
		if query.Get("api_version") != "4" {
			s.t.Errorf("question read without api_version=4: %s", r.URL.String())
		}
	}
}

// faultyBackend records channel logs and lets a test replace single backend calls
type faultyBackend struct {
	*courier.MockBackend

	getChannelByAddress   func(ctx context.Context, channelType courier.ChannelType, address courier.ChannelAddress) (courier.Channel, error)
	lookupMsgByExternalID func(ctx context.Context, channel courier.Channel, externalID string) (courier.Msg, error)
	writeMsg              func(ctx context.Context, msg courier.Msg) error
	redisPool             *redis.Pool

	logsMu sync.Mutex
	logs   []*courier.ChannelLog
}

func newFaultyBackend() *faultyBackend {
	return &faultyBackend{MockBackend: courier.NewMockBackend()}
}

func (b *faultyBackend) GetChannelByAddress(ctx context.Context, channelType courier.ChannelType, address courier.ChannelAddress) (courier.Channel, error) {
	if b.getChannelByAddress != nil {
		return b.getChannelByAddress(ctx, channelType, address)
	}
	return b.MockBackend.GetChannelByAddress(ctx, channelType, address)
}

func (b *faultyBackend) LookupMsgByExternalID(ctx context.Context, channel courier.Channel, externalID string) (courier.Msg, error) {
	if b.lookupMsgByExternalID != nil {
		return b.lookupMsgByExternalID(ctx, channel, externalID)
	}
	return b.MockBackend.LookupMsgByExternalID(ctx, channel, externalID)
}

func (b *faultyBackend) WriteMsg(ctx context.Context, msg courier.Msg) error {
	if b.writeMsg != nil {
		return b.writeMsg(ctx, msg)
	}
	return b.MockBackend.WriteMsg(ctx, msg)
}

func (b *faultyBackend) RedisPool() *redis.Pool {
	if b.redisPool != nil {
		return b.redisPool
	}
	return b.MockBackend.RedisPool()
}

func (b *faultyBackend) WriteChannelLogs(ctx context.Context, logs []*courier.ChannelLog) error {
	b.logsMu.Lock()
	b.logs = append(b.logs, logs...)
	b.logsMu.Unlock()
	return b.MockBackend.WriteChannelLogs(ctx, logs)
}

func (b *faultyBackend) channelLogs() []*courier.ChannelLog {
	b.logsMu.Lock()
	defer b.logsMu.Unlock()
	return append([]*courier.ChannelLog(nil), b.logs...)
}

// newTestServerWithChannel builds the handler, with workers disabled, on a test server that knows the channel
func newTestServerWithChannel(t testing.TB, backend *faultyBackend, channel courier.Channel) (courier.Server, *handler) {
	if channel != nil {
		backend.AddChannel(channel)
	}
	s := handlers.NewTestServer(backend)
	h := newTestHandler()
	require.NoError(t, h.Initialize(s))
	return s, h
}

func postNotification(t testing.TB, s courier.Server, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "https://"+s.Config().Domain+receiveURL, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	s.Router().ServeHTTP(recorder, req)
	return recorder
}

func queuedBodies(t testing.TB, pool *redis.Pool) []string {
	conn := pool.Get()
	defer conn.Close()
	raws, err := redis.Strings(conn.Do("HVALS", itemsKey))
	require.NoError(t, err)
	bodies := []string{}
	for _, raw := range raws {
		item := queueItem{}
		require.NoError(t, json.Unmarshal([]byte(raw), &item))
		bodies = append(bodies, item.Body)
	}
	return bodies
}
