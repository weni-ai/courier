package weniwebchat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nyaruka/courier"
	. "github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/gocommon/urns"
	"github.com/stretchr/testify/require"
)

const channelUUID = "8eb23e93-5ecb-45ba-b726-3b064e0c568c"

var testChannels = []courier.Channel{
	courier.NewMockChannel(channelUUID, "WWC", "250788383383", "", map[string]interface{}{}),
}

// ReceiveMsg test

var receiveURL = fmt.Sprintf("/c/wwc/%s/receive", channelUUID)

// Order metadata for tests
var orderMetadata1 = json.RawMessage(`{"order":{"product_items":[{"product_retailer_id":"product-001","name":"Smart TV 50\"","price":"2999.90","currency":"BRL","seller_id":"seller-001","quantity":2},{"product_retailer_id":"product-002","name":"Smartphone","price":"1999.90","currency":"BRL","seller_id":"seller-002","quantity":1}]},"overwrite_message":{"order":{"product_items":[{"product_retailer_id":"product-001","name":"Smart TV 50\"","price":"2999.90","currency":"BRL","seller_id":"seller-001","quantity":2},{"product_retailer_id":"product-002","name":"Smartphone","price":"1999.90","currency":"BRL","seller_id":"seller-002","quantity":1}]}}}`)
var orderMetadata2 = json.RawMessage(`{"order":{"product_items":[{"product_retailer_id":"product-abc","name":"Headphones","price":"299.90","currency":"BRL","seller_id":"audio-seller","quantity":3}]},"overwrite_message":{"order":{"product_items":[{"product_retailer_id":"product-abc","name":"Headphones","price":"299.90","currency":"BRL","seller_id":"audio-seller","quantity":3}]}}}`)

// Conversation starter metadata for tests
var conversationStarterMetadata = json.RawMessage(`{"from_conversation_starter":true}`)

const (
	textMsgTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":"text",
			"timestamp":%q,
			"text":%q
		}
	}
	`

	textMsgWithIDTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":"text",
			"timestamp":%q,
			"text":%q,
			"id":%q
		}
	}
	`

	textMsgWithStarterTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":"text",
			"timestamp":%q,
			"text":%q,
			"from_conversation_starter": %s
		}
	}
	`

	textMsgWithContactFieldsTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":"text",
			"timestamp":%q,
			"text":%q
		},
		"contact_fields":%s
	}
	`

	imgMsgTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":"image",
			"timestamp":%q,
			"media_url":%q,
			"caption":%q
		}
	}
	`

	mediaMsgTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":%q,
			"timestamp":%q,
			"media_url":%q
		}
	}
	`

	locationMsgTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":"location",
			"timestamp":%q,
			"latitude":%q,
			"longitude":%q
		}
	}
	`

	orderMsgTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":"order",
			"timestamp":%q,
			"order":{
				"product_items":[
					{
						"product_retailer_id":"product-001",
						"name":"Smart TV 50\"",
						"price":"2999.90",
						"currency":"BRL",
						"seller_id":"seller-001",
						"quantity":2
					},
					{
						"product_retailer_id":"product-002",
						"name":"Smartphone",
						"price":"1999.90",
						"currency":"BRL",
						"seller_id":"seller-002",
						"quantity":1
					}
				]
			}
		}
	}
	`

	orderMsgSingleItemTemplate = `
	{
		"type":"message",
		"from":%q,
		"message":{
			"type":"order",
			"timestamp":%q,
			"order":{
				"product_items":[
					{
						"product_retailer_id":"product-abc",
						"name":"Headphones",
						"price":"299.90",
						"currency":"BRL",
						"seller_id":"audio-seller",
						"quantity":3
					}
				]
			}
		}
	}
	`

	invalidMsgTemplate = `
	{
		"type":"foo",
		"from":"bar",
		"message": {
			"id":"000001",
			"type":"text",
			"timestamp":"1616586927"
		}
	}
	`
)

