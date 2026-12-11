package mercadolivre

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/courier/utils"
	"github.com/nyaruka/gocommon/urns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testBuyerURN         = "mercadolivre:" + testBuyerID
	testReply            = "Seu pedido chega amanhã."
	testAnswer           = "Sim, temos na cor azul."
	testSentMessageID    = "7a1b2c3d4e5f60718293a4b5c6d7e8f9"
	testPendingMessageID = "8b2c3d4e5f60718293a4b5c6d7e8f90a"
	testUploadedID       = "123456789_a1b2c3d4-e5f6-4789-abcd-ef0123456789.jpg"
	testUploadedPDFID    = "123456789_b2c3d4e5-f6a7-4890-bcde-f01234567890.pdf"
	testAgentMLM         = "3037204279"

	sendPackPath     = "/messages/packs/" + testPackID + "/sellers/" + testSellerID
	sendConvPath     = sendPackPath + "/conversations/resale-seller"
	sendQuestionPath = "/questions/" + testQuestionID
	packReadQuery    = "mark_as_read=false&tag=post_sale"
	postSaleQuery    = "tag=post_sale"
	questionQuery    = "api_version=4"
)

// removed deletes a key from the metadata built by postSaleMetadata and preSaleMetadata; nil writes null
var removed = &struct{}{}

func buildMetadata(t testing.TB, ml map[string]interface{}, changes map[string]interface{}) json.RawMessage {
	for key, value := range changes {
		if value == removed {
			delete(ml, key)
		} else {
			ml[key] = value
		}
	}
	encoded, err := json.Marshal(map[string]interface{}{"ml": ml})
	require.NoError(t, err)
	return encoded
}

// postSaleMetadata is the metadata.ml the inbound worker writes for a post-sale message, as Mailroom copies it
func postSaleMetadata(t testing.TB, changes map[string]interface{}) json.RawMessage {
	return buildMetadata(t, map[string]interface{}{
		"kind":                   "post_sale",
		"message_id":             testMessageID,
		"pack_id":                testPackID,
		"order_ids":              []string{testPackID},
		"buyer_id":               testBuyerID,
		"nickname":               testNickname,
		"seller_id":              testSellerID,
		"site_id":                "MLB",
		"conversation_status":    "active",
		"conversation_substatus": nil,
		"item_id":                nil,
		"question_id":            nil,
	}, changes)
}

func preSaleMetadata(t testing.TB, changes map[string]interface{}) json.RawMessage {
	return buildMetadata(t, map[string]interface{}{
		"kind":                   "pre_sale",
		"message_id":             nil,
		"pack_id":                nil,
		"order_ids":              []string{},
		"buyer_id":               testBuyerID,
		"nickname":               testNickname,
		"seller_id":              testSellerID,
		"site_id":                "MLB",
		"conversation_status":    nil,
		"conversation_substatus": nil,
		"item_id":                testItemID,
		"question_id":            testQuestionID,
	}, changes)
}

type sendExpectation struct {
	outcome         string
	reason          string
	httpStatus      int
	conversation    string
	substatus       string
	maxLength       int
	attachmentIndex *int
}

func (e sendExpectation) value() map[string]interface{} {
	orNull := func(value string) interface{} {
		if value == "" {
			return nil
		}
		return value
	}
	orNullInt := func(value int) interface{} {
		if value == 0 {
			return nil
		}
		return value
	}
	return map[string]interface{}{
		"outcome":                e.outcome,
		"reason":                 orNull(e.reason),
		"http_status":            orNullInt(e.httpStatus),
		"conversation_status":    orNull(e.conversation),
		"conversation_substatus": orNull(e.substatus),
		"max_length":             orNullInt(e.maxLength),
		"attachment_index":       e.attachmentIndex,
	}
}

// withSend is the metadata expected after the send: the original keys plus ml.send
func withSend(t testing.TB, metadata json.RawMessage, expected sendExpectation) json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(metadata))
	decoder.UseNumber()
	root := map[string]interface{}{}
	require.NoError(t, decoder.Decode(&root))
	ml, _ := root["ml"].(map[string]interface{})
	if ml == nil {
		ml = map[string]interface{}{}
	}
	ml["send"] = expected.value()
	root["ml"] = ml
	encoded, err := json.Marshal(root)
	require.NoError(t, err)
	return encoded
}

func jsonText(t testing.TB, text string) string {
	encoded, err := json.Marshal(text)
	require.NoError(t, err)
	return string(encoded)
}

func messageBody(t testing.TB, agentID, text string, attachmentIDs ...string) string {
	attachments := ""
	if len(attachmentIDs) > 0 {
		encoded, err := json.Marshal(attachmentIDs)
		require.NoError(t, err)
		attachments = `,"attachments":` + string(encoded)
	}
	return fmt.Sprintf(`{"from":{"user_id":"%s"},"to":{"user_id":"%s"},"text":%s%s}`, testSellerID, agentID, jsonText(t, text), attachments)
}

func answerBody(t testing.TB, text string) string {
	return fmt.Sprintf(`{"question_id":%s,"text":%s}`, testQuestionID, jsonText(t, text))
}

// runSendCases points the ML API at each case server and restores it after the test
func runSendCases(t *testing.T, cases []handlers.ChannelSendTestCase) {
	previous := apiBaseURL
	t.Cleanup(func() { apiBaseURL = previous })
	for i := range cases {
		cases[i].URN = testBuyerURN
		cases[i].SendPrep = func(server *httptest.Server, _ courier.ChannelHandler, _ courier.Channel, _ courier.Msg) {
			apiBaseURL = server.URL
		}
	}
	handlers.RunChannelSendTestCases(t, newMLChannel(nil), newTestHandler(), cases, nil)
}

