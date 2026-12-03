package courier

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nyaruka/courier/billing"
	"github.com/nyaruka/courier/templates"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingMsgEventsClient records every SendAsync call (routing key + payload).
type recordingMsgEventsClient struct {
	calls []struct {
		routingKey string
		msg        billing.Message
	}
}

func (c *recordingMsgEventsClient) Send(msg billing.Message, routingKey string) error {
	c.calls = append(c.calls, struct {
		routingKey string
		msg        billing.Message
	}{routingKey: routingKey, msg: msg})
	return nil
}

func (c *recordingMsgEventsClient) SendAsync(msg billing.Message, routingKey string, pre func(), post func()) {
	if pre != nil {
		pre()
	}
	_ = c.Send(msg, routingKey)
	if post != nil {
		post()
	}
}

func (c *recordingMsgEventsClient) routingKeys() []string {
	keys := make([]string, len(c.calls))
	for i, call := range c.calls {
		keys[i] = call.routingKey
	}
	return keys
}

func newTestOutgoingMsg(channelType string, metadata map[string]interface{}) (Msg, MsgStatus) {
	channel := NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", channelType, "12345", "BR", map[string]interface{}{})
	msg := &mockMsg{
		channel:     channel,
		id:          NewMsgID(10),
		text:        "hello from agent",
		urn:         urns.URN("whatsapp:5511999999999"),
		contactName: "Contact",
	}
	if metadata != nil {
		raw, _ := json.Marshal(metadata)
		msg.metadata = raw
	}

	status := &mockMsgStatus{
		channel:    channel,
		id:         msg.id,
		status:     MsgWired,
		externalID: "wamid.HBgNNTUxMTk5OTk5OTk5ORUCABIYFjNBMDJCOTk5OTk5OTk5OTk5OTk5AA==",
	}
	return msg, status
}

func TestPublishOutgoingMsgEvents_AB2StillPublishesWAC(t *testing.T) {
	client := &recordingMsgEventsClient{}
	msg, status := newTestOutgoingMsg("WAC", map[string]interface{}{
		"chats_msg_uuid": "68f2c4c7-fa2a-40a6-b518-3b609a0bd413",
	})

	publishOutgoingMsgEvents(client, msg, status, true, true, false, nil)

	require.Len(t, client.calls, 1, "AB2 must still publish WAMID return event")
	assert.Equal(t, billing.RoutingKeyWAC, client.calls[0].routingKey)
	assert.Equal(t, "68f2c4c7-fa2a-40a6-b518-3b609a0bd413", client.calls[0].msg.ChatsUUID)
	assert.Equal(t, status.ExternalID(), client.calls[0].msg.MessageID)
	assert.NotContains(t, client.routingKeys(), billing.RoutingKeyCreate, "billing create must stay suppressed for AB2")
}

func TestPublishOutgoingMsgEvents_AB1PublishesWACAndCreate(t *testing.T) {
	client := &recordingMsgEventsClient{}
	msg, status := newTestOutgoingMsg("WAC", map[string]interface{}{
		"chats_msg_uuid": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
	})

	publishOutgoingMsgEvents(client, msg, status, true, false, false, nil)

	assert.Equal(t, []string{billing.RoutingKeyWAC, billing.RoutingKeyCreate}, client.routingKeys())
	assert.Equal(t, "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", client.calls[0].msg.ChatsUUID)
	assert.Equal(t, status.ExternalID(), client.calls[0].msg.MessageID)
}

func TestPublishOutgoingMsgEvents_NonWACSkipsWACKey(t *testing.T) {
	client := &recordingMsgEventsClient{}
	msg, status := newTestOutgoingMsg("WA", map[string]interface{}{
		"chats_msg_uuid": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
	})

	publishOutgoingMsgEvents(client, msg, status, true, false, false, nil)

	assert.Equal(t, []string{billing.RoutingKeyCreate}, client.routingKeys())
}

