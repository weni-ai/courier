package mercadolivre

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/billing"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testMessageText = "Olá, quando meu pedido será enviado?"

type fakeBilling struct {
	mu       sync.Mutex
	messages []billing.Message
}

func (f *fakeBilling) Send(msg billing.Message, routingKey string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeBilling) SendAsync(msg billing.Message, routingKey string, pre func(), post func()) {
	f.Send(msg, routingKey)
}

func (f *fakeBilling) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.messages)
}

// messageWith returns message_current.json with its message changed by the given function
func messageWith(t *testing.T, change func(m map[string]interface{})) string {
	return messageFixtureWith(t, "message_current.json", change)
}

// messageFixtureWith changes the message of a current-shape fixture, or the whole body of a legacy one
func messageFixtureWith(t *testing.T, name string, change func(m map[string]interface{})) string {
	decoder := json.NewDecoder(strings.NewReader(fixture(t, name)))
	decoder.UseNumber()
	body := map[string]interface{}{}
	require.NoError(t, decoder.Decode(&body))
	if messages, isCurrent := body["messages"].([]interface{}); isCurrent {
		change(messages[0].(map[string]interface{}))
	} else {
		change(body)
	}
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	return string(encoded)
}

// runRounds processes the queue the way several instances would: 4 concurrent workers per round, advancing now
// past the busy delay between rounds, until the queue is empty
func runRounds(t *testing.T, w *workerHarness, now time.Time) {
	for round := 0; round < 5; round++ {
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					processed, err := w.h.processNext(context.Background(), now)
					if err != nil {
						t.Error(err)
						return
					}
					if !processed {
						return
					}
				}
			}()
		}
		wg.Wait()

		pending, err := w.h.queue.pendingCount()
		require.NoError(t, err)
		if pending == 0 {
			return
		}
		now = now.Add(reservationBusyRetryDelay + time.Second)
	}
	require.FailNow(t, "the queue is not empty after 5 rounds")
}

// assertMLMetadata checks metadata.ml against contracts/metadata-ml.schema.json: every key present, nothing else
func assertMLMetadata(t *testing.T, msg courier.Msg, expected map[string]interface{}) {
	metadata := map[string]map[string]interface{}{}
	require.NoError(t, json.Unmarshal(msg.Metadata(), &metadata))
	ml, found := metadata["ml"]
	require.True(t, found, "metadata has no ml key")

	keys := []string{"kind", "message_id", "pack_id", "order_ids", "buyer_id", "nickname", "seller_id", "site_id",
		"conversation_status", "conversation_substatus", "item_id", "question_id"}
	assert.Len(t, ml, len(keys))
	for _, key := range keys {
		value, present := ml[key]
		require.True(t, present, "metadata.ml has no %s", key)
		switch key {
		case "order_ids":
			assert.IsType(t, []interface{}{}, value, key)
		case "kind", "buyer_id", "seller_id":
			assert.IsType(t, "", value, key)
		default:
			if value != nil {
				assert.IsType(t, "", value, key)
			}
		}
	}
	for key, value := range expected {
		assert.Equal(t, value, ml[key], key)
	}
}

func (w *workerHarness) finalOutcomes(ids []string) map[string]string {
	outcomes := map[string]string{}
	for _, id := range ids {
		entry := w.outcomeEntry(id)
		outcomes[id] = entry.Data["outcome"].(string) + "/" + entry.Data["reason"].(string)
	}
	return outcomes
}