var testCases = []ChannelHandleTestCase{
	{
		Label:    "Receive Valid Text Msg",
		URL:      receiveURL,
		Data:     fmt.Sprintf(textMsgTemplate, "2345678", "1616586927", "Hello Test!"),
		Name:     Sp("2345678"),
		URN:      Sp("ext:2345678"),
		Text:     Sp("Hello Test!"),
		Status:   200,
		Response: "Accepted",
	},
	{
		Label:      "Receive Text Msg With Message ID",
		URL:        receiveURL,
		Data:       fmt.Sprintf(textMsgWithIDTemplate, "2345678", "1616586927", "Hello Test!", "3f1a8c0e-6b2d-4e5a-9c7d-1b0e4a6c8d20"),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Text:       Sp("Hello Test!"),
		ExternalID: Sp("3f1a8c0e-6b2d-4e5a-9c7d-1b0e4a6c8d20"),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:      "Receive Text Msg Without Message ID",
		URL:        receiveURL,
		Data:       fmt.Sprintf(textMsgTemplate, "2345678", "1616586927", "Hello Test!"),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Text:       Sp("Hello Test!"),
		ExternalID: Sp(""),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:      "Receive Text Msg With Overlong Message ID",
		URL:        receiveURL,
		Data:       fmt.Sprintf(textMsgWithIDTemplate, "2345678", "1616586927", "Hello Test!", strings.Repeat("a", 65)),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Text:       Sp("Hello Test!"),
		ExternalID: Sp(""),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:      "Receive Text Msg With Spaced Message ID",
		URL:        receiveURL,
		Data:       fmt.Sprintf(textMsgWithIDTemplate, "2345678", "1616586927", "Hello Test!", "bad id"),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Text:       Sp("Hello Test!"),
		ExternalID: Sp(""),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:    "Receive Text Msg From Conversation Starter",
		URL:      receiveURL,
		Data:     fmt.Sprintf(textMsgWithStarterTemplate, "2345678", "1616586927", "Qual a diferença entre os modelos?", "true"),
		Name:     Sp("2345678"),
		URN:      Sp("ext:2345678"),
		Text:     Sp("Qual a diferença entre os modelos?"),
		Metadata: &conversationStarterMetadata,
		Status:   200,
		Response: "Accepted",
	},
	{
		Label:    "Receive Text Msg With Conversation Starter False",
		URL:      receiveURL,
		Data:     fmt.Sprintf(textMsgWithStarterTemplate, "2345678", "1616586927", "Hello Test!", "false"),
		Name:     Sp("2345678"),
		URN:      Sp("ext:2345678"),
		Text:     Sp("Hello Test!"),
		Status:   200,
		Response: "Accepted",
	},
	{
		Label:    "Receive Valid Text Msg With Contact Fields",
		URL:      receiveURL,
		Data:     fmt.Sprintf(textMsgWithContactFieldsTemplate, "2345678", "1616586927", "Hello With Fields!", `{"name":"John Doe","email":"john@example.com"}`),
		Name:     Sp("2345678"),
		URN:      Sp("ext:2345678"),
		Text:     Sp("Hello With Fields!"),
		Status:   200,
		Response: "Accepted",
	},
	{
		Label:    "Receive Valid Text Msg With Empty Contact Fields",
		URL:      receiveURL,
		Data:     fmt.Sprintf(textMsgWithContactFieldsTemplate, "2345678", "1616586927", "Hello Empty Fields!", `{}`),
		Name:     Sp("2345678"),
		URN:      Sp("ext:2345678"),
		Text:     Sp("Hello Empty Fields!"),
		Status:   200,
		Response: "Accepted",
	},
	{
		Label:    "Receive Valid Text Msg With Null Contact Fields",
		URL:      receiveURL,
		Data:     fmt.Sprintf(textMsgWithContactFieldsTemplate, "2345678", "1616586927", "Hello Null Fields!", `null`),
		Name:     Sp("2345678"),
		URN:      Sp("ext:2345678"),
		Text:     Sp("Hello Null Fields!"),
		Status:   200,
		Response: "Accepted",
	},
	{
		Label:      "Receive Valid Image With Caption",
		URL:        receiveURL,
		Data:       fmt.Sprintf(imgMsgTemplate, "2345678", "1616586927", "https://link.to/image.png", "My Caption"),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Text:       Sp("My Caption"),
		Attachment: Sp("https://link.to/image.png"),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:      "Receive Valid Audio",
		URL:        receiveURL,
		Data:       fmt.Sprintf(mediaMsgTemplate, "2345678", "audio", "1616586927", "https://link.to/audio.mp3"),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Attachment: Sp("https://link.to/audio.mp3"),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:      "Receive Valid Video",
		URL:        receiveURL,
		Data:       fmt.Sprintf(mediaMsgTemplate, "2345678", "video", "1616586927", "https://link.to/video.mp4"),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Attachment: Sp("https://link.to/video.mp4"),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:      "Receive Valid File",
		URL:        receiveURL,
		Data:       fmt.Sprintf(mediaMsgTemplate, "2345678", "file", "1616586927", "https://link.to/document.pdf"),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Attachment: Sp("https://link.to/document.pdf"),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:      "Receive Valid Location",
		URL:        receiveURL,
		Data:       fmt.Sprintf(locationMsgTemplate, "2345678", "1616586927", "-9.6996104", "-35.7794614"),
		Name:       Sp("2345678"),
		URN:        Sp("ext:2345678"),
		Attachment: Sp("geo:-9.6996104,-35.7794614"),
		Status:     200,
		Response:   "Accepted",
	},
	{
		Label:    "Receive Valid Order",
		URL:      receiveURL,
		Data:     fmt.Sprintf(orderMsgTemplate, "2345678", "1616586927"),
		Name:     Sp("2345678"),
		URN:      Sp("ext:2345678"),
		Text:     Sp(""),
		Metadata: &orderMetadata1,
		Status:   200,
		Response: "Accepted",
	},
	{
		Label:    "Receive Order Single Item",
		URL:      receiveURL,
		Data:     fmt.Sprintf(orderMsgSingleItemTemplate, "2345678", "1616586927"),
		Name:     Sp("2345678"),
		URN:      Sp("ext:2345678"),
		Text:     Sp(""),
		Metadata: &orderMetadata2,
		Status:   200,
		Response: "Accepted",
	},
	{
		Label:  "Receive Invalid JSON",
		URL:    receiveURL,
		Data:   "{}",
		Status: 400,
	},
	{
		Label:    "Receive Text Msg With Blank Message Text",
		URL:      receiveURL,
		Data:     fmt.Sprintf(textMsgTemplate, "2345678", "1616586927", ""),
		Status:   400,
		Response: "blank message, media, location or order",
	},
	{
		Label:    "Receive Invalid Timestamp",
		URL:      receiveURL,
		Data:     fmt.Sprintf(textMsgTemplate, "2345678", "foo", "Hello Test!"),
		Status:   400,
		Response: "invalid timestamp: foo",
	},
	{
		Label:    "Receive Invalid Message",
		URL:      receiveURL,
		Data:     invalidMsgTemplate,
		Status:   200,
		Response: "ignoring request, unknown message type",
	},
}

