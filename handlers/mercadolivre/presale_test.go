package mercadolivre

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testQuestionText = "Tem na cor azul?"

// questionWith returns a question fixture with its fields changed by the given function
func questionWith(t *testing.T, name string, change func(q map[string]interface{})) string {
	decoder := json.NewDecoder(strings.NewReader(fixture(t, name)))
	decoder.UseNumber()
	body := map[string]interface{}{}
	require.NoError(t, decoder.Decode(&body))
	change(body)
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	return string(encoded)
}

func questionReservationKey() string {
	return "ml:" + testChannelUUID + ":q:" + testQuestionID
}

func TestPreSaleConcurrentRedelivery(t *testing.T) {
	questionPath := "/questions/" + testQuestionID
	usersPath := "/users/" + testBuyerID

	tcs := []struct {
		label    string
		routes   map[string]stubResponse
		nickname string
		fetchErr int
	}{
		{label: "buyer from from.id", nickname: testNickname},
		{label: "buyer from buyer_id", routes: map[string]stubResponse{questionPath: {file: "question_buyer_id_only.json"}}, nickname: testNickname},
		{label: "users fails", routes: map[string]stubResponse{usersPath: {status: http.StatusInternalServerError, body: `{}`}}, fetchErr: 1},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, newMLChannel(nil), nil)
			billingClient := &fakeBilling{}
			w.server.SetBilling(billingClient)
			for path, response := range tc.routes {
				w.stub.set(path, response)
			}

			ids := []string{w.post(fixture(t, notificationQuestionsFile))}
			for attempt := 3; attempt <= 6; attempt++ {
				ids = append(ids, w.post(redelivery(t, notificationQuestionsFile, attempt)))
			}

			runRounds(t, w, time.Now())

			require.Equal(t, 1, w.backend.LenQueuedMsgs())
			msg, err := w.backend.GetLastQueueMsg()
			require.NoError(t, err)
			assert.Equal(t, urns.URN("mercadolivre:"+testBuyerID), msg.URN().Identity())
			assert.Equal(t, tc.nickname, msg.URN().Display())
			assert.Equal(t, testQuestionID, msg.ExternalID())
			assert.Equal(t, testQuestionText, msg.Text())
			require.NotNil(t, msg.ReceivedOn())
			assert.True(t, time.Date(2026, 12, 4, 14, 15, 0, 0, time.UTC).Equal(*msg.ReceivedOn()))
			assert.Equal(t, tc.nickname, msg.ContactName())

			var nickname interface{}
			if tc.nickname != "" {
				nickname = tc.nickname
			}
			assertMLMetadata(t, msg, map[string]interface{}{
				"kind":                   kindPreSale,
				"message_id":             nil,
				"pack_id":                nil,
				"order_ids":              []interface{}{},
				"buyer_id":               testBuyerID,
				"nickname":               nickname,
				"seller_id":              testSellerID,
				"site_id":                "MLB",
				"conversation_status":    nil,
				"conversation_substatus": nil,
				"item_id":                testItemID,
				"question_id":            testQuestionID,
			})

			value, _ := reservationState(t, w.conn, questionReservationKey())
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

			fetches, fetchErrors, received := 0, 0, 0
			for _, log := range w.backend.channelLogs() {
				switch log.Description {
				case fetchLogDescription:
					fetches++
				case fetchLogErrorDescription:
					fetchErrors++
				case receivedLogDescription:
					received++
				}
				assert.NotContains(t, log.Request+log.Response+log.URL, testAccessToken)
			}
			assert.Equal(t, 2-tc.fetchErr, fetches)
			assert.Equal(t, tc.fetchErr, fetchErrors)
			assert.Equal(t, 1, received)

			assert.Equal(t, []string{questionPath, usersPath}, w.stub.requestPaths())
			assert.Equal(t, questionsAPIVersion, w.stub.recorded()[0].query.Get(queryAPIVersion))
			assert.Equal(t, 1, billingClient.count())
			w.assertNoPII()
		})
	}
}

func TestPreSaleDiscards(t *testing.T) {
	questionPath := "/questions/" + testQuestionID
	withQuestion := func(change func(q map[string]interface{})) func(t *testing.T) stubResponse {
		return func(t *testing.T) stubResponse {
			return stubResponse{body: questionWith(t, "question_unanswered.json", change)}
		}
	}
	withStatus := func(status string) func(t *testing.T) stubResponse {
		return withQuestion(func(q map[string]interface{}) { q["status"] = status })
	}

	tcs := []struct {
		label    string
		response func(t *testing.T) stubResponse
		reason   string
	}{
		{"answered", withStatus("ANSWERED"), "question_answered"},
		{"under review", withStatus("UNDER_REVIEW"), "question_under_review"},
		{"banned", withStatus("BANNED"), "question_banned"},
		{"deleted", withStatus("DELETED"), "question_deleted"},
		{"disabled", withStatus("DISABLED"), "question_disabled"},
		{"closed unanswered", withStatus("CLOSED_UNANSWERED"), "question_closed_unanswered"},
		{"unknown status", withStatus("SOMETHING_NEW"), "question_something_new"},
		{"hold", withQuestion(func(q map[string]interface{}) { q["hold"] = true }), reasonQuestionHold},
		{"suspected spam", withQuestion(func(q map[string]interface{}) { q["suspected_spam"] = true }), reasonQuestionSuspectedSpam},
		{"empty text", withQuestion(func(q map[string]interface{}) { q["text"] = "  " }), reasonEmptyText},
		{"no buyer", withQuestion(func(q map[string]interface{}) { q["from"] = map[string]interface{}{} }), reasonBuyerNotResolved},
		{"not found", func(t *testing.T) stubResponse {
			return stubResponse{status: http.StatusNotFound, body: `{"message":"not found"}`}
		}, reasonResourceNotFound},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			w := newWorkerHarness(t, newMLChannel(nil), nil)
			w.stub.set(questionPath, tc.response(t))
			id := w.post(fixture(t, notificationQuestionsFile))

			assert.True(t, w.process(time.Now()))
			w.assertOutcome(id, outcomeDiscarded, tc.reason, logrus.InfoLevel)
			assert.Zero(t, w.backend.LenQueuedMsgs())
			assertItemGone(t, w.conn, id)
			assert.Empty(t, w.reservationKeys(), "the reservation must be released")
			w.assertNoPII()
		})
	}
}

