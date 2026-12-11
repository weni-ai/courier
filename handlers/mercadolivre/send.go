package mercadolivre

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/utils"
	"github.com/sirupsen/logrus"
)

const (
	sendRateLimitRetries   = 2
	preSaleMaxAnswerLength = 2000

	metadataKeyML         = "ml"
	metadataKeySend       = "send"
	metadataKeyKind       = "kind"
	metadataKeyPackID     = "pack_id"
	metadataKeyQuestionID = "question_id"
	metadataKeySiteID     = "site_id"

	packsSegment         = "packs/"
	sellersSegment       = "/sellers/"
	conversationsSegment = "/conversations/"
	answersPath          = "/answers"

	conversationStatusActive  = "active"
	questionStatusAnswered    = "ANSWERED"
	questionStatusUnderReview = "UNDER_REVIEW"

	sendOutcomeSent               = "sent"
	sendOutcomePendingModeration  = "pending_moderation"
	sendOutcomeBlocked            = "blocked"
	sendOutcomeTemporary          = "temporary"
	sendOutcomeTextTooLong        = "text_too_long"
	sendOutcomeTextRejected       = "text_rejected"
	sendOutcomeAttachmentRejected = "attachment_rejected"
	sendOutcomeMissingContext     = "missing_context"

	reasonMLMetadataMissing        = "ml_metadata_missing"
	reasonKindInvalid              = "ml_kind_invalid"
	reasonPackIDInvalid            = "pack_id_invalid"
	reasonQuestionIDInvalid        = "question_id_invalid"
	reasonAttachmentsNotSent       = "attachments_not_sent"
	reasonConversationPrefix       = "conversation_"
	reasonTextTooLong              = "text_too_long"
	reasonSiteUnknown              = "site_unknown"
	reasonInvalidConversationPath  = "invalid_conversation_path"
	reasonPendingReview            = "pending_review"
	reasonSendForbidden            = "send_forbidden"
	reasonMediationInProcess       = "mediation_in_process"
	reasonFulfillmentNotDelivered  = "fulfillment_not_delivered"
	reasonProviderTextTooLong      = "provider_text_too_long"
	reasonUnsupportedCharacters    = "unsupported_characters"
	reasonAttachmentKeyInvalid     = "attachment_key_invalid"
	reasonConversationIDInvalid    = "conversation_id_invalid"
	reasonRateLimited              = "rate_limited"
	reasonAlreadyAnswered          = "already_answered"
	reasonQuestionUnderReview      = "question_under_review"
	reasonMessageIDMissing         = "message_id_missing"
	reasonMetadataNotObject        = "metadata_not_object"
	sendLogMessage                 = "msg sent"
	sendLogMessagePublishedNoID    = "msg published without a message id"
	sendLogMessageMetadataUnmerged = "send outcome not written to metadata"

	// markers of the documented ML error bodies, matched case-insensitively in the message and error fields
	markerSendForbidden           = "blocked_conversation_send_message_forbidden"
	markerMediationInProcess      = "mediation is in process"
	markerFulfillmentNotDelivered = "has not been yet delivered"
	markerTextTooLong             = "message content is too long"
	markerUnsupportedCharacters   = "not supported"
)

// tests lower this to exercise the retry without real waits
var sendRateLimitBaseDelay = time.Second

// messagingAgentIDs is the ML messaging agent of each site: post-sale messages go to the agent, never to the buyer
var messagingAgentIDs = map[string]string{
	"MLB": "3037675074",
	"MLC": "3020819166",
	"MLA": "3037674934",
	"MLM": "3037204279",
	"MCO": "3037204123",
	"MLU": "3037204685",
}

var conversationTypeRegex = regexp.MustCompile(`/conversations/([A-Za-z0-9_-]{1,64})$`)

// sendContext is the metadata.ml of the inbound message the reply answers, copied by Mailroom
type sendContext struct {
	kind       string
	resourceID string
	siteID     string
}