func TestSendPostSale(t *testing.T) {
	packGET := handlers.MockedRequest{Method: http.MethodGet, Path: sendPackPath, RawQuery: packReadQuery}
	post := func(path, body string) handlers.MockedRequest {
		return handlers.MockedRequest{Method: http.MethodPost, Path: path, RawQuery: postSaleQuery, Body: body}
	}
	activePack := handlers.MockedResponse{Status: 200, Body: fixture(t, "pack_messages_active.json")}
	sent := handlers.MockedResponse{Status: 200, Body: fixture(t, "message_sent.json")}

	metadata := postSaleMetadata(t, nil)
	noSite := postSaleMetadata(t, map[string]interface{}{"site_id": nil})
	defaultBody := messageBody(t, testAgentID, testReply)
	exactLength := strings.Repeat("é", 349) + "!"
	tooLong := strings.Repeat("é", 350) + "!"

	active := func(e sendExpectation) sendExpectation {
		e.conversation = conversationStatusActive
		return e
	}
	rejectedPost := func(label string, status int, file string, expected sendExpectation, statusValue string) handlers.ChannelSendTestCase {
		return handlers.ChannelSendTestCase{
			Label: label, Text: testReply, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{
				packGET:                         activePack,
				post(sendPackPath, defaultBody): {Status: status, Body: fixture(t, file)},
			},
			Status: statusValue, StatusMetadata: withSend(t, metadata, active(expected)),
		}
	}

	runSendCases(t, []handlers.ChannelSendTestCase{
		{
			Label: "default route", Text: testReply, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{packGET: activePack, post(sendPackPath, defaultBody): sent},
			Status:    "W", ExternalID: testSentMessageID, Path: sendPackPath,
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "sent", httpStatus: 200})),
		},
		{
			Label: "conversation route with the site from the GET", Text: testReply, Metadata: noSite,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{
				packGET: {Status: 200, Body: fixture(t, "pack_messages_conversation.json")},
				post(sendConvPath, messageBody(t, testAgentMLM, testReply)): {Status: 201, Body: fixture(t, "message_sent.json")},
			},
			Status: "W", ExternalID: testSentMessageID, Path: sendConvPath,
			StatusMetadata: withSend(t, noSite, active(sendExpectation{outcome: "sent", httpStatus: 201})),
		},
		{
			Label: "site from the GET on the default route", Text: testReply, Metadata: noSite,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{packGET: activePack, post(sendPackPath, defaultBody): sent},
			Status:    "W", ExternalID: testSentMessageID,
		},
		{
			Label: "pending review", Text: testReply, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{
				packGET:                         activePack,
				post(sendPackPath, defaultBody): {Status: 202, Body: fixture(t, "message_pending_review.json")},
			},
			Status: "W", ExternalID: testPendingMessageID,
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "pending_moderation", reason: "pending_review", httpStatus: 202})),
		},
		{
			Label: "202 without pending review", Text: testReply, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{
				packGET:                         activePack,
				post(sendPackPath, defaultBody): {Status: 202, Body: fixture(t, "message_sent.json")},
			},
			Status: "W", ExternalID: testSentMessageID,
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "sent", httpStatus: 202})),
		},
		{
			Label: "2xx without a message id", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: activePack, post(sendPackPath, defaultBody): {Status: 200, Body: `{}`}},
			Status:         "W",
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "sent", httpStatus: 200})),
		},
		{
			Label: "blocked conversation", Text: testReply, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{packGET: {Status: 200, Body: fixture(t, "pack_messages_blocked.json")}},
			Status:    "F", Path: sendPackPath,
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "blocked", reason: "conversation_blocked", httpStatus: 200, conversation: "blocked", substatus: "blocked_by_time"}),
		},
		{
			Label: "text above the seller limit", Text: tooLong, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: activePack},
			Status:         "F",
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "text_too_long", reason: "text_too_long", httpStatus: 200, maxLength: 350})),
		},
		{
			Label: "text at the seller limit", Text: exactLength, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{packGET: activePack, post(sendPackPath, messageBody(t, testAgentID, exactLength)): sent},
			Status:    "W", ExternalID: testSentMessageID,
		},
		{
			Label: "unknown site", Text: testReply, Metadata: noSite,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: {Status: 200, Body: fixture(t, "pack_messages_no_site.json")}},
			Status:         "F",
			StatusMetadata: withSend(t, noSite, sendExpectation{outcome: "missing_context", reason: "site_unknown", httpStatus: 200}),
		},
		{
			Label: "invalid conversation path", Text: testReply, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{
				packGET: {Status: 200, Body: `{"conversation_status":{"path":"/packs/1/sellers/2/conversations/../../users","status":"active"},"messages":[]}`},
			},
			Status:         "F",
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "missing_context", reason: "invalid_conversation_path", httpStatus: 200})),
		},
		{
			Label: "pack not found", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: {Status: 404, Body: `{"message":"not found","error":"not_found","status":404}`}},
			Status:         "F",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "missing_context", reason: "resource_not_found", httpStatus: 404}),
		},
		{
			Label: "pack forbidden", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: {Status: 403, Body: `{"message":"User access token invalid for resource","error":"forbidden","status":403}`}},
			Status:         "F",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "missing_context", reason: "provider_rejected_403", httpStatus: 403}),
		},
		{
			Label: "pack 401", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: {Status: 401, Body: `{}`}},
			Status:         "E",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "temporary", reason: "provider_status_401", httpStatus: 401}),
		},
		{
			Label: "pack 500", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: {Status: 500, Body: `{}`}},
			Status:         "E",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "temporary", reason: "provider_status_500", httpStatus: 500}),
		},
		{
			Label: "pack body does not parse", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: {Status: 200, Body: `not json`}},
			Status:         "E",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "temporary", reason: "provider_invalid_body", httpStatus: 200}),
		},
		rejectedPost("send forbidden", 403, "error_send_forbidden.json", sendExpectation{outcome: "blocked", reason: "send_forbidden", httpStatus: 403}, "F"),
		rejectedPost("mediation in process", 403, "error_mediation_in_process.json", sendExpectation{outcome: "blocked", reason: "mediation_in_process", httpStatus: 403}, "F"),
		rejectedPost("full not delivered", 403, "error_fulfillment_not_delivered.json", sendExpectation{outcome: "blocked", reason: "fulfillment_not_delivered", httpStatus: 403}, "F"),
		rejectedPost("provider text too long", 400, "error_text_too_long.json", sendExpectation{outcome: "text_too_long", reason: "provider_text_too_long", httpStatus: 400, maxLength: 350}, "F"),
		rejectedPost("unsupported characters", 400, "error_unsupported_characters.json", sendExpectation{outcome: "text_rejected", reason: "unsupported_characters", httpStatus: 400}, "F"),
		rejectedPost("conversation id invalid", 409, "error_conversation_id_invalid.json", sendExpectation{outcome: "temporary", reason: "conversation_id_invalid", httpStatus: 409}, "E"),
		rejectedPost("422 without attachments", 422, "error_attachment_key_invalid.json", sendExpectation{outcome: "text_rejected", reason: "provider_rejected_422", httpStatus: 422}, "F"),
		{
			Label: "undocumented 403 (rejected sequence)", Text: testReply, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{
				packGET:                         activePack,
				post(sendPackPath, defaultBody): {Status: 403, Body: `{"message":"forbidden","error":"forbidden","status":403}`},
			},
			Status:         "F",
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "text_rejected", reason: "provider_rejected_403", httpStatus: 403})),
		},
		{
			Label: "post 401", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: activePack, post(sendPackPath, defaultBody): {Status: 401, Body: `{}`}},
			Status:         "E",
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "temporary", reason: "provider_status_401", httpStatus: 401})),
		},
		{
			Label: "post 500", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: activePack, post(sendPackPath, defaultBody): {Status: 500, Body: `{}`}},
			Status:         "E",
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "temporary", reason: "provider_status_500", httpStatus: 500})),
		},
		{
			Label: "post 503", Text: testReply, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{packGET: activePack, post(sendPackPath, defaultBody): {Status: 503, Body: `{}`}},
			Status:         "E",
			StatusMetadata: withSend(t, metadata, active(sendExpectation{outcome: "temporary", reason: "provider_status_503", httpStatus: 503})),
		},
	})
}

