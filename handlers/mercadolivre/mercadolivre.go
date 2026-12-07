package mercadolivre

import (
	"context"
	"errors"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
)

const (
	channelType = courier.ChannelType("ML")
	channelName = "Mercado Livre"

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
)

var errSendNotSupported = errors.New("sending is not supported for Mercado Livre channels")

type handler struct {
	handlers.BaseHandler

	workersEnabled bool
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

// Initialize is called by the engine once everything is loaded
func (h *handler) Initialize(s courier.Server) error {
	h.SetServer(s)
	return nil
}

// SendMsg fails every message: outbound post-sale messages and pre-sale answers are not supported yet
func (h *handler) SendMsg(ctx context.Context, msg courier.Msg) (courier.MsgStatus, error) {
	status := h.Backend().NewMsgStatusForID(msg.Channel(), msg.ID(), courier.MsgFailed)
	status.AddLog(courier.NewChannelLogFromError(sendErrorLogDescription, msg.Channel(), msg.ID(), 0, errSendNotSupported))
	return status, nil
}