func TestPublishOutgoingMsgEvents_FailedSendPublishesNothing(t *testing.T) {
	client := &recordingMsgEventsClient{}
	msg, status := newTestOutgoingMsg("WAC", map[string]interface{}{
		"chats_msg_uuid": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
	})
	status.SetStatus(MsgFailed)

	publishOutgoingMsgEvents(client, msg, status, false, false, false, nil)

	assert.Empty(t, client.calls)
}

func TestPublishOutgoingMsgEvents_NilClientIsNoop(t *testing.T) {
	msg, status := newTestOutgoingMsg("WAC", nil)
	assert.NotPanics(t, func() {
		publishOutgoingMsgEvents(nil, msg, status, true, false, false, nil)
	})
}

type recordingTemplatesClient struct {
	calls []struct {
		routingKey string
		msg        templates.TemplateMessage
	}
}

func (c *recordingTemplatesClient) SendTemplateData(msg templates.TemplateMessage) error {
	c.calls = append(c.calls, struct {
		routingKey string
		msg        templates.TemplateMessage
	}{msg: msg})
	return nil
}

func (c *recordingTemplatesClient) SendTemplateStatus(msg templates.TemplateMessage) error {
	return c.SendTemplateData(msg)
}

func (c *recordingTemplatesClient) SendAsync(msg templates.TemplateMessage, routingKey string, pre func(), post func()) {
	if pre != nil {
		pre()
	}
	c.calls = append(c.calls, struct {
		routingKey string
		msg        templates.TemplateMessage
	}{routingKey: routingKey, msg: msg})
	if post != nil {
		post()
	}
}

func (c *recordingTemplatesClient) Close() error { return nil }

func testTemplateMetadata() *templates.TemplateMetadata {
	metadata := &templates.TemplateMetadata{Templating: &templates.MsgTemplating{}}
	metadata.Templating.Template.Name = "hello"
	metadata.Templating.Template.UUID = "11111111-1111-1111-1111-111111111111"
	metadata.Templating.Language = "pt_BR"
	metadata.Templating.Namespace = "ns"
	return metadata
}

func TestPublishTemplateSend_ErroredOmitsFailure(t *testing.T) {
	client := &recordingMsgEventsClient{}
	templatesClient := &recordingTemplatesClient{}
	msg, status := newTestOutgoingMsg("WAC", nil)
	status.SetStatus(MsgErrored)
	status.AddLog(&ChannelLog{Error: "temporary"})

	publishOutgoingMsgEvents(client, msg, status, false, false, true, testTemplateMetadata())
	publishTemplateSend(templatesClient, msg, status, testTemplateMetadata())

	assert.Empty(t, client.calls)
	require.Len(t, templatesClient.calls, 1)
	assert.Equal(t, templates.RoutingKeySend, templatesClient.calls[0].routingKey)
	assert.Equal(t, "", templatesClient.calls[0].msg.Status)
	assert.Nil(t, templatesClient.calls[0].msg.Metadata)
}

func TestPublishTemplateSend_NonTemplatePublishesNothing(t *testing.T) {
	client := &recordingMsgEventsClient{}
	templatesClient := &recordingTemplatesClient{}
	msg, status := newTestOutgoingMsg("WA", nil)
	status.SetStatus(MsgFailed)
	status.AddLog(&ChannelLog{Error: strings.Repeat("á", failureReasonMaxLen+40)})

	publishOutgoingMsgEvents(client, msg, status, false, false, false, nil)
	publishTemplateSend(templatesClient, msg, status, nil)

	assert.Empty(t, client.calls)
	assert.Empty(t, templatesClient.calls)
}

func TestPublishTemplateSend_FailedIncludesReason(t *testing.T) {
	templatesClient := &recordingTemplatesClient{}
	msg, status := newTestOutgoingMsg("WAC", nil)
	status.SetStatus(MsgFailed)
	status.SetExternalID("")
	status.AddLog(NewChannelLogFromError("Message Loop", msg.Channel(), msg.ID(), 0, assert.AnError))

	publishTemplateSend(templatesClient, msg, status, testTemplateMetadata())

	require.Len(t, templatesClient.calls, 1)
	assert.Equal(t, templates.RoutingKeySend, templatesClient.calls[0].routingKey)
	assert.Equal(t, string(MsgFailed), templatesClient.calls[0].msg.Status)
	assert.Equal(t, "", templatesClient.calls[0].msg.MessageID)
	require.NotNil(t, templatesClient.calls[0].msg.Metadata)
	assert.Equal(t, assert.AnError.Error(), templatesClient.calls[0].msg.Metadata.FailureReason)
}