// sendRun is the state of one send: every ML call adds its channel log and the status of the last call made
type sendRun struct {
	msg        courier.Msg
	channel    courier.Channel
	token      string
	context    *sendContext
	logs       []*courier.ChannelLog
	attempts   int
	lastStatus int

	conversationStatus    string
	conversationSubstatus string
}

func (r *sendRun) addLog(log *courier.ChannelLog) {
	if log != nil {
		r.logs = append(r.logs, log)
	}
}

// result is an outcome decided after the calls made so far; its HTTP status is the last call's
func (r *sendRun) result(outcome, reason string) sendResult {
	return sendResult{outcome: outcome, reason: reason, httpStatus: r.lastStatus}
}

type sendResult struct {
	outcome         string
	reason          string
	httpStatus      int
	maxLength       int
	attachmentIndex *int
	externalID      string
	err             error
}

func (r sendResult) withError(err error) sendResult {
	r.err = err
	return r
}

func (r sendResult) withMaxLength(maxLength int) sendResult {
	r.maxLength = maxLength
	return r
}

func (r sendResult) withAttachment(index int) sendResult {
	r.attachmentIndex = &index
	return r
}

func (r sendResult) statusValue() courier.MsgStatusValue {
	switch r.outcome {
	case sendOutcomeSent, sendOutcomePendingModeration:
		return courier.MsgWired
	case sendOutcomeTemporary:
		return courier.MsgErrored
	default:
		return courier.MsgFailed
	}
}

// mlSendMetadata is metadata.ml.send: every key is always written, nil as null
type mlSendMetadata struct {
	Outcome               string  `json:"outcome"`
	Reason                *string `json:"reason"`
	HTTPStatus            *int    `json:"http_status"`
	ConversationStatus    *string `json:"conversation_status"`
	ConversationSubstatus *string `json:"conversation_substatus"`
	MaxLength             *int    `json:"max_length"`
	AttachmentIndex       *int    `json:"attachment_index"`
}

func (r *sendRun) sendMetadata(result sendResult) mlSendMetadata {
	return mlSendMetadata{
		Outcome:               result.outcome,
		Reason:                nullable(result.reason),
		HTTPStatus:            nullableInt(result.httpStatus),
		ConversationStatus:    nullable(r.conversationStatus),
		ConversationSubstatus: nullable(r.conversationSubstatus),
		MaxLength:             nullableInt(result.maxLength),
		AttachmentIndex:       result.attachmentIndex,
	}
}

// SendMsg publishes a reply to a post-sale conversation or a pre-sale question. It never returns an error: every
// failure is a classified status, so the sender never replaces it with a generic one.
func (h *handler) SendMsg(ctx context.Context, msg courier.Msg) (courier.MsgStatus, error) {
	start := time.Now()
	run := &sendRun{msg: msg, channel: msg.Channel()}
	result := h.send(ctx, run, start)

	status := h.Backend().NewMsgStatusForID(run.channel, msg.ID(), result.statusValue())
	for _, log := range run.logs {
		status.AddLog(log)
	}
	if result.externalID != "" {
		status.SetExternalID(result.externalID)
	}

	sendMetadata, err := json.Marshal(run.sendMetadata(result))
	if err == nil {
		if merged, ok := mergeSendMetadata(msg.Metadata(), sendMetadata); ok {
			status.SetMetadata(merged)
		} else {
			sendLog(run).WithField("reason", reasonMetadataNotObject).Warn(sendLogMessageMetadataUnmerged)
		}
	}

	reportSend(run, result, start)
	return status, nil
}