func TestSendPreSale(t *testing.T) {
	questionGET := handlers.MockedRequest{Method: http.MethodGet, Path: sendQuestionPath, RawQuery: questionQuery}
	post := func(text string) handlers.MockedRequest {
		return handlers.MockedRequest{Method: http.MethodPost, Path: answersPath, Body: answerBody(t, text)}
	}
	unanswered := handlers.MockedResponse{Status: 200, Body: fixture(t, "question_unanswered.json")}
	posted := handlers.MockedResponse{Status: 200, Body: fixture(t, "answer_posted.json")}
	metadata := preSaleMetadata(t, nil)

	withStatus := func(status string) handlers.MockedResponse {
		return handlers.MockedResponse{Status: 200, Body: questionWith(t, "question_unanswered.json", func(q map[string]interface{}) { q["status"] = status })}
	}
	blocked := func(label string, response handlers.MockedResponse, reason string) handlers.ChannelSendTestCase {
		return handlers.ChannelSendTestCase{
			Label: label, Text: testAnswer, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{questionGET: response},
			Status:    "F", Path: sendQuestionPath,
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "blocked", reason: reason, httpStatus: 200}),
		}
	}
	numericID := preSaleMetadata(t, map[string]interface{}{"question_id": json.Number(testQuestionID)})
	maxAnswer := strings.Repeat("a", 1999) + "ã"

	runSendCases(t, []handlers.ChannelSendTestCase{
		{
			Label: "unanswered question", Text: testAnswer, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{questionGET: unanswered, post(testAnswer): posted},
			Status:    "W", Path: answersPath,
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "sent", httpStatus: 200}),
		},
		{
			Label: "question id as a JSON number", Text: testAnswer, Metadata: numericID,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{questionGET: unanswered, post(testAnswer): posted},
			Status:    "W",
		},
		{
			Label: "answer at the limit", Text: maxAnswer, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{questionGET: unanswered, post(maxAnswer): posted},
			Status:    "W",
		},
		{
			Label: "answer above the limit", Text: maxAnswer + "a", Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{questionGET: unanswered},
			Status:    "F", Path: sendQuestionPath,
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "text_too_long", reason: "text_too_long", httpStatus: 200, maxLength: 2000}),
		},
		blocked("answered with another text", handlers.MockedResponse{Status: 200, Body: questionWith(t, "question_answered.json", func(q map[string]interface{}) {
			q["answer"] = map[string]interface{}{"text": "Não temos essa cor.", "status": "ACTIVE"}
		})}, "question_answered"),
		blocked("closed unanswered", withStatus("CLOSED_UNANSWERED"), "question_closed_unanswered"),
		blocked("banned", withStatus("BANNED"), "question_banned"),
		blocked("deleted", withStatus("DELETED"), "question_deleted"),
		blocked("disabled", withStatus("DISABLED"), "question_disabled"),
		blocked("unknown status", withStatus("SOMETHING_NEW"), "question_something_new"),
		blocked("status missing", withStatus(""), "question_status_missing"),
		{
			Label: "under review", Text: testAnswer, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{questionGET: {Status: 200, Body: fixture(t, "question_under_review.json")}},
			Status:         "E",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "temporary", reason: "question_under_review", httpStatus: 200}),
		},
		{
			Label: "seller mismatch", Text: testAnswer, Metadata: metadata,
			Responses: map[handlers.MockedRequest]handlers.MockedResponse{
				questionGET: {Status: 200, Body: questionWith(t, "question_unanswered.json", func(q map[string]interface{}) { q["seller_id"] = json.Number("999") })},
			},
			Status:         "F",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "missing_context", reason: "seller_mismatch", httpStatus: 200}),
		},
		{
			Label: "question not found", Text: testAnswer, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{questionGET: {Status: 404, Body: `{}`}},
			Status:         "F",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "missing_context", reason: "resource_not_found", httpStatus: 404}),
		},
		{
			Label: "answer rejected", Text: testAnswer, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{questionGET: unanswered, post(testAnswer): {Status: 400, Body: `{"message":"invalid text","error":"bad_request","status":400}`}},
			Status:         "F",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "text_rejected", reason: "provider_rejected_400", httpStatus: 400}),
		},
		{
			Label: "answer 500", Text: testAnswer, Metadata: metadata,
			Responses:      map[handlers.MockedRequest]handlers.MockedResponse{questionGET: unanswered, post(testAnswer): {Status: 500, Body: `{}`}},
			Status:         "E",
			StatusMetadata: withSend(t, metadata, sendExpectation{outcome: "temporary", reason: "provider_status_500", httpStatus: 500}),
		},
	})
}

// sendFixture calls SendMsg directly, for sequences a static Responses map cannot express
type sendFixture struct {
	stub    *mlStub
	backend *faultyBackend
	handler *handler
	channel courier.Channel
}

func newSendFixture(t *testing.T, overrides map[string]interface{}) *sendFixture {
	stub := newMLStub(t)
	backend := newFaultyBackend()
	channel := newMLChannel(overrides)
	_, h := newTestServerWithChannel(t, backend, channel)

	stub.set(sendPackPath, stubResponse{file: "pack_messages_active.json"})
	stub.setSequence(http.MethodPost, sendPackPath, stubResponse{file: "message_sent.json"})
	stub.setSequence(http.MethodPost, answersPath, stubResponse{file: "answer_posted.json"})
	stub.set("/storage/sample.jpg", stubResponse{file: "sample.jpg", headers: map[string]string{"Content-Type": "image/jpeg"}})
	stub.set("/storage/sample.pdf", stubResponse{file: "sample.pdf", headers: map[string]string{"Content-Type": "application/pdf"}})
	stub.setSequence(http.MethodPost, attachmentsUploadPath, stubResponse{status: http.StatusCreated, file: "attachment_uploaded.json"})
	return &sendFixture{stub: stub, backend: backend, handler: h, channel: channel}
}

func (f *sendFixture) sendWithin(t *testing.T, timeout time.Duration, text string, metadata json.RawMessage, attachments ...string) courier.MsgStatus {
	msg := f.backend.NewOutgoingMsg(f.channel, courier.NewMsgID(10), urns.URN(testBuyerURN), text, false, nil, "", 0, "", "")
	for _, attachment := range attachments {
		msg.WithAttachment(attachment)
	}
	if metadata != nil {
		msg.WithMetadata(metadata)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	status, err := f.handler.SendMsg(ctx, msg)
	require.NoError(t, err)
	require.NotNil(t, status)
	return status
}

func (f *sendFixture) send(t *testing.T, text string, metadata json.RawMessage, attachments ...string) courier.MsgStatus {
	return f.sendWithin(t, 35*time.Second, text, metadata, attachments...)
}

// sendOf decodes metadata.ml.send from a status
func sendOf(t *testing.T, status courier.MsgStatus) map[string]interface{} {
	root := map[string]interface{}{}
	require.NoError(t, json.Unmarshal(status.Metadata(), &root))
	ml, _ := root["ml"].(map[string]interface{})
	require.NotNil(t, ml)
	send, _ := ml["send"].(map[string]interface{})
	require.NotNil(t, send)
	return send
}

func assertSend(t *testing.T, status courier.MsgStatus, statusValue courier.MsgStatusValue, outcome, reason string) map[string]interface{} {
	t.Helper()
	assert.Equal(t, statusValue, status.Status())
	send := sendOf(t, status)
	assert.Equal(t, outcome, send["outcome"])
	if reason == "" {
		assert.Nil(t, send["reason"])
	} else {
		assert.Equal(t, reason, send["reason"])
	}
	return send
}

func TestSendPreSaleExternalID(t *testing.T) {
	f := newSendFixture(t, nil)
	status := f.send(t, testAnswer, preSaleMetadata(t, nil))

	assertSend(t, status, courier.MsgWired, "sent", "")
	assert.Equal(t, "", status.ExternalID(), "the question_id must never be the external ID")
	require.Len(t, f.stub.requestsTo(http.MethodPost, answersPath), 1)
	assert.Equal(t, answerBody(t, testAnswer), string(f.stub.requestsTo(http.MethodPost, answersPath)[0].body))
}

func TestSendPreSaleAlreadyAnswered(t *testing.T) {
	answered := func(answerText string) stubResponse {
		return stubResponse{body: questionWith(t, "question_answered.json", func(q map[string]interface{}) {
			q["answer"] = map[string]interface{}{"text": answerText, "status": "ACTIVE"}
		})}
	}

	for _, tc := range []struct{ label, reply, answer string }{
		{"same text", testAnswer, testAnswer},
		{"whitespace on the reply", "  " + testAnswer + "\n", testAnswer},
		{"whitespace on the answer", testAnswer, " " + testAnswer + " "},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := newSendFixture(t, nil)
			f.stub.set(sendQuestionPath, answered(tc.answer))

			status := f.send(t, tc.reply, preSaleMetadata(t, nil))
			assertSend(t, status, courier.MsgWired, "sent", "already_answered")
			assert.Equal(t, "", status.ExternalID())
			assert.Equal(t, []string{sendQuestionPath}, f.stub.requestPaths())
		})
	}

	t.Run("ambiguous failure then retry", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, answersPath, stubResponse{status: http.StatusInternalServerError, body: `{}`})

		first := f.send(t, testAnswer, preSaleMetadata(t, nil))
		assertSend(t, first, courier.MsgErrored, "temporary", "provider_status_500")

		f.stub.set(sendQuestionPath, answered(testAnswer))
		second := f.send(t, testAnswer, preSaleMetadata(t, nil))
		assertSend(t, second, courier.MsgWired, "sent", "already_answered")
		assert.Len(t, f.stub.requestsTo(http.MethodPost, answersPath), 1)
	})
}