func TestPublishTemplateSend_NoLogOmitsMetadata(t *testing.T) {
	templatesClient := &recordingTemplatesClient{}
	msg, status := newTestOutgoingMsg("WAC", nil)
	status.SetStatus(MsgFailed)
	status.SetFailedReason(FailedReasonOtherOwner)

	publishTemplateSend(templatesClient, msg, status, testTemplateMetadata())

	require.Len(t, templatesClient.calls, 1)
	assert.Equal(t, string(MsgFailed), templatesClient.calls[0].msg.Status)
	assert.Nil(t, templatesClient.calls[0].msg.Metadata)
}

func TestPublishTemplateSend_SuccessOmitsMetadata(t *testing.T) {
	templatesClient := &recordingTemplatesClient{}
	msg, status := newTestOutgoingMsg("WAC", nil)

	publishTemplateSend(templatesClient, msg, status, testTemplateMetadata())

	require.Len(t, templatesClient.calls, 1)
	assert.Equal(t, "", templatesClient.calls[0].msg.Status)
	assert.Nil(t, templatesClient.calls[0].msg.Metadata)
	raw, err := json.Marshal(templatesClient.calls[0].msg)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"metadata"`)
}

func TestPublishTemplateSend_NilClientIsNoop(t *testing.T) {
	msg, status := newTestOutgoingMsg("WAC", nil)
	status.SetStatus(MsgFailed)
	assert.NotPanics(t, func() {
		publishTemplateSend(nil, msg, status, testTemplateMetadata())
	})
}

func TestPublishFailedStatusLogsOmitReasonAndContact(t *testing.T) {
	hook := captureLogrus(t)
	msg, status := newTestOutgoingMsg("WAC", nil)
	msg.WithUUID(NewMsgUUIDFromString("11111111-2222-3333-4444-555555555555"))
	status.SetStatus(MsgFailed)
	status.AddLog(&ChannelLog{Error: "REASONTOKEN131049"})

	publishTemplateSend(&recordingTemplatesClient{}, msg, status, testTemplateMetadata())

	var found *logrus.Entry
	for _, entry := range hook.entries {
		if entry.Data["event"] == failedStatusPublishedEvent {
			found = entry
			break
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, msg.Channel().UUID().String(), found.Data["channel_uuid"])
	assert.Equal(t, status.ExternalID(), found.Data["message_id"])
	assert.Equal(t, "11111111-2222-3333-4444-555555555555", found.Data["msg_uuid"])
	assert.Equal(t, "templates", found.Data["destination"])
	assert.Equal(t, templates.RoutingKeySend, found.Data["routing_key"])
	assert.Equal(t, true, found.Data["reason_present"])

	line, err := found.String()
	require.NoError(t, err)
	assert.NotContains(t, line, "REASONTOKEN131049")
	assert.NotContains(t, line, "5511999999999")
	assert.NotContains(t, line, "Contact")
	assert.NotContains(t, line, "hello from agent")
}

type captureLogHook struct {
	entries []*logrus.Entry
}

func (h *captureLogHook) Levels() []logrus.Level { return logrus.AllLevels }

func (h *captureLogHook) Fire(entry *logrus.Entry) error {
	h.entries = append(h.entries, entry)
	return nil
}

func captureLogrus(t *testing.T) *captureLogHook {
	t.Helper()
	hook := &captureLogHook{}
	logger := logrus.StandardLogger()
	previous := make(logrus.LevelHooks)
	for level, hooks := range logger.Hooks {
		previous[level] = append([]logrus.Hook(nil), hooks...)
	}
	logger.AddHook(hook)
	t.Cleanup(func() { logger.ReplaceHooks(previous) })
	return hook
}
