package weniwebchat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/nyaruka/courier"
	. "github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/gocommon/urns"
	"github.com/stretchr/testify/require"
)

const agentAuthor = `{"type":"human_agent","name":"Julia","id":"ha_5f0c3a9e1b7d4c2a8e6f0b1d3c5a7e9f"}`
const startedEvent = `{"action_type":"human_support_event","human_support_event":{"event_id":"6f1d2c3b-4a59-5e6f-8a7b-9c0d1e2f3a4b","event":"started","occurred_at":"2026-11-03T17:34:05.120Z"}}`

type recordedHit struct {
	body string
	auth string
	idem string
}

func newScriptServer(t *testing.T, codes []int) (*httptest.Server, *[]recordedHit) {
	t.Helper()
	hits := make([]recordedHit, 0)
	var n int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		hits = append(hits, recordedHit{
			body: string(raw),
			auth: r.Header.Get("Authorization"),
			idem: r.Header.Get("Idempotency-Key"),
		})
		code := http.StatusAccepted
		if n < len(codes) {
			code = codes[n]
		}
		n++
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"message":"message published","client":null}`))
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

func setupHumanSupport(t *testing.T, server *httptest.Server) (*handler, *courier.MockBackend, courier.Channel) {
	t.Helper()
	mb := courier.NewMockBackend()
	channel := courier.NewMockChannel(channelUUID, "WWC", "250788383383", "", map[string]interface{}{})
	channel.SetConfig(courier.ConfigBaseURL, server.URL)
	mb.AddChannel(channel)
	h := newHandler().(*handler)
	s := NewTestServer(mb)
	require.NoError(t, h.Initialize(s))
	return h, mb, channel
}

func newSupportMsg(mb *courier.MockBackend, channel courier.Channel, metadata string) courier.Msg {
	msg := mb.NewOutgoingMsg(channel, courier.NewMsgID(10), urns.URN("ext:123"), "hello", false, nil, "", 0, "", "")
	msg.WithUUID(courier.NewMsgUUID())
	if metadata != "" {
		msg.WithMetadata(json.RawMessage(metadata))
	}
	return msg
}

func TestHumanSupportActions(t *testing.T) {
	server, hits := newScriptServer(t, nil)
	h, mb, channel := setupHumanSupport(t, server)

	_, err := h.SendAction(context.Background(), newSupportMsg(mb, channel, startedEvent))
	require.NoError(t, err)
	require.Len(t, *hits, 1)
	require.Empty(t, (*hits)[0].auth)
	require.Equal(t, "6f1d2c3b-4a59-5e6f-8a7b-9c0d1e2f3a4b", (*hits)[0].idem)
	require.Contains(t, (*hits)[0].body, `"type":"human_support_event"`)
	require.Contains(t, (*hits)[0].body, `"event":"started"`)
	require.Contains(t, (*hits)[0].body, `"occurred_at":"2026-11-03T17:34:05.120Z"`)
	require.NotContains(t, (*hits)[0].body, "occurred_at_ms")

	before := len(*hits)
	_, err = h.SendAction(context.Background(), newSupportMsg(mb, channel, `{"action_type":"human_support_event","human_support_event":{"event_id":"nope","event":"started","occurred_at":"2026-11-03T17:34:05Z"}}`))
	require.Error(t, err)
	require.Len(t, *hits, before)

	_, err = h.SendAction(context.Background(), newSupportMsg(mb, channel, `{"action_type":"message_status","message_status":{"ids":["msg_1"],"status":"read"}}`))
	require.NoError(t, err)
	require.Contains(t, (*hits)[len(*hits)-1].body, `"message_status":{"ids":["msg_1"],"status":"read"}`)
}

func TestHumanSupportActionRetriesServerError(t *testing.T) {
	server, hits := newScriptServer(t, []int{http.StatusInternalServerError, http.StatusAccepted})
	h, mb, channel := setupHumanSupport(t, server)
	_, err := h.SendAction(context.Background(), newSupportMsg(mb, channel, startedEvent))
	require.NoError(t, err)
	require.Len(t, *hits, 2)
}

func TestHumanSupportMessageAuthor(t *testing.T) {
	previous := timestamp
	timestamp = "1616700878"
	t.Cleanup(func() { timestamp = previous })

	server, hits := newScriptServer(t, nil)
	h, mb, channel := setupHumanSupport(t, server)

	status, err := h.SendMsg(context.Background(), newSupportMsg(mb, channel, `{"author":`+agentAuthor+`}`))
	require.NoError(t, err)
	require.Equal(t, courier.MsgSent, status.Status())
	require.Contains(t, (*hits)[0].body, `"author":{"type":"human_agent","name":"Julia","id":"ha_5f0c3a9e1b7d4c2a8e6f0b1d3c5a7e9f"}`)
	require.NotContains(t, (*hits)[0].body, "agent_first_name")
	require.Empty(t, (*hits)[0].auth)

	before := len(*hits)
	status, err = h.SendMsg(context.Background(), newSupportMsg(mb, channel, `{"author":{"type":"human_agent","name":"Julia"}}`))
	require.NoError(t, err)
	require.Equal(t, courier.MsgSent, status.Status())
	require.NotContains(t, (*hits)[before].body, `"author"`)
}

func TestHumanSupportTyping(t *testing.T) {
	server, hits := newScriptServer(t, nil)
	h, mb, channel := setupHumanSupport(t, server)

	_, err := h.SendAction(context.Background(), newSupportMsg(mb, channel, `{"action_type":"typing_indicator","author":`+agentAuthor+`}`))
	require.NoError(t, err)
	require.Contains(t, (*hits)[0].body, `"type":"typing_start"`)
	require.Contains(t, (*hits)[0].body, `"from":"human_agent"`)
	require.Contains(t, (*hits)[0].body, `"name":"Julia"`)

	before := len(*hits)
	_, err = h.SendAction(context.Background(), newSupportMsg(mb, channel, `{"action_type":"typing_stop","author":`+agentAuthor+`}`))
	require.NoError(t, err)
	require.Len(t, *hits, before)
}

func TestRedactAuthorName(t *testing.T) {
	dump := `{"message":{"author":{"type":"human_agent","name":"Julia","id":"ha_5f0c3a9e1b7d4c2a8e6f0b1d3c5a7e9f"},"text":"oi"}}`
	got := redactAuthorName(dump)
	require.Contains(t, got, `"name":"[redacted]"`)
	require.NotContains(t, got, "Julia")
	require.Contains(t, got, "oi")

	braceDump := `{"message":{"author":{"type":"human_agent","name":"Ju}lia","id":"ha_5f0c3a9e1b7d4c2a8e6f0b1d3c5a7e9f"},"text":"oi"}}`
	braceGot := redactAuthorName(braceDump)
	require.Contains(t, braceGot, `"name":"[redacted]"`)
	require.NotContains(t, braceGot, "Ju}lia")
	require.Contains(t, braceGot, "oi")

	quoteDump := `{"message":{"author":{"type":"human_agent","name":"Ju\"lia","id":"ha_5f0c3a9e1b7d4c2a8e6f0b1d3c5a7e9f"},"text":"oi"}}`
	quoteGot := redactAuthorName(quoteDump)
	require.Contains(t, quoteGot, `"name":"[redacted]"`)
	require.NotContains(t, quoteGot, `Ju\"lia`)
	require.Contains(t, quoteGot, "oi")
}