func TestSendRateLimit(t *testing.T) {
	previous := sendRateLimitBaseDelay
	sendRateLimitBaseDelay = time.Millisecond
	t.Cleanup(func() { sendRateLimitBaseDelay = previous })

	limited := stubResponse{status: http.StatusTooManyRequests, body: `{"message":"too many requests","status":429}`}

	t.Run("post succeeds after two 429", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, sendPackPath, limited, limited, stubResponse{status: http.StatusCreated, file: "message_sent.json"})

		status := f.send(t, testReply, postSaleMetadata(t, nil))
		assertSend(t, status, courier.MsgWired, "sent", "")
		assert.Equal(t, testSentMessageID, status.ExternalID())
		assert.Len(t, f.stub.requestsTo(http.MethodPost, sendPackPath), 3)
		assert.Len(t, status.Logs(), 4, "one channel log per attempt")
	})

	t.Run("post exhausted", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, sendPackPath, limited)

		status := f.send(t, testReply, postSaleMetadata(t, nil))
		send := assertSend(t, status, courier.MsgErrored, "temporary", "rate_limited")
		assert.Equal(t, float64(429), send["http_status"])
		assert.Len(t, f.stub.requestsTo(http.MethodPost, sendPackPath), 3)
	})

	t.Run("get 429 then 200", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodGet, sendPackPath, limited, stubResponse{file: "pack_messages_active.json"})

		status := f.send(t, testReply, postSaleMetadata(t, nil))
		assertSend(t, status, courier.MsgWired, "sent", "")
		assert.Len(t, f.stub.requestsTo(http.MethodGet, sendPackPath), 2)
	})

	t.Run("pre-sale post exhausted", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, answersPath, limited)

		status := f.send(t, testAnswer, preSaleMetadata(t, nil))
		assertSend(t, status, courier.MsgErrored, "temporary", "rate_limited")
		assert.Len(t, f.stub.requestsTo(http.MethodPost, answersPath), 3)
	})

	t.Run("context shorter than the next wait", func(t *testing.T) {
		sendRateLimitBaseDelay = time.Second
		defer func() { sendRateLimitBaseDelay = time.Millisecond }()

		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, sendPackPath, limited)

		start := time.Now()
		status := f.sendWithin(t, 300*time.Millisecond, testReply, postSaleMetadata(t, nil))
		assertSend(t, status, courier.MsgErrored, "temporary", "rate_limited")
		assert.Len(t, f.stub.requestsTo(http.MethodPost, sendPackPath), 1)
		assert.Less(t, int64(time.Since(start)), int64(300*time.Millisecond))
	})
}

func TestSendTimeouts(t *testing.T) {
	t.Run("pack read", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.set(sendPackPath, stubResponse{file: "pack_messages_active.json", delay: 2 * time.Second})

		status := f.sendWithin(t, 200*time.Millisecond, testReply, postSaleMetadata(t, nil))
		send := assertSend(t, status, courier.MsgErrored, "temporary", "provider_unreachable")
		assert.Nil(t, send["http_status"])
	})

	t.Run("message post", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, sendPackPath, stubResponse{file: "message_sent.json", delay: 2 * time.Second})

		status := f.sendWithin(t, 200*time.Millisecond, testReply, postSaleMetadata(t, nil))
		assertSend(t, status, courier.MsgErrored, "temporary", "provider_unreachable")
		assert.Equal(t, "", status.ExternalID())
	})
}

func TestSendRefusals(t *testing.T) {
	expired := time.Now().Add(time.Minute).UTC().Format(time.RFC3339)

	tcs := []struct {
		label     string
		overrides map[string]interface{}
		text      string
		metadata  func(t *testing.T) json.RawMessage
		status    courier.MsgStatusValue
		outcome   string
		reason    string
	}{
		{"no metadata", nil, testReply, func(t *testing.T) json.RawMessage { return nil }, courier.MsgFailed, "missing_context", "ml_metadata_missing"},
		{"metadata without ml", nil, testReply, func(t *testing.T) json.RawMessage { return json.RawMessage(`{"flow":"x"}`) }, courier.MsgFailed, "missing_context", "ml_metadata_missing"},
		{"ml is null", nil, testReply, func(t *testing.T) json.RawMessage { return json.RawMessage(`{"ml":null}`) }, courier.MsgFailed, "missing_context", "ml_metadata_missing"},
		{"kind invalid", nil, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, map[string]interface{}{"kind": "chat"})
		}, courier.MsgFailed, "missing_context", "ml_kind_invalid"},
		{"pack id missing", nil, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, map[string]interface{}{"pack_id": removed})
		}, courier.MsgFailed, "missing_context", "pack_id_invalid"},
		{"pack id not numeric", nil, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, map[string]interface{}{"pack_id": "abc"})
		}, courier.MsgFailed, "missing_context", "pack_id_invalid"},
		{"pack id path-like", nil, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, map[string]interface{}{"pack_id": "../1"})
		}, courier.MsgFailed, "missing_context", "pack_id_invalid"},
		{"question id missing", nil, testAnswer, func(t *testing.T) json.RawMessage {
			return preSaleMetadata(t, map[string]interface{}{"question_id": nil})
		}, courier.MsgFailed, "missing_context", "question_id_invalid"},
		{"oauth needs reconnect", map[string]interface{}{configOAuthStatus: "needs_reconnect"}, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, nil)
		}, courier.MsgFailed, "blocked", "oauth_status_needs_reconnect"},
		{"oauth missing", map[string]interface{}{configOAuthStatus: nil}, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, nil)
		}, courier.MsgFailed, "blocked", "oauth_status_missing"},
		{"post-sale switch off", map[string]interface{}{configPostSaleEnabled: false}, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, nil)
		}, courier.MsgFailed, "blocked", "post_sale_disabled"},
		{"pre-sale switch off", map[string]interface{}{configPreSaleEnabled: false}, testAnswer, func(t *testing.T) json.RawMessage {
			return preSaleMetadata(t, nil)
		}, courier.MsgFailed, "blocked", "pre_sale_disabled"},
		{"empty post-sale text", nil, "", func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, nil)
		}, courier.MsgFailed, "text_rejected", "empty_text"},
		{"empty pre-sale text", nil, " ", func(t *testing.T) json.RawMessage {
			return preSaleMetadata(t, nil)
		}, courier.MsgFailed, "text_rejected", "empty_text"},
		{"token expiring", map[string]interface{}{configExpiresAt: expired}, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, nil)
		}, courier.MsgErrored, "temporary", "token_expired"},
		{"token empty", map[string]interface{}{configAccessToken: ""}, testReply, func(t *testing.T) json.RawMessage {
			return postSaleMetadata(t, nil)
		}, courier.MsgErrored, "temporary", "config_invalid"},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			f := newSendFixture(t, tc.overrides)
			metadata := tc.metadata(t)
			status := f.send(t, tc.text, metadata)

			assert.Equal(t, 0, f.stub.requestCount(), "no ML call")
			assert.Empty(t, status.Logs())
			if metadata == nil {
				metadata = json.RawMessage(`{}`)
			}
			assert.Equal(t, tc.status, status.Status())
			require.JSONEq(t, string(withSend(t, metadata, sendExpectation{outcome: tc.outcome, reason: tc.reason})), string(status.Metadata()))
		})
	}
}