func TestBuildOrderMetadata(t *testing.T) {
	order := miOrder{
		ProductItems: []miProductItem{
			{
				ProductRetailerID: "product-001",
				Name:              "Smart TV 50\"",
				Price:             "2999.90",
				SalePrice:         "2599.90",
				Currency:          "BRL",
				SellerID:          "seller-001",
				Quantity:          2,
				ProductURL:        "https://loja.com/tv",
				Extra:             map[string]interface{}{"line_note": "gift wrap"},
			},
		},
	}

	metadata, err := buildOrderMetadata(order)
	if err != nil {
		t.Fatalf("buildOrderMetadata() error = %v", err)
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal(metadata, &parsed); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}

	orderRoot, ok := parsed["order"].(map[string]interface{})
	if !ok {
		t.Fatal("expected order at metadata root")
	}
	overwrite, ok := parsed["overwrite_message"].(map[string]interface{})
	if !ok {
		t.Fatal("expected overwrite_message at metadata root")
	}
	orderOverwrite, ok := overwrite["order"].(map[string]interface{})
	if !ok {
		t.Fatal("expected order inside overwrite_message")
	}

	orderRootJSON, _ := json.Marshal(orderRoot)
	orderOverwriteJSON, _ := json.Marshal(orderOverwrite)
	if string(orderRootJSON) != string(orderOverwriteJSON) {
		t.Fatalf("overwrite_message.order differs from order: %s vs %s", orderRootJSON, orderOverwriteJSON)
	}

	items, ok := orderRoot["product_items"].([]interface{})
	if !ok || len(items) != 1 {
		t.Fatalf("expected one product item, got %#v", orderRoot["product_items"])
	}
	item, ok := items[0].(map[string]interface{})
	if !ok {
		t.Fatal("expected product item map")
	}
	if item["price"] != "2999.90" {
		t.Fatalf("expected webchat price field, got %#v", item["price"])
	}
	if _, hasItemPrice := item["item_price"]; hasItemPrice {
		t.Fatal("did not expect WPP item_price field")
	}
}

func TestHandler(t *testing.T) {
	RunChannelTestCases(t, testChannels, newHandler(), testCases)
}

func TestIncomingMsgMetadata(t *testing.T) {
	tests := []struct {
		name     string
		payload  *miPayload
		expected json.RawMessage
	}{
		{
			name: "text without starter flag",
			payload: &miPayload{Message: miMessage{
				Type: "text",
				Text: "Hello Test!",
			}},
			expected: nil,
		},
		{
			name: "text with starter true",
			payload: &miPayload{Message: miMessage{
				Type:                    "text",
				Text:                    "Qual a diferença entre os modelos?",
				FromConversationStarter: true,
			}},
			expected: json.RawMessage(`{"from_conversation_starter":true}`),
		},
		{
			name: "text with starter false",
			payload: &miPayload{Message: miMessage{
				Type:                    "text",
				Text:                    "Hello Test!",
				FromConversationStarter: false,
			}},
			expected: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := incomingMsgMetadata(tt.payload)
			if tt.expected == nil {
				if got != nil {
					t.Errorf("incomingMsgMetadata() = %s, want nil", got)
				}
				return
			}
			if got == nil {
				t.Errorf("incomingMsgMetadata() = nil, want %s", tt.expected)
				return
			}
			var wantObj, gotObj interface{}
			if err := json.Unmarshal(tt.expected, &wantObj); err != nil {
				t.Fatalf("invalid expected JSON: %v", err)
			}
			if err := json.Unmarshal(got, &gotObj); err != nil {
				t.Fatalf("invalid result JSON: %v", err)
			}
			wantJSON, _ := json.Marshal(wantObj)
			gotJSON, _ := json.Marshal(gotObj)
			if string(wantJSON) != string(gotJSON) {
				t.Errorf("incomingMsgMetadata() = %s, want %s", gotJSON, wantJSON)
			}
		})
	}
}

func BenchmarkHandler(b *testing.B) {
	RunChannelBenchmarks(b, testChannels, newHandler(), testCases)
}

// SendMsg test

func prepareSendMsg(s *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
	c.(*courier.MockChannel).SetConfig(courier.ConfigBaseURL, s.URL)
	timestamp = "1616700878"
}

func mockAttachmentURLs(mediaServer *httptest.Server, testCases []ChannelSendTestCase) []ChannelSendTestCase {
	casesWithMockedUrls := make([]ChannelSendTestCase, len(testCases))

	for i, testCase := range testCases {
		mockedCase := testCase

		for j, attachment := range testCase.Attachments {
			mockedCase.Attachments[j] = strings.Replace(attachment, "https://foo.bar", mediaServer.URL, 1)
		}
		casesWithMockedUrls[i] = mockedCase
	}
	return casesWithMockedUrls
}

