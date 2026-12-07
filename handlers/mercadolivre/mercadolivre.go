package mercadolivre

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/sirupsen/logrus"
)

const (
	channelType = courier.ChannelType("ML")
	channelName = "Mercado Livre"

	receiveAction = "receive"
	receivePath   = "/c/ml/" + receiveAction

	maxNotificationBodyBytes = 16 * 1024

	enqueueRedisTimeout = 200 * time.Millisecond
	workerRedisTimeout  = 2 * time.Second

	inboundWorkersPerInstance = 4
	emptyQueuePollInterval    = time.Second
	pendingGaugeInterval      = time.Minute

	itemProcessingTimeout = 90 * time.Second
	mlRequestTimeout      = 10 * time.Second
	itemLeaseDuration     = 120 * time.Second

	reservationLeaseDuration  = 3 * time.Minute
	reservationDoneTTL        = 72 * time.Hour
	reservationBusyRetryDelay = 15 * time.Second

	maxItemAttempts  = 12
	retryBaseBackoff = 5 * time.Second
	retryMaxBackoff  = 30 * time.Minute

	tokenExpirySafetyMargin = 2 * time.Minute
	redactedHeaderValue     = "[REDACTED]"
	envelopeVersion         = 1
)

// tests lower these to exercise the caps
var (
	maxPendingItems     = 100000
	deadLetterMaxLength = 10000
)

const (
	configAccessToken     = "access_token"
	configExpiresAt       = "expires_at"
	configOAuthStatus     = "oauth_status"
	configPostSaleEnabled = "post_sale_enabled"
	configPreSaleEnabled  = "pre_sale_enabled"

	oauthStatusActive = "active"

	sendErrorLogDescription = "Sending Error"

	logComponent = "mercadolivre"

	responseAccepted           = "Accepted"
	responseQueued             = "queued"
	responseError              = "Error"
	responseServiceUnavailable = "service unavailable"

	reasonAppIDUnset          = "app_id_unset"
	reasonQueueFull           = "queue_full"
	reasonEnqueueFailed       = "enqueue_failed"
	reasonApplicationMismatch = "application_mismatch"
	reasonTopicOutOfScope     = "topic_out_of_scope"
	reasonActionNotCreated    = "action_not_created"
	reasonInvalidResource     = "invalid_resource"
)

// ignoredDetails is the response detail of each reason the webhook ignores a notification for
var ignoredDetails = map[string]string{
	reasonApplicationMismatch: "application mismatch",
	reasonTopicOutOfScope:     "topic out of scope",
	reasonActionNotCreated:    "action not created",
	reasonInvalidResource:     "invalid resource",
}

var errSendNotSupported = errors.New("sending is not supported for Mercado Livre channels")

type handler struct {
	handlers.BaseHandler

	workersEnabled bool
	queue          *inboundQueue
}

func newHandler() courier.ChannelHandler {
	return &handler{
		BaseHandler:    handlers.NewBaseHandlerWithParams(channelType, channelName, false),
		workersEnabled: true,
	}
}

func init() {
	courier.RegisterHandler(newHandler())
}

// Initialize is called by the engine once everything is loaded. Workers start only when the app ID is set, so
// environments without Mercado Livre do not poll Redis.
func (h *handler) Initialize(s courier.Server) error {
	h.SetServer(s)
	h.queue = &inboundQueue{pool: s.Backend().RedisPool()}
	s.AddHandlerRoute(h, http.MethodPost, receiveAction, h.receive)

	if h.workersEnabled && s.Config().MercadolivreAppID != "" {
		h.startWorkers()
	}
	return nil
}

// GetChannel only validates the notification: the channel is resolved by the worker, outside the request
func (h *handler) GetChannel(ctx context.Context, r *http.Request) (courier.Channel, error) {
	body, err := handlers.ReadBody(r, maxNotificationBodyBytes+1)
	if err != nil {
		return nil, err
	}
	if len(body) > maxNotificationBodyBytes {
		return nil, errBodyTooLarge
	}
	if _, err := parseNotification(body); err != nil {
		return nil, err
	}
	return nil, nil
}

// receive answers ML within its deadline: it filters the notification and enqueues it, with no ML call and no
// database query. It always writes its own response and never returns an error, since there is no channel.
func (h *handler) receive(ctx context.Context, channel courier.Channel, w http.ResponseWriter, r *http.Request) ([]courier.Event, error) {
	appID := h.Server().Config().MercadolivreAppID
	if appID == "" {
		h.writeUnavailable(ctx, w, reasonAppIDUnset, nil)
		return nil, nil
	}

	body, err := handlers.ReadBody(r, maxNotificationBodyBytes+1)
	if err != nil {
		courier.WriteError(ctx, w, r, err)
		return nil, nil
	}
	n, err := parseNotification(body)
	if err != nil {
		courier.WriteError(ctx, w, r, err)
		return nil, nil
	}

	if reason := ignoreReason(n, appID); reason != "" {
		courier.LogRequestIgnored(r, nil, reason)
		courier.WriteIgnored(ctx, w, r, ignoredDetails[reason])
		return nil, nil
	}

	if _, err := h.queue.enqueue(body, time.Now()); err != nil {
		reason := reasonEnqueueFailed
		if err == errQueueFull {
			reason = reasonQueueFull
		}
		h.writeUnavailable(ctx, w, reason, err)
		return nil, nil
	}

	courier.WriteDataResponse(ctx, w, http.StatusOK, responseAccepted, []interface{}{courier.NewInfoData(responseQueued)})
	return nil, nil
}

// ignoreReason applies the filters that need nothing but the notification itself
func ignoreReason(n *notification, appID string) string {
	if n.ApplicationID != appID {
		return reasonApplicationMismatch
	}
	if n.Topic != topicMessages && n.Topic != topicQuestions {
		return reasonTopicOutOfScope
	}
	if n.Topic == topicMessages && !n.hasAction(actionCreated) {
		return reasonActionNotCreated
	}
	if _, valid := n.resourceID(); !valid {
		return reasonInvalidResource
	}
	return ""
}

// writeUnavailable answers 503 so ML redelivers; the reason is logged, never returned
func (h *handler) writeUnavailable(ctx context.Context, w http.ResponseWriter, reason string, err error) {
	log := logrus.WithField("comp", logComponent).WithField("reason", reason)
	if err != nil {
		log = log.WithError(err)
	}
	log.Error("notification not accepted")

	courier.WriteDataResponse(ctx, w, http.StatusServiceUnavailable, responseError, []interface{}{courier.NewErrorData(responseServiceUnavailable)})
}

// SendMsg fails every message: outbound post-sale messages and pre-sale answers are not supported yet
func (h *handler) SendMsg(ctx context.Context, msg courier.Msg) (courier.MsgStatus, error) {
	status := h.Backend().NewMsgStatusForID(msg.Channel(), msg.ID(), courier.MsgFailed)
	status.AddLog(courier.NewChannelLogFromError(sendErrorLogDescription, msg.Channel(), msg.ID(), 0, errSendNotSupported))
	return status, nil
}