func TestSendMetadataMerge(t *testing.T) {
	t.Run("keeps other keys and replaces a previous send", func(t *testing.T) {
		f := newSendFixture(t, nil)
		metadata := json.RawMessage(`{"flow":{"uuid":"4a1c2b3d-0000-4000-8000-000000000001"},"ml":{"kind":"post_sale","pack_id":"` + testPackID + `","site_id":"MLB","extra":[1,2],"send":{"outcome":"temporary","reason":"provider_status_500"}}}`)

		status := f.send(t, testReply, metadata)
		require.JSONEq(t, `{
			"flow": {"uuid": "4a1c2b3d-0000-4000-8000-000000000001"},
			"ml": {
				"kind": "post_sale", "pack_id": "`+testPackID+`", "site_id": "MLB", "extra": [1, 2],
				"send": {"outcome": "sent", "reason": null, "http_status": 200, "conversation_status": "active",
					"conversation_substatus": null, "max_length": null, "attachment_index": null}
			}
		}`, string(status.Metadata()))
	})

	t.Run("metadata that is not an object is left untouched", func(t *testing.T) {
		f := newSendFixture(t, nil)
		status := f.send(t, testReply, json.RawMessage(`["not","an","object"]`))
		assert.Equal(t, courier.MsgFailed, status.Status())
		assert.Nil(t, status.Metadata())
	})

	t.Run("merge rules", func(t *testing.T) {
		send := json.RawMessage(`{"outcome":"sent"}`)

		merged, ok := mergeSendMetadata(nil, send)
		require.True(t, ok)
		assert.JSONEq(t, `{"ml":{"send":{"outcome":"sent"}}}`, string(merged))

		merged, ok = mergeSendMetadata(json.RawMessage(`null`), send)
		require.True(t, ok)
		assert.JSONEq(t, `{"ml":{"send":{"outcome":"sent"}}}`, string(merged))

		merged, ok = mergeSendMetadata(json.RawMessage(`{"ml":null,"a":1}`), send)
		require.True(t, ok)
		assert.JSONEq(t, `{"a":1,"ml":{"send":{"outcome":"sent"}}}`, string(merged))

		_, ok = mergeSendMetadata(json.RawMessage(`"text"`), send)
		assert.False(t, ok)
		_, ok = mergeSendMetadata(json.RawMessage(`{"ml":"text"}`), send)
		assert.False(t, ok)
	})
}