func TestPostSaleConcurrentRedelivery(t *testing.T) {
	tcs := []struct {
		label      string
		message    string
		fetchCalls int
		paths      []string
	}{
		{"current shape", "message_current.json", 3, []string{"/messages/" + testMessageID, "/packs/" + testPackID, "/orders/" + testPackID}},
		{"empty pack", "message_current_empty_pack.json", 2, []string{"/messages/" + testMessageID, "/orders/" + testPackID}},
		{"legacy shape", "message_legacy.json", 2, []string{"/messages/" + testMessageID, "/orders/" + testPackID}},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, newMLChannel(nil), nil)
			billingClient := &fakeBilling{}
			w.server.SetBilling(billingClient)
			w.stub.set("/messages/"+testMessageID, stubResponse{file: tc.message})

			ids := []string{w.post(fixture(t, notificationMessagesFile))}
			for attempt := 2; attempt <= 5; attempt++ {
				ids = append(ids, w.post(redelivery(t, notificationMessagesFile, attempt)))
			}

			runRounds(t, w, time.Now())

			require.Equal(t, 1, w.backend.LenQueuedMsgs())
			msg, err := w.backend.GetLastQueueMsg()
			require.NoError(t, err)
			assert.Equal(t, urns.URN("mercadolivre:"+testBuyerID), msg.URN().Identity())
			assert.Equal(t, testNickname, msg.URN().Display())
			assert.Equal(t, testMessageID, msg.ExternalID())
			assert.Equal(t, testMessageText, msg.Text())
			require.NotNil(t, msg.ReceivedOn())
			assert.True(t, time.Date(2026, 12, 4, 13, 44, 32, 0, time.UTC).Equal(*msg.ReceivedOn()))
			assert.Equal(t, testNickname, msg.ContactName())
			assert.Equal(t, testNickname, w.backend.GetLastContactName())

			assertMLMetadata(t, msg, map[string]interface{}{
				"kind":        kindPostSale,
				"message_id":  testMessageID,
				"pack_id":     testPackID,
				"order_ids":   []interface{}{testPackID},
				"buyer_id":    testBuyerID,
				"nickname":    testNickname,
				"seller_id":   testSellerID,
				"site_id":     "MLB",
				"item_id":     nil,
				"question_id": nil,
			})

			value, _ := reservationState(t, w.conn, messageReservationKey())
			assert.Equal(t, reservationDone, value)
			assert.Empty(t, w.itemIDs())

			written := 0
			for _, outcome := range w.finalOutcomes(ids) {
				if outcome == outcomeWritten+"/" {
					written++
				} else {
					assert.Equal(t, outcomeDiscarded+"/"+reasonDuplicate, outcome)
				}
			}
			assert.Equal(t, 1, written)

			fetches, received := 0, 0
			for _, log := range w.backend.channelLogs() {
				switch log.Description {
				case fetchLogDescription:
					fetches++
				case receivedLogDescription:
					received++
				}
				assert.NotContains(t, log.Request+log.Response+log.URL, testAccessToken)
			}
			assert.Equal(t, tc.fetchCalls, fetches)
			assert.Equal(t, 1, received)

			assert.Equal(t, tc.paths, w.stub.requestPaths())
			assert.Equal(t, 1, billingClient.count())
			w.assertNoPII()
		})
	}
}

func TestPostSaleDiscards(t *testing.T) {
	messagePath := "/messages/" + testMessageID

	tcs := []struct {
		label  string
		routes map[string]stubResponse
		reason string
	}{
		{
			label: "seller echo",
			routes: map[string]stubResponse{messagePath: {body: messageWith(t, func(m map[string]interface{}) {
				m["from"] = map[string]interface{}{"user_id": json.Number(testSellerID)}
			})}},
			reason: reasonSellerEcho,
		},
		{
			label: "moderation rejected",
			routes: map[string]stubResponse{messagePath: {body: messageWith(t, func(m map[string]interface{}) {
				m["message_moderation"].(map[string]interface{})["status"] = "rejected"
			})}},
			reason: reasonModerationRejected,
		},
		{
			label: "moderation pending",
			routes: map[string]stubResponse{messagePath: {body: messageWith(t, func(m map[string]interface{}) {
				m["message_moderation"].(map[string]interface{})["status"] = "pending_review"
			})}},
			reason: reasonModerationPending,
		},
		{
			label: "status read",
			routes: map[string]stubResponse{messagePath: {body: messageWith(t, func(m map[string]interface{}) {
				m["status"] = "read"
			})}},
			reason: "status_read",
		},
		{
			label: "empty text",
			routes: map[string]stubResponse{messagePath: {body: messageWith(t, func(m map[string]interface{}) {
				m["text"] = "   "
			})}},
			reason: reasonEmptyText,
		},
		{
			label: "no pack and no order",
			routes: map[string]stubResponse{messagePath: {body: messageWith(t, func(m map[string]interface{}) {
				m["message_resources"] = []interface{}{}
			})}},
			reason: reasonPackNotResolved,
		},
		{
			label:  "pack without orders",
			routes: map[string]stubResponse{"/packs/" + testPackID: {body: `{"id":2000000000000001,"orders":[]}`}},
			reason: reasonPackWithoutOrders,
		},
		{
			label:  "order without buyer",
			routes: map[string]stubResponse{"/orders/" + testPackID: {file: "order_partial.json"}},
			reason: reasonBuyerNotResolved,
		},
		{
			label:  "message not found",
			routes: map[string]stubResponse{messagePath: {status: http.StatusNotFound, body: `{"message":"not found"}`}},
			reason: reasonResourceNotFound,
		},
		{
			label:  "pack not found",
			routes: map[string]stubResponse{"/packs/" + testPackID: {status: http.StatusNotFound, body: `{"message":"not found"}`}},
			reason: reasonResourceNotFound,
		},
		{
			label:  "message not in response",
			routes: map[string]stubResponse{messagePath: {body: `{"messages":[]}`}},
			reason: reasonMessageNotInResponse,
		},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, newMLChannel(nil), nil)
			for path, response := range tc.routes {
				w.stub.set(path, response)
			}
			id := w.post(fixture(t, notificationMessagesFile))

			assert.True(t, w.process(time.Now()))
			w.assertOutcome(id, outcomeDiscarded, tc.reason, logrus.InfoLevel)
			assert.Zero(t, w.backend.LenQueuedMsgs())
			assertItemGone(t, w.conn, id)
			assert.Empty(t, w.reservationKeys(), "the reservation must be released")
			assert.NotEmpty(t, w.backend.channelLogs())
			w.assertNoPII()
		})
	}
}