// send runs every local check before the first ML call: context, channel state, token, text and attachments
func (h *handler) send(ctx context.Context, run *sendRun, now time.Time) sendResult {
	sc, reason := parseSendContext(run.msg.Metadata())
	if reason != "" {
		return run.result(sendOutcomeMissingContext, reason)
	}
	run.context = sc

	if status := run.channel.StringConfigForKey(configOAuthStatus, ""); status != oauthStatusActive {
		return run.result(sendOutcomeBlocked, oauthStatusReason(status))
	}
	if sc.kind == kindPostSale && !run.channel.BoolConfigForKey(configPostSaleEnabled, false) {
		return run.result(sendOutcomeBlocked, reasonPostSaleDisabled)
	}
	if sc.kind == kindPreSale && !run.channel.BoolConfigForKey(configPreSaleEnabled, false) {
		return run.result(sendOutcomeBlocked, reasonPreSaleDisabled)
	}

	token, reason, err := checkToken(run.channel, now)
	if reason != "" {
		return run.result(sendOutcomeTemporary, reason).withError(err)
	}
	run.token = token

	text := run.msg.Text()
	if sc.kind == kindPreSale {
		if strings.TrimSpace(text) == "" {
			return run.result(sendOutcomeTextRejected, reasonEmptyText)
		}
		return h.sendPreSale(ctx, run, text, len(run.msg.Attachments()) > 0)
	}

	attachments, rejection, rejected := parseOutboundAttachments(run.msg.Attachments())
	if rejected {
		return rejection
	}
	if strings.TrimSpace(text) == "" && len(attachments) == 0 {
		return run.result(sendOutcomeTextRejected, reasonEmptyText)
	}
	return h.sendPostSale(ctx, run, text, attachments)
}

// parseSendContext reads metadata.ml, which comes from the courier queue and is not trusted
func parseSendContext(metadata json.RawMessage) (*sendContext, string) {
	root := map[string]json.RawMessage{}
	if len(metadata) == 0 || decodeJSON(metadata, &root) != nil || len(root[metadataKeyML]) == 0 {
		return nil, reasonMLMetadataMissing
	}
	var ml map[string]interface{}
	if decodeJSON(root[metadataKeyML], &ml) != nil || ml == nil {
		return nil, reasonMLMetadataMissing
	}

	sc := &sendContext{}
	sc.kind, _ = ml[metadataKeyKind].(string)

	idKey, invalidReason := "", ""
	switch sc.kind {
	case kindPostSale:
		idKey, invalidReason = metadataKeyPackID, reasonPackIDInvalid
	case kindPreSale:
		idKey, invalidReason = metadataKeyQuestionID, reasonQuestionIDInvalid
	default:
		return nil, reasonKindInvalid
	}

	id, isID := decimalString(ml[idKey])
	if !isID || !numericIDRegex.MatchString(id) {
		return nil, invalidReason
	}
	sc.resourceID = id

	if site, _ := ml[metadataKeySiteID].(string); siteIDRegex.MatchString(site) {
		sc.siteID = site
	}
	return sc, ""
}

// packConversation is what the sender reads from the pack GET
type packConversation struct {
	path      string
	status    string
	substatus string
	maxLength int
	siteID    string
}

func parsePackConversation(body []byte) (*packConversation, error) {
	raw := struct {
		ConversationStatus *struct {
			Path      string `json:"path"`
			Status    string `json:"status"`
			Substatus string `json:"substatus"`
		} `json:"conversation_status"`
		SellerMaxMessageLength interface{} `json:"seller_max_message_length"`
		Messages               []struct {
			SiteID interface{} `json:"site_id"`
		} `json:"messages"`
	}{}
	if err := decodeJSON(body, &raw); err != nil {
		return nil, err
	}

	pack := &packConversation{}
	if raw.ConversationStatus != nil {
		pack.path = raw.ConversationStatus.Path
		pack.status = raw.ConversationStatus.Status
		pack.substatus = raw.ConversationStatus.Substatus
	}
	if number, isNumber := raw.SellerMaxMessageLength.(json.Number); isNumber {
		if maxLength, err := number.Int64(); err == nil && maxLength > 0 {
			pack.maxLength = int(maxLength)
		}
	}
	for _, message := range raw.Messages {
		if site, _ := message.SiteID.(string); siteIDRegex.MatchString(site) {
			pack.siteID = site
			break
		}
	}
	return pack, nil
}