func TestSendPostSaleAttachments(t *testing.T) {
	metadata := postSaleMetadata(t, nil)

	t.Run("uploads in order and posts the IDs", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, attachmentsUploadPath,
			stubResponse{status: http.StatusCreated, file: "attachment_uploaded.json"},
			stubResponse{status: http.StatusCreated, body: `{"id":"` + testUploadedPDFID + `"}`})

		status := f.send(t, testReply, metadata, "image/jpeg:"+f.stub.storageURL("sample.jpg"), "application/pdf:"+f.stub.storageURL("sample.pdf"))
		assertSend(t, status, courier.MsgWired, "sent", "")
		assert.Equal(t, testSentMessageID, status.ExternalID())

		uploads := f.stub.requestsTo(http.MethodPost, attachmentsUploadPath)
		require.Len(t, uploads, 2)
		assertUpload(t, uploads[0], "sample.jpg", "image/jpeg", fixture(t, "sample.jpg"))
		assertUpload(t, uploads[1], "sample.pdf", "application/pdf", fixture(t, "sample.pdf"))

		for _, path := range []string{"/storage/sample.jpg", "/storage/sample.pdf"} {
			downloads := f.stub.requestsTo(http.MethodGet, path)
			require.Len(t, downloads, 1)
			assert.Empty(t, downloads[0].header.Get("Authorization"), "the ML token never goes to the storage")
		}

		posts := f.stub.requestsTo(http.MethodPost, sendPackPath)
		require.Len(t, posts, 1)
		assert.Equal(t, messageBody(t, testAgentID, testReply, testUploadedID, testUploadedPDFID), string(posts[0].body))
		assert.Equal(t, []string{sendPackPath, "/storage/sample.jpg", attachmentsUploadPath, "/storage/sample.pdf", attachmentsUploadPath, sendPackPath}, f.stub.requestPaths())
	})

	t.Run("empty text with an attachment", func(t *testing.T) {
		f := newSendFixture(t, nil)
		status := f.send(t, "", metadata, "image/jpeg:"+f.stub.storageURL("sample.jpg"))
		assertSend(t, status, courier.MsgWired, "sent", "")

		posts := f.stub.requestsTo(http.MethodPost, sendPackPath)
		require.Len(t, posts, 1)
		assert.Equal(t, messageBody(t, testAgentID, "", testUploadedID), string(posts[0].body))
	})

	t.Run("generated filenames", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.set("/storage/photo.png", stubResponse{file: "sample.jpg"})
		f.stub.set("/storage/inv@oice.pdf", stubResponse{file: "sample.pdf"})
		f.stub.setSequence(http.MethodPost, attachmentsUploadPath,
			stubResponse{status: http.StatusCreated, file: "attachment_uploaded.json"},
			stubResponse{status: http.StatusCreated, body: `{"id":"` + testUploadedPDFID + `"}`})

		status := f.send(t, testReply, metadata, "image/jpeg:"+f.stub.storageURL("photo.png"), "application/pdf:"+f.stub.storageURL("inv%40oice.pdf"))
		assertSend(t, status, courier.MsgWired, "sent", "")

		uploads := f.stub.requestsTo(http.MethodPost, attachmentsUploadPath)
		require.Len(t, uploads, 2)
		assertUpload(t, uploads[0], "attachment-0.jpg", "image/jpeg", fixture(t, "sample.jpg"))
		assertUpload(t, uploads[1], "attachment-1.pdf", "application/pdf", fixture(t, "sample.pdf"))
	})

	t.Run("local refusals make no call", func(t *testing.T) {
		tooMany := []string{}
		for i := 0; i <= maxOutboundAttachments; i++ {
			tooMany = append(tooMany, "image/jpeg:https://storage.example.com/sample.jpg")
		}

		for _, tc := range []struct {
			label       string
			attachments []string
			reason      string
			index       interface{}
		}{
			{"video", []string{"image/jpeg:https://storage.example.com/a.jpg", "video/mp4:https://storage.example.com/a.mp4"}, "attachment_type_unsupported", float64(1)},
			{"location", []string{"geo:-23.5,-46.6"}, "attachment_type_unsupported", float64(0)},
			{"ftp url", []string{"image/png:ftp://storage.example.com/a.png"}, "attachment_url_invalid", float64(0)},
			{"user info", []string{"application/pdf:https://user:pass@storage.example.com/a.pdf"}, "attachment_url_invalid", float64(0)},
			{"relative url", []string{"image/png:/a.png"}, "attachment_url_invalid", float64(0)},
			{"too many", tooMany, "too_many_attachments", nil},
		} {
			t.Run(tc.label, func(t *testing.T) {
				f := newSendFixture(t, nil)
				status := f.send(t, testReply, metadata, tc.attachments...)
				send := assertSend(t, status, courier.MsgFailed, "attachment_rejected", tc.reason)
				assert.Equal(t, tc.index, send["attachment_index"])
				assert.Equal(t, 0, f.stub.requestCount())
			})
		}
	})

	failures := []struct {
		label    string
		prepare  func(f *sendFixture)
		status   courier.MsgStatusValue
		outcome  string
		reason   string
		http     interface{}
		uploads  int
		storages int
	}{
		{"download 404", func(f *sendFixture) {
			f.stub.set("/storage/sample.jpg", stubResponse{status: http.StatusNotFound, body: "gone"})
		},
			courier.MsgFailed, "attachment_rejected", "attachment_unavailable", float64(404), 0, 1},
		{"download 500", func(f *sendFixture) {
			f.stub.set("/storage/sample.jpg", stubResponse{status: http.StatusInternalServerError, body: "oops"})
		},
			courier.MsgErrored, "temporary", "attachment_download_failed", float64(500), 0, 1},
		{"download empty", func(f *sendFixture) { f.stub.set("/storage/sample.jpg", stubResponse{body: ""}) },
			courier.MsgFailed, "attachment_rejected", "attachment_empty", float64(200), 0, 1},
		{"upload 400", func(f *sendFixture) {
			f.stub.setSequence(http.MethodPost, attachmentsUploadPath, stubResponse{status: http.StatusBadRequest, file: "error_attachment_rejected.json"})
		}, courier.MsgFailed, "attachment_rejected", "provider_rejected_400", float64(400), 1, 1},
		{"upload 500", func(f *sendFixture) {
			f.stub.setSequence(http.MethodPost, attachmentsUploadPath, stubResponse{status: http.StatusInternalServerError, body: `{}`})
		}, courier.MsgErrored, "temporary", "provider_status_500", float64(500), 1, 1},
		{"upload 401", func(f *sendFixture) {
			f.stub.setSequence(http.MethodPost, attachmentsUploadPath, stubResponse{status: http.StatusUnauthorized, body: `{}`})
		}, courier.MsgErrored, "temporary", "provider_status_401", float64(401), 1, 1},
		{"upload invalid id", func(f *sendFixture) {
			f.stub.setSequence(http.MethodPost, attachmentsUploadPath, stubResponse{status: http.StatusCreated, body: `{"id":"../etc/passwd"}`})
		}, courier.MsgErrored, "temporary", "provider_invalid_body", float64(201), 1, 1},
	}
	for _, tc := range failures {
		t.Run(tc.label, func(t *testing.T) {
			f := newSendFixture(t, nil)
			tc.prepare(f)

			status := f.send(t, testReply, metadata, "image/jpeg:"+f.stub.storageURL("sample.jpg"), "application/pdf:"+f.stub.storageURL("sample.pdf"))
			send := assertSend(t, status, tc.status, tc.outcome, tc.reason)
			assert.Equal(t, float64(0), send["attachment_index"])
			assert.Equal(t, tc.http, send["http_status"])
			assert.Len(t, f.stub.requestsTo(http.MethodPost, attachmentsUploadPath), tc.uploads)
			assert.Len(t, f.stub.requestsTo(http.MethodGet, "/storage/sample.jpg"), tc.storages)
			assert.Empty(t, f.stub.requestsTo(http.MethodGet, "/storage/sample.pdf"), "the second attachment never moves")
			assert.Empty(t, f.stub.requestsTo(http.MethodPost, sendPackPath), "no message post")
		})
	}

	t.Run("oversize", func(t *testing.T) {
		previous := maxOutboundAttachmentBytes
		maxOutboundAttachmentBytes = 10
		t.Cleanup(func() { maxOutboundAttachmentBytes = previous })

		for _, tc := range []struct {
			label   string
			chunked bool
		}{{"by content length", false}, {"without content length", true}} {
			t.Run(tc.label, func(t *testing.T) {
				f := newSendFixture(t, nil)
				f.stub.set("/storage/sample.jpg", stubResponse{file: "sample.jpg", chunked: tc.chunked})

				status := f.send(t, testReply, metadata, "image/jpeg:"+f.stub.storageURL("sample.jpg"))
				send := assertSend(t, status, courier.MsgFailed, "attachment_rejected", "attachment_too_large")
				assert.Equal(t, float64(0), send["attachment_index"])
				assert.Empty(t, f.stub.requestsTo(http.MethodPost, attachmentsUploadPath))
				assert.Empty(t, f.stub.requestsTo(http.MethodPost, sendPackPath))
			})
		}
	})

	t.Run("upload 429 then 201", func(t *testing.T) {
		previous := sendRateLimitBaseDelay
		sendRateLimitBaseDelay = time.Millisecond
		t.Cleanup(func() { sendRateLimitBaseDelay = previous })

		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, attachmentsUploadPath,
			stubResponse{status: http.StatusTooManyRequests, body: `{}`},
			stubResponse{status: http.StatusCreated, file: "attachment_uploaded.json"})

		status := f.send(t, testReply, metadata, "image/jpeg:"+f.stub.storageURL("sample.jpg"))
		assertSend(t, status, courier.MsgWired, "sent", "")
		uploads := f.stub.requestsTo(http.MethodPost, attachmentsUploadPath)
		require.Len(t, uploads, 2)
		assertUpload(t, uploads[1], "sample.jpg", "image/jpeg", fixture(t, "sample.jpg"))
	})

	t.Run("attachment key invalid", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.setSequence(http.MethodPost, sendPackPath, stubResponse{status: http.StatusUnprocessableEntity, file: "error_attachment_key_invalid.json"})

		status := f.send(t, testReply, metadata, "image/jpeg:"+f.stub.storageURL("sample.jpg"))
		send := assertSend(t, status, courier.MsgErrored, "temporary", "attachment_key_invalid")
		assert.Nil(t, send["attachment_index"])
	})

	t.Run("blocked conversation moves no file", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.set(sendPackPath, stubResponse{file: "pack_messages_blocked.json"})

		status := f.send(t, testReply, metadata, "image/jpeg:"+f.stub.storageURL("sample.jpg"))
		assertSend(t, status, courier.MsgFailed, "blocked", "conversation_blocked")
		assert.Equal(t, []string{sendPackPath}, f.stub.requestPaths())
	})
}

