package mercadolivre

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/nyaruka/gocommon/urns"
)

const (
	messagesPath = "/messages/"
	packsPath    = "/packs/"
	ordersPath   = "/orders/"

	resourceNamePacks  = "packs"
	resourceNameOrders = "orders"

	messageStatusAvailable         = "available"
	moderationRejected             = "rejected"
	moderationPendingReview        = "pending_review"
	missingContentBuyer            = "buyer"
	missingContentSeller           = "seller"
	kindPostSale                   = "post_sale"
	reasonStatusPrefix             = "status_"
	reasonStatusMissing            = "status_missing"
	reasonSellerEcho               = "seller_echo"
	reasonModerationRejected       = "moderation_rejected"
	reasonModerationPending        = "moderation_pending"
	reasonMessageNotInResponse     = "message_not_in_response"
	reasonPackNotResolved          = "pack_not_resolved"
	reasonPackWithoutOrders        = "pack_without_orders"
	reasonOrderPartial             = "order_partial"
	reasonBuyerNotResolved         = "buyer_not_resolved"
	reasonSellerMismatch           = "seller_mismatch"
	reasonEmptyText                = "empty_text"
	reasonAttachmentSecurityThreat = "attachment_security_threat"
	reasonAttachmentInvalidID      = "attachment_invalid_id"
	reasonAttachmentSiteUnknown    = "attachment_site_unknown"
	reasonResourceNotFound         = "resource_not_found"
	reasonProviderInvalidBody      = "provider_invalid_body"
	reasonProviderRejectedFmt      = "provider_rejected_%d"
	reasonProviderStatusFmt        = "provider_status_%d"
	reasonProviderUnreachable      = "provider_unreachable"
)

var (
	errMessageNotInResponse = errors.New("message not in response")
	errInvalidPackID        = errors.New("pack id must be 1 to 20 digits")
	errInvalidOrderID       = errors.New("order id must be 1 to 20 digits")
)

type mlAttachment struct {
	Filename                string `json:"filename"`
	PotentialSecurityThreat bool   `json:"potential_security_threat"`
}

// mlMessage is a post-sale message in either of the two shapes ML answers with
type mlMessage struct {
	ID                    string
	FromUserID            string
	Status                string
	Text                  string
	ReceivedOn            string
	Moderation            string
	SiteID                string
	PackID                string
	OrderID               string
	ConversationStatus    string
	ConversationSubstatus string
	Attachments           []mlAttachment
}

type mlStatusField struct {
	Status string `json:"status"`
}

type mlResource struct {
	ID   interface{} `json:"id"`
	Name string      `json:"name"`
}

// rawMLMessage holds the fields of both shapes: current (id, text string, message_date, message_moderation,
// message_resources, message_attachments) and legacy (message_id, text.plain, date_received, moderation,
// resource/resource_id, attachments)
type rawMLMessage struct {
	ID        string `json:"id"`
	MessageID string `json:"message_id"`
	From      struct {
		UserID interface{} `json:"user_id"`
	} `json:"from"`
	Status      string          `json:"status"`
	Text        json.RawMessage `json:"text"`
	SiteID      string          `json:"site_id"`
	MessageDate struct {
		Received string `json:"received"`
	} `json:"message_date"`
	DateReceived       string         `json:"date_received"`
	MessageModeration  mlStatusField  `json:"message_moderation"`
	Moderation         mlStatusField  `json:"moderation"`
	MessageResources   []mlResource   `json:"message_resources"`
	Resource           string         `json:"resource"`
	ResourceID         interface{}    `json:"resource_id"`
	MessageAttachments []mlAttachment `json:"message_attachments"`
	Attachments        []mlAttachment `json:"attachments"`
	ConversationStatus *struct {
		Status    string `json:"status"`
		Substatus string `json:"substatus"`
	} `json:"conversation_status"`
}

// parseMLMessage takes the message whose ID is messageID from a GET /messages/{id} answer
func parseMLMessage(body []byte, messageID string) (*mlMessage, error) {
	envelope := struct {
		Messages []json.RawMessage `json:"messages"`
	}{}
	if err := decodeJSON(body, &envelope); err != nil {
		return nil, err
	}
	candidates := envelope.Messages
	if candidates == nil {
		candidates = []json.RawMessage{body}
	}

	for _, candidate := range candidates {
		raw := rawMLMessage{}
		if err := decodeJSON(candidate, &raw); err != nil {
			return nil, err
		}
		id := raw.ID
		if id == "" {
			id = raw.MessageID
		}
		if id == messageID {
			return raw.toMessage(id)
		}
	}
	return nil, errMessageNotInResponse
}