// conversationType is the final segment of a /conversations/ path; valid is false when the segment is unsafe
func conversationType(path string) (string, bool) {
	if !strings.Contains(path, conversationsSegment) {
		return "", true
	}
	match := conversationTypeRegex.FindStringSubmatch(path)
	if match == nil {
		return "", false
	}
	return match[1], true
}

type mlUserRef struct {
	UserID string `json:"user_id"`
}

type outboundMessage struct {
	From        mlUserRef `json:"from"`
	To          mlUserRef `json:"to"`
	Text        string    `json:"text"`
	Attachments []string  `json:"attachments,omitempty"`
}

type outboundAnswer struct {
	QuestionID json.Number `json:"question_id"`
	Text       string      `json:"text"`
}

// sendPostSale reads the pack before any write: the GET decides blocks, the length limit, the site and the route
func (h *handler) sendPostSale(ctx context.Context, run *sendRun, text string, attachments []outboundAttachment) sendResult {
	seller := run.channel.Address()
	packPath := messagesPath + packsSegment + run.context.resourceID + sellersSegment + seller

	readQuery := url.Values{queryTag: []string{tagPostSale}, queryMarkAsRead: []string{markAsReadFalse}}
	rr, status, err := h.callML(ctx, run, http.MethodGet, packPath, readQuery, nil)
	if result, failed := run.readFailure(status, err); failed {
		return result
	}
	pack, err := parsePackConversation(rr.Body)
	if err != nil {
		return run.result(sendOutcomeTemporary, reasonProviderInvalidBody).withError(err)
	}
	run.conversationStatus, run.conversationSubstatus = pack.status, pack.substatus

	if pack.status != "" && pack.status != conversationStatusActive {
		return run.result(sendOutcomeBlocked, reasonConversationPrefix+pack.status)
	}
	if pack.maxLength > 0 && utf8.RuneCountInString(text) > pack.maxLength {
		return run.result(sendOutcomeTextTooLong, reasonTextTooLong).withMaxLength(pack.maxLength)
	}

	site := firstNonEmpty(run.context.siteID, pack.siteID)
	agentID, known := messagingAgentIDs[site]
	if !known {
		return run.result(sendOutcomeMissingContext, reasonSiteUnknown)
	}

	sendPath := packPath
	kind, valid := conversationType(pack.path)
	if !valid {
		return run.result(sendOutcomeMissingContext, reasonInvalidConversationPath)
	}
	if kind != "" {
		sendPath += conversationsSegment + kind
	}

	attachmentIDs := []string{}
	for _, attachment := range attachments {
		id, result, ok := h.transferAttachment(ctx, run, attachment, site)
		if !ok {
			return result
		}
		attachmentIDs = append(attachmentIDs, id)
	}

	body, err := marshalJSON(outboundMessage{
		From:        mlUserRef{UserID: seller},
		To:          mlUserRef{UserID: agentID},
		Text:        text,
		Attachments: attachmentIDs,
	})
	if err != nil {
		return run.result(sendOutcomeTextRejected, reasonProviderInvalidBody).withError(err)
	}

	writeQuery := url.Values{queryTag: []string{tagPostSale}}
	rr, status, err = h.callML(ctx, run, http.MethodPost, sendPath, writeQuery, body)
	result := run.classifyMessagePost(rr, status, err, len(attachmentIDs) > 0, pack.maxLength)
	if result.statusValue() == courier.MsgWired && result.externalID == "" {
		sendLog(run).WithField("reason", reasonMessageIDMissing).Warn(sendLogMessagePublishedNoID)
	}
	return result
}