// assertUpload checks one multipart upload: the query, the token and a single file part with the exact bytes
func assertUpload(t *testing.T, upload recordedRequest, filename, contentType, content string) {
	t.Helper()
	assert.Equal(t, "MLB", upload.query.Get("site_id"))
	assert.Equal(t, "post_sale", upload.query.Get("tag"))
	assert.Equal(t, "Bearer "+testAccessToken, upload.header.Get("Authorization"))

	mediaType, params, err := mime.ParseMediaType(upload.header.Get("Content-Type"))
	require.NoError(t, err)
	assert.Equal(t, "multipart/form-data", mediaType)

	reader := multipart.NewReader(bytes.NewReader(upload.body), params["boundary"])
	part, err := reader.NextPart()
	require.NoError(t, err)
	assert.Equal(t, "file", part.FormName())
	assert.Equal(t, filename, part.FileName())
	assert.Equal(t, contentType, part.Header.Get("Content-Type"))
	data, err := io.ReadAll(part)
	require.NoError(t, err)
	assert.Equal(t, content, string(data))

	_, err = reader.NextPart()
	assert.Equal(t, io.EOF, err, "a single part")
}

func TestSendPreSaleAttachments(t *testing.T) {
	t.Run("text is sent without the attachment", func(t *testing.T) {
		f := newSendFixture(t, nil)
		status := f.send(t, testAnswer, preSaleMetadata(t, nil), "image/jpeg:"+f.stub.storageURL("sample.jpg"))

		assertSend(t, status, courier.MsgWired, "sent", "attachments_not_sent")
		posts := f.stub.requestsTo(http.MethodPost, answersPath)
		require.Len(t, posts, 1)
		assert.Equal(t, answerBody(t, testAnswer), string(posts[0].body))
		assert.Empty(t, f.stub.requestsTo(http.MethodGet, "/storage/sample.jpg"))
	})

	t.Run("attachment only", func(t *testing.T) {
		f := newSendFixture(t, nil)
		status := f.send(t, "", preSaleMetadata(t, nil), "image/jpeg:"+f.stub.storageURL("sample.jpg"))

		assertSend(t, status, courier.MsgFailed, "text_rejected", "empty_text")
		assert.Equal(t, 0, f.stub.requestCount())
	})
}

func TestSendAttachmentLogs(t *testing.T) {
	f := newSendFixture(t, nil)
	status := f.send(t, testReply, postSaleMetadata(t, nil), "image/jpeg:"+f.stub.storageURL("sample.jpg"))
	require.Equal(t, courier.MsgWired, status.Status())

	logs := status.Logs()
	descriptions := []string{}
	for _, log := range logs {
		descriptions = append(descriptions, log.Description)
		assert.Equal(t, courier.NewMsgID(10), log.MsgID)
		assert.NotContains(t, log.Request, testAccessToken)
		assert.NotContains(t, log.URL, testStorageSignature)
		assert.NotContains(t, log.Request, testStorageSignature)
	}
	assert.Equal(t, []string{fetchLogDescription, fetchAttachmentLogDescription, uploadAttachmentLogDescription, sendLogDescription}, descriptions)

	download := logs[1]
	assert.Equal(t, f.stub.server.URL+"/storage/sample.jpg", download.URL)
	assert.Equal(t, http.StatusOK, download.StatusCode)

	upload := logs[2]
	assert.Contains(t, upload.Request, "Authorization: "+redactedHeaderValue)
	assert.Contains(t, upload.Request, "filename=sample.jpg type=image/jpeg size=44 bytes")
	assert.NotContains(t, upload.Request, "sample-jpeg-bytes")
	assert.Contains(t, upload.Response, testUploadedID)

	post := logs[3]
	assert.Contains(t, post.Request, "Authorization: "+redactedHeaderValue)
	assert.Contains(t, post.Request, testReply)

	t.Run("failed download", func(t *testing.T) {
		f := newSendFixture(t, nil)
		f.stub.set("/storage/sample.jpg", stubResponse{status: http.StatusForbidden, body: "expired"})
		status := f.send(t, testReply, postSaleMetadata(t, nil), "image/jpeg:"+f.stub.storageURL("sample.jpg"))

		logs := status.Logs()
		require.Len(t, logs, 2)
		assert.Equal(t, fetchAttachmentLogErrorDescription, logs[1].Description)
		assert.NotContains(t, logs[1].URL, testStorageSignature)
		assert.NotEmpty(t, logs[1].Error)
	})
}

func TestCallPost(t *testing.T) {
	stub := newMLStub(t)
	stub.setSequence(http.MethodPost, answersPath, stubResponse{file: "answer_posted.json"})
	channel := newMLChannel(nil)

	rr, log, status, err := newTestHandler().call(context.Background(), channel, courier.NewMsgID(7), testAccessToken, http.MethodPost, answersPath, nil, []byte(`{"text":"oi"}`))
	require.NoError(t, err)
	assert.Equal(t, fetchOK, status)
	assert.Equal(t, http.StatusOK, rr.StatusCode)

	requests := stub.requestsTo(http.MethodPost, answersPath)
	require.Len(t, requests, 1)
	assert.Equal(t, "application/json", requests[0].header.Get("Content-Type"))
	assert.Equal(t, "Bearer "+testAccessToken, requests[0].header.Get("Authorization"))
	assert.Equal(t, utils.HTTPUserAgent, requests[0].header.Get("User-Agent"))
	assert.Equal(t, `{"text":"oi"}`, string(requests[0].body))

	assert.Equal(t, sendLogDescription, log.Description)
	assert.Equal(t, courier.NewMsgID(7), log.MsgID)
	assert.Contains(t, log.Request, "Authorization: "+redactedHeaderValue)
	assert.NotContains(t, log.Request, testAccessToken)

	stub.setSequence(http.MethodPost, answersPath, stubResponse{status: http.StatusBadRequest, body: `{}`})
	_, log, status, _ = newTestHandler().call(context.Background(), channel, courier.NewMsgID(7), testAccessToken, http.MethodPost, answersPath, nil, []byte(`{}`))
	assert.Equal(t, fetchRejected, status)
	assert.Equal(t, sendLogErrorDescription, log.Description)
}

