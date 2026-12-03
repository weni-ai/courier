package facebookapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/billing"
	"github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/courier/templates"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	wacFailedReason = "131049: This message was not delivered to maintain healthy ecosystem engagement.: REASONTOKEN131049"
	wacFailedPhone  = "15551230001"
	wacFailedWAMID  = "wamid.FAIL"
)

type recordingBillingClient struct {
	calls []struct {
		routingKey string
		msg        billing.Message
	}
}

func (c *recordingBillingClient) Send(msg billing.Message, routingKey string) error {
	c.calls = append(c.calls, struct {
		routingKey string
		msg        billing.Message
	}{routingKey: routingKey, msg: msg})
	return nil
}

func (c *recordingBillingClient) SendAsync(msg billing.Message, routingKey string, pre func(), post func()) {
	if pre != nil {
		pre()
	}
	_ = c.Send(msg, routingKey)
	if post != nil {
		post()
	}
}

func (c *recordingBillingClient) routingKeys() []string {
	keys := make([]string, len(c.calls))
	for i, call := range c.calls {
		keys[i] = call.routingKey
	}
	return keys
}

type recordingTemplateClient struct {
	calls []struct {
		routingKey string
		msg        templates.TemplateMessage
	}
}

func (c *recordingTemplateClient) SendTemplateData(msg templates.TemplateMessage) error { return nil }

func (c *recordingTemplateClient) SendTemplateStatus(msg templates.TemplateMessage) error {
	return nil
}

func (c *recordingTemplateClient) SendAsync(msg templates.TemplateMessage, routingKey string, pre func(), post func()) {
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

func (c *recordingTemplateClient) Close() error { return nil }

func newWACFailedStatusHarness(t *testing.T, address string) (*courier.MockBackend, courier.Server, *recordingBillingClient, *recordingTemplateClient, courier.Channel) {
	t.Helper()
	mb := courier.NewMockBackend()
	s := handlers.NewTestServer(mb)
	channel := courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "WAC", address, "", map[string]interface{}{
		courier.ConfigAuthToken: "a123",
	})
	mb.AddChannel(channel)
	newHandler("WAC", "Cloud API WhatsApp", false).Initialize(s)
	billingClient := &recordingBillingClient{}
	templatesClient := &recordingTemplateClient{}
	s.SetBilling(billingClient)
	s.SetTemplates(templatesClient)
	return mb, s, billingClient, templatesClient, channel
}

func wacStatusBody(phoneNumberID, status, recipientID, errorsJSON string) string {
	recipient := ""
	if recipientID != "" {
		recipient = fmt.Sprintf(`,"recipient_id":"%s"`, recipientID)
	}
	errorsField := ""
	if errorsJSON != "" {
		errorsField = `,"errors":` + errorsJSON
	}
	waID := recipientID
	if waID == "" {
		waID = wacFailedPhone
	}
	return fmt.Sprintf(`{
		"object": "whatsapp_business_account",
		"entry": [{
			"id": "8856996819413533",
			"changes": [{
				"value": {
					"messaging_product": "whatsapp",
					"metadata": {"display_phone_number": "+1 555 123 0001", "phone_number_id": "%s"},
					"contacts": [{"profile": {"name": "Pat Example"}, "wa_id": "%s"}],
					"statuses": [{
						"id": "%s",
						"status": "%s",
						"timestamp": "1454119029",
						"type": "message"%s%s
					}]
				},
				"field": "messages"
			}]
		}]
	}`, phoneNumberID, waID, wacFailedWAMID, status, recipient, errorsField)
}

func wacFailedErrors() string {
	return `[{"code":131049,"title":"This message was not delivered to maintain healthy ecosystem engagement.","error_data":{"details":"REASONTOKEN131049"}},{"code":999,"title":"second error"}]`
}

func seedTemplateMessage(t *testing.T, mb *courier.MockBackend, channel courier.Channel, externalID string) json.RawMessage {
	t.Helper()
	raw := json.RawMessage(`{"templating":{"template":{"name":"hello","uuid":"11111111-1111-1111-1111-111111111111","category":"utility"},"language":"en"}}`)
	urn, err := urns.NewWhatsAppURN(wacFailedPhone)
	require.NoError(t, err)
	msg := mb.NewIncomingMsg(channel, urn, "hi").WithExternalID(externalID).WithMetadata(raw)
	mb.AddMsgByExternalID(msg)
	return raw
}