func TestPreSaleSellerMismatch(t *testing.T) {
	w := newWorkerHarness(t, newMLChannel(nil), nil)
	w.stub.set("/questions/"+testQuestionID, stubResponse{body: questionWith(t, "question_unanswered.json", func(q map[string]interface{}) {
		q["seller_id"] = json.Number("987654321")
	})})
	id := w.post(fixture(t, notificationQuestionsFile))

	assert.True(t, w.process(time.Now()))
	w.assertOutcome(id, outcomeDropped, reasonSellerMismatch, logrus.ErrorLevel)
	assert.Zero(t, w.backend.LenQueuedMsgs())
	assert.Empty(t, w.reservationKeys())
	assert.NotEmpty(t, w.backend.channelLogs())
}

func TestPreSalePII(t *testing.T) {
	personal := []string{"11999998888", "comprador@example.com", "Fulano", "Silva"}

	w := newWorkerHarness(t, newMLChannel(nil), nil)
	w.stub.set("/questions/"+testQuestionID, stubResponse{body: questionWith(t, "question_unanswered.json", func(q map[string]interface{}) {
		q["from"] = map[string]interface{}{
			"id":         json.Number(testBuyerID),
			"phone":      map[string]interface{}{"area_code": "11", "number": "999998888", "full": "11999998888"},
			"email":      "comprador@example.com",
			"first_name": "Fulano",
			"last_name":  "Silva",
		}
	})})
	id := w.post(fixture(t, notificationQuestionsFile))

	assert.True(t, w.process(time.Now()))
	w.assertOutcome(id, outcomeWritten, "", logrus.InfoLevel)
	msg, err := w.backend.GetLastQueueMsg()
	require.NoError(t, err)

	for _, value := range personal {
		assert.NotContains(t, msg.URN().String(), value)
		assert.NotContains(t, msg.ContactName(), value)
		assert.NotContains(t, string(msg.Metadata()), value)
		for _, line := range w.logs.Lines(t) {
			assert.NotContains(t, line, value)
		}
	}
}

func TestSameBuyerAcrossTopics(t *testing.T) {
	channel := newMLChannel(nil)
	written := []courier.Msg{}
	w := newWorkerHarness(t, channel, nil)
	w.backend.writeMsg = func(ctx context.Context, msg courier.Msg) error {
		written = append(written, msg)
		return w.backend.MockBackend.WriteMsg(ctx, msg)
	}
	postSale := w.post(fixture(t, notificationMessagesFile))
	preSale := w.post(fixture(t, notificationQuestionsFile))

	now := time.Now()
	for w.process(now) {
	}
	w.assertOutcome(postSale, outcomeWritten, "", logrus.InfoLevel)
	w.assertOutcome(preSale, outcomeWritten, "", logrus.InfoLevel)

	require.Len(t, written, 2)
	byKind := map[string]urns.URN{}
	for _, msg := range written {
		metadata := map[string]map[string]interface{}{}
		require.NoError(t, json.Unmarshal(msg.Metadata(), &metadata))
		byKind[metadata["ml"]["kind"].(string)] = msg.URN()
	}
	require.Len(t, byKind, 2)
	assert.Equal(t, urns.URN("mercadolivre:"+testBuyerID), byKind[kindPostSale].Identity())
	assert.Equal(t, byKind[kindPostSale].Identity(), byKind[kindPreSale].Identity())

	postSaleContact, err := w.backend.FindContact(context.Background(), channel, byKind[kindPostSale])
	require.NoError(t, err)
	preSaleContact, err := w.backend.FindContact(context.Background(), channel, byKind[kindPreSale])
	require.NoError(t, err)
	assert.Equal(t, postSaleContact.UUID(), preSaleContact.UUID(), "both topics must reach a single contact")
}

func TestPreSaleStateChange(t *testing.T) {
	questionPath := "/questions/" + testQuestionID
	w := newWorkerHarness(t, newMLChannel(nil), nil)
	w.stub.set(questionPath, stubResponse{body: questionWith(t, "question_unanswered.json", func(q map[string]interface{}) {
		q["status"] = "UNDER_REVIEW"
	})})
	first := w.post(fixture(t, notificationQuestionsFile))

	assert.True(t, w.process(time.Now()))
	w.assertOutcome(first, outcomeDiscarded, "question_under_review", logrus.InfoLevel)

	w.stub.set(questionPath, stubResponse{file: "question_unanswered.json"})
	second := w.post(redelivery(t, notificationQuestionsFile, 3))

	assert.True(t, w.process(time.Now()))
	w.assertOutcome(second, outcomeWritten, "", logrus.InfoLevel)
	assert.Equal(t, 1, w.backend.LenQueuedMsgs())
}