func TestParseSendContext(t *testing.T) {
	tcs := []struct {
		label    string
		metadata string
		context  *sendContext
		reason   string
	}{
		{"post-sale", `{"ml":{"kind":"post_sale","pack_id":"2000000000000001","site_id":"MLB"}}`, &sendContext{kind: kindPostSale, resourceID: testPackID, siteID: "MLB"}, ""},
		{"numeric pack id", `{"ml":{"kind":"post_sale","pack_id":2000000000000001}}`, &sendContext{kind: kindPostSale, resourceID: testPackID}, ""},
		{"20-digit question id", `{"ml":{"kind":"pre_sale","question_id":12345678901234567890}}`, &sendContext{kind: kindPreSale, resourceID: "12345678901234567890"}, ""},
		{"invalid site ignored", `{"ml":{"kind":"post_sale","pack_id":"1","site_id":"../x"}}`, &sendContext{kind: kindPostSale, resourceID: "1"}, ""},
		{"empty", ``, nil, reasonMLMetadataMissing},
		{"not json", `{`, nil, reasonMLMetadataMissing},
		{"array", `[]`, nil, reasonMLMetadataMissing},
		{"ml not an object", `{"ml":"x"}`, nil, reasonMLMetadataMissing},
		{"kind missing", `{"ml":{"pack_id":"1"}}`, nil, reasonKindInvalid},
		{"negative id", `{"ml":{"kind":"post_sale","pack_id":-1}}`, nil, reasonPackIDInvalid},
		{"decimal id", `{"ml":{"kind":"post_sale","pack_id":1.5}}`, nil, reasonPackIDInvalid},
		{"21 digits", `{"ml":{"kind":"pre_sale","question_id":"123456789012345678901"}}`, nil, reasonQuestionIDInvalid},
	}
	for _, tc := range tcs {
		sc, reason := parseSendContext(json.RawMessage(tc.metadata))
		assert.Equal(t, tc.reason, reason, tc.label)
		assert.Equal(t, tc.context, sc, tc.label)
	}
}

func TestConversationType(t *testing.T) {
	tcs := []struct {
		path  string
		kind  string
		valid bool
	}{
		{"/packs/1/sellers/2/conversations/resale-seller", "resale-seller", true},
		{"/packs/1/sellers/2/conversations/claims_v2", "claims_v2", true},
		{"/packs/1/sellers/2", "", true},
		{"", "", true},
		{"/packs/1/sellers/2/conversations/", "", false},
		{"/packs/1/sellers/2/conversations/../../users", "", false},
		{"/packs/1/sellers/2/conversations/a b", "", false},
		{"/packs/1/sellers/2/conversations/" + strings.Repeat("a", 65), "", false},
	}
	for _, tc := range tcs {
		kind, valid := conversationType(tc.path)
		assert.Equal(t, tc.kind, kind, tc.path)
		assert.Equal(t, tc.valid, valid, tc.path)
	}
}

func TestMessagingAgentIDs(t *testing.T) {
	assert.Equal(t, map[string]string{
		"MLB": "3037675074", "MLC": "3020819166", "MLA": "3037674934",
		"MLM": "3037204279", "MCO": "3037204123", "MLU": "3037204685",
	}, messagingAgentIDs)
}

func TestUploadFilename(t *testing.T) {
	tcs := []struct {
		contentType string
		url         string
		expected    string
	}{
		{"image/jpeg", "https://s.example.com/a/photo.jpg?sig=1", "photo.jpg"},
		{"image/jpeg", "https://s.example.com/a/photo.JPEG", "photo.JPEG"},
		{"image/jpg", "https://s.example.com/a/photo.jpeg", "photo.jpeg"},
		{"application/pdf", "https://s.example.com/nota-fiscal_123.pdf", "nota-fiscal_123.pdf"},
		{"image/jpeg", "https://s.example.com/photo.png", "attachment-3.jpg"},
		{"image/png", "https://s.example.com/my%20photo.png", "attachment-3.png"},
		{"image/heic", "https://s.example.com/", "attachment-3.heic"},
		{"application/pdf", "https://s.example.com/" + strings.Repeat("a", 197) + ".pdf", "attachment-3.pdf"},
		{"application/pdf", "https://s.example.com/" + strings.Repeat("a", 196) + ".pdf", strings.Repeat("a", 196) + ".pdf"},
	}
	for _, tc := range tcs {
		assert.Equal(t, tc.expected, uploadFilename(outboundAttachment{index: 3, contentType: tc.contentType, url: tc.url}), tc.url)
	}
}

func TestParseOutboundAttachments(t *testing.T) {
	parsed, _, rejected := parseOutboundAttachments([]string{"IMAGE/JPEG:https://s.example.com/a.jpg", "application/pdf:http://s.example.com/b.pdf"})
	require.False(t, rejected)
	assert.Equal(t, []outboundAttachment{
		{index: 0, contentType: "image/jpeg", url: "https://s.example.com/a.jpg"},
		{index: 1, contentType: "application/pdf", url: "http://s.example.com/b.pdf"},
	}, parsed)

	for contentType := range outboundAttachmentExtensions {
		_, _, rejected := parseOutboundAttachments([]string{contentType + ":https://s.example.com/f"})
		assert.False(t, rejected, contentType)
	}

	exactly := make([]string, maxOutboundAttachments)
	for i := range exactly {
		exactly[i] = "image/png:https://s.example.com/a.png"
	}
	_, _, rejected = parseOutboundAttachments(exactly)
	assert.False(t, rejected)
}

func TestErrorMarkers(t *testing.T) {
	markers := errorMarkers([]byte(fixture(t, "error_mediation_in_process.json")))
	assert.True(t, markers.contain(markerMediationInProcess))
	assert.False(t, markers.contain(markerSendForbidden))

	upper := errorMarkers([]byte(`{"message":"other","error":"BLOCKED_CONVERSATION_SEND_MESSAGE_FORBIDDEN"}`))
	assert.True(t, upper.contain(markerSendForbidden))

	assert.False(t, errorMarkers([]byte(`not json`)).contain(markerTextTooLong))
	assert.False(t, errorMarkers([]byte(`{"message":1}`)).contain(markerTextTooLong))
}

func TestPostedMessage(t *testing.T) {
	tcs := []struct {
		body    string
		id      string
		pending bool
	}{
		{`{"id":"abc123"}`, "abc123", false},
		{`{"message_id":"def456"}`, "def456", false},
		{`{"messages":[{"id":"ghi789"}]}`, "ghi789", false},
		{`{"id":"abc","status":"pending_review"}`, "abc", true},
		{`{"id":"abc","message_moderation":{"status":"pending_review"}}`, "abc", true},
		{`{"id":"abc","moderation":{"status":"pending_review"}}`, "abc", true},
		{`{"id":"../x"}`, "", false},
		{`{}`, "", false},
		{`not json`, "", false},
	}
	for _, tc := range tcs {
		published := postedMessage([]byte(tc.body))
		assert.Equal(t, tc.id, published.id, tc.body)
		assert.Equal(t, tc.pending, published.pendingReview, tc.body)
	}
}

func TestRateLimitDelay(t *testing.T) {
	assert.Equal(t, 500*time.Millisecond, rateLimitDelay(1, 0))
	assert.Equal(t, 999*time.Millisecond, rateLimitDelay(1, 0.998))
	assert.Equal(t, time.Second, rateLimitDelay(2, 0))
	assert.Equal(t, 2*time.Second-time.Millisecond*2, rateLimitDelay(2, 0.998))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	assert.False(t, waitWithin(ctx, time.Second), "a wait past the deadline is not started")
	assert.Less(t, int64(time.Since(start)), int64(10*time.Millisecond))
	assert.True(t, waitWithin(ctx, time.Millisecond))

	cancelled, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	assert.False(t, waitWithin(cancelled, time.Second))
}
