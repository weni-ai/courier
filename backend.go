package courier

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/gocommon/urns"
)

// BackendConstructorFunc defines a function to create a particular backend type
type BackendConstructorFunc func(*Config) Backend

// Backend represents the part of Courier that deals with looking up and writing channels and results
type Backend interface {
	// Start starts the backend and opens any db connections it needs
	Start() error

	// Stop stops any backend processes
	Stop() error

	// Cleanup closes any active connections to databases
	Cleanup() error

	// GetChannel returns the channel with the passed in type and UUID
	GetChannel(context.Context, ChannelType, ChannelUUID) (Channel, error)

	// GetChannelByAddress returns the channel with the passed in type and address
	GetChannelByAddress(context.Context, ChannelType, ChannelAddress) (Channel, error)

	// GetChannelsByType returns active channels with the passed in type.
	GetChannelsByType(context.Context, ChannelType) ([]Channel, error)

	// GetChannelByAddressWithRouterToken returns the channel with the passed in type and address and a value from config by key
	GetChannelByAddressWithRouterToken(context.Context, ChannelType, ChannelAddress, string) (Channel, error)

	// GetContact returns (or creates) the contact for the passed in channel and URN
	GetContact(context context.Context, channel Channel, urn urns.URN, auth string, name string) (Contact, error)

	// FindContact looks up a contact by URN without creating one. Returns ErrContactNotFound if none exists.
	FindContact(context context.Context, channel Channel, urn urns.URN) (Contact, error)

	// GetContactFieldValue returns the current text value for a contact field key, or empty if unset.
	GetContactFieldValue(context.Context, Channel, Contact, string) (string, error)

	// IsEmailMailboxBlocked reports whether any active contact in the channel's
	// org is blocked for the given real mailbox address — either the exact
	// mailto: URN or any synthetic +wt-<8hex> thread variant derived from it.
	// Used by the email handler so blocking one virtual contact stops all
	// future inbound from that mailbox.
	IsEmailMailboxBlocked(context context.Context, channel Channel, address string) (bool, error)

	// AddURNtoContact adds a URN to the passed in contact
	AddURNtoContact(context context.Context, channel Channel, contact Contact, urn urns.URN) (urns.URN, error)

	// RemoveURNFromcontact removes a URN from the passed in contact
	RemoveURNfromContact(context context.Context, channel Channel, contact Contact, urn urns.URN) (urns.URN, error)

	// ReplaceWhatsAppBSUIDOnContact removes existing WhatsApp BSUID URNs in the same category
	// as newURN (regular or parent) on the contact and associates newURN with it.
	ReplaceWhatsAppBSUIDOnContact(context context.Context, channel Channel, contact Contact, newURN urns.URN) (urns.URN, error)

	// DeleteMsgWithExternalID delete a message we receive an event that it should be deleted
	DeleteMsgWithExternalID(ctx context.Context, channel Channel, externalID string) error

	// NewIncomingMsg creates a new message from the given params
	NewIncomingMsg(channel Channel, urn urns.URN, text string) Msg

	// WriteMsg writes the passed in message to our backend
	WriteMsg(context.Context, Msg) error

	// WriteSellerEcho inserts an outgoing message at status sent and queues
	// seller_msg_event. The bool is true when this call created the contact.
	// The message is not pushed onto the send queue and is not a msg_event.
	WriteSellerEcho(ctx context.Context, channel Channel, urn urns.URN, text string, attachments []string, externalID string, sentOn time.Time) (Msg, bool, error)

	// WriteIGDMHandoff inserts an incoming message and queues ig_dm_handoff.
	// The bool is true when this call created the contact. The message is not
	// a msg_event and is not pushed onto the send queue. An already-written
	// msg (CheckExternalIDSeen) is a no-op.
	WriteIGDMHandoff(ctx context.Context, msg Msg, trigger string, extra map[string]interface{}) (Msg, bool, error)

	// NewMsgStatusForID creates a new Status object for the given message id
	NewMsgStatusForID(Channel, MsgID, MsgStatusValue) MsgStatus

	// NewMsgStatusForExternalID creates a new Status object for the given external id
	NewMsgStatusForExternalID(Channel, string, MsgStatusValue) MsgStatus

	// WriteMsgStatus writes the passed in status update to our backend
	WriteMsgStatus(context.Context, MsgStatus) error

	// NewChannelEvent creates a new channel event for the given channel and event type
	NewChannelEvent(Channel, ChannelEventType, urns.URN) ChannelEvent

	// WriteChannelEvent writes the passed in channel even returning any error
	WriteChannelEvent(context.Context, ChannelEvent) error

	// WriteChannelLogs writes the passed in channel logs to our backend
	WriteChannelLogs(context.Context, []*ChannelLog) error

	// WriteContactLastSeen writes the passed in contact last seen to our backend
	WriteContactLastSeen(context.Context, Msg, time.Time) error

	// WriteCtwaToDB writes the passed in ctwa event to our backend
	WriteCtwaToDB(context.Context, CtwaEvent) error

	// QueueTemplateLastDispatch enqueues a template last dispatch record for async persistence
	QueueTemplateLastDispatch(context.Context, Msg, TemplateLastDispatchData, time.Time)

	// WriteWAConversationHandover writes the passed in WA conversation handover to our backend
	WriteWAConversationHandover(context.Context, WAConversationHandoverEvent) error

	// HasPendingWAConversationHandover returns whether an unconsumed wa_conversation_handover row with
	// non-empty context exists for the channel and URN. It never creates a contact.
	HasPendingWAConversationHandover(context.Context, ChannelUUID, urns.URN) (bool, error)

	// RefreshWACRoutingEnabled reads wa_conversation_routing_enabled for the channel directly from the
	// database, bypassing the local channel caches. When the value is false it evicts the channel from
	// those caches so later lookups reload it. An unknown or inactive channel returns false and no error.
	RefreshWACRoutingEnabled(ctx context.Context, channel Channel) (bool, error)

	// DeletePendingWAConversationHandovers deletes the channel's wa_conversation_handover rows that
	// have not been consumed, in bounded batches, and returns how many were deleted.
	DeletePendingWAConversationHandovers(ctx context.Context, channelUUID ChannelUUID) (int64, error)

	// PopNextOutgoingMsg returns the next message that needs to be sent, callers should call MarkOutgoingMsgComplete with the
	// returned message when they have dealt with the message (regardless of whether it was sent or not)
	PopNextOutgoingMsg(context.Context) (Msg, error)

	// WasMsgSent returns whether the backend thinks the passed in message was already sent. This can be used in cases where
	// a backend wants to implement a failsafe against double sending messages (say if they were double queued)
	WasMsgSent(context.Context, MsgID) (bool, error)

	// ClearMsgSent clears any internal status that a message was previously sent. This can be used in the case where
	// a message is being forced in being resent by a user
	ClearMsgSent(context.Context, MsgID) error

	// IsMsgLoop returns whether the passed in message is part of a message loop, possibly with another bot. Backends should
	// implement their own logic to implement this.
	IsMsgLoop(ctx context.Context, msg Msg) (bool, error)

	// MarkOutgoingMsgComplete marks the passed in message as having been processed. Note this should be called even in the case
	// of errors during sending as it will manage the number of active workers per channel. The optional status parameter can be
	// used to determine any sort of deduping of msg sends
	MarkOutgoingMsgComplete(context.Context, Msg, MsgStatus)

	// Check if external ID has been seen in a period
	CheckExternalIDSeen(Msg) Msg

	// Mark a external ID as seen for a period
	WriteExternalIDSeen(Msg)

	// Health returns a string describing any health problems the backend has, or empty string if all is well
	Health() string

	// Status returns a string describing the current status, this can detail queue sizes or other attributes
	Status() string

	// Heartbeat is called every minute, it can be used by backends to log status to a dashboard such as librato
	Heartbeat() error

	// RedisPool returns the redisPool for this backend
	RedisPool() *redis.Pool

	GetRunEventsByMsgUUIDFromDB(context.Context, string) ([]RunEvent, error)

	GetMessage(context.Context, string) (Msg, error)

	// LookupMsgByExternalID returns the most recent message on the passed in
	// channel that has the given external_id, used by handlers (e.g. email) to
	// resolve the thread parent at send time. Returns a non-nil error when no
	// match exists; callers should treat any non-nil error as "no parent" and
	// fall back gracefully.
	LookupMsgByExternalID(context.Context, Channel, string) (Msg, error)

	// LookupContactURNByExternalID returns the contact URN of the most recent
	// message on the channel with the given external_id. A missing message
	// returns NilURN and a nil error. A non-nil error means the lookup failed.
	LookupContactURNByExternalID(context.Context, Channel, string) (urns.URN, error)

	// LookupMsgByID returns the message with the given Temba id. Used by the
	// email handler when response_to_id is set but response_to_external_id is not.
	LookupMsgByID(context.Context, MsgID) (Msg, error)

	// LookupLastMsgWithExternalID returns the most recent visible message on the
	// channel for the contact URN that carries a non-empty external_id. Used by the
	// email handler to thread replies when mailroom did not set response_to_external_id.
	LookupLastMsgWithExternalID(context.Context, Channel, urns.URN) (Msg, error)

	// LookupLastMsgByContactURN returns the latest visible message on the channel
	// for the contact URN whose metadata carries an email "cc" list, including
	// rows with an empty external_id. Rows without a list (such as the reply being
	// sent) are skipped. A missing row returns ErrMsgNotFound. Any other error
	// means the read failed.
	LookupLastMsgByContactURN(context.Context, Channel, urns.URN) (Msg, error)

	UpdateChannelConfig(context.Context, Channel, map[string]interface{}) error

	UpdateChannelConfigByWabaID(context.Context, string, map[string]interface{}) error

	GetProjectUUIDFromChannelUUID(context.Context, ChannelUUID) (string, error)

	// SignAttachmentURL returns a presigned URL for attachments stored in our S3 buckets, other URLs are returned unchanged
	SignAttachmentURL(context.Context, string) (string, error)
}

// NewBackend creates the type of backend passed in
func NewBackend(config *Config) (Backend, error) {
	backendFunc, found := registeredBackends[strings.ToLower(config.Backend)]
	if !found {
		return nil, fmt.Errorf("no such backend type: '%s'", config.Backend)
	}
	return backendFunc(config), nil
}

// RegisterBackend adds a new backend, called by individual backends in their init() func
func RegisterBackend(backendType string, constructorFunc BackendConstructorFunc) {
	registeredBackends[strings.ToLower(backendType)] = constructorFunc
}

var registeredBackends = make(map[string]BackendConstructorFunc)
