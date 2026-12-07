package mercadolivre

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/metrics"
	"github.com/nyaruka/courier/utils"
	"github.com/nyaruka/gocommon/urns"
	"github.com/nyaruka/librato"
	"github.com/sirupsen/logrus"
)

const (
	outcomeWritten    = "written"
	outcomeDiscarded  = "discarded"
	outcomeDropped    = "dropped"
	outcomeRetry      = "retry"
	outcomeDeadLetter = "dead_letter"

	reasonInvalidPayload      = "invalid_payload"
	reasonChannelNotFound     = "channel_not_found"
	reasonChannelLookupFailed = "channel_lookup_failed"
	reasonOAuthStatusPrefix   = "oauth_status_"
	reasonOAuthStatusMissing  = "oauth_status_missing"
	reasonPostSaleDisabled    = "post_sale_disabled"
	reasonPreSaleDisabled     = "pre_sale_disabled"
	reasonDuplicate           = "duplicate"
	reasonBusy                = "busy"
	reasonReservationFailed   = "reservation_failed"
	reasonTokenExpired        = "token_expired"
	reasonConfigInvalid       = "config_invalid"
	reasonPanic               = "panic"
	reasonUnknownVersion      = "unknown_version"
	reasonItemMissing         = "item_missing"
	reasonLeaseLost           = "lease_lost"
	reasonFinishFailed        = "finish_failed"
	reasonReleaseFailed       = "release_failed"
	reasonLookupFailed        = "lookup_failed"
	reasonWriteFailed         = "write_failed"
	reasonConfirmFailed       = "confirm_failed"

	receivedLogDescription  = "Message Received"
	libratoMsgReceiveFormat = "courier.msg_receive_%s"
)

var (
	errEmptyAccessToken = errors.New("access_token is empty")
	errInvalidExpiresAt = errors.New("expires_at is not RFC 3339")
)

// setPendingGauge is a variable so tests can count the samples
var setPendingGauge = metrics.SetMLInboundPending

// itemResult is how the pipeline ended for one item
type itemResult struct {
	outcome string
	reason  string
	delay   time.Duration
	err     error
	msg     courier.Msg
	logs    []*courier.ChannelLog
	channel courier.Channel
}

func discarded(reason string) itemResult {
	return itemResult{outcome: outcomeDiscarded, reason: reason}
}

func dropped(reason string, err error) itemResult {
	return itemResult{outcome: outcomeDropped, reason: reason, err: err}
}

func retried(reason string, err error) itemResult {
	return itemResult{outcome: outcomeRetry, reason: reason, err: err}
}

func retriedAfter(reason string, delay time.Duration) itemResult {
	return itemResult{outcome: outcomeRetry, reason: reason, delay: delay}
}

// itemRun is the state of one item through the pipeline. It lives outside the result so that a panic keeps the
// channel, the channel logs and the reservation to release.
type itemRun struct {
	item         *queueItem
	notification *notification
	resourceID   string
	channel      courier.Channel
	token        string
	reservation  string
	claimedOn    time.Time
	logs         []*courier.ChannelLog
}

func (r *itemRun) addLog(log *courier.ChannelLog) {
	if log != nil {
		r.logs = append(r.logs, log)
	}
}

// startWorkers starts the inbound worker loops, which stop when the server does
func (h *handler) startWorkers() {
	wg := h.Server().WaitGroup()
	for i := 0; i < inboundWorkersPerInstance; i++ {
		wg.Add(1)
		go h.workerLoop(i)
	}
}

// workerLoop processes due items until the server stops. Loop 0 also samples the pending gauge, so each instance
// reports it once.
func (h *handler) workerLoop(index int) {
	defer h.Server().WaitGroup().Done()

	stop := h.Server().StopChan()
	log := logrus.WithFields(logrus.Fields{"comp": logComponent, "worker": index})
	var nextGaugeSample time.Time

	for {
		select {
		case <-stop:
			return
		default:
		}

		if index == 0 && !time.Now().Before(nextGaugeSample) {
			if count, err := h.queue.pendingCount(); err != nil {
				log.WithError(err).Error("error counting inbound items")
			} else {
				setPendingGauge(float64(count))
			}
			nextGaugeSample = time.Now().Add(pendingGaugeInterval)
		}

		processed, err := h.processNext(context.Background(), time.Now())
		if err != nil {
			log.WithError(err).Error("error claiming inbound item")
		}
		if err != nil || !processed {
			select {
			case <-stop:
				return
			case <-time.After(emptyQueuePollInterval):
			}
		}
	}
}