// sendPreSale answers only an UNANSWERED question; ML takes one answer per question, so the GET also tells an
// answer published by an earlier ambiguous attempt
func (h *handler) sendPreSale(ctx context.Context, run *sendRun, text string, hasAttachments bool) sendResult {
	query := url.Values{queryAPIVersion: []string{questionsAPIVersion}}
	rr, status, err := h.callML(ctx, run, http.MethodGet, questionsPath+run.context.resourceID, query, nil)
	if result, failed := run.readFailure(status, err); failed {
		return result
	}
	question, err := parseQuestion(rr.Body)
	if err != nil {
		return run.result(sendOutcomeTemporary, reasonProviderInvalidBody).withError(err)
	}
	if question.SellerID != run.channel.Address() {
		return run.result(sendOutcomeMissingContext, reasonSellerMismatch)
	}

	switch question.Status {
	case questionStatusUnanswered:
	case questionStatusAnswered:
		if strings.TrimSpace(question.AnswerText) == strings.TrimSpace(text) {
			return run.result(sendOutcomeSent, reasonAlreadyAnswered)
		}
		return run.result(sendOutcomeBlocked, reasonQuestionPrefix+strings.ToLower(question.Status))
	case questionStatusUnderReview:
		return run.result(sendOutcomeTemporary, reasonQuestionUnderReview)
	case "":
		return run.result(sendOutcomeBlocked, reasonQuestionStatusMissing)
	default:
		return run.result(sendOutcomeBlocked, reasonQuestionPrefix+strings.ToLower(question.Status))
	}

	if utf8.RuneCountInString(text) > preSaleMaxAnswerLength {
		return run.result(sendOutcomeTextTooLong, reasonTextTooLong).withMaxLength(preSaleMaxAnswerLength)
	}

	body, err := marshalJSON(outboundAnswer{QuestionID: json.Number(run.context.resourceID), Text: text})
	if err != nil {
		return run.result(sendOutcomeTextRejected, reasonProviderInvalidBody).withError(err)
	}
	_, status, err = h.callML(ctx, run, http.MethodPost, answersPath, nil, body)

	// the answer has no ID of its own and the question_id must never be the external ID (spec 012), so none is set
	switch {
	case status == fetchOK && hasAttachments:
		return run.result(sendOutcomeSent, reasonAttachmentsNotSent)
	case status == fetchOK:
		return run.result(sendOutcomeSent, "")
	case status == fetchNotFound, status == fetchRejected:
		return run.result(sendOutcomeTextRejected, fmt.Sprintf(reasonProviderRejectedFmt, run.lastStatus)).withError(err)
	}
	return run.temporaryFailure(err)
}

// callML makes one ML JSON call, repeated while ML answers 429
func (h *handler) callML(ctx context.Context, run *sendRun, method, path string, query url.Values, body []byte) (*utils.RequestResponse, fetchStatus, error) {
	var rr *utils.RequestResponse
	var status fetchStatus
	var err error
	retryOnRateLimit(ctx, run, func() int {
		var log *courier.ChannelLog
		rr, log, status, err = h.call(ctx, run.channel, run.msg.ID(), run.token, method, path, query, body)
		run.addLog(log)
		run.lastStatus = 0
		if rr != nil {
			run.lastStatus = rr.StatusCode
		}
		return run.lastStatus
	})
	return rr, status, err
}

// retryOnRateLimit repeats attempt up to sendRateLimitRetries times while it answers 429: ML did not process a
// request it answered 429 to, so repeating it cannot publish anything twice. The wait never outlives ctx.
func retryOnRateLimit(ctx context.Context, run *sendRun, attempt func() int) {
	for retry := 1; ; retry++ {
		run.attempts++
		if attempt() != http.StatusTooManyRequests || retry > sendRateLimitRetries {
			return
		}
		if !waitWithin(ctx, rateLimitDelay(retry, rand.Float64())) {
			return
		}
	}
}

// rateLimitDelay doubles from sendRateLimitBaseDelay; half of it is fixed and the other half is scaled by jitter,
// which must be in [0, 1)
func rateLimitDelay(retry int, jitter float64) time.Duration {
	delay := sendRateLimitBaseDelay << uint(retry-1)
	half := delay / 2
	return half + time.Duration(jitter*float64(delay-half))
}