func TestPostSaleDrops(t *testing.T) {
	tcs := []struct {
		label  string
		path   string
		route  stubResponse
		reason string
	}{
		{"seller mismatch", "/orders/" + testPackID, stubResponse{body: strings.Replace(fixture(t, "order.json"), `"id": 123456789`, `"id": 987654321`, 1)}, reasonSellerMismatch},
		{"provider rejected", "/messages/" + testMessageID, stubResponse{status: http.StatusBadRequest, body: `{"message":"bad request"}`}, "provider_rejected_400"},
		{"invalid body", "/messages/" + testMessageID, stubResponse{body: `{`}, reasonProviderInvalidBody},
		{"invalid order body", "/orders/" + testPackID, stubResponse{body: `[]`}, reasonProviderInvalidBody},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, newMLChannel(nil), nil)
			w.stub.set(tc.path, tc.route)
			id := w.post(fixture(t, notificationMessagesFile))

			assert.True(t, w.process(time.Now()))
			w.assertOutcome(id, outcomeDropped, tc.reason, logrus.ErrorLevel)
			assert.Zero(t, w.backend.LenQueuedMsgs())
			assertItemGone(t, w.conn, id)
			assert.Empty(t, w.reservationKeys(), "the reservation must be released")
			assert.NotEmpty(t, w.backend.channelLogs())
			w.assertNoPII()
		})
	}
}