// processNext claims one due item, processes it and finishes it. It returns false when nothing was due.
func (h *handler) processNext(ctx context.Context, now time.Time) (bool, error) {
	claimedOn := time.Now()
	item, status, err := h.queue.claim(now)
	if err != nil {
		return false, err
	}

	switch status {
	case claimNone:
		return false, nil
	case claimMissing:
		itemLog(item, nil).WithField("reason", reasonItemMissing).Warn("inbound item missing")
		return true, nil
	case claimUnknownVersion:
		itemLog(item, nil).WithField("reason", reasonUnknownVersion).Error("inbound item has an unknown envelope version")
		return true, nil
	case claimDead:
		h.report(item, itemResult{outcome: outcomeDeadLetter, reason: reasonAttemptsExhausted}, claimedOn)
		return true, nil
	}

	result := h.processItem(ctx, item, now)
	result = h.finish(item, result, now)
	h.writeChannelLogs(item, result)
	h.report(item, result, claimedOn)
	return true, nil
}

// processItem runs the pipeline under the item timeout. A panic is a retry, and every outcome other than a write
// releases the reservation, so a later notification for the same resource can still enter.
func (h *handler) processItem(ctx context.Context, item *queueItem, now time.Time) (result itemResult) {
	ctx, cancel := context.WithTimeout(ctx, itemProcessingTimeout)
	defer cancel()

	run := &itemRun{item: item, claimedOn: time.Now()}
	defer func() {
		if recovered := recover(); recovered != nil {
			result = retried(reasonPanic, fmt.Errorf("panic: %v", recovered))
		}
		if run.reservation != "" && result.outcome != outcomeWritten {
			h.releaseReservation(run)
		}
		result.channel = run.channel
		result.logs = run.logs
	}()

	return h.runPipeline(ctx, run, now)
}

func (h *handler) runPipeline(ctx context.Context, run *itemRun, now time.Time) itemResult {
	n, err := parseNotification([]byte(run.item.Body))
	if err != nil {
		return discarded(reasonInvalidPayload)
	}
	resourceID, valid := n.resourceID()
	if !valid {
		return discarded(reasonInvalidPayload)
	}
	run.notification, run.resourceID = n, resourceID

	channel, err := h.Backend().GetChannelByAddress(ctx, channelType, courier.ChannelAddress(n.UserID))
	if errors.Is(err, courier.ErrChannelNotFound) || errors.Is(err, courier.ErrChannelWrongType) {
		return discarded(reasonChannelNotFound)
	}
	if err != nil {
		return retried(reasonChannelLookupFailed, err)
	}
	run.channel = channel

	if status := channel.StringConfigForKey(configOAuthStatus, ""); status != oauthStatusActive {
		return discarded(oauthStatusReason(status))
	}
	if n.Topic == topicMessages && !channel.BoolConfigForKey(configPostSaleEnabled, false) {
		return discarded(reasonPostSaleDisabled)
	}
	if n.Topic == topicQuestions && !channel.BoolConfigForKey(configPreSaleEnabled, false) {
		return discarded(reasonPreSaleDisabled)
	}

	if result, reserved := h.reserveResource(run); !reserved {
		return result
	}

	token, reason, err := checkToken(channel, now)
	if reason != "" {
		return retried(reason, err)
	}
	run.token = token

	if n.Topic == topicQuestions {
		return h.processPreSale(ctx, run, now)
	}
	return h.processPostSale(ctx, run, now)
}

func oauthStatusReason(status string) string {
	if status == "" {
		return reasonOAuthStatusMissing
	}
	return reasonOAuthStatusPrefix + status
}

func (h *handler) reserveResource(run *itemRun) (itemResult, bool) {
	key := reservationKey(run.channel.UUID(), run.notification.Topic, run.resourceID)

	conn := h.queue.pool.Get()
	defer conn.Close()

	result, err := reserve(conn, key, run.item.ID, run.item.Lease)
	if err != nil {
		return retried(reasonReservationFailed, err), false
	}
	switch result {
	case reserveDone:
		return discarded(reasonDuplicate), false
	case reserveBusy:
		return retriedAfter(reasonBusy, reservationBusyRetryDelay), false
	}
	run.reservation = key
	return itemResult{}, true
}

func (h *handler) releaseReservation(run *itemRun) {
	conn := h.queue.pool.Get()
	defer conn.Close()

	if _, err := release(conn, run.reservation, run.item.ID, run.item.Lease); err != nil {
		itemLog(run.item, run.channel).WithField("reason", reasonReleaseFailed).WithError(err).Warn("reservation not released")
	}
}