func (raw *rawMLMessage) toMessage(id string) (*mlMessage, error) {
	text, err := messageText(raw.Text)
	if err != nil {
		return nil, err
	}

	msg := &mlMessage{
		ID:          id,
		Status:      raw.Status,
		Text:        text,
		SiteID:      raw.SiteID,
		ReceivedOn:  firstNonEmpty(raw.MessageDate.Received, raw.DateReceived),
		Moderation:  firstNonEmpty(raw.MessageModeration.Status, raw.Moderation.Status),
		Attachments: raw.MessageAttachments,
	}
	if msg.Attachments == nil {
		msg.Attachments = raw.Attachments
	}
	msg.FromUserID, _ = decimalString(raw.From.UserID)

	for _, resource := range raw.MessageResources {
		switch resource.Name {
		case resourceNamePacks:
			msg.PackID, _ = decimalString(resource.ID)
		case resourceNameOrders:
			msg.OrderID, _ = decimalString(resource.ID)
		}
	}
	if raw.Resource == resourceNameOrders {
		msg.OrderID, _ = decimalString(raw.ResourceID)
	}
	if raw.ConversationStatus != nil {
		msg.ConversationStatus = raw.ConversationStatus.Status
		msg.ConversationSubstatus = raw.ConversationStatus.Substatus
	}
	return msg, nil
}

// messageText reads text as a string (current shape) or as an object with plain (legacy shape)
func messageText(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, nil
	}
	legacy := struct {
		Plain string `json:"plain"`
	}{}
	if err := json.Unmarshal(raw, &legacy); err != nil {
		return "", err
	}
	return legacy.Plain, nil
}

// mlOrder is what the worker reads from GET /orders/{id}
type mlOrder struct {
	BuyerID  string
	Nickname string
	SellerID string
	Site     string
}

func parseOrder(body []byte) (*mlOrder, error) {
	raw := struct {
		Buyer *struct {
			ID       interface{} `json:"id"`
			Nickname string      `json:"nickname"`
		} `json:"buyer"`
		Seller *struct {
			ID interface{} `json:"id"`
		} `json:"seller"`
		Context struct {
			Site string `json:"site"`
		} `json:"context"`
	}{}
	if err := decodeJSON(body, &raw); err != nil {
		return nil, err
	}

	order := &mlOrder{}
	if raw.Buyer != nil {
		if buyerID, _ := decimalString(raw.Buyer.ID); numericIDRegex.MatchString(buyerID) {
			order.BuyerID = buyerID
			order.Nickname = raw.Buyer.Nickname
		}
	}
	if raw.Seller != nil {
		order.SellerID, _ = decimalString(raw.Seller.ID)
	}
	if siteIDRegex.MatchString(raw.Context.Site) {
		order.Site = raw.Context.Site
	}
	return order, nil
}

func parsePackOrders(body []byte) ([]string, error) {
	raw := struct {
		Orders []struct {
			ID interface{} `json:"id"`
		} `json:"orders"`
	}{}
	if err := decodeJSON(body, &raw); err != nil {
		return nil, err
	}
	orderIDs := make([]string, 0, len(raw.Orders))
	for _, order := range raw.Orders {
		orderID, _ := decimalString(order.ID)
		if !numericIDRegex.MatchString(orderID) {
			return nil, errInvalidOrderID
		}
		orderIDs = append(orderIDs, orderID)
	}
	return orderIDs, nil
}