func TestPostSaleAttachments(t *testing.T) {
	const (
		receipt = "471826944_ba20cdf4-26b4-4c21-a689-5eabe271ddb3.png"
		invoice = "471826944_6f2e9a01-77c1-4a8e-9e2b-0f5a3c1d2e4f.pdf"
	)
	messagePath := "/messages/" + testMessageID
	ordersPath := "/orders/" + testPackID
	attachmentsFile := "message_attachments.json"
	firstEntryOnly := func(m map[string]interface{}) {
		m["message_attachments"] = m["message_attachments"].([]interface{})[:1]
	}
	threatOnly := func(m map[string]interface{}) {
		m["message_attachments"] = m["message_attachments"].([]interface{})[2:3]
	}

	tcs := []struct {
		label       string
		routes      func(t *testing.T) map[string]stubResponse
		outcome     string
		reason      string
		text        string
		attachments []string
		skipped     []string
	}{
		{
			label: "four entries",
			routes: func(t *testing.T) map[string]stubResponse {
				return map[string]stubResponse{messagePath: {file: attachmentsFile}}
			},
			outcome:     outcomeWritten,
			text:        "Segue o comprovante",
			attachments: []string{"{base}/messages/attachments/" + receipt + "?site_id=MLB&tag=post_sale", "{base}/messages/attachments/" + invoice + "?site_id=MLB&tag=post_sale"},
			skipped:     []string{reasonAttachmentSecurityThreat, reasonAttachmentInvalidID},
		},
		{
			label: "empty text with a valid attachment",
			routes: func(t *testing.T) map[string]stubResponse {
				return map[string]stubResponse{messagePath: {body: messageFixtureWith(t, attachmentsFile, func(m map[string]interface{}) {
					m["text"] = ""
					firstEntryOnly(m)
				})}}
			},
			outcome:     outcomeWritten,
			text:        "",
			attachments: []string{"{base}/messages/attachments/" + receipt + "?site_id=MLB&tag=post_sale"},
		},
		{
			label: "empty text with a flagged attachment",
			routes: func(t *testing.T) map[string]stubResponse {
				return map[string]stubResponse{messagePath: {body: messageFixtureWith(t, attachmentsFile, func(m map[string]interface{}) {
					m["text"] = ""
					threatOnly(m)
				})}}
			},
			outcome: outcomeDiscarded,
			reason:  reasonEmptyText,
			skipped: []string{reasonAttachmentSecurityThreat},
		},
		{
			label: "site from the order",
			routes: func(t *testing.T) map[string]stubResponse {
				return map[string]stubResponse{
					messagePath: {body: messageFixtureWith(t, attachmentsFile, func(m map[string]interface{}) {
						delete(m, "site_id")
						firstEntryOnly(m)
					})},
					ordersPath: {body: strings.Replace(fixture(t, "order.json"), `"site": "MLB"`, `"site": "MLA"`, 1)},
				}
			},
			outcome:     outcomeWritten,
			text:        "Segue o comprovante",
			attachments: []string{"{base}/messages/attachments/" + receipt + "?site_id=MLA&tag=post_sale"},
		},
		{
			label: "no site",
			routes: func(t *testing.T) map[string]stubResponse {
				return map[string]stubResponse{
					messagePath: {body: messageFixtureWith(t, attachmentsFile, func(m map[string]interface{}) {
						delete(m, "site_id")
						firstEntryOnly(m)
					})},
					ordersPath: {body: strings.Replace(fixture(t, "order.json"), `"site": "MLB",`, ``, 1)},
				}
			},
			outcome: outcomeWritten,
			text:    "Segue o comprovante",
			skipped: []string{reasonAttachmentSiteUnknown},
		},
		{
			label: "legacy entry without filename",
			routes: func(t *testing.T) map[string]stubResponse {
				return map[string]stubResponse{messagePath: {body: messageFixtureWith(t, "message_legacy.json", func(m map[string]interface{}) {
					m["attachments"] = []interface{}{map[string]interface{}{}}
				})}}
			},
			outcome: outcomeWritten,
			text:    testMessageText,
			skipped: []string{reasonAttachmentInvalidID},
		},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, newMLChannel(nil), nil)
			for path, response := range tc.routes(t) {
				w.stub.set(path, response)
			}
			id := w.post(fixture(t, notificationMessagesFile))

			assert.True(t, w.process(time.Now()))
			w.assertOutcome(id, tc.outcome, tc.reason, logrus.InfoLevel)

			if tc.outcome == outcomeWritten {
				require.Equal(t, 1, w.backend.LenQueuedMsgs())
				msg, err := w.backend.GetLastQueueMsg()
				require.NoError(t, err)
				assert.Equal(t, tc.text, msg.Text())
				expected := []string{}
				for _, attachment := range tc.attachments {
					expected = append(expected, strings.Replace(attachment, "{base}", apiBaseURL, 1))
				}
				assert.Equal(t, expected, append([]string{}, msg.Attachments()...))
			} else {
				assert.Zero(t, w.backend.LenQueuedMsgs())
			}

			skipped := []string{}
			for _, entry := range w.logs.Entries() {
				reason, _ := entry.Data["reason"].(string)
				if strings.HasPrefix(reason, "attachment_") {
					skipped = append(skipped, reason)
					assert.Equal(t, id, entry.Data["item_id"])
					assert.Equal(t, testChannelUUID, entry.Data["channel_uuid"])
				}
			}
			assert.ElementsMatch(t, tc.skipped, skipped)

			for _, line := range w.logs.Lines(t) {
				assert.NotContains(t, line, "comprovante.")
				assert.NotContains(t, line, "nota-fiscal")
			}
			w.assertNoPII()
		})
	}
}

