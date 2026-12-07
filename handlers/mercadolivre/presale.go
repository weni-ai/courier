package mercadolivre

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/nyaruka/gocommon/urns"
)

const (
	questionsPath = "/questions/"
	usersPath     = "/users/"

	questionStatusUnanswered = "UNANSWERED"
	kindPreSale              = "pre_sale"

	reasonQuestionPrefix        = "question_"
	reasonQuestionStatusMissing = "question_status_missing"
	reasonQuestionHold          = "question_hold"
	reasonQuestionSuspectedSpam = "question_suspected_spam"
)

var itemSiteRegex = regexp.MustCompile(`^([A-Z]{3})[0-9]+$`)

// mlQuestion is what the worker reads from GET /questions/{id}. The asker's phone, email and names are never read.
type mlQuestion struct {
	SellerID      string
	Status        string
	Text          string
	ItemID        string
	DateCreated   string
	BuyerID       string
	Hold          bool
	SuspectedSpam bool
}

func parseQuestion(body []byte) (*mlQuestion, error) {
	raw := struct {
		SellerID      interface{} `json:"seller_id"`
		Status        string      `json:"status"`
		Text          string      `json:"text"`
		ItemID        string      `json:"item_id"`
		DateCreated   string      `json:"date_created"`
		Hold          bool        `json:"hold"`
		SuspectedSpam bool        `json:"suspected_spam"`
		From          *struct {
			ID interface{} `json:"id"`
		} `json:"from"`
		BuyerID interface{} `json:"buyer_id"`
	}{}
	if err := decodeJSON(body, &raw); err != nil {
		return nil, err
	}

	question := &mlQuestion{
		Status:        raw.Status,
		Text:          raw.Text,
		ItemID:        raw.ItemID,
		DateCreated:   raw.DateCreated,
		Hold:          raw.Hold,
		SuspectedSpam: raw.SuspectedSpam,
	}
	question.SellerID, _ = decimalString(raw.SellerID)

	if raw.From != nil {
		if buyerID, _ := decimalString(raw.From.ID); numericIDRegex.MatchString(buyerID) {
			question.BuyerID = buyerID
		}
	}
	if question.BuyerID == "" {
		if buyerID, _ := decimalString(raw.BuyerID); numericIDRegex.MatchString(buyerID) {
			question.BuyerID = buyerID
		}
	}
	return question, nil
}

// processPreSale turns an unanswered question into an inbound message from its asker
func (h *handler) processPreSale(ctx context.Context, run *itemRun, now time.Time) itemResult {
	address := run.channel.Address()

	query := url.Values{queryAPIVersion: []string{questionsAPIVersion}}
	rr, result, ok := h.fetchResource(ctx, run, questionsPath+run.resourceID, query)
	if !ok {
		return result
	}
	question, err := parseQuestion(rr.Body)
	if err != nil {
		return dropped(reasonProviderInvalidBody, err)
	}
	if question.SellerID != address {
		return dropped(reasonSellerMismatch, nil)
	}

	// ANSWERED is the notification of the seller's own answer, the pre-sale echo
	switch {
	case question.Status == "":
		return discarded(reasonQuestionStatusMissing)
	case question.Status != questionStatusUnanswered:
		return discarded(reasonQuestionPrefix + strings.ToLower(question.Status))
	case question.Hold:
		return discarded(reasonQuestionHold)
	case question.SuspectedSpam:
		return discarded(reasonQuestionSuspectedSpam)
	case strings.TrimSpace(question.Text) == "":
		return discarded(reasonEmptyText)
	case question.BuyerID == "":
		return discarded(reasonBuyerNotResolved)
	}

	nickname := h.fetchNickname(ctx, run, question.BuyerID)

	urn, err := urns.NewURNFromParts(urns.MercadoLivreScheme, question.BuyerID, "", nickname)
	if err != nil {
		return dropped(reasonProviderInvalidBody, err)
	}

	site := ""
	if match := itemSiteRegex.FindStringSubmatch(question.ItemID); match != nil {
		site = match[1]
	}

	return h.writeInbound(ctx, run, inboundMsg{
		urn:         urn,
		text:        question.Text,
		externalID:  run.resourceID,
		receivedOn:  parseReceivedOn(question.DateCreated, now),
		contactName: nickname,
		metadata: map[string]interface{}{
			"kind":                   kindPreSale,
			"message_id":             nil,
			"pack_id":                nil,
			"order_ids":              []string{},
			"buyer_id":               question.BuyerID,
			"nickname":               nullable(nickname),
			"seller_id":              address,
			"site_id":                nullable(site),
			"conversation_status":    nil,
			"conversation_substatus": nil,
			"item_id":                nullable(question.ItemID),
			"question_id":            run.resourceID,
		},
	})
}

// fetchNickname is best effort: any failure leaves the nickname empty and is never retried
func (h *handler) fetchNickname(ctx context.Context, run *itemRun, buyerID string) string {
	rr, log, status, _ := h.fetch(ctx, run.channel, run.token, usersPath+buyerID, nil)
	run.addLog(log)
	if status != fetchOK {
		return ""
	}

	user := struct {
		Nickname string `json:"nickname"`
	}{}
	if err := decodeJSON(rr.Body, &user); err != nil {
		return ""
	}
	return user.Nickname
}