// waitWithin sleeps for delay unless ctx ends first or its deadline comes before the end of the wait
func waitWithin(ctx context.Context, delay time.Duration) bool {
	if deadline, ok := ctx.Deadline(); ok && time.Now().Add(delay).After(deadline) {
		return false
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// readFailure maps a failed ML read: a resource this seller cannot read is a broken context, anything transient
// is left to the Mailroom retry
func (r *sendRun) readFailure(status fetchStatus, err error) (sendResult, bool) {
	switch {
	case status == fetchOK:
		return sendResult{}, false
	case status == fetchNotFound:
		return r.result(sendOutcomeMissingContext, reasonResourceNotFound).withError(err), true
	case status == fetchRejected:
		return r.result(sendOutcomeMissingContext, fmt.Sprintf(reasonProviderRejectedFmt, r.lastStatus)).withError(err), true
	}
	return r.temporaryFailure(err), true
}

// temporaryFailure is the E outcome of a call that ML did not answer conclusively
func (r *sendRun) temporaryFailure(err error) sendResult {
	switch r.lastStatus {
	case 0:
		return r.result(sendOutcomeTemporary, reasonProviderUnreachable).withError(err)
	case http.StatusTooManyRequests:
		return r.result(sendOutcomeTemporary, reasonRateLimited).withError(err)
	}
	return r.result(sendOutcomeTemporary, fmt.Sprintf(reasonProviderStatusFmt, r.lastStatus)).withError(err)
}

// classifyMessagePost maps the answer to the post-sale message POST
func (r *sendRun) classifyMessagePost(rr *utils.RequestResponse, status fetchStatus, err error, hasAttachments bool, maxLength int) sendResult {
	code := r.lastStatus
	if status == fetchOK {
		published := postedMessage(rr.Body)
		result := r.result(sendOutcomeSent, "")
		if code == http.StatusAccepted && published.pendingReview {
			result = r.result(sendOutcomePendingModeration, reasonPendingReview)
		}
		result.externalID = published.id
		return result
	}

	switch {
	case code == http.StatusConflict:
		return r.result(sendOutcomeTemporary, reasonConversationIDInvalid).withError(err)
	case status != fetchNotFound && status != fetchRejected:
		return r.temporaryFailure(err)
	}

	markers := errorMarkers(rr.Body)
	switch {
	case code == http.StatusForbidden && markers.contain(markerSendForbidden):
		return r.result(sendOutcomeBlocked, reasonSendForbidden).withError(err)
	case code == http.StatusForbidden && markers.contain(markerMediationInProcess):
		return r.result(sendOutcomeBlocked, reasonMediationInProcess).withError(err)
	case code == http.StatusForbidden && markers.contain(markerFulfillmentNotDelivered):
		return r.result(sendOutcomeBlocked, reasonFulfillmentNotDelivered).withError(err)
	case code == http.StatusBadRequest && markers.contain(markerTextTooLong):
		return r.result(sendOutcomeTextTooLong, reasonProviderTextTooLong).withMaxLength(maxLength).withError(err)
	case code == http.StatusBadRequest && markers.contain(markerUnsupportedCharacters):
		return r.result(sendOutcomeTextRejected, reasonUnsupportedCharacters).withError(err)
	case code == http.StatusUnprocessableEntity && hasAttachments:
		// the keys were created by this attempt, so only a new attempt with new uploads can recover
		return r.result(sendOutcomeTemporary, reasonAttachmentKeyInvalid).withError(err)
	}
	return r.result(sendOutcomeTextRejected, fmt.Sprintf(reasonProviderRejectedFmt, code)).withError(err)
}

type publishedMessage struct {
	id            string
	pendingReview bool
}

// postedMessage reads the message ID (id, message_id or messages[0].id) and the moderation status from a 2xx answer.
// An answer that does not parse still means the message was published.
func postedMessage(body []byte) publishedMessage {
	raw := struct {
		ID                interface{}   `json:"id"`
		MessageID         interface{}   `json:"message_id"`
		Status            interface{}   `json:"status"`
		MessageModeration mlStatusField `json:"message_moderation"`
		Moderation        mlStatusField `json:"moderation"`
		Messages          []struct {
			ID interface{} `json:"id"`
		} `json:"messages"`
	}{}
	if decodeJSON(body, &raw) != nil {
		return publishedMessage{}
	}

	candidates := []interface{}{raw.ID, raw.MessageID}
	if len(raw.Messages) > 0 {
		candidates = append(candidates, raw.Messages[0].ID)
	}
	published := publishedMessage{}
	for _, candidate := range candidates {
		if id, _ := decimalString(candidate); messageResourceRegex.MatchString(id) {
			published.id = id
			break
		}
	}
	status, _ := raw.Status.(string)
	published.pendingReview = status == moderationPendingReview ||
		raw.MessageModeration.Status == moderationPendingReview ||
		raw.Moderation.Status == moderationPendingReview
	return published
}

type mlErrorMarkers []string

func (m mlErrorMarkers) contain(marker string) bool {
	for _, value := range m {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

// errorMarkers are the lowercased message and error fields of an ML error body
func errorMarkers(body []byte) mlErrorMarkers {
	raw := map[string]interface{}{}
	if decodeJSON(body, &raw) != nil {
		return nil
	}
	markers := mlErrorMarkers{}
	for _, key := range []string{"message", "error"} {
		if value, isString := raw[key].(string); isString {
			markers = append(markers, strings.ToLower(value))
		}
	}
	return markers
}

// mergeSendMetadata replaces metadata.ml.send and keeps every other key. Metadata that is not a JSON object, or
// whose ml is not an object, is left untouched.
func mergeSendMetadata(existing, sendMetadata json.RawMessage) (json.RawMessage, bool) {
	root := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &root); err != nil {
			return nil, false
		}
		if root == nil {
			root = map[string]json.RawMessage{}
		}
	}

	ml := map[string]json.RawMessage{}
	if raw := root[metadataKeyML]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &ml); err != nil {
			return nil, false
		}
		if ml == nil {
			ml = map[string]json.RawMessage{}
		}
	}
	ml[metadataKeySend] = sendMetadata

	encodedML, err := json.Marshal(ml)
	if err != nil {
		return nil, false
	}
	root[metadataKeyML] = encodedML

	merged, err := json.Marshal(root)
	if err != nil {
		return nil, false
	}
	return merged, true
}