// checkToken returns the access token, or the retry reason when it is missing, unparseable or about to expire.
// Courier never refreshes the token.
func checkToken(channel courier.Channel, now time.Time) (string, string, error) {
	token := channel.StringConfigForKey(configAccessToken, "")
	if token == "" {
		return "", reasonConfigInvalid, errEmptyAccessToken
	}
	expiresAt, err := time.Parse(time.RFC3339, channel.StringConfigForKey(configExpiresAt, ""))
	if err != nil {
		return "", reasonConfigInvalid, errInvalidExpiresAt
	}
	if !now.Add(tokenExpirySafetyMargin).Before(expiresAt) {
		return "", reasonTokenExpired, nil
	}
	return token, "", nil
}

// finish completes or reschedules the item, or moves it to the dead-letter list once its attempts are exhausted
func (h *handler) finish(item *queueItem, result itemResult, now time.Time) itemResult {
	var err error
	if result.outcome == outcomeRetry {
		if item.Attempts >= maxItemAttempts {
			result.outcome = outcomeDeadLetter
			err = h.queue.deadLetter(item, result.reason, now)
		} else {
			delay := result.delay
			if delay == 0 {
				delay = retryDelay(item.Attempts, rand.Float64())
			}
			err = h.queue.reschedule(item, now.Add(delay))
		}
	} else {
		err = h.queue.complete(item)
	}

	if err == errLeaseLost {
		itemLog(item, result.channel).WithField("reason", reasonLeaseLost).Warn("inbound item lease lost")
	} else if err != nil {
		itemLog(item, result.channel).WithField("reason", reasonFinishFailed).WithError(err).Error("inbound item not finished")
	}
	return result
}

// writeChannelLogs writes the ML call logs once the channel is known, with the message ID when one was written
func (h *handler) writeChannelLogs(item *queueItem, result itemResult) {
	if result.channel == nil || len(result.logs) == 0 {
		return
	}
	if result.msg != nil {
		for _, log := range result.logs {
			log.MsgID = result.msg.ID()
		}
	}
	if err := h.Backend().WriteChannelLogs(context.Background(), result.logs); err != nil {
		itemLog(item, result.channel).WithError(err).Warn("channel logs not written")
	}
}

// report logs the one entry of the item and counts its outcome
func (h *handler) report(item *queueItem, result itemResult, claimedOn time.Time) {
	metrics.IncMLInboundOutcome(result.outcome)

	log := itemLog(item, result.channel).WithFields(logrus.Fields{
		"outcome":    result.outcome,
		"reason":     result.reason,
		"elapsed_ms": float64(time.Since(claimedOn)) / float64(time.Millisecond),
	})
	if result.err != nil {
		log = log.WithError(result.err)
	}

	switch {
	case result.outcome == outcomeWritten:
		log.WithFields(logrus.Fields{
			"msg_uuid":        result.msg.UUID(),
			"msg_id":          result.msg.ID(),
			"msg_attachments": result.msg.Attachments(),
		}).Info("msg received")
	case result.outcome == outcomeDiscarded:
		log.Info("inbound item discarded")
	case result.outcome == outcomeRetry && result.reason != reasonConfigInvalid:
		log.Warn("inbound item will be retried")
	case result.outcome == outcomeRetry:
		log.Error("inbound item will be retried")
	case result.outcome == outcomeDropped:
		log.Error("inbound item dropped")
	default:
		log.Error("inbound item moved to the dead-letter list")
	}
}

// itemLog carries the fields that correlate an item across attempts; none of them is personal data
func itemLog(item *queueItem, channel courier.Channel) *logrus.Entry {
	fields := logrus.Fields{"comp": logComponent, "item_id": item.ID, "attempts": item.Attempts}
	if n, err := parseNotification([]byte(item.Body)); err == nil {
		fields["topic"] = n.Topic
		fields["ml_user_id"] = n.UserID
		if resourceID, valid := n.resourceID(); valid {
			fields["ml_resource"] = resourceID
		}
	}
	if channel != nil {
		fields["channel_uuid"] = channel.UUID().String()
	}
	return logrus.WithFields(fields)
}

// fetchResource reads one ML resource, keeps its channel log and maps its status; ok is false when the pipeline
// must stop with the returned result
func (h *handler) fetchResource(ctx context.Context, run *itemRun, path string, query url.Values) (*utils.RequestResponse, itemResult, bool) {
	rr, log, status, err := h.fetch(ctx, run.channel, run.token, path, query)
	run.addLog(log)

	statusCode := 0
	if rr != nil {
		statusCode = rr.StatusCode
	}

	switch status {
	case fetchOK:
		return rr, itemResult{}, true
	case fetchNotFound:
		return rr, discarded(reasonResourceNotFound), false
	case fetchRejected:
		return rr, dropped(fmt.Sprintf(reasonProviderRejectedFmt, statusCode), err), false
	}
	if statusCode == 0 {
		return rr, retried(reasonProviderUnreachable, err), false
	}
	return rr, retried(fmt.Sprintf(reasonProviderStatusFmt, statusCode), err), false
}