var sendTestCases = []ChannelSendTestCase{
	{
		Label:          "Plain Send",
		Text:           "Simple Message",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message"},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "Unicode Send",
		Text:           "☺",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"☺"},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
	},
	{
		Label:       "Invalid Text Send",
		Text:        "Error",
		URN:         "ext:371298371241",
		Status:      string(courier.MsgFailed),
		Path:        "/send",
		Headers:     map[string]string{"Content-type": "application/json"},
		RequestBody: `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Error"},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		SendPrep:    prepareSendMsg,

		ResponseStatus: 500,
	},
	{
		Label: "Medias Send",
		Text:  "Medias",
		Attachments: []string{
			"audio/mp3:https://foo.bar/audio.mp3",
			"application/pdf:https://foo.bar/file.pdf",
			"image/jpg:https://foo.bar/image.jpg",
			"video/mp4:https://foo.bar/video.mp4",
		},
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "Single Image With Caption",
		Text:           "This is the caption",
		Attachments:    []string{"image/jpg:https://foo.bar/image.jpg"},
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "Attachment With Quick Replies",
		Text:           "Choose an option",
		Attachments:    []string{"image/jpg:https://foo.bar/image.jpg"},
		QuickReplies:   []string{"Yes", "No"},
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "Invalid Media Type Send",
		Text:           "Medias",
		Attachments:    []string{"foo/bar:https://foo.bar/foo.bar"},
		URN:            "ext:371298371241",
		Status:         string(courier.MsgFailed),
		ResponseStatus: 400,
		SendPrep:       prepareSendMsg,
	},
	{
		Label:       "Invalid Media Send",
		Text:        "Medias",
		Attachments: []string{"image/png:https://foo.bar/image.png"},
		URN:         "ext:371298371241",
		Status:      string(courier.MsgFailed),
		SendPrep:    prepareSendMsg,

		ResponseStatus: 500,
	},
	{
		Label:          "No Timestamp Prepare",
		Text:           "No prepare",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		ResponseStatus: 200,
		SendPrep: func(s *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
			c.(*courier.MockChannel).SetConfig(courier.ConfigBaseURL, s.URL)
			timestamp = ""
		},
	},
	{
		Label:          "Quick Replies Send",
		Text:           "Simple Message",
		QuickReplies:   []string{"Yes", "No", "\\/Slash", "\\\\Backslash"},
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message","quick_replies":["Yes","No","/Slash","\\Backslash"]},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "Rationale Kind Send",
		Text:           "Checking your order...",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Checking your order..."},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c","message_kind":"rationale"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"message_kind":"rationale"}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "Kind With Quick Replies",
		Text:           "Simple Message",
		QuickReplies:   []string{"Yes", "No"},
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message","quick_replies":["Yes","No"]},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c","message_kind":"rationale"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"message_kind":"rationale","quick_replies":["Yes","No"]}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "List Message Send",
		Text:           "Please choose:",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Please choose:","list_message":{"button_text":"Options","list_items":[{"uuid":"1","title":"Option 1","description":"First option"},{"uuid":"2","title":"Option 2","description":"Second option"}]}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"interaction_type":"list","list_message":{"button_text":"Options","list_items":[{"uuid":"1","title":"Option 1","description":"First option"},{"uuid":"2","title":"Option 2","description":"Second option"}]}}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "CTA Message Send",
		Text:           "Click the button below:",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Click the button below:","cta_message":{"url":"https://example.com","display_text":"Visit Website"}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"interaction_type":"cta_url","cta_message":{"url":"https://example.com","display_text":"Visit Website"}}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label: "Blank Base URL",
		Text:  "Hello",
		URN:   "ext:371298371241",
		Error: "blank base_url",
		SendPrep: func(s *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
			c.(*courier.MockChannel).SetConfig(courier.ConfigBaseURL, "")
			timestamp = "1616700878"
		},
	},
	{
		Label:          "AC-C1 Custom Data Object",
		Text:           "Simple Message",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message","custom_data":{"order_id":"1234567890-01","coupon":{"code":"BLACKFRIDAY10","expires_at":"2026-11-30T23:59:59Z"},"tags":["vip","recovery"]}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"custom_data":{"order_id":"1234567890-01","coupon":{"code":"BLACKFRIDAY10","expires_at":"2026-11-30T23:59:59Z"},"tags":["vip","recovery"]}}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "AC-C2 Metadata Without Custom Data",
		Text:           "Simple Message",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message"},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"topic":"purchase"}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "AC-C3 Custom Data Null",
		Text:           "Simple Message",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message"},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"custom_data":null}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "AC-C3 Custom Data String",
		Text:           "Simple Message",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message"},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"custom_data":"oops"}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "AC-C3 Custom Data Array",
		Text:           "Simple Message",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message"},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"custom_data":[1]}`),
		SendPrep:       prepareSendMsg,
	},
	{
		Label:          "AC-C5 Text Quick Replies Custom Data",
		Text:           "Simple Message",
		QuickReplies:   []string{"Yes", "No", "\\/Slash", "\\\\Backslash"},
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"text","timestamp":"1616700878","text":"Simple Message","quick_replies":["Yes","No","/Slash","\\Backslash"],"custom_data":{"order_id":"1234567890-01"}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		Metadata:       json.RawMessage(`{"custom_data":{"order_id":"1234567890-01"}}`),
		SendPrep:       prepareSendMsg,
	},
}

func TestSending(t *testing.T) {
	mediaServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		res.WriteHeader(200)

		res.Write([]byte("media bytes"))
	}))
	mockedSendTestCases := mockAttachmentURLs(mediaServer, sendTestCases)
	mediaServer.Close()

	RunChannelSendTestCases(t, testChannels[0], newHandler(), mockedSendTestCases, nil)
}

// setSendURL takes care of setting the send_url to our test server host
func setSendURL(s *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
	c.(*courier.MockChannel).SetConfig(courier.ConfigBaseURL, s.URL)
}

var ActionTestCases = []ChannelSendTestCase{
	{
		Label:          "Send Typing Indicator",
		URN:            "ext:123",
		Metadata:       json.RawMessage(`{"action_type":"typing_indicator"}`),
		ResponseStatus: 200,
		RequestBody:    `{"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c","from":"ai-assistant","to":"123","type":"typing_start"}`,
		SendPrep:       setSendURL,
	},
}

func TestActions(t *testing.T) {
	RunChannelActionTestCases(t, testChannels[0], newHandler(), ActionTestCases, nil)
}

func TestMimeTypeToMessageType(t *testing.T) {
	tests := []struct {
		mimeType    string
		expected    string
		shouldMatch bool
	}{
		{"audio/mp3", "audio", true},
		{"audio/wav", "audio", true},
		{"audio/ogg", "audio", true},
		{"application/pdf", "file", true},
		{"application/json", "file", true},
		{"application/octet-stream", "file", true},
		{"image/png", "image", true},
		{"image/jpeg", "image", true},
		{"image/gif", "image", true},
		{"video/mp4", "video", true},
		{"video/quicktime", "video", true},
		{"text/plain", "", false},
		{"foo/bar", "", false},
		{"", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.mimeType, func(t *testing.T) {
			result, ok := mimeTypeToMessageType(tt.mimeType)
			if ok != tt.shouldMatch {
				t.Errorf("mimeTypeToMessageType(%q) match = %v, want %v", tt.mimeType, ok, tt.shouldMatch)
			}
			if result != tt.expected {
				t.Errorf("mimeTypeToMessageType(%q) = %q, want %q", tt.mimeType, result, tt.expected)
			}
		})
	}
}