// marshalJSON encodes without HTML escaping, so the text reaches ML and the channel log as the agent wrote it
func marshalJSON(v interface{}) ([]byte, error) {
	buffer := &bytes.Buffer{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

func nullableInt(value int) *int {
	if value == 0 {
		return nil
	}
	return &value
}

// sendLog carries the fields that correlate a send; none of them is personal data
func sendLog(run *sendRun) *logrus.Entry {
	fields := logrus.Fields{
		"comp":         logComponent,
		"channel_uuid": run.channel.UUID().String(),
		"msg_id":       run.msg.ID(),
		"msg_uuid":     run.msg.UUID(),
	}
	if run.context != nil {
		fields["ml_kind"] = run.context.kind
		fields["ml_resource"] = run.context.resourceID
	}
	return logrus.WithFields(fields)
}

// reportSend logs the one entry of the send, never its text, URN or token
func reportSend(run *sendRun, result sendResult, start time.Time) {
	log := sendLog(run).WithFields(logrus.Fields{
		"outcome":     result.outcome,
		"reason":      result.reason,
		"http_status": result.httpStatus,
		"attempts":    run.attempts,
		"attachments": len(run.msg.Attachments()),
		"elapsed_ms":  float64(time.Since(start)) / float64(time.Millisecond),
	})
	if result.attachmentIndex != nil {
		log = log.WithField("attachment_index", *result.attachmentIndex)
	}
	if result.err != nil {
		log = log.WithError(result.err)
	}

	switch {
	case result.outcome == sendOutcomeMissingContext:
		log.Error(sendLogMessage)
	case result.outcome == sendOutcomeTemporary && result.reason == reasonConfigInvalid:
		log.Error(sendLogMessage)
	case result.outcome == sendOutcomeTemporary:
		log.Warn(sendLogMessage)
	default:
		log.Info(sendLogMessage)
	}
}