// mlMetadata is metadata.ml (contracts/metadata-ml.schema.json): every key is always written, nil as null
type mlMetadata struct {
	Kind                  string   `json:"kind"`
	MessageID             *string  `json:"message_id"`
	PackID                *string  `json:"pack_id"`
	OrderIDs              []string `json:"order_ids"`
	BuyerID               string   `json:"buyer_id"`
	Nickname              *string  `json:"nickname"`
	SellerID              string   `json:"seller_id"`
	SiteID                *string  `json:"site_id"`
	ConversationStatus    *string  `json:"conversation_status"`
	ConversationSubstatus *string  `json:"conversation_substatus"`
	ItemID                *string  `json:"item_id"`
	QuestionID            *string  `json:"question_id"`
}

// inboundMsg is what a topic resolved for the message to write
type inboundMsg struct {
	urn         urns.URN
	text        string
	externalID  string
	receivedOn  time.Time
	contactName string
	attachments []string
	metadata    mlMetadata
}

// writeInbound writes the message once: the pre-write check on the external ID covers a previous attempt that
// wrote but could not confirm, and the reservation is confirmed only after the write
func (h *handler) writeInbound(ctx context.Context, run *itemRun, in inboundMsg) itemResult {
	_, err := h.Backend().LookupMsgByExternalID(ctx, run.channel, in.externalID)
	if err == nil {
		h.confirmReservation(run)
		return discarded(reasonDuplicate)
	}
	if !errors.Is(err, courier.ErrMsgNotFound) {
		return retried(reasonLookupFailed, err)
	}

	if in.metadata.OrderIDs == nil {
		in.metadata.OrderIDs = []string{}
	}
	metadata, err := json.Marshal(struct {
		ML mlMetadata `json:"ml"`
	}{in.metadata})
	if err != nil {
		return dropped(reasonProviderInvalidBody, err)
	}

	msg := h.Backend().NewIncomingMsg(run.channel, in.urn, in.text).
		WithExternalID(in.externalID).
		WithReceivedOn(in.receivedOn).
		WithMetadata(metadata)
	if in.contactName != "" {
		msg.WithContactName(in.contactName)
	}
	for _, attachment := range in.attachments {
		msg.WithAttachment(attachment)
	}

	if err := h.Backend().WriteMsg(ctx, msg); err != nil {
		return retried(reasonWriteFailed, err)
	}

	h.confirmReservation(run)

	elapsed := time.Since(run.claimedOn)
	run.addLog(courier.NewChannelLog(receivedLogDescription, run.channel, msg.ID(), http.MethodPost, receivePath,
		http.StatusOK, run.item.Body, "", elapsed, nil))

	librato.Gauge(fmt.Sprintf(libratoMsgReceiveFormat, run.channel.ChannelType()), elapsed.Seconds())
	metrics.SetMsgReceiveByType(run.channel.ChannelType().String(), float64(elapsed)/float64(time.Millisecond))
	metrics.SetMsgReceiveByUUID(run.channel.UUID().UUID, float64(elapsed)/float64(time.Millisecond))

	if err := courier.HandleReceivedMsgBilling(h.Server(), msg); err != nil {
		itemLog(run.item, run.channel).WithError(err).Warn("billing message not sent")
	}

	return itemResult{outcome: outcomeWritten, msg: msg}
}

// confirmReservation marks the resource as written. A failed confirm is only logged: the pre-write check keeps a
// redelivery from writing twice.
func (h *handler) confirmReservation(run *itemRun) {
	conn := h.queue.pool.Get()
	defer conn.Close()

	confirmed, err := confirm(conn, run.reservation, run.item.ID, run.item.Lease)
	if err != nil || !confirmed {
		log := itemLog(run.item, run.channel).WithField("reason", reasonConfirmFailed)
		if err != nil {
			log = log.WithError(err)
		}
		log.Warn("reservation not confirmed")
	}
	run.reservation = ""
}

// parseReceivedOn is the ML timestamp when it parses, else now
func parseReceivedOn(value string, now time.Time) time.Time {
	if receivedOn, err := time.Parse(time.RFC3339, value); err == nil {
		return receivedOn.UTC()
	}
	return now.UTC()
}

// nullable is nil for an empty value, so it is written as null
func nullable(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func decodeJSON(body []byte, v interface{}) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	return decoder.Decode(v)
}
