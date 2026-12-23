package weniwebchat

import (
	"bytes"
	"context"
	"encoding/json"
	"math/rand"
	"net/http"
	"regexp"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/utils"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

const (
	wwcActionAttempts    = 3
	wwcActionBaseBackoff = 500 * time.Millisecond
	maxAuthorNameRunes   = 80
	maxStatusMessageIDs  = 200
)

var (
	clientMessageIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	agentIDPattern         = regexp.MustCompile(`^ha_[0-9a-f]{32}$`)
	eventIDPattern         = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	// authorObjectPattern matches the author object while treating JSON strings as
	// opaque tokens, so a brace or escaped quote inside a name does not end the match.
	authorObjectPattern = regexp.MustCompile(`"author"\s*:\s*\{(?:"(?:\\.|[^"\\])*"|[^}"])*\}`)
	authorNamePattern   = regexp.MustCompile(`"name"\s*:\s*"(?:\\.|[^"\\])*"`)
)

type wireAuthor struct {
	Type string `json:"type"`
	Name string `json:"name,omitempty"`
	ID   string `json:"id,omitempty"`
}

type queuedMeta struct {
	Author            *wireAuthor       `json:"author"`
	HumanSupportEvent *humanSupportBody `json:"human_support_event"`
	MessageStatus     *statusBody       `json:"message_status"`
}

type humanSupportBody struct {
	EventID    string `json:"event_id"`
	Event      string `json:"event"`
	OccurredAt string `json:"occurred_at"`
}

type statusBody struct {
	IDs    []string `json:"ids"`
	Status string   `json:"status"`
}

type eventPayload struct {
	Type              string            `json:"type"`
	To                string            `json:"to"`
	From              string            `json:"from"`
	ChannelUUID       string            `json:"channel_uuid"`
	HumanSupportEvent *humanSupportBody `json:"human_support_event"`
}

type statusPayload struct {
	Type          string      `json:"type"`
	To            string      `json:"to"`
	From          string      `json:"from"`
	ChannelUUID   string      `json:"channel_uuid"`
	MessageStatus *statusBody `json:"message_status"`
}

type typingPayload struct {
	Type        string      `json:"type"`
	To          string      `json:"to"`
	From        string      `json:"from"`
	ChannelUUID string      `json:"channel_uuid"`
	Author      *wireAuthor `json:"author,omitempty"`
}

func acceptInboundMessageID(id string) bool {
	return clientMessageIDPattern.MatchString(id)
}

func noteRejectedMessageID(channel courier.Channel) {
	logrus.WithFields(logrus.Fields{
		"channel_uuid":        channel.UUID().String(),
		"message_id_rejected": true,
	}).Warn("wwc inbound message id rejected")
}

func authorFromMetadata(meta []byte) *wireAuthor {
	if len(meta) == 0 {
		return nil
	}
	var queued queuedMeta
	if err := json.Unmarshal(meta, &queued); err != nil || queued.Author == nil {
		return nil
	}
	author, ok := normalizeAuthor(queued.Author)
	if !ok {
		logrus.WithField("author_rejected", true).Warn("wwc author dropped")
		return nil
	}
	return author
}

func normalizeAuthor(a *wireAuthor) (*wireAuthor, bool) {
	if a == nil || a.Type == "" {
		return nil, true
	}
	switch a.Type {
	case "contact", "ai_agent":
		if a.Name != "" || a.ID != "" {
			return nil, false
		}
		return &wireAuthor{Type: a.Type}, true
	case "human_agent":
		if a.ID == "" && a.Name == "" {
			return &wireAuthor{Type: "human_agent"}, true
		}
		if !agentIDPattern.MatchString(a.ID) {
			return nil, false
		}
		if a.Name != "" {
			if a.Name != trimSpace(a.Name) || utf8.RuneCountInString(a.Name) > maxAuthorNameRunes || hasSpace(a.Name) {
				return nil, false
			}
		}
		return &wireAuthor{Type: "human_agent", Name: a.Name, ID: a.ID}, true
	default:
		return nil, false
	}
}

func trimSpace(s string) string {
	return string(bytes.TrimSpace([]byte(s)))
}

func hasSpace(s string) bool {
	for _, r := range s {
		if unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func (h *handler) sendHumanSupportAction(ctx context.Context, msg courier.Msg) error {
	baseURL := msg.Channel().StringConfigForKey(courier.ConfigBaseURL, "")
	if baseURL == "" {
		return errors.New("blank base_url")
	}
	var queued queuedMeta
	if err := json.Unmarshal(msg.Metadata(), &queued); err != nil {
		return errors.New("invalid human support payload")
	}

	var (
		body []byte
		key  string
		err  error
	)
	switch msg.ActionType() {
	case courier.MsgActionHumanSupportEvent:
		if !validEvent(queued.HumanSupportEvent) {
			return errors.New("invalid human support event")
		}
		body, err = json.Marshal(eventPayload{
			Type:              "human_support_event",
			To:                msg.URN().Path(),
			From:              "system",
			ChannelUUID:       msg.Channel().UUID().String(),
			HumanSupportEvent: queued.HumanSupportEvent,
		})
		key = queued.HumanSupportEvent.EventID
	case courier.MsgActionMessageStatus:
		if !validStatus(queued.MessageStatus) {
			return errors.New("invalid message status")
		}
		body, err = json.Marshal(statusPayload{
			Type:          "message_status",
			To:            msg.URN().Path(),
			From:          "system",
			ChannelUUID:   msg.Channel().UUID().String(),
			MessageStatus: queued.MessageStatus,
		})
		key = msg.UUID().String()
	default:
		return nil
	}
	if err != nil {
		return err
	}
	return postAction(ctx, baseURL+"/send", body, key)
}

func validEvent(ev *humanSupportBody) bool {
	if ev == nil || !eventIDPattern.MatchString(ev.EventID) {
		return false
	}
	if ev.Event != "started" && ev.Event != "ended" {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, ev.OccurredAt); err != nil {
		if _, err = time.Parse(time.RFC3339, ev.OccurredAt); err != nil {
			return false
		}
	}
	return true
}

func validStatus(st *statusBody) bool {
	if st == nil || (st.Status != "delivered" && st.Status != "read") {
		return false
	}
	if len(st.IDs) == 0 || len(st.IDs) > maxStatusMessageIDs {
		return false
	}
	seen := map[string]struct{}{}
	for _, id := range st.IDs {
		if !acceptInboundMessageID(id) {
			return false
		}
		if _, ok := seen[id]; ok {
			return false
		}
		seen[id] = struct{}{}
	}
	return true
}

func postAction(ctx context.Context, sendURL string, body []byte, idempotencyKey string) error {
	var last error
	for attempt := 0; attempt < wwcActionAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, sendURL, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if idempotencyKey != "" {
			req.Header.Set("Idempotency-Key", idempotencyKey)
		}
		rr, reqErr := utils.MakeHTTPRequest(req)
		if rr != nil && rr.StatusCode >= 200 && rr.StatusCode < 300 {
			return nil
		}
		if reqErr != nil {
			last = reqErr
		} else if rr != nil {
			last = errors.Errorf("weni webchat API error (%d)", rr.StatusCode)
		} else {
			last = errors.New("weni webchat API error")
		}
		if !retryAction(rr) || attempt == wwcActionAttempts-1 {
			return last
		}
		if !sleepActionBackoff(ctx, attempt) {
			return ctx.Err()
		}
	}
	return last
}

func retryAction(rr *utils.RequestResponse) bool {
	if rr == nil || rr.StatusCode == 0 {
		return true
	}
	switch rr.StatusCode {
	case http.StatusInternalServerError, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func sleepActionBackoff(ctx context.Context, attempt int) bool {
	backoff := wwcActionBaseBackoff << attempt
	half := int64(backoff / 2)
	wait := time.Duration(0)
	if half > 0 {
		wait = time.Duration(half + rand.Int63n(half))
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func redactAuthorName(dump string) string {
	return authorObjectPattern.ReplaceAllStringFunc(dump, func(obj string) string {
		return authorNamePattern.ReplaceAllString(obj, `"name":"[redacted]"`)
	})
}

func (h *handler) sendTyping(ctx context.Context, msg courier.Msg) error {
	if msg.ActionType() == courier.MsgActionTypingStop {
		return nil
	}
	baseURL := msg.Channel().StringConfigForKey(courier.ConfigBaseURL, "")
	if baseURL == "" {
		return errors.New("blank base_url")
	}
	author := authorFromMetadata(msg.Metadata())
	from := "ai-assistant"
	if author != nil && author.Type == "human_agent" {
		from = "human_agent"
	} else {
		author = nil
	}
	raw, err := json.Marshal(typingPayload{
		Type:        "typing_start",
		To:          msg.URN().Path(),
		From:        from,
		ChannelUUID: msg.Channel().UUID().String(),
		Author:      author,
	})
	if err != nil {
		return err
	}
	return postAction(ctx, baseURL+"/send", raw, msg.UUID().String())
}