func TestNormalizeQuickReplies(t *testing.T) {
	tests := []struct {
		name     string
		input    []string
		expected []string
	}{
		{
			name:     "no transformation needed",
			input:    []string{"Yes", "No", "Maybe"},
			expected: []string{"Yes", "No", "Maybe"},
		},
		{
			name:     "escaped forward slash",
			input:    []string{"\\/option"},
			expected: []string{"/option"},
		},
		{
			name:     "escaped backslash",
			input:    []string{"\\\\backslash"},
			expected: []string{"\\backslash"},
		},
		{
			name:     "mixed escapes",
			input:    []string{"normal", "\\/slash", "\\\\backslash"},
			expected: []string{"normal", "/slash", "\\backslash"},
		},
		{
			name:     "empty input",
			input:    []string{},
			expected: nil,
		},
		{
			name:     "nil input",
			input:    nil,
			expected: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := normalizeQuickReplies(tt.input)
			if len(result) != len(tt.expected) {
				t.Errorf("normalizeQuickReplies(%v) length = %d, want %d", tt.input, len(result), len(tt.expected))
				return
			}
			for i := range result {
				if result[i] != tt.expected[i] {
					t.Errorf("normalizeQuickReplies(%v)[%d] = %q, want %q", tt.input, i, result[i], tt.expected[i])
				}
			}
		})
	}
}