// processPostSale turns a post-sale message notification into an inbound message from the order's buyer
func (h *handler) processPostSale(ctx context.Context, run *itemRun, now time.Time) itemResult {
	address := run.channel.Address()

	query := url.Values{queryTag: []string{tagPostSale}, queryMarkAsRead: []string{markAsReadFalse}}
	rr, result, ok := h.fetchResource(ctx, run, messagesPath+run.resourceID, query)
	if !ok {
		return result
	}
	msg, err := parseMLMessage(rr.Body, run.resourceID)
	if errors.Is(err, errMessageNotInResponse) {
		return discarded(reasonMessageNotInResponse)
	}
	if err != nil {
		return dropped(reasonProviderInvalidBody, err)
	}

	if reason := postSaleDiscardReason(msg, address); reason != "" {
		return discarded(reason)
	}

	// ML documentation: when the packs resource is empty, the order ID is the pack ID
	packID, orderIDs := msg.PackID, []string(nil)
	if packID == "" && msg.OrderID != "" {
		packID, orderIDs = msg.OrderID, []string{msg.OrderID}
	}
	if packID == "" {
		return discarded(reasonPackNotResolved)
	}
	if !numericIDRegex.MatchString(packID) {
		return dropped(reasonProviderInvalidBody, errInvalidPackID)
	}

	if orderIDs == nil {
		rr, result, ok := h.fetchResource(ctx, run, packsPath+packID, nil)
		if !ok {
			return result
		}
		if orderIDs, err = parsePackOrders(rr.Body); err != nil {
			return dropped(reasonProviderInvalidBody, err)
		}
		if len(orderIDs) == 0 {
			return discarded(reasonPackWithoutOrders)
		}
	}

	rr, result, ok = h.fetchResource(ctx, run, ordersPath+orderIDs[0], nil)
	if !ok {
		return result
	}
	// ML answers 206 when it could not fill some fields this time, and lists them in X-Content-Missing
	if rr.StatusCode == http.StatusPartialContent && contentMissing(responseHeader(rr, headerContentMissing), missingContentBuyer, missingContentSeller) {
		return retried(reasonOrderPartial, nil)
	}
	order, err := parseOrder(rr.Body)
	if err != nil {
		return dropped(reasonProviderInvalidBody, err)
	}
	if order.SellerID != address {
		return dropped(reasonSellerMismatch, nil)
	}
	// from.user_id is never the buyer: in MLB and MLC it carries the messaging agent ID
	if order.BuyerID == "" {
		return discarded(reasonBuyerNotResolved)
	}

	attachments := attachmentURLs(run, msg, order.Site)
	if strings.TrimSpace(msg.Text) == "" && len(attachments) == 0 {
		return discarded(reasonEmptyText)
	}

	urn, err := urns.NewURNFromParts(urns.MercadoLivreScheme, order.BuyerID, "", order.Nickname)
	if err != nil {
		return dropped(reasonProviderInvalidBody, err)
	}

	// the notification _id changes on every redelivery, so the ML message ID is the external ID
	return h.writeInbound(ctx, run, inboundMsg{
		urn:         urn,
		text:        msg.Text,
		externalID:  run.resourceID,
		receivedOn:  parseReceivedOn(msg.ReceivedOn, now),
		contactName: order.Nickname,
		attachments: attachments,
		metadata: mlMetadata{
			Kind:                  kindPostSale,
			MessageID:             nullable(run.resourceID),
			PackID:                nullable(packID),
			OrderIDs:              orderIDs,
			BuyerID:               order.BuyerID,
			Nickname:              nullable(order.Nickname),
			SellerID:              address,
			SiteID:                nullable(order.Site),
			ConversationStatus:    nullable(msg.ConversationStatus),
			ConversationSubstatus: nullable(msg.ConversationSubstatus),
		},
	})
}

// attachmentURLs builds the download URL of every attachment that can be fetched, in API order. The site is the
// message's, else the order's; skipped entries are logged without their user-controlled original filename.
func attachmentURLs(run *itemRun, msg *mlMessage, orderSite string) []string {
	site := orderSite
	if siteIDRegex.MatchString(msg.SiteID) {
		site = msg.SiteID
	}

	urls := []string{}
	for _, attachment := range msg.Attachments {
		reason := ""
		switch {
		case attachment.PotentialSecurityThreat:
			reason = reasonAttachmentSecurityThreat
		case !validAttachmentFilename(attachment.Filename):
			reason = reasonAttachmentInvalidID
		case site == "":
			reason = reasonAttachmentSiteUnknown
		}
		if reason != "" {
			itemLog(run.item, run.channel).WithField("reason", reason).Info("attachment skipped")
			continue
		}
		urls = append(urls, attachmentURL(attachment.Filename, site))
	}
	return urls
}

func postSaleDiscardReason(msg *mlMessage, address string) string {
	switch {
	case msg.FromUserID == address:
		return reasonSellerEcho
	case msg.Moderation == moderationRejected:
		return reasonModerationRejected
	case msg.Moderation == moderationPendingReview:
		return reasonModerationPending
	case msg.Status == "":
		return reasonStatusMissing
	case msg.Status != messageStatusAvailable:
		return reasonStatusPrefix + msg.Status
	}
	return ""
}

// contentMissing reports whether an X-Content-Missing value lists any of the given fields
func contentMissing(header string, fields ...string) bool {
	for _, missing := range strings.Split(header, ",") {
		missing = strings.ToLower(strings.TrimSpace(missing))
		for _, field := range fields {
			if missing == field {
				return true
			}
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