func TestWACFailedStatusPublish(t *testing.T) {
	t.Run("failed non-template publishes nothing", func(t *testing.T) {
		mb, s, billingClient, templatesClient, _ := newWACFailedStatusHarness(t, "12345")

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacStatusBody("12345", "failed", wacFailedPhone, wacFailedErrors()), nil, 200, handlers.Sp(`"type":"status"`), addValidSignatureWAC)

		assert.Empty(t, billingClient.calls)
		assert.Empty(t, templatesClient.calls)

		written, err := mb.GetLastMsgStatus()
		require.NoError(t, err)
		assert.Equal(t, courier.MsgFailed, written.Status())
		assert.Empty(t, written.FailedReason())
		assert.Empty(t, written.Metadata())
	})

	t.Run("failed template publishes template-status and not billing", func(t *testing.T) {
		mb, s, billingClient, templatesClient, channel := newWACFailedStatusHarness(t, "12345")
		seeded := seedTemplateMessage(t, mb, channel, wacFailedWAMID)
		logs := handlers.CaptureLogs(t)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacStatusBody("12345", "failed", wacFailedPhone, wacFailedErrors()), nil, 200, handlers.Sp(`"type":"status"`), addValidSignatureWAC)

		assert.Empty(t, billingClient.calls)
		require.Len(t, templatesClient.calls, 1)
		assert.Equal(t, templates.RoutingKeyStatus, templatesClient.calls[0].routingKey)
		assert.Equal(t, string(courier.MsgFailed), templatesClient.calls[0].msg.Status)
		assert.Equal(t, "utility", templatesClient.calls[0].msg.TemplateType)
		require.NotNil(t, templatesClient.calls[0].msg.Metadata)
		assert.Equal(t, wacFailedReason, templatesClient.calls[0].msg.Metadata.FailureReason)

		written, err := mb.GetLastMsgStatus()
		require.NoError(t, err)
		assert.Empty(t, written.FailedReason())
		assert.JSONEq(t, string(seeded), string(written.Metadata()))
		assert.NotContains(t, string(written.Metadata()), "failure_reason")
		assertFailedPublishLog(t, logs, "templates", templates.RoutingKeyStatus, true)
	})

	t.Run("sent publishes no billing", func(t *testing.T) {
		_, s, billingClient, templatesClient, _ := newWACFailedStatusHarness(t, "12345")
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/validStatusWAC.json")), nil, 200, handlers.Sp(`"type":"status"`), addValidSignatureWAC)
		assert.Empty(t, billingClient.calls)
		assert.Empty(t, templatesClient.calls)
	})

	t.Run("delivered and read omit metadata", func(t *testing.T) {
		for _, statusName := range []string{"delivered", "read"} {
			t.Run(statusName, func(t *testing.T) {
				mb, s, billingClient, templatesClient, channel := newWACFailedStatusHarness(t, "12345")
				seedTemplateMessage(t, mb, channel, "external_id")
				body := string(courier.ReadFile("./testdata/wac/validDeliveredStatusWAC.json"))
				if statusName == "read" {
					body = strings.Replace(body, `"status": "delivered"`, `"status": "read"`, 1)
				}
				handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, handlers.Sp(`"type":"status"`), addValidSignatureWAC)

				require.Len(t, billingClient.calls, 1)
				assert.Equal(t, billing.RoutingKeyUpdate, billingClient.calls[0].routingKey)
				raw, err := json.Marshal(billingClient.calls[0].msg)
				require.NoError(t, err)
				assert.NotContains(t, string(raw), `"metadata"`)

				require.Len(t, templatesClient.calls, 1)
				assert.Equal(t, templates.RoutingKeyStatus, templatesClient.calls[0].routingKey)
				assert.Nil(t, templatesClient.calls[0].msg.Metadata)
				templateRaw, err := json.Marshal(templatesClient.calls[0].msg)
				require.NoError(t, err)
				assert.NotContains(t, string(templateRaw), `"metadata"`)
			})
		}
	})

	t.Run("failed template without a usable error omits metadata", func(t *testing.T) {
		for _, errorsJSON := range []string{`[]`, `[{"code":0,"title":"","error_data":{"details":"  "}}]`} {
			mb, s, billingClient, templatesClient, channel := newWACFailedStatusHarness(t, "12345")
			seedTemplateMessage(t, mb, channel, wacFailedWAMID)
			handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacStatusBody("12345", "failed", wacFailedPhone, errorsJSON), nil, 200, handlers.Sp(`"type":"status"`), addValidSignatureWAC)

			assert.Empty(t, billingClient.calls)
			require.Len(t, templatesClient.calls, 1)
			assert.Equal(t, string(courier.MsgFailed), templatesClient.calls[0].msg.Status)
			assert.Nil(t, templatesClient.calls[0].msg.Metadata)
			raw, err := json.Marshal(templatesClient.calls[0].msg)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), `"metadata"`)

			written, err := mb.GetLastMsgStatus()
			require.NoError(t, err)
			assert.Empty(t, written.FailedReason())
			assert.NotContains(t, string(written.Metadata()), "failure_reason")
		}
	})

	t.Run("bad signature writes nothing", func(t *testing.T) {
		mb, s, billingClient, templatesClient, _ := newWACFailedStatusHarness(t, "12345")
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacStatusBody("12345", "failed", wacFailedPhone, wacFailedErrors()), nil, http.StatusBadRequest, handlers.Sp("invalid request signature"), addInvalidSignature)
		assert.Empty(t, billingClient.calls)
		assert.Empty(t, templatesClient.calls)
		_, err := mb.GetLastMsgStatus()
		assert.Error(t, err)
	})

	t.Run("demo address publishes nothing", func(t *testing.T) {
		mb, s, billingClient, templatesClient, _ := newWACFailedStatusHarness(t, "1234567890")
		demo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		t.Cleanup(demo.Close)
		s.Config().WhatsappCloudDemoURL = demo.URL

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacStatusBody("1234567890", "failed", wacFailedPhone, wacFailedErrors()), nil, 200, nil, addValidSignatureWAC)
		assert.Empty(t, billingClient.calls)
		assert.Empty(t, templatesClient.calls)
		_, err := mb.GetLastMsgStatus()
		assert.Error(t, err)
	})

	t.Run("missing recipient skips the publish", func(t *testing.T) {
		mb, s, billingClient, templatesClient, channel := newWACFailedStatusHarness(t, "12345")
		seedTemplateMessage(t, mb, channel, wacFailedWAMID)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacStatusBody("12345", "failed", "", wacFailedErrors()), nil, 200, handlers.Sp(`"type":"status"`), addValidSignatureWAC)

		assert.Empty(t, billingClient.calls)
		assert.Empty(t, templatesClient.calls)
		written, err := mb.GetLastMsgStatus()
		require.NoError(t, err)
		assert.Equal(t, courier.MsgFailed, written.Status())
	})

	t.Run("nil billing client still publishes the template", func(t *testing.T) {
		mb, s, billingClient, templatesClient, channel := newWACFailedStatusHarness(t, "12345")
		s.SetBilling(nil)
		seedTemplateMessage(t, mb, channel, wacFailedWAMID)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacStatusBody("12345", "failed", wacFailedPhone, wacFailedErrors()), nil, 200, handlers.Sp(`"type":"status"`), addValidSignatureWAC)

		assert.Empty(t, billingClient.calls)
		require.Len(t, templatesClient.calls, 1)
		assert.Equal(t, wacFailedReason, templatesClient.calls[0].msg.Metadata.FailureReason)
	})

	t.Run("nil template client publishes nothing for a failure", func(t *testing.T) {
		mb, s, billingClient, templatesClient, channel := newWACFailedStatusHarness(t, "12345")
		s.SetTemplates(nil)
		seedTemplateMessage(t, mb, channel, wacFailedWAMID)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, wacStatusBody("12345", "failed", wacFailedPhone, wacFailedErrors()), nil, 200, handlers.Sp(`"type":"status"`), addValidSignatureWAC)

		assert.Empty(t, billingClient.calls)
		assert.Empty(t, templatesClient.calls)
	})
}

func assertFailedPublishLog(t *testing.T, logs *handlers.LogCaptureHook, destination, routingKey string, reasonPresent bool) {
	t.Helper()
	var found *logrus.Entry
	for _, entry := range logs.Entries() {
		if entry.Data["event"] == "failed_status_published" && entry.Data["destination"] == destination {
			found = entry
			break
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, "8eb23e93-5ecb-45ba-b726-3b064e0c568c", found.Data["channel_uuid"])
	assert.Equal(t, wacFailedWAMID, found.Data["message_id"])
	assert.Equal(t, routingKey, found.Data["routing_key"])
	assert.Equal(t, reasonPresent, found.Data["reason_present"])

	line, err := found.String()
	require.NoError(t, err)
	assert.NotContains(t, line, "REASONTOKEN131049")
	assert.NotContains(t, line, wacFailedPhone)
	assert.NotContains(t, line, "Pat Example")
}