// Product message tests - all products are sent as product_list with sections
var productSendTestCases = []ChannelSendTestCase{
	{
		Label:          "Single Product Send (as product_list)",
		Text:           "Check out this product!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Check out this product!","interactive":{"type":"product_list","action":{"sections":[{"title":"Product Name","product_items":[{"product_retailer_id":"product-123","name":"Smart TV 50\"","price":"2999.90","currency":"BRL","image":"https://example.com/tv.jpg","description":"Smart TV 4K 50 inches","seller_id":"seller-001"}]}],"name":"View Product"}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Product Name","product_retailer_info":[{"retailer_id":"product-123","name":"Smart TV 50\"","price":"2999.90","currency":"BRL","image":"https://example.com/tv.jpg","description":"Smart TV 4K 50 inches","seller_id":"seller-001"}]}],"action":"View Product"}`),
	},
	{
		Label:          "Multiple Products in One Section",
		Text:           "Here are some products!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Here are some products!","interactive":{"type":"product_list","action":{"sections":[{"title":"Electronics","product_items":[{"product_retailer_id":"product-1","name":"TV 4K","price":"1999.00","currency":"BRL","image":"https://example.com/tv.jpg","description":"Smart TV 4K","seller_id":"seller-001"},{"product_retailer_id":"product-2","name":"Smartphone","price":"999.00","currency":"BRL","image":"https://example.com/phone.jpg","description":"Latest smartphone","seller_id":"seller-002"}]}],"name":"View Products"}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Electronics","product_retailer_info":[{"retailer_id":"product-1","name":"TV 4K","price":"1999.00","currency":"BRL","image":"https://example.com/tv.jpg","description":"Smart TV 4K","seller_id":"seller-001"},{"retailer_id":"product-2","name":"Smartphone","price":"999.00","currency":"BRL","image":"https://example.com/phone.jpg","description":"Latest smartphone","seller_id":"seller-002"}]}],"action":"View Products"}`),
	},
	{
		Label:          "Multiple Sections Send",
		Text:           "Browse our products!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Browse our products!","interactive":{"type":"product_list","action":{"sections":[{"title":"Electronics","product_items":[{"product_retailer_id":"tv-001","name":"Smart TV","price":"2500.00","currency":"BRL","image":"https://example.com/tv.jpg","description":"55 inch Smart TV","seller_id":"electronics-seller"}]},{"title":"Clothing","product_items":[{"product_retailer_id":"shirt-001","name":"T-Shirt","price":"49.90","currency":"BRL","image":"https://example.com/shirt.jpg","description":"Cotton T-Shirt","seller_id":"clothing-seller"}]}],"name":"Shop Now"}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Electronics","product_retailer_info":[{"retailer_id":"tv-001","name":"Smart TV","price":"2500.00","currency":"BRL","image":"https://example.com/tv.jpg","description":"55 inch Smart TV","seller_id":"electronics-seller"}]},{"product":"Clothing","product_retailer_info":[{"retailer_id":"shirt-001","name":"T-Shirt","price":"49.90","currency":"BRL","image":"https://example.com/shirt.jpg","description":"Cotton T-Shirt","seller_id":"clothing-seller"}]}],"action":"Shop Now"}`),
	},
	{
		Label:          "Products with Header and Footer",
		Text:           "Check our catalog!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Check our catalog!","interactive":{"type":"product_list","header":{"type":"text","text":"Special Offers"},"footer":{"text":"Limited time only!"},"action":{"sections":[{"title":"Deals","product_items":[{"product_retailer_id":"deal-001","name":"Headphones","price":"199.90","currency":"BRL","image":"https://example.com/headphones.jpg","description":"Wireless Headphones","seller_id":"audio-seller"}]}],"name":"View Deals"}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Deals","product_retailer_info":[{"retailer_id":"deal-001","name":"Headphones","price":"199.90","currency":"BRL","image":"https://example.com/headphones.jpg","description":"Wireless Headphones","seller_id":"audio-seller"}]}],"action":"View Deals","header_text":"Special Offers","footer":"Limited time only!"}`),
	},
	{
		Label:          "Product with Sale Price",
		Text:           "Special offer!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Special offer!","interactive":{"type":"product_list","action":{"sections":[{"title":"On Sale","product_items":[{"product_retailer_id":"sale-001","name":"Laptop","price":"2999.90","sale_price":"1999.90","currency":"BRL","image":"https://example.com/laptop.jpg","description":"Gaming Laptop","seller_id":"tech-seller"}]}],"name":"View Sale"}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"On Sale","product_retailer_info":[{"retailer_id":"sale-001","name":"Laptop","price":"2999.90","sale_price":"1999.90","currency":"BRL","image":"https://example.com/laptop.jpg","description":"Gaming Laptop","seller_id":"tech-seller"}]}],"action":"View Sale"}`),
	},
	{
		Label:          "Single Product Send with Product URL",
		Text:           "Check out this product!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Check out this product!","interactive":{"type":"product_list","action":{"sections":[{"title":"Product Name","product_items":[{"product_retailer_id":"product-123","name":"Smart TV 50\"","price":"2999.90","currency":"BRL","image":"https://example.com/tv.jpg","description":"Smart TV 4K 50 inches","seller_id":"seller-001","product_url":"https://store.example.com/tv-50"}]}],"name":"View Product"}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Product Name","product_retailer_info":[{"retailer_id":"product-123","name":"Smart TV 50\"","price":"2999.90","currency":"BRL","image":"https://example.com/tv.jpg","description":"Smart TV 4K 50 inches","seller_id":"seller-001","product_url":"https://store.example.com/tv-50"}]}],"action":"View Product"}`),
	},
	{
		Label:          "Product with extra metadata on retailer info",
		Text:           "Product includes custom extra fields",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Product includes custom extra fields","interactive":{"type":"product_list","action":{"sections":[{"title":"Product Name","product_items":[{"product_retailer_id":"product-123","name":"Smart TV 50\"","price":"2999.90","currency":"BRL","image":"https://example.com/tv.jpg","description":"Smart TV 4K 50 inches","seller_id":"seller-001","extra":{"sku":"ABC123","variant_id":"v1"}}]}],"name":"View Product"}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Product Name","product_retailer_info":[{"retailer_id":"product-123","name":"Smart TV 50\"","price":"2999.90","currency":"BRL","image":"https://example.com/tv.jpg","description":"Smart TV 4K 50 inches","seller_id":"seller-001","extra":{"sku":"ABC123","variant_id":"v1"}}]}],"action":"View Product"}`),
	},
	{
		Label:          "Product Carousel Single Section",
		Text:           "Check out our carousel!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Check out our carousel!","interactive":{"type":"product_carousel","action":{"product_items":[{"product_retailer_id":"prod-1","name":"Wireless Headphones","price":"299.90","currency":"BRL","image":"https://example.com/headphones.jpg","description":"Bluetooth headphones","seller_id":"audio-seller"},{"product_retailer_id":"prod-2","name":"Smartwatch","price":"599.90","currency":"BRL","image":"https://example.com/watch.jpg","description":"Fitness smartwatch","seller_id":"tech-seller"}]}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Featured","product_retailer_info":[{"retailer_id":"prod-1","name":"Wireless Headphones","price":"299.90","currency":"BRL","image":"https://example.com/headphones.jpg","description":"Bluetooth headphones","seller_id":"audio-seller"},{"retailer_id":"prod-2","name":"Smartwatch","price":"599.90","currency":"BRL","image":"https://example.com/watch.jpg","description":"Fitness smartwatch","seller_id":"tech-seller"}]}],"action":"Browse","product_carousel":true}`),
	},
	{
		Label:          "Product Carousel Multiple Sections with Header and Footer",
		Text:           "Our best picks!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Our best picks!","interactive":{"type":"product_carousel","header":{"type":"text","text":"Hot Deals"},"footer":{"text":"While stocks last"},"action":{"product_items":[{"product_retailer_id":"elec-1","name":"Tablet","price":"1499.90","currency":"BRL","image":"https://example.com/tablet.jpg","description":"10 inch tablet","seller_id":"tech-seller"},{"product_retailer_id":"acc-1","name":"Case","price":"49.90","currency":"BRL","image":"https://example.com/case.jpg","description":"Protective case","seller_id":"acc-seller"}]}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Electronics","product_retailer_info":[{"retailer_id":"elec-1","name":"Tablet","price":"1499.90","currency":"BRL","image":"https://example.com/tablet.jpg","description":"10 inch tablet","seller_id":"tech-seller"}]},{"product":"Accessories","product_retailer_info":[{"retailer_id":"acc-1","name":"Case","price":"49.90","currency":"BRL","image":"https://example.com/case.jpg","description":"Protective case","seller_id":"acc-seller"}]}],"action":"Shop Now","header_text":"Hot Deals","footer":"While stocks last","product_carousel":true}`),
	},
	{
		Label:          "Product Carousel false falls back to product_list",
		Text:           "Regular list!",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"Regular list!","interactive":{"type":"product_list","action":{"sections":[{"title":"Products","product_items":[{"product_retailer_id":"p-1","name":"Item","price":"10.00","currency":"BRL","image":"https://example.com/item.jpg","description":"An item","seller_id":"seller"}]}],"name":"View"}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"products":[{"product":"Products","product_retailer_info":[{"retailer_id":"p-1","name":"Item","price":"10.00","currency":"BRL","image":"https://example.com/item.jpg","description":"An item","seller_id":"seller"}]}],"action":"View","product_carousel":false}`),
	},
	{
		Label:          "Catalog Message with Body Fallback and Escapes (product_list)",
		Text:           "",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã","interactive":{"type":"product_list","header":{"type":"text","text":"Geladeiras \"127V\"\nLinha A\\B"},"footer":{"text":"Condições • 12x\nsem juros"},"action":{"sections":[{"title":"Geladeiras","product_items":[{"product_retailer_id":"gel-1","name":"Geladeira \"Frost\" 380L","price":"2999.90","currency":"BRL","image":"https://example.com/gel.jpg","description":"Linha 1\nC:\\manual ç • ã","seller_id":"seller-001"}]}],"name":"Ver \"opções\""}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"body":"linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã","header_text":"Geladeiras \"127V\"\nLinha A\\B","footer":"Condições \u2022 12x\nsem juros","action":"Ver \"opções\"","products":[{"product":"Geladeiras","product_retailer_info":[{"retailer_id":"gel-1","name":"Geladeira \"Frost\" 380L","price":"2999.90","currency":"BRL","image":"https://example.com/gel.jpg","description":"Linha 1\nC:\\manual ç • ã","seller_id":"seller-001"}]}]}`),
	},
	{
		Label:          "Product Carousel with Body Fallback and Escapes",
		Text:           "",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã","interactive":{"type":"product_carousel","header":{"type":"text","text":"Ofertas \"Top\"\nA\\B"},"footer":{"text":"Válido • hoje\nconfira"},"action":{"product_items":[{"product_retailer_id":"gel-1","name":"Geladeira \"Frost\" 380L","price":"2999.90","currency":"BRL","image":"https://example.com/gel.jpg","description":"Linha 1\nC:\\manual ç • ã","seller_id":"seller-001"}]}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"body":"linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã","header_text":"Ofertas \"Top\"\nA\\B","footer":"Válido \u2022 hoje\nconfira","action":"Ignorado","product_carousel":true,"products":[{"product":"Geladeiras","product_retailer_info":[{"retailer_id":"gel-1","name":"Geladeira \"Frost\" 380L","price":"2999.90","currency":"BRL","image":"https://example.com/gel.jpg","description":"Linha 1\nC:\\manual ç • ã","seller_id":"seller-001"}]}]}`),
	},
	{
		Label:          "Catalog Message with Null and Non-String Metadata Fields",
		Text:           "",
		URN:            "ext:371298371241",
		Status:         string(courier.MsgSent),
		Path:           "/send",
		Headers:        map[string]string{"Content-type": "application/json"},
		RequestBody:    `{"type":"message","to":"371298371241","from":"250788383383","message":{"type":"interactive","timestamp":"1616700878","text":"linha 1\nlinha 2","interactive":{"type":"product_list","action":{"sections":[{"title":"Products","product_items":[{"product_retailer_id":"p-1","name":"Item","price":"10.00","currency":"BRL","image":"https://example.com/item.jpg","description":"An item","seller_id":"seller"}]}]}}},"channel_uuid":"8eb23e93-5ecb-45ba-b726-3b064e0c568c"}`,
		ResponseStatus: 200,
		SendPrep:       prepareSendMsg,
		Metadata:       json.RawMessage(`{"body":"linha 1\nlinha 2","header_text":null,"footer":123,"action":["invalid"],"products":[{"product":"Products","product_retailer_info":[{"retailer_id":"p-1","name":"Item","price":"10.00","currency":"BRL","image":"https://example.com/item.jpg","description":"An item","seller_id":"seller"}]}]}`),
	},
}

func TestProductSending(t *testing.T) {
	RunChannelSendTestCases(t, testChannels[0], newHandler(), productSendTestCases, nil)
}

func TestExtractProductSectionsExtra(t *testing.T) {
	products := []map[string]interface{}{
		{
			"product": "Electronics",
			"product_retailer_info": []interface{}{
				map[string]interface{}{
					"retailer_id": "p-1",
					"name":        "Item",
					"price":       "10.00",
					"currency":    "BRL",
					"image":       "https://example.com/i.jpg",
					"description": "Desc",
					"seller_id":   "seller-1",
					"extra": map[string]interface{}{
						"sku":        "SKU-9",
						"variant_id": "var-2",
					},
				},
			},
		},
	}
	sections := extractProductSections(products)
	if len(sections) != 1 || len(sections[0].ProductItems) != 1 {
		t.Fatalf("expected 1 section with 1 product, got %d sections", len(sections))
	}
	item := sections[0].ProductItems[0]
	if item.Extra == nil {
		t.Fatal("expected Extra to be set")
	}
	if item.Extra["sku"] != "SKU-9" || item.Extra["variant_id"] != "var-2" {
		t.Errorf("Extra = %#v, want sku=SKU-9 variant_id=var-2", item.Extra)
	}
}

func TestCustomDataFromMetadata(t *testing.T) {
	tests := []struct {
		name     string
		metadata json.RawMessage
		want     json.RawMessage
	}{
		{name: "object", metadata: json.RawMessage(`{"custom_data":{"order_id":"1"}}`), want: json.RawMessage(`{"order_id":"1"}`)},
		{name: "missing", metadata: json.RawMessage(`{"topic":"x"}`), want: nil},
		{name: "null", metadata: json.RawMessage(`{"custom_data":null}`), want: nil},
		{name: "string", metadata: json.RawMessage(`{"custom_data":"oops"}`), want: nil},
		{name: "array", metadata: json.RawMessage(`{"custom_data":[1]}`), want: nil},
		{name: "empty metadata", metadata: nil, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := customDataFromMetadata(tt.metadata)
			if tt.want == nil {
				require.Nil(t, got)
				return
			}
			require.JSONEq(t, string(tt.want), string(got))
		})
	}
}

func captureSendBodies(t *testing.T, msg courier.Msg, channel courier.Channel) []string {
	t.Helper()
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		bodies = append(bodies, string(body))
		w.WriteHeader(200)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	channel.(*courier.MockChannel).SetConfig(courier.ConfigBaseURL, server.URL)
	timestamp = "1616700878"

	mb := courier.NewMockBackend()
	mb.AddChannel(channel)
	h := newHandler()
	s := NewTestServer(mb)
	require.NoError(t, h.Initialize(s))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, err := h.SendMsg(ctx, msg)
	require.NoError(t, err)
	require.Equal(t, courier.MsgSent, status.Status())
	return bodies
}

func TestCustomDataLastAttachmentOnly(t *testing.T) {
	mb := courier.NewMockBackend()
	channel := testChannels[0]
	msg := mb.NewOutgoingMsg(channel, courier.NewMsgID(10), urns.URN("ext:371298371241"), "Medias", false, nil, "", 0, "", "")
	msg.WithAttachment("image/jpg:https://foo.bar/first.jpg")
	msg.WithAttachment("image/jpg:https://foo.bar/second.jpg")
	msg.WithAttachment("image/jpg:https://foo.bar/third.jpg")
	msg.WithMetadata(json.RawMessage(`{"custom_data":{"order_id":"1234567890-01"}}`))

	bodies := captureSendBodies(t, msg, channel)
	require.Len(t, bodies, 3)
	require.Contains(t, bodies[0], "first.jpg")
	require.NotContains(t, bodies[0], "custom_data")
	require.Contains(t, bodies[1], "second.jpg")
	require.NotContains(t, bodies[1], "custom_data")
	require.Contains(t, bodies[2], "third.jpg")
	require.Contains(t, bodies[2], `"custom_data":{"order_id":"1234567890-01"}`)
}

func TestCustomDataLastProductBatchOnly(t *testing.T) {
	var products bytes.Buffer
	products.WriteString(`{"action":"View","custom_data":{"order_id":"1234567890-01"},"products":[`)
	for i := 0; i < 11; i++ {
		if i > 0 {
			products.WriteByte(',')
		}
		fmt.Fprintf(&products, `{"product":"Section-%02d","product_retailer_info":[{"retailer_id":"p-%d","name":"Item","price":"10.00","currency":"BRL","image":"https://example.com/i.jpg","description":"An item","seller_id":"seller"}]}`, i, i)
	}
	products.WriteString(`]}`)

	mb := courier.NewMockBackend()
	channel := testChannels[0]
	msg := mb.NewOutgoingMsg(channel, courier.NewMsgID(10), urns.URN("ext:371298371241"), "Catalog", false, nil, "", 0, "", "")
	msg.WithMetadata(products.Bytes())

	bodies := captureSendBodies(t, msg, channel)
	require.Len(t, bodies, 2)
	require.Contains(t, bodies[0], "Section-00")
	require.NotContains(t, bodies[0], "custom_data")
	require.Contains(t, bodies[1], "Section-10")
	require.Contains(t, bodies[1], `"custom_data":{"order_id":"1234567890-01"}`)
}

func TestProductSendDecodedEscapes(t *testing.T) {
	const (
		wantBody        = "linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã"
		wantHeader      = "Geladeiras \"127V\"\nLinha A\\B"
		wantFooter      = "Condições • 12x\nsem juros"
		wantAction      = "Ver \"opções\""
		wantProductName = "Geladeira \"Frost\" 380L"
		wantProductDesc = "Linha 1\nC:\\manual ç • ã"
	)

	tests := []struct {
		name            string
		productCarousel bool
		wantType        string
	}{
		{name: "product_list", productCarousel: false, wantType: InteractiveProductListType},
		{name: "product_carousel", productCarousel: true, wantType: InteractiveProductCarouselType},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			meta := fmt.Sprintf(
				`{"body":"linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã","header_text":"Geladeiras \"127V\"\nLinha A\\B","footer":"Condições \u2022 12x\nsem juros","action":"Ver \"opções\"","product_carousel":%t,"products":[{"product":"Geladeiras","product_retailer_info":[{"retailer_id":"gel-1","name":"Geladeira \"Frost\" 380L","price":"2999.90","currency":"BRL","image":"https://example.com/gel.jpg","description":"Linha 1\nC:\\manual ç • ã","seller_id":"seller-001"}]}]}`,
				tt.productCarousel,
			)

			mb := courier.NewMockBackend()
			channel := testChannels[0]
			msg := mb.NewOutgoingMsg(channel, courier.NewMsgID(10), urns.URN("ext:371298371241"), "", false, nil, "", 0, "", "")
			msg.WithMetadata(json.RawMessage(meta))

			bodies := captureSendBodies(t, msg, channel)
			require.Len(t, bodies, 1)
			require.NotContains(t, bodies[0], `\\n`, "raw JSON payload must not double-escape newlines")

			var sent moPayload
			require.NoError(t, json.Unmarshal([]byte(bodies[0]), &sent))
			require.Equal(t, wantBody, sent.Message.Text)
			require.NotNil(t, sent.Message.Interactive)
			require.Equal(t, tt.wantType, sent.Message.Interactive.Type)
			require.NotNil(t, sent.Message.Interactive.Header)
			require.Equal(t, wantHeader, sent.Message.Interactive.Header.Text)
			require.NotNil(t, sent.Message.Interactive.Footer)
			require.Equal(t, wantFooter, sent.Message.Interactive.Footer.Text)
			require.NotNil(t, sent.Message.Interactive.Action)

			var item wwcProductItem
			if tt.productCarousel {
				require.Len(t, sent.Message.Interactive.Action.ProductItems, 1)
				item = sent.Message.Interactive.Action.ProductItems[0]
			} else {
				require.Equal(t, wantAction, sent.Message.Interactive.Action.Name)
				require.Len(t, sent.Message.Interactive.Action.Sections, 1)
				require.Len(t, sent.Message.Interactive.Action.Sections[0].ProductItems, 1)
				item = sent.Message.Interactive.Action.Sections[0].ProductItems[0]
			}
			require.Equal(t, wantProductName, item.Name)
			require.Equal(t, wantProductDesc, item.Description)
		})
	}
}