func TestPostSalePreWriteCheck(t *testing.T) {
	channel := newMLChannel(nil)
	w := newWorkerHarness(t, channel, nil)
	w.backend.AddMsgByExternalID(w.backend.NewIncomingMsg(channel, urns.URN("mercadolivre:"+testBuyerID), "earlier").WithExternalID(testMessageID))
	id := w.post(fixture(t, notificationMessagesFile))

	assert.True(t, w.process(time.Now()))
	w.assertOutcome(id, outcomeDiscarded, reasonDuplicate, logrus.InfoLevel)
	assert.Zero(t, w.backend.LenQueuedMsgs())
	value, _ := reservationState(t, w.conn, messageReservationKey())
	assert.Equal(t, reservationDone, value)
}

func TestParseMLMessage(t *testing.T) {
	t.Run("current shape", func(t *testing.T) {
		msg, err := parseMLMessage([]byte(fixture(t, "message_current.json")), testMessageID)
		require.NoError(t, err)
		assert.Equal(t, testMessageID, msg.ID)
		assert.Equal(t, testAgentID, msg.FromUserID)
		assert.Equal(t, "available", msg.Status)
		assert.Equal(t, testMessageText, msg.Text)
		assert.Equal(t, "2026-12-04T13:44:32.000Z", msg.ReceivedOn)
		assert.Equal(t, "clean", msg.Moderation)
		assert.Equal(t, "MLB", msg.SiteID)
		assert.Equal(t, testPackID, msg.PackID)
		assert.Equal(t, "", msg.OrderID)
		assert.Empty(t, msg.Attachments)
	})

	t.Run("current shape with empty pack", func(t *testing.T) {
		msg, err := parseMLMessage([]byte(fixture(t, "message_current_empty_pack.json")), testMessageID)
		require.NoError(t, err)
		assert.Equal(t, "", msg.PackID)
		assert.Equal(t, testPackID, msg.OrderID)
	})

	t.Run("current shape with attachments", func(t *testing.T) {
		msg, err := parseMLMessage([]byte(fixture(t, "message_attachments.json")), testMessageID)
		require.NoError(t, err)
		require.Len(t, msg.Attachments, 4)
		assert.Equal(t, "471826944_ba20cdf4-26b4-4c21-a689-5eabe271ddb3.png", msg.Attachments[0].Filename)
		assert.False(t, msg.Attachments[0].PotentialSecurityThreat)
		assert.True(t, msg.Attachments[2].PotentialSecurityThreat)
		assert.Equal(t, "../x", msg.Attachments[3].Filename)
	})

	t.Run("legacy shape", func(t *testing.T) {
		msg, err := parseMLMessage([]byte(fixture(t, "message_legacy.json")), testMessageID)
		require.NoError(t, err)
		assert.Equal(t, testMessageID, msg.ID)
		assert.Equal(t, testAgentID, msg.FromUserID)
		assert.Equal(t, "available", msg.Status)
		assert.Equal(t, testMessageText, msg.Text)
		assert.Equal(t, "2026-12-04T13:44:32.000Z", msg.ReceivedOn)
		assert.Equal(t, "clean", msg.Moderation)
		assert.Equal(t, "MLB", msg.SiteID)
		assert.Equal(t, "", msg.PackID)
		assert.Equal(t, testPackID, msg.OrderID)
		assert.Empty(t, msg.Attachments)
	})

	t.Run("legacy attachment without filename", func(t *testing.T) {
		body := `{"message_id":"` + testMessageID + `","text":{"plain":""},"attachments":[{}],"status":"available"}`
		msg, err := parseMLMessage([]byte(body), testMessageID)
		require.NoError(t, err)
		require.Len(t, msg.Attachments, 1)
		assert.Equal(t, "", msg.Attachments[0].Filename)
	})

	t.Run("another message in the response", func(t *testing.T) {
		_, err := parseMLMessage([]byte(fixture(t, "message_current.json")), "anotherMessage")
		assert.True(t, errors.Is(err, errMessageNotInResponse))

		_, err = parseMLMessage([]byte(`{"messages":[]}`), testMessageID)
		assert.True(t, errors.Is(err, errMessageNotInResponse))
	})

	t.Run("malformed", func(t *testing.T) {
		_, err := parseMLMessage([]byte(`{`), testMessageID)
		assert.Error(t, err)
		assert.False(t, errors.Is(err, errMessageNotInResponse))

		_, err = parseMLMessage([]byte(`[1, 2]`), testMessageID)
		assert.Error(t, err)
	})
}
