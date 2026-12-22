package courier

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/buger/jsonparser"
	"github.com/nyaruka/gocommon/urns"
	"github.com/nyaruka/gocommon/uuids"

	"github.com/gomodule/redigo/redis"
	_ "github.com/lib/pq" // postgres driver
)

// envOr returns the value of the environment variable key, or fallback if not set.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

//-----------------------------------------------------------------------------
// Mock backend implementation
//-----------------------------------------------------------------------------

// MockBackend is a mocked version of a backend which doesn't require a real database or cache
type MockBackend struct {
	channels                map[ChannelUUID]Channel
	channelsByAddress       map[ChannelAddress]Channel
	contacts                map[urns.URN]Contact
	queueMsgs               []Msg
	errorOnQueue            bool
	errorOnWAHandover       bool
	errorOnSellerEchoWrite  bool
	errorOnSellerEchoQueue  bool
	sellerEchoes            []SellerEcho
	errorOnIGDMHandoffWrite bool
	errorOnIGDMHandoffQueue bool
	igDMHandoffs            []IGDMHandoff
	msgLoop                 bool
	backendCalls            []string

	// pendingWAHandovers mirrors unconsumed wa_conversation_handover rows with non-empty context,
	// keyed "<channelUUID>|<urnIdentity>".
	pendingWAHandovers    map[string]bool
	errorOnWAPendingCheck bool
	waPendingCheckCalls   int

	// wacRoutingFresh overrides what RefreshWACRoutingEnabled returns per channel; without an override it
	// returns the channel's config value.
	wacRoutingFresh        map[ChannelUUID]bool
	errorOnWACRoutingRead  bool
	wacRoutingReadCalls    int
	errorOnWAPendingDelete bool

	mutex            sync.RWMutex
	outgoingMsgs     []Msg
	msgStatuses      []MsgStatus
	channelEvents    []ChannelEvent
	channelLogs      []*ChannelLog
	contactLastSeens []Contact
	lastContactName  string

	sentMsgs  map[MsgID]bool
	redisPool *redis.Pool

	seenExternalIDs []string

	// msgsByExternalID is seeded by tests to back LookupMsgByExternalID; keyed
	// as "<channelUUID>|<externalID>".
	msgsByExternalID map[string]Msg

	// msgsByID is seeded by tests to back LookupMsgByID.
	msgsByID map[MsgID]Msg

	// lastMsgByChannelURN is seeded by tests to back LookupLastMsgWithExternalID;
	// keyed as "<channelUUID>|<urnIdentity>".
	lastMsgByChannelURN map[string]Msg

	// lastMsgByContactURN is seeded by tests to back LookupLastMsgByContactURN.
	// Unlike lastMsgByChannelURN it accepts a message with an empty external_id.
	lastMsgByContactURN map[string]Msg

	// lastMsgByContactURNErr, when set for a channel + URN, is returned by
	// LookupLastMsgByContactURN before the seeded message is considered.
	lastMsgByContactURNErr map[string]error

	// blockedEmailMailboxes is seeded by tests to back IsEmailMailboxBlocked;
	// keyed by lowercased real mailbox address (no mailto: prefix).
	blockedEmailMailboxes map[string]bool

	// contactFieldValues tracks contact field values for GetContactFieldValue in tests.
	contactFieldValues map[urns.URN]map[string]string
	templateLastDispatches []templateLastDispatchCall

	ctwaEvents []CtwaEvent

	waHandoverEvents []WAConversationHandoverEvent

	// updateChannelConfigByWabaIDErrors is seeded by tests so
	// UpdateChannelConfigByWabaID fails for specific waba IDs.
	updateChannelConfigByWabaIDErrors map[string]error

	// updatedWabaIDs records every waba ID passed to UpdateChannelConfigByWabaID.
	updatedWabaIDs []string

	// attachmentURLSigner is seeded by tests to back SignAttachmentURL, when
	// nil URLs are returned unchanged.
	attachmentURLSigner func(string) (string, error)
}

type templateLastDispatchCall struct {
	msg     Msg
	data    TemplateLastDispatchData
	firedOn time.Time
}

// NewMockBackend returns a new mock backend suitable for testing
func NewMockBackend() *MockBackend {
	redisPool := &redis.Pool{
		Wait:        true,              // makes callers wait for a connection
		MaxActive:   5,                 // only open this many concurrent connections at once
		MaxIdle:     2,                 // only keep up to 2 idle
		IdleTimeout: 240 * time.Second, // how long to wait before reaping a connection
		Dial: func() (redis.Conn, error) {
			conn, err := redis.Dial("tcp", envOr("REDIS_HOST", "localhost")+":6379")
			if err != nil {
				return nil, err
			}
			_, err = conn.Do("SELECT", 0)
			return conn, err
		},
	}
	conn := redisPool.Get()
	defer conn.Close()

	_, err := conn.Do("FLUSHDB")
	if err != nil {
		log.Fatal(err)
	}

	return &MockBackend{
		channels:               make(map[ChannelUUID]Channel),
		channelsByAddress:      make(map[ChannelAddress]Channel),
		contacts:               make(map[urns.URN]Contact),
		sentMsgs:               make(map[MsgID]bool),
		redisPool:              redisPool,
		msgsByExternalID:       make(map[string]Msg),
		msgsByID:               make(map[MsgID]Msg),
		lastMsgByChannelURN:    make(map[string]Msg),
		lastMsgByContactURN:    make(map[string]Msg),
		lastMsgByContactURNErr: make(map[string]error),
		blockedEmailMailboxes:  make(map[string]bool),
	}
}

// AddMsgByExternalID seeds a parent message keyed by its channel + external_id
// so tests can exercise LookupMsgByExternalID.
func (mb *MockBackend) AddMsgByExternalID(msg Msg) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	if msg == nil || msg.Channel() == nil || msg.ExternalID() == "" {
		return
	}
	key := fmt.Sprintf("%s|%s", msg.Channel().UUID(), msg.ExternalID())
	mb.msgsByExternalID[key] = msg
}

// AddMsgByID seeds a parent message keyed by its Temba id.
func (mb *MockBackend) AddMsgByID(msg Msg) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	if msg == nil || msg.ID() == NilMsgID {
		return
	}
	mb.msgsByID[msg.ID()] = msg
}

// AddLastMsgForContact seeds the latest message for a channel + contact URN pair.
func (mb *MockBackend) AddLastMsgForContact(msg Msg) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	if msg == nil || msg.Channel() == nil || msg.URN() == urns.NilURN || msg.ExternalID() == "" {
		return
	}
	key := fmt.Sprintf("%s|%s", msg.Channel().UUID(), msg.URN().Identity())
	mb.lastMsgByChannelURN[key] = msg
}

// AddLastMsgByContactURN seeds the latest message for a channel + contact URN,
// including a message whose external_id is empty.
func (mb *MockBackend) AddLastMsgByContactURN(msg Msg) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	if msg == nil || msg.Channel() == nil || msg.URN() == urns.NilURN {
		return
	}
	key := fmt.Sprintf("%s|%s", msg.Channel().UUID(), msg.URN().Identity())
	mb.lastMsgByContactURN[key] = msg
}

// SetLastMsgByContactURNErr makes LookupLastMsgByContactURN fail for this pair.
func (mb *MockBackend) SetLastMsgByContactURNErr(channel Channel, urn urns.URN, err error) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	if channel == nil || urn == urns.NilURN {
		return
	}
	key := fmt.Sprintf("%s|%s", channel.UUID(), urn.Identity())
	mb.lastMsgByContactURNErr[key] = err
}

// GetLastQueueMsg returns the last message queued to the server
func (mb *MockBackend) GetLastQueueMsg() (Msg, error) {
	if len(mb.queueMsgs) == 0 {
		return nil, ErrMsgNotFound
	}
	return mb.queueMsgs[len(mb.queueMsgs)-1], nil
}

// GetLastChannelEvent returns the last event written to the server
func (mb *MockBackend) GetLastChannelEvent() (ChannelEvent, error) {
	if len(mb.channelEvents) == 0 {
		return nil, errors.New("no channel events")
	}
	return mb.channelEvents[len(mb.channelEvents)-1], nil
}

// GetLastChannelLog returns the last channel log written to the server
func (mb *MockBackend) GetLastChannelLog() (*ChannelLog, error) {
	if len(mb.channelLogs) == 0 {
		return nil, errors.New("no channel logs")
	}
	return mb.channelLogs[len(mb.channelLogs)-1], nil
}

// GetLastMsgStatus returns the last status written to the server
func (mb *MockBackend) GetLastMsgStatus() (MsgStatus, error) {
	if len(mb.msgStatuses) == 0 {
		return nil, errors.New("no msg statuses")
	}
	return mb.msgStatuses[len(mb.msgStatuses)-1], nil
}

// GetLastContactName returns the contact name set on the last msg or channel event written
func (mb *MockBackend) GetLastContactName() string {
	return mb.lastContactName
}

// DeleteMsgWithExternalID delete a message we receive an event that it should be deleted
func (mb *MockBackend) DeleteMsgWithExternalID(ctx context.Context, channel Channel, externalID string) error {
	return nil
}

// NewIncomingMsg creates a new message from the given params
func (mb *MockBackend) NewIncomingMsg(channel Channel, urn urns.URN, text string) Msg {
	return &mockMsg{channel: channel, urn: urn, text: text}
}

// NewMockOutgoingMsg creates a mock outgoing message for tests.
func NewMockOutgoingMsg(channel Channel, text string, metadata json.RawMessage) Msg {
	return &mockMsg{
		channel:  channel,
		text:     text,
		metadata: metadata,
	}
}

// NewOutgoingMsg creates a new outgoing message from the given params
func (mb *MockBackend) NewOutgoingMsg(channel Channel, id MsgID, urn urns.URN, text string, highPriority bool, quickReplies []string, topic string, responseToID int64, responseToExternalID string, textLanguage string) Msg {
	msgResponseToID := NilMsgID
	if responseToID != 0 {
		msgResponseToID = NewMsgID(responseToID)
	}

	return &mockMsg{channel: channel, id: id, urn: urn, text: text, highPriority: highPriority, quickReplies: quickReplies, topic: topic, responseToID: msgResponseToID, responseToExternalID: responseToExternalID, textLanguage: textLanguage}
}

// PushOutgoingMsg is a test method to add a message to our queue of messages to send
func (mb *MockBackend) PushOutgoingMsg(msg Msg) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.outgoingMsgs = append(mb.outgoingMsgs, msg)
}

// PopNextOutgoingMsg returns the next message that should be sent, or nil if there are none to send
func (mb *MockBackend) PopNextOutgoingMsg(ctx context.Context) (Msg, error) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	if len(mb.outgoingMsgs) > 0 {
		msg, rest := mb.outgoingMsgs[0], mb.outgoingMsgs[1:]
		mb.outgoingMsgs = rest
		return msg, nil
	}

	return nil, nil
}

// WasMsgSent returns whether the passed in msg was already sent
func (mb *MockBackend) WasMsgSent(ctx context.Context, id MsgID) (bool, error) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	return mb.sentMsgs[id], nil
}

func (mb *MockBackend) ClearMsgSent(ctx context.Context, id MsgID) error {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	delete(mb.sentMsgs, id)
	return nil
}

// IsMsgLoop returns whether the passed in msg is a loop
func (mb *MockBackend) IsMsgLoop(ctx context.Context, msg Msg) (bool, error) {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()

	return mb.msgLoop, nil
}

// SetMsgLoop makes IsMsgLoop report every msg as a loop (or not).
func (mb *MockBackend) SetMsgLoop(loop bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.msgLoop = loop
}

// MarkOutgoingMsgComplete marks the passed msg as having been dealt with
func (mb *MockBackend) MarkOutgoingMsgComplete(ctx context.Context, msg Msg, s MsgStatus) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.sentMsgs[msg.ID()] = true
}

// WriteChannelLogs writes the passed in channel logs to the DB
func (mb *MockBackend) WriteChannelLogs(ctx context.Context, logs []*ChannelLog) error {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	for _, log := range logs {
		mb.channelLogs = append(mb.channelLogs, log)
	}
	return nil
}

// SetErrorOnQueue is a mock method which makes the QueueMsg call throw the passed in error on next call
func (mb *MockBackend) SetErrorOnQueue(shouldError bool) {
	mb.errorOnQueue = shouldError
}

// SetErrorOnWAHandover makes WriteWAConversationHandover return an error.
func (mb *MockBackend) SetErrorOnWAHandover(shouldError bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.errorOnWAHandover = shouldError
}

// BackendCalls returns the ordered write calls recorded by the mock.
func (mb *MockBackend) BackendCalls() []string {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()

	calls := make([]string, len(mb.backendCalls))
	copy(calls, mb.backendCalls)
	return calls
}

// SellerEcho is one seller echo recorded by MockBackend.
type SellerEcho struct {
	URN         urns.URN
	Text        string
	Attachments []string
	ExternalID  string
	SentOn      time.Time
	Metadata    json.RawMessage
	NewContact  bool
	Contact     Contact
	Msg         Msg
}

// SetErrorOnSellerEchoWrite makes the next WriteSellerEcho fail before recording.
func (mb *MockBackend) SetErrorOnSellerEchoWrite(shouldError bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.errorOnSellerEchoWrite = shouldError
}

// SetErrorOnSellerEchoQueue makes the next WriteSellerEcho fail before recording.
func (mb *MockBackend) SetErrorOnSellerEchoQueue(shouldError bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.errorOnSellerEchoQueue = shouldError
}

// SellerEchoes returns the seller echoes recorded by WriteSellerEcho.
func (mb *MockBackend) SellerEchoes() []SellerEcho {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()
	out := make([]SellerEcho, len(mb.sellerEchoes))
	copy(out, mb.sellerEchoes)
	return out
}

// WriteSellerEcho records a seller echo without queueing it as an incoming message.
// The returned message contact name is empty. Contact is the mock contact for the URN.
func (mb *MockBackend) WriteSellerEcho(ctx context.Context, channel Channel, urn urns.URN, text string, attachments []string, externalID string, sentOn time.Time) (Msg, bool, error) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	if mb.errorOnSellerEchoWrite {
		return nil, false, errors.New("unable to write seller echo")
	}
	if mb.errorOnSellerEchoQueue {
		return nil, false, errors.New("unable to queue seller echo")
	}

	contact, found := mb.contacts[urn]
	newContact := !found
	if !found {
		uuid, _ := NewContactUUID(string(uuids.New()))
		contact = &mockContact{channel, urn, "", uuid}
		mb.contacts[urn] = contact
	}

	sent := sentOn
	var storedAttachments []string
	if attachments != nil {
		storedAttachments = append([]string(nil), attachments...)
	}
	msg := &mockMsg{
		channel:     channel,
		uuid:        NewMsgUUID(),
		text:        text,
		attachments: storedAttachments,
		externalID:  externalID,
		urn:         urn,
		metadata:    SellerEchoMetadata(),
		sentOn:      &sent,
	}
	mb.sellerEchoes = append(mb.sellerEchoes, SellerEcho{
		URN:         urn,
		Text:        text,
		Attachments: storedAttachments,
		ExternalID:  externalID,
		SentOn:      sentOn,
		Metadata:    SellerEchoMetadata(),
		NewContact:  newContact,
		Contact:     contact,
		Msg:         msg,
	})
	mb.backendCalls = append(mb.backendCalls, "seller_echo")
	mb.lastContactName = ""
	return msg, newContact, nil
}

// IGDMHandoff is one Instagram DM handoff recorded by MockBackend.
type IGDMHandoff struct {
	URN         urns.URN
	Text        string
	Attachments []string
	ExternalID  string
	ReceivedOn  time.Time
	Trigger     string
	Metadata    json.RawMessage
	NewContact  bool
	Contact     Contact
	Msg         Msg
}

// SetErrorOnIGDMHandoffWrite makes the next WriteIGDMHandoff fail before recording.
func (mb *MockBackend) SetErrorOnIGDMHandoffWrite(shouldError bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.errorOnIGDMHandoffWrite = shouldError
}

// SetErrorOnIGDMHandoffQueue makes the next WriteIGDMHandoff fail before recording.
func (mb *MockBackend) SetErrorOnIGDMHandoffQueue(shouldError bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.errorOnIGDMHandoffQueue = shouldError
}

// IGDMHandoffs returns the Instagram DM handoffs recorded by WriteIGDMHandoff.
func (mb *MockBackend) IGDMHandoffs() []IGDMHandoff {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()
	out := make([]IGDMHandoff, len(mb.igDMHandoffs))
	copy(out, mb.igDMHandoffs)
	return out
}

// WriteIGDMHandoff records an Instagram secondary DM without queueing it as a msg_event.
func (mb *MockBackend) WriteIGDMHandoff(ctx context.Context, msg Msg, trigger string, extra map[string]interface{}) (Msg, bool, error) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	m := msg.(*mockMsg)
	if m.alreadyWritten {
		return m, false, nil
	}
	if mb.errorOnIGDMHandoffWrite {
		return nil, false, errors.New("unable to write ig dm handoff")
	}
	if mb.errorOnIGDMHandoffQueue {
		return nil, false, errors.New("unable to queue ig dm handoff")
	}

	urn := m.URN()
	contact, found := mb.contacts[urn]
	newContact := !found
	if !found {
		uuid, _ := NewContactUUID(string(uuids.New()))
		contact = &mockContact{m.Channel(), urn, "", uuid}
		mb.contacts[urn] = contact
	}

	var storedAttachments []string
	if m.attachments != nil {
		storedAttachments = append([]string(nil), m.attachments...)
	}
	metadata := IGDMHandoffMetadata(trigger, extra)
	m.metadata = metadata
	receivedOn := time.Time{}
	if m.receivedOn != nil {
		receivedOn = *m.receivedOn
	}
	mb.igDMHandoffs = append(mb.igDMHandoffs, IGDMHandoff{
		URN:         urn,
		Text:        m.text,
		Attachments: storedAttachments,
		ExternalID:  m.externalID,
		ReceivedOn:  receivedOn,
		Trigger:     trigger,
		Metadata:    metadata,
		NewContact:  newContact,
		Contact:     contact,
		Msg:         m,
	})
	mb.backendCalls = append(mb.backendCalls, "ig_dm_handoff")
	mb.lastContactName = ""
	return m, newContact, nil
}

// WriteMsg queues the passed in message internally
func (mb *MockBackend) WriteMsg(ctx context.Context, m Msg) error {
	mock := m.(*mockMsg)

	// this msg has already been written (we received it twice), we are a no op
	if mock.alreadyWritten {
		return nil
	}

	if mb.errorOnQueue {
		return errors.New("unable to queue message")
	}

	mb.queueMsgs = append(mb.queueMsgs, m)
	mb.lastContactName = m.(*mockMsg).contactName

	// ensure a contact exists for this URN (mirrors contactForURN on write)
	if _, found := mb.contacts[m.URN()]; !found {
		uuid, _ := NewContactUUID(string(uuids.New()))
		mb.contacts[m.URN()] = &mockContact{m.Channel(), m.URN(), m.URNAuth(), uuid}
	}

	mb.mutex.Lock()
	mb.backendCalls = append(mb.backendCalls, "msg")
	mb.mutex.Unlock()

	if fields := m.NewContactFields(); len(fields) > 0 {
		if mb.contactFieldValues == nil {
			mb.contactFieldValues = make(map[urns.URN]map[string]string)
		}
		if mb.contactFieldValues[m.URN()] == nil {
			mb.contactFieldValues[m.URN()] = make(map[string]string)
		}
		for key, value := range fields {
			mb.contactFieldValues[m.URN()][key] = value
		}
	}
	return nil
}

// NewMsgStatusForID creates a new Status object for the given message id
func (mb *MockBackend) NewMsgStatusForID(channel Channel, id MsgID, status MsgStatusValue) MsgStatus {
	return &mockMsgStatus{
		channel:   channel,
		id:        id,
		status:    status,
		createdOn: time.Now().In(time.UTC),
	}
}

// NewMsgStatusForExternalID creates a new Status object for the given external id
func (mb *MockBackend) NewMsgStatusForExternalID(channel Channel, externalID string, status MsgStatusValue) MsgStatus {
	return &mockMsgStatus{
		channel:    channel,
		externalID: externalID,
		status:     status,
		createdOn:  time.Now().In(time.UTC),
	}
}

// WriteMsgStatus writes the status update to our queue.
// When a test has seeded the outbound row with AddMsgByExternalID, the stored
// metadata is copied onto the status, matching the RETURNING clause of the
// real status update. The handler itself does not set that metadata.
func (mb *MockBackend) WriteMsgStatus(ctx context.Context, status MsgStatus) error {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	if status.Metadata() == nil && status.ExternalID() != "" {
		key := fmt.Sprintf("%s|%s", status.ChannelUUID(), status.ExternalID())
		if msg, ok := mb.msgsByExternalID[key]; ok && msg != nil && len(msg.Metadata()) > 0 {
			copied := make(json.RawMessage, len(msg.Metadata()))
			copy(copied, msg.Metadata())
			status.SetMetadata(copied)
		}
	}

	mb.msgStatuses = append(mb.msgStatuses, status)
	return nil
}

// WriteContactLastSeen writes the contact last seen to our queue
func (mb *MockBackend) WriteContactLastSeen(ctx context.Context, msg Msg, lastSeenOn time.Time) error {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	contact, found := mb.contacts[msg.URN()]
	if !found {
		return errors.New("contact not found")
	}
	mb.contactLastSeens = append(mb.contactLastSeens, contact)
	return nil
}

// WriteCtwaToDB writes the passed in ctwa event to our backend (mock implementation)
func (mb *MockBackend) WriteCtwaToDB(ctx context.Context, event CtwaEvent) error {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.ctwaEvents = append(mb.ctwaEvents, event)
	return nil
}

// QueueTemplateLastDispatch records template last dispatch queue calls for testing.
func (mb *MockBackend) QueueTemplateLastDispatch(_ context.Context, msg Msg, data TemplateLastDispatchData, firedOn time.Time) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.templateLastDispatches = append(mb.templateLastDispatches, templateLastDispatchCall{
		msg:     msg,
		data:    data,
		firedOn: firedOn,
	})
}

// WriteWAConversationHandover writes the passed in WA conversation handover to our backend (mock implementation)
func (mb *MockBackend) WriteWAConversationHandover(ctx context.Context, event WAConversationHandoverEvent) error {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.backendCalls = append(mb.backendCalls, "wa_handover")
	if mb.errorOnWAHandover {
		return errors.New("unable to write wa conversation handover")
	}

	mb.waHandoverEvents = append(mb.waHandoverEvents, event)
	if event.ContextText != "" {
		mb.setPendingWAHandoverLocked(event.ChannelUUID, event.ContactURN, true)
	}
	return nil
}

func pendingWAHandoverKey(channelUUID ChannelUUID, urn urns.URN) string {
	return channelUUID.String() + "|" + string(urn.Identity())
}

// setPendingWAHandoverLocked requires mb.mutex to be held for writing.
func (mb *MockBackend) setPendingWAHandoverLocked(channelUUID ChannelUUID, urn urns.URN, pending bool) {
	if mb.pendingWAHandovers == nil {
		mb.pendingWAHandovers = make(map[string]bool)
	}
	mb.pendingWAHandovers[pendingWAHandoverKey(channelUUID, urn)] = pending
}

// HasPendingWAConversationHandover reports whether a pending row with context exists (mock implementation)
func (mb *MockBackend) HasPendingWAConversationHandover(ctx context.Context, channelUUID ChannelUUID, urn urns.URN) (bool, error) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.waPendingCheckCalls++
	if mb.errorOnWAPendingCheck {
		return false, errors.New("unable to check pending wa conversation handover")
	}
	return mb.pendingWAHandovers[pendingWAHandoverKey(channelUUID, urn)], nil
}

// SeedPendingWAConversationHandover marks a pending row with context for the channel and URN, as standby
// or messages accumulation would.
func (mb *MockBackend) SeedPendingWAConversationHandover(channelUUID ChannelUUID, urn urns.URN) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.setPendingWAHandoverLocked(channelUUID, urn, true)
}

// ConsumePendingWAConversationHandover clears the pending row, as Mailroom does when it consumes it.
func (mb *MockBackend) ConsumePendingWAConversationHandover(channelUUID ChannelUUID, urn urns.URN) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.setPendingWAHandoverLocked(channelUUID, urn, false)
}

// SetErrorOnWAPendingCheck makes HasPendingWAConversationHandover return an error.
func (mb *MockBackend) SetErrorOnWAPendingCheck(shouldError bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.errorOnWAPendingCheck = shouldError
}

// PendingCheckCalls returns how many times HasPendingWAConversationHandover was called.
func (mb *MockBackend) PendingCheckCalls() int {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()
	return mb.waPendingCheckCalls
}

// RefreshWACRoutingEnabled returns the routing override for the channel, or its config value (mock implementation)
func (mb *MockBackend) RefreshWACRoutingEnabled(ctx context.Context, channel Channel) (bool, error) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.backendCalls = append(mb.backendCalls, "wac_routing_read")
	mb.wacRoutingReadCalls++
	if mb.errorOnWACRoutingRead {
		return false, errors.New("unable to read wac routing config")
	}
	if enabled, found := mb.wacRoutingFresh[channel.UUID()]; found {
		return enabled, nil
	}
	return channel.BoolConfigForKey(ConfigWAConversationRoutingEnabled, false), nil
}

// DeletePendingWAConversationHandovers clears the channel's pending rows and returns how many were cleared (mock implementation)
func (mb *MockBackend) DeletePendingWAConversationHandovers(ctx context.Context, channelUUID ChannelUUID) (int64, error) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.backendCalls = append(mb.backendCalls, "wa_handover_delete")
	if mb.errorOnWAPendingDelete {
		return 0, errors.New("unable to delete pending wa conversation handovers")
	}

	prefix := channelUUID.String() + "|"
	var deleted int64
	for key, pending := range mb.pendingWAHandovers {
		if pending && strings.HasPrefix(key, prefix) {
			mb.pendingWAHandovers[key] = false
			deleted++
		}
	}
	return deleted, nil
}

// SetWACRoutingFresh makes RefreshWACRoutingEnabled return the given value for the channel, as if the key had
// changed in the database after the channel was cached.
func (mb *MockBackend) SetWACRoutingFresh(uuid ChannelUUID, enabled bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	if mb.wacRoutingFresh == nil {
		mb.wacRoutingFresh = make(map[ChannelUUID]bool)
	}
	mb.wacRoutingFresh[uuid] = enabled
}

// SetErrorOnWACRoutingRead makes RefreshWACRoutingEnabled return an error.
func (mb *MockBackend) SetErrorOnWACRoutingRead(shouldError bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.errorOnWACRoutingRead = shouldError
}

// WACRoutingReadCalls returns how many times RefreshWACRoutingEnabled was called.
func (mb *MockBackend) WACRoutingReadCalls() int {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()
	return mb.wacRoutingReadCalls
}

// SetErrorOnWAPendingDelete makes DeletePendingWAConversationHandovers return an error.
func (mb *MockBackend) SetErrorOnWAPendingDelete(shouldError bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.errorOnWAPendingDelete = shouldError
}

// PendingWAHandover reports whether a pending row with context exists for the channel and URN.
func (mb *MockBackend) PendingWAHandover(channelUUID ChannelUUID, urn urns.URN) bool {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()
	return mb.pendingWAHandovers[pendingWAHandoverKey(channelUUID, urn)]
}

// CtwaEvents returns CTWA events written through the mock backend.
func (mb *MockBackend) CtwaEvents() []CtwaEvent {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()

	events := make([]CtwaEvent, len(mb.ctwaEvents))
	copy(events, mb.ctwaEvents)
	return events
}

// WAHandoverEvents returns WA conversation handover events written through the mock backend.
func (mb *MockBackend) WAHandoverEvents() []WAConversationHandoverEvent {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()

	events := make([]WAConversationHandoverEvent, len(mb.waHandoverEvents))
	copy(events, mb.waHandoverEvents)
	return events
}

// NewChannelEvent creates a new channel event with the passed in parameters
func (mb *MockBackend) NewChannelEvent(channel Channel, eventType ChannelEventType, urn urns.URN) ChannelEvent {
	return &mockChannelEvent{
		channel:   channel,
		eventType: eventType,
		urn:       urn,
	}
}

// WriteChannelEvent writes the channel event passed in
func (mb *MockBackend) WriteChannelEvent(ctx context.Context, event ChannelEvent) error {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()

	mb.channelEvents = append(mb.channelEvents, event)
	mb.lastContactName = event.(*mockChannelEvent).contactName
	return nil
}

// GetChannel returns the channel with the passed in type and channel uuid
func (mb *MockBackend) GetChannel(ctx context.Context, cType ChannelType, uuid ChannelUUID) (Channel, error) {
	channel, found := mb.channels[uuid]
	if !found {
		return nil, ErrChannelNotFound
	}
	return channel, nil
}

// GetChannelByAddress returns the channel with the passed in type and channel address
func (mb *MockBackend) GetChannelByAddress(ctx context.Context, cType ChannelType, address ChannelAddress) (Channel, error) {
	channel, found := mb.channelsByAddress[address]
	if !found {
		return nil, ErrChannelNotFound
	}
	return channel, nil
}

// GetChannelsByType returns mock channels matching the passed in type.
func (mb *MockBackend) GetChannelsByType(ctx context.Context, cType ChannelType) ([]Channel, error) {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()

	out := make([]Channel, 0, len(mb.channels))
	for _, ch := range mb.channels {
		if cType == AnyChannelType || ch.ChannelType() == cType {
			out = append(out, ch)
		}
	}
	return out, nil
}

func (mb *MockBackend) GetChannelByAddressWithRouterToken(ctx context.Context, cType ChannelType, address ChannelAddress, routerToken string) (Channel, error) {
	channel, found := mb.channelsByAddress[ChannelAddress(routerToken)]
	if !found {
		return nil, ErrChannelNotFound
	}
	return channel, nil
}

// GetContact creates a new contact with the passed in channel and URN
func (mb *MockBackend) GetContact(ctx context.Context, channel Channel, urn urns.URN, auth string, name string) (Contact, error) {
	contact, found := mb.contacts[urn]
	if !found {
		uuid, _ := NewContactUUID(string(uuids.New()))
		contact = &mockContact{channel, urn, auth, uuid}
		mb.contacts[urn] = contact
	}
	return contact, nil
}

// FindContact looks up a contact by URN without creating one
func (mb *MockBackend) FindContact(ctx context.Context, channel Channel, urn urns.URN) (Contact, error) {
	contact, found := mb.contacts[urn]
	if !found {
		return nil, ErrContactNotFound
	}
	return contact, nil
}

// GetContactFieldValue returns the current text value for a contact field key.
func (mb *MockBackend) GetContactFieldValue(ctx context.Context, channel Channel, contact Contact, fieldKey string) (string, error) {
	mc, ok := contact.(*mockContact)
	if !ok {
		return "", nil
	}
	if mb.contactFieldValues == nil {
		return "", nil
	}
	if fields, ok := mb.contactFieldValues[mc.urn]; ok {
		return fields[fieldKey], nil
	}
	return "", nil
}

// SetContactFieldValue seeds a contact field value for tests.
func (mb *MockBackend) SetContactFieldValue(urn urns.URN, fieldKey, value string) {
	if mb.contactFieldValues == nil {
		mb.contactFieldValues = make(map[urns.URN]map[string]string)
	}
	if mb.contactFieldValues[urn] == nil {
		mb.contactFieldValues[urn] = make(map[string]string)
	}
	mb.contactFieldValues[urn][fieldKey] = value
}

// SetEmailMailboxBlocked marks a real mailbox as blocked for IsEmailMailboxBlocked tests.
func (mb *MockBackend) SetEmailMailboxBlocked(address string, blocked bool) {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" {
		return
	}
	if blocked {
		mb.blockedEmailMailboxes[address] = true
	} else {
		delete(mb.blockedEmailMailboxes, address)
	}
}

// IsEmailMailboxBlocked reports whether the real mailbox was marked blocked via SetEmailMailboxBlocked.
func (mb *MockBackend) IsEmailMailboxBlocked(ctx context.Context, channel Channel, address string) (bool, error) {
	mb.mutex.RLock()
	defer mb.mutex.RUnlock()
	return mb.blockedEmailMailboxes[strings.ToLower(strings.TrimSpace(address))], nil
}

// AddURNtoContact adds a URN to the passed in contact
func (mb *MockBackend) AddURNtoContact(context context.Context, channel Channel, contact Contact, urn urns.URN) (urns.URN, error) {
	mb.contacts[urn] = contact
	return urn, nil
}

// RemoveURNFromcontact removes a URN from the passed in contact
func (mb *MockBackend) RemoveURNfromContact(context context.Context, channel Channel, contact Contact, urn urns.URN) (urns.URN, error) {
	contact, found := mb.contacts[urn]
	if found {
		delete(mb.contacts, urn)
	}
	return urn, nil
}

// ReplaceWhatsAppBSUIDOnContact removes existing WhatsApp BSUID URNs in the same category
// as newURN (regular or parent) on the contact and associates newURN with it.
func (mb *MockBackend) ReplaceWhatsAppBSUIDOnContact(_ context.Context, _ Channel, contact Contact, newURN urns.URN) (urns.URN, error) {
	newIdentity := newURN.Identity()
	newPath := newURN.Path()
	for urn, c := range mb.contacts {
		if c.UUID() != contact.UUID() || urn.Scheme() != urns.WhatsAppScheme || !IsWhatsAppBSUIDOrParentPath(urn.Path()) {
			continue
		}
		if !SameWhatsAppBSUIDCategory(urn.Path(), newPath) {
			continue
		}
		if urn.Identity() != newIdentity {
			delete(mb.contacts, urn)
		}
	}
	mb.contacts[newURN] = contact
	return newURN, nil
}

// AddChannel adds a test channel to the test server
func (mb *MockBackend) AddChannel(channel Channel) {
	mb.channels[channel.UUID()] = channel
	mb.channelsByAddress[channel.ChannelAddress()] = channel
}

// ClearChannels is a utility function on our mock server to clear all added channels
func (mb *MockBackend) ClearChannels() {
	mb.channels = nil
	mb.channelsByAddress = nil
}

// Start starts our mock backend
func (mb *MockBackend) Start() error { return nil }

// Stop stops our mock backend
func (mb *MockBackend) Stop() error { return nil }

// Cleanup cleans up any connections that are open
func (mb *MockBackend) Cleanup() error { return nil }

// ClearQueueMsgs clears our mock msg queue
func (mb *MockBackend) ClearQueueMsgs() {
	mb.queueMsgs = nil
}

// ClearContacts clears all contacts from the mock backend
func (mb *MockBackend) ClearContacts() {
	mb.mutex.Lock()
	defer mb.mutex.Unlock()
	mb.contacts = make(map[urns.URN]Contact)
	mb.blockedEmailMailboxes = make(map[string]bool)
}

// ClearSeenExternalIDs clears our mock seen external ids
func (mb *MockBackend) ClearSeenExternalIDs() {
	mb.seenExternalIDs = nil
}

// LenQueuedMsgs Get the length of queued msgs
func (mb *MockBackend) LenQueuedMsgs() int {
	return len(mb.queueMsgs)
}

// CheckExternalIDSeen checks if external ID has been seen in a period
func (mb *MockBackend) CheckExternalIDSeen(msg Msg) Msg {
	m := msg.(*mockMsg)

	for _, b := range mb.seenExternalIDs {
		if b == msg.ExternalID() {
			m.alreadyWritten = true
			return m
		}
	}
	return m
}

// WriteExternalIDSeen marks a external ID as seen for a period
func (mb *MockBackend) WriteExternalIDSeen(msg Msg) {
	mb.seenExternalIDs = append(mb.seenExternalIDs, msg.ExternalID())
}

// Health gives a string representing our health, empty for our mock
func (mb *MockBackend) Health() string {
	return ""
}

// Status returns a string describing the status of the service, queue size etc..
func (mb *MockBackend) Status() string {
	return ""
}

// Heartbeat is a noop for our mock backend
func (mb *MockBackend) Heartbeat() error {
	return nil
}

// RedisPool returns the redisPool for this backend
func (mb *MockBackend) RedisPool() *redis.Pool {
	return mb.redisPool
}

func (b *MockBackend) GetRunEventsByMsgUUIDFromDB(ctx context.Context, msgUUID string) ([]RunEvent, error) {
	return nil, nil
}

func (b *MockBackend) GetMessage(ctx context.Context, msgUUID string) (Msg, error) {
	return nil, nil
}

func (b *MockBackend) LookupMsgByExternalID(ctx context.Context, channel Channel, externalID string) (Msg, error) {
	if channel == nil || externalID == "" {
		return nil, ErrMsgNotFound
	}
	b.mutex.RLock()
	defer b.mutex.RUnlock()
	key := fmt.Sprintf("%s|%s", channel.UUID(), externalID)
	msg, ok := b.msgsByExternalID[key]
	if !ok {
		return nil, ErrMsgNotFound
	}
	return msg, nil
}

// LookupContactURNByExternalID returns the URN stored on the seeded message.
// A missing message is not an error: the caller falls back to another id.
func (b *MockBackend) LookupContactURNByExternalID(ctx context.Context, channel Channel, externalID string) (urns.URN, error) {
	msg, err := b.LookupMsgByExternalID(ctx, channel, externalID)
	if err != nil {
		if err == ErrMsgNotFound {
			return urns.NilURN, nil
		}
		return urns.NilURN, err
	}
	if msg == nil {
		return urns.NilURN, nil
	}
	return msg.URN(), nil
}

func (b *MockBackend) LookupMsgByID(ctx context.Context, id MsgID) (Msg, error) {
	if id == NilMsgID {
		return nil, ErrMsgNotFound
	}
	b.mutex.RLock()
	defer b.mutex.RUnlock()
	msg, ok := b.msgsByID[id]
	if !ok {
		return nil, ErrMsgNotFound
	}
	return msg, nil
}

func (b *MockBackend) LookupLastMsgWithExternalID(ctx context.Context, channel Channel, urn urns.URN) (Msg, error) {
	if channel == nil || urn == urns.NilURN {
		return nil, ErrMsgNotFound
	}
	b.mutex.RLock()
	defer b.mutex.RUnlock()
	key := fmt.Sprintf("%s|%s", channel.UUID(), urn.Identity())
	msg, ok := b.lastMsgByChannelURN[key]
	if !ok || msg.ExternalID() == "" {
		return nil, ErrMsgNotFound
	}
	return msg, nil
}

func (b *MockBackend) LookupLastMsgByContactURN(ctx context.Context, channel Channel, urn urns.URN) (Msg, error) {
	if channel == nil || urn == urns.NilURN {
		return nil, ErrMsgNotFound
	}
	b.mutex.RLock()
	defer b.mutex.RUnlock()
	key := fmt.Sprintf("%s|%s", channel.UUID(), urn.Identity())
	if err, ok := b.lastMsgByContactURNErr[key]; ok && err != nil {
		return nil, err
	}
	msg, ok := b.lastMsgByContactURN[key]
	if !ok {
		return nil, ErrMsgNotFound
	}
	return msg, nil
}

func (b *MockBackend) GetProjectUUIDFromChannelUUID(ctx context.Context, channelUUID ChannelUUID) (string, error) {
	return "9bab7353-561c-42f7-860e-e24c86cfb8e6", nil
}

func buildMockBackend(config *Config) Backend {
	return NewMockBackend()
}

func init() {
	RegisterBackend("mock", buildMockBackend)
}

//-----------------------------------------------------------------------------
// Mock channel implementation
//-----------------------------------------------------------------------------

// MockChannel implements the Channel interface and is used in our tests
type MockChannel struct {
	uuid        ChannelUUID
	channelType ChannelType
	schemes     []string
	address     ChannelAddress
	country     string
	role        string
	config      map[string]interface{}
	orgConfig   map[string]interface{}
}

// UUID returns the uuid for this channel
func (c *MockChannel) UUID() ChannelUUID { return c.uuid }

// Name returns the name of this channel, we just return our UUID for our mock instances
func (c *MockChannel) Name() string { return fmt.Sprintf("Channel: %s", c.uuid.String()) }

// ChannelType returns the type of this channel
func (c *MockChannel) ChannelType() ChannelType { return c.channelType }

// SetScheme sets the scheme for this channel
func (c *MockChannel) SetScheme(scheme string) { c.schemes = []string{scheme} }

// Schemes returns the schemes for this channel
func (c *MockChannel) Schemes() []string { return c.schemes }

// IsScheme returns whether the passed in scheme is the scheme for this channel
func (c *MockChannel) IsScheme(scheme string) bool {
	return len(c.schemes) == 1 && c.schemes[0] == scheme
}

// Address returns the address as a string of this channel
func (c *MockChannel) Address() string { return c.address.String() }

// ChannelAddress returns the address of this channel
func (c *MockChannel) ChannelAddress() ChannelAddress { return c.address }

// Country returns the country this channel is for (if any)
func (c *MockChannel) Country() string { return c.country }

// SetConfig sets the passed in config parameter
func (c *MockChannel) SetConfig(key string, value interface{}) {
	c.config[key] = value
}

// CallbackDomain returns the callback domain to use for this channel
func (c *MockChannel) CallbackDomain(fallbackDomain string) string {
	value, found := c.config[ConfigCallbackDomain]
	if !found {
		return fallbackDomain
	}
	return value.(string)
}

// ConfigForKey returns the config value for the passed in key
func (c *MockChannel) ConfigForKey(key string, defaultValue interface{}) interface{} {
	value, found := c.config[key]
	if !found {
		return defaultValue
	}
	return value
}

// StringConfigForKey returns the config value for the passed in key
func (c *MockChannel) StringConfigForKey(key string, defaultValue string) string {
	val := c.ConfigForKey(key, defaultValue)
	str, isStr := val.(string)
	if !isStr {
		return defaultValue
	}
	return str
}

// BoolConfigForKey returns the config value for the passed in key
func (c *MockChannel) BoolConfigForKey(key string, defaultValue bool) bool {
	val := c.ConfigForKey(key, defaultValue)
	b, isBool := val.(bool)
	if !isBool {
		return defaultValue
	}
	return b
}

// IntConfigForKey returns the config value for the passed in key
func (c *MockChannel) IntConfigForKey(key string, defaultValue int) int {
	val := c.ConfigForKey(key, defaultValue)

	// golang unmarshals number literals in JSON into float64s by default
	f, isFloat := val.(float64)
	if isFloat {
		return int(f)
	}

	// test authors may use literal ints
	i, isInt := val.(int)
	if isInt {
		return i
	}

	str, isStr := val.(string)
	if isStr {
		i, err := strconv.Atoi(str)
		if err == nil {
			return i
		}
	}
	return defaultValue
}

// OrgConfigForKey returns the org config value for the passed in key
func (c *MockChannel) OrgConfigForKey(key string, defaultValue interface{}) interface{} {
	value, found := c.orgConfig[key]
	if !found {
		return defaultValue
	}
	return value
}

// SetRoles sets the role on the channel
func (c *MockChannel) SetRoles(roles []ChannelRole) {
	c.role = fmt.Sprint(roles)
}

// Roles returns the roles of this channel
func (c *MockChannel) Roles() []ChannelRole {
	roles := []ChannelRole{}
	for _, char := range strings.Split(c.role, "") {
		roles = append(roles, ChannelRole(char))
	}
	return roles
}

// HasRole returns whether the passed in channel supports the passed role
func (c *MockChannel) HasRole(role ChannelRole) bool {
	for _, r := range c.Roles() {
		if r == role {
			return true
		}
	}
	return false
}

// NewMockChannel creates a new mock channel for the passed in type, address, country and config
func NewMockChannel(uuid string, channelType string, address string, country string, config map[string]interface{}) *MockChannel {
	cUUID, _ := NewChannelUUID(uuid)

	channel := &MockChannel{
		uuid:        cUUID,
		channelType: ChannelType(channelType),
		schemes:     []string{urns.TelScheme},
		address:     ChannelAddress(address),
		country:     country,
		config:      config,
		role:        "SR",
		orgConfig:   map[string]interface{}{},
	}
	return channel
}

func (c *MockChannel) WithSchemes(schemes []string) *MockChannel {
	c.schemes = schemes
	return c
}

// Config returns the channel's configuration
func (c *MockChannel) Config() map[string]interface{} {
	return c.config
}

//-----------------------------------------------------------------------------
// Mock msg implementation
//-----------------------------------------------------------------------------

type mockMsg struct {
	channel              Channel
	id                   MsgID
	uuid                 MsgUUID
	text                 string
	attachments          []string
	externalID           string
	urn                  urns.URN
	urnAuth              string
	contactName          string
	highPriority         bool
	quickReplies         []string
	topic                string
	responseToID         MsgID
	responseToExternalID string
	metadata             json.RawMessage
	newContactFields     map[string]string
	alreadyWritten       bool
	isResend             bool
	textLanguage         string

	receivedOn *time.Time
	sentOn     *time.Time
	wiredOn    *time.Time

	broadcastID int64

	products    []map[string]interface{}
	listMessage ListMessage
}

func (m *mockMsg) SessionStatus() string { return "" }

func (m *mockMsg) Channel() Channel                    { return m.channel }
func (m *mockMsg) ID() MsgID                           { return m.id }
func (m *mockMsg) EventID() int64                      { return int64(m.id) }
func (m *mockMsg) UUID() MsgUUID                       { return m.uuid }
func (m *mockMsg) Text() string                        { return m.text }
func (m *mockMsg) Attachments() []string               { return m.attachments }
func (m *mockMsg) ExternalID() string                  { return m.externalID }
func (m *mockMsg) URN() urns.URN                       { return m.urn }
func (m *mockMsg) URNAuth() string                     { return m.urnAuth }
func (m *mockMsg) ContactName() string                 { return m.contactName }
func (m *mockMsg) HighPriority() bool                  { return m.highPriority }
func (m *mockMsg) QuickReplies() []string              { return m.quickReplies }
func (m *mockMsg) Topic() string                       { return m.topic }
func (m *mockMsg) ResponseToID() MsgID                 { return m.responseToID }
func (m *mockMsg) ResponseToExternalID() string        { return m.responseToExternalID }
func (m *mockMsg) Metadata() json.RawMessage           { return m.metadata }
func (m *mockMsg) NewContactFields() map[string]string { return m.newContactFields }
func (m *mockMsg) IsResend() bool                      { return m.isResend }
func (m *mockMsg) TextLanguage() string                { return m.textLanguage }

func (m *mockMsg) ReceivedOn() *time.Time { return m.receivedOn }
func (m *mockMsg) SentOn() *time.Time     { return m.sentOn }
func (m *mockMsg) WiredOn() *time.Time    { return m.wiredOn }

func (m *mockMsg) WithContactName(name string) Msg { m.contactName = name; return m }
func (m *mockMsg) WithNewContactFields(fields map[string]string) Msg {
	m.newContactFields = fields
	return m
}
func (m *mockMsg) WithURNAuth(auth string) Msg       { m.urnAuth = auth; return m }
func (m *mockMsg) WithReceivedOn(date time.Time) Msg { m.receivedOn = &date; return m }
func (m *mockMsg) WithExternalID(id string) Msg      { m.externalID = id; return m }
func (m *mockMsg) WithID(id MsgID) Msg               { m.id = id; return m }
func (m *mockMsg) WithUUID(uuid MsgUUID) Msg         { m.uuid = uuid; return m }
func (m *mockMsg) WithAttachment(url string) Msg {
	m.attachments = append(m.attachments, url)
	return m
}
func (m *mockMsg) WithMetadata(metadata json.RawMessage) Msg { m.metadata = metadata; return m }
func (m *mockMsg) WithAttachments(attachments []string) Msg {
	m.attachments = attachments
	return m
}
func (m *mockMsg) Status() MsgStatusValue { return "" }

func (m *mockMsg) Header() string {
	return MetadataString(m.metadata, "header")
}

func (m *mockMsg) IGCommentID() string {
	if m.metadata == nil {
		return ""
	}
	igCommentID, _, _, _ := jsonparser.Get(m.metadata, "ig_comment_id")
	return string(igCommentID)
}

func (m *mockMsg) IGResponseType() string {
	if m.metadata == nil {
		return ""
	}
	igResponseType, _, _, _ := jsonparser.Get(m.metadata, "ig_response_type")
	return string(igResponseType)
}

func (m *mockMsg) IGTag() string {
	if m.metadata == nil {
		return ""
	}
	igTag, _, _, _ := jsonparser.Get(m.metadata, "ig_tag")
	return string(igTag)
}

func (m *mockMsg) Body() string {
	return MetadataString(m.metadata, "body")
}

func (m *mockMsg) Footer() string {
	return MetadataString(m.metadata, "footer")
}

func (m *mockMsg) Products() []map[string]interface{} {
	if m.products != nil {
		return m.products
	}

	if m.Metadata() == nil {
		return nil
	}

	p, _, _, _ := jsonparser.Get(m.Metadata(), "products")
	err := json.Unmarshal(p, &m.products)
	if err != nil {
		return nil
	}

	return m.products
}

func (m *mockMsg) Action() string {
	return MetadataString(m.metadata, "action")
}

func (m *mockMsg) SendCatalog() bool {
	if m.metadata == nil {
		return false
	}
	byteValue, _, _, _ := jsonparser.Get(m.metadata, "send_catalog")
	sendCatalog, err := strconv.ParseBool(string(byteValue))
	if err != nil {
		return false
	}
	return sendCatalog
}

func (m *mockMsg) ProductCarousel() bool {
	if m.metadata == nil {
		return false
	}
	byteValue, _, _, _ := jsonparser.Get(m.metadata, "product_carousel")
	v, err := strconv.ParseBool(string(byteValue))
	if err != nil {
		return false
	}
	return v
}

func (m *mockMsg) ListMessage() ListMessage {
	if m.metadata == nil {
		return ListMessage{}
	}

	var metadata map[string]interface{}
	err := json.Unmarshal(m.metadata, &metadata)
	if err != nil {
		return m.listMessage
	}

	byteValue, _, _, _ := jsonparser.Get(m.metadata, "interaction_type")
	interactionType := string(byteValue)

	if interactionType == "list" {
		m.listMessage = ListMessage{}
		m.listMessage.ButtonText = metadata["list_message"].(map[string]interface{})["button_text"].(string)

		listItems := metadata["list_message"].(map[string]interface{})["list_items"].([]interface{})
		m.listMessage.ListItems = make([]ListItems, len(listItems))
		for i, item := range listItems {
			itemMap := item.(map[string]interface{})
			m.listMessage.ListItems[i] = ListItems{
				Title: itemMap["title"].(string),
				UUID:  itemMap["uuid"].(string),
			}

			if itemMap["description"] != nil {
				m.listMessage.ListItems[i].Description = itemMap["description"].(string)
			}
		}
	}
	return m.listMessage
}

func (m *mockMsg) HeaderType() string {
	if m.metadata == nil {
		return ""
	}
	byteValue, _, _, _ := jsonparser.Get(m.metadata, "header_type")
	return string(byteValue)
}

func (m *mockMsg) HeaderText() string {
	return MetadataString(m.metadata, "header_text")
}

func (m *mockMsg) InteractionType() string {
	if m.metadata == nil {
		return ""
	}
	byteValue, _, _, _ := jsonparser.Get(m.metadata, "interaction_type")
	return string(byteValue)
}

func (m *mockMsg) DirectSend() bool {
	if m.metadata == nil {
		return false
	}
	byteValue, _, _, _ := jsonparser.Get(m.metadata, "direct_send")
	directSend, err := strconv.ParseBool(string(byteValue))
	if err != nil {
		return false
	}
	return directSend
}

func (m *mockMsg) DirectSendTemplateName() string {
	if m.metadata == nil {
		return ""
	}
	byteValue, _, _, _ := jsonparser.Get(m.metadata, "direct_send_template_name")
	return string(byteValue)
}

func (m *mockMsg) TTLSeconds() int {
	if m.metadata == nil {
		return 0
	}
	byteValue, _, _, _ := jsonparser.Get(m.metadata, "ttl_seconds")
	ttlSeconds, err := strconv.Atoi(string(byteValue))
	if err != nil {
		return 0
	}
	return ttlSeconds
}

func (m *mockMsg) CTAMessage() *CTAMessage {
	if m.metadata == nil {
		return nil
	}

	var metadata map[string]interface{}
	err := json.Unmarshal(m.metadata, &metadata)
	if err != nil {
		return nil
	}

	if metadata == nil {
		return nil
	}

	if interactionType, ok := metadata["interaction_type"].(string); ok && interactionType == "cta_url" {
		if ctaMessageData, ok := metadata["cta_message"].(map[string]interface{}); ok {
			ctaMessage := &CTAMessage{}
			if displayText, ok := ctaMessageData["display_text"].(string); ok {
				ctaMessage.DisplayText = displayText
			}
			if actionURL, ok := ctaMessageData["url"].(string); ok {
				ctaMessage.URL = actionURL
			}
			return ctaMessage
		}
	}
	return nil
}

func (m *mockMsg) FlowMessage() *FlowMessage {
	if m.metadata == nil {
		return nil
	}

	var metadata map[string]interface{}
	err := json.Unmarshal(m.metadata, &metadata)
	if err != nil {
		return nil
	}

	if metadata == nil {
		return nil
	}

	if interactionType, ok := metadata["interaction_type"].(string); ok && interactionType == "flow_msg" {
		if flowMessageData, ok := metadata["flow_message"].(map[string]interface{}); ok {
			flowMessage := &FlowMessage{}
			if flowID, ok := flowMessageData["flow_id"].(string); ok {
				flowMessage.FlowID = flowID
			}
			if flowScreen, ok := flowMessageData["flow_screen"].(string); ok {
				flowMessage.FlowScreen = flowScreen
			}
			if flowData, ok := flowMessageData["flow_data"].(map[string]interface{}); ok {
				convertedFlowData := map[string]interface{}{}
				for key, value := range flowData {
					convertedFlowData[key] = value
				}
				flowMessage.FlowData = convertedFlowData
			}
			if flowCTA, ok := flowMessageData["flow_cta"].(string); ok {
				flowMessage.FlowCTA = flowCTA
			}
			if flowMode, ok := flowMessageData["flow_mode"].(string); ok {
				flowMessage.FlowMode = flowMode
			}
			if flowToken, ok := flowMessageData["flow_token"].(string); ok {
				flowMessage.FlowToken = flowToken
			}
			return flowMessage
		}
	}
	return nil
}

func (m *mockMsg) OrderDetailsMessage() *OrderDetailsMessage {
	if m.metadata == nil {
		return nil
	}

	var metadata map[string]interface{}
	err := json.Unmarshal(m.metadata, &metadata)
	if err != nil {
		return nil
	}

	if metadata == nil {
		return nil
	}

	if orderDetailsMessageData, ok := metadata["order_details_message"].(map[string]interface{}); ok {
		orderDetailsMessage := &OrderDetailsMessage{}
		if referenceID, ok := orderDetailsMessageData["reference_id"].(string); ok {
			orderDetailsMessage.ReferenceID = referenceID
		}
		if paymentSettings, ok := orderDetailsMessageData["payment_settings"].(map[string]interface{}); ok {
			orderDetailsMessage.PaymentSettings = OrderPaymentSettings{}
			if payment_type, ok := paymentSettings["type"].(string); ok {
				orderDetailsMessage.PaymentSettings.Type = payment_type
			}
			if payment_link, ok := paymentSettings["payment_link"].(string); ok {
				orderDetailsMessage.PaymentSettings.PaymentLink = payment_link
			}
			if pix_config, ok := paymentSettings["pix_config"].(map[string]interface{}); ok {
				orderDetailsMessage.PaymentSettings.PixConfig = OrderPixConfig{}
				if pix_config_key, ok := pix_config["key"].(string); ok {
					orderDetailsMessage.PaymentSettings.PixConfig.Key = pix_config_key
				}
				if pix_config_key_type, ok := pix_config["key_type"].(string); ok {
					orderDetailsMessage.PaymentSettings.PixConfig.KeyType = pix_config_key_type
				}
				if pix_config_merchant_name, ok := pix_config["merchant_name"].(string); ok {
					orderDetailsMessage.PaymentSettings.PixConfig.MerchantName = pix_config_merchant_name
				}
				if pix_config_code, ok := pix_config["code"].(string); ok {
					orderDetailsMessage.PaymentSettings.PixConfig.Code = pix_config_code
				}
			}
			if offsite_card_pay, ok := paymentSettings["offsite_card_pay"].(map[string]interface{}); ok {
				orderDetailsMessage.PaymentSettings.OffsiteCardPay = OffsiteCardPay{}
				if offsite_card_pay_last_four_digits, ok := offsite_card_pay["last_four_digits"].(string); ok {
					orderDetailsMessage.PaymentSettings.OffsiteCardPay.LastFourDigits = offsite_card_pay_last_four_digits
				}
				if offsite_card_pay_credential_id, ok := offsite_card_pay["credential_id"].(string); ok {
					orderDetailsMessage.PaymentSettings.OffsiteCardPay.CredentialID = offsite_card_pay_credential_id
				}
			}
		}
		if totalAmount, ok := orderDetailsMessageData["total_amount"].(float64); ok {
			orderDetailsMessage.TotalAmount = int(totalAmount)
		}
		if orderData, ok := orderDetailsMessageData["order"].(map[string]interface{}); ok {
			orderDetailsMessage.Order = Order{}
			if itemsData, ok := orderData["items"].([]interface{}); ok {
				orderDetailsMessage.Order.Items = make([]OrderItem, len(itemsData))
				for i, item := range itemsData {
					if itemMap, ok := item.(map[string]interface{}); ok {
						itemAmount := itemMap["amount"].(map[string]interface{})
						item := OrderItem{
							RetailerID: itemMap["retailer_id"].(string),
							Name:       itemMap["name"].(string),
							Quantity:   int(itemMap["quantity"].(float64)),
							Amount: OrderAmountWithOffset{
								Value:  int(itemAmount["value"].(float64)),
								Offset: int(itemAmount["offset"].(float64)),
							},
						}

						if itemMap["sale_amount"] != nil {
							saleAmount := itemMap["sale_amount"].(map[string]interface{})
							item.SaleAmount = &OrderAmountWithOffset{
								Value:  int(saleAmount["value"].(float64)),
								Offset: int(saleAmount["offset"].(float64)),
							}
						}

						orderDetailsMessage.Order.Items[i] = item
					}
				}
			}
			if subtotal, ok := orderData["subtotal"].(float64); ok {
				orderDetailsMessage.Order.Subtotal = int(subtotal)
			}
			if taxData, ok := orderData["tax"].(map[string]interface{}); ok {
				orderDetailsMessage.Order.Tax = OrderAmountWithDescription{}
				if value, ok := taxData["value"].(float64); ok {
					orderDetailsMessage.Order.Tax.Value = int(value)
				}
				if description, ok := taxData["description"].(string); ok {
					orderDetailsMessage.Order.Tax.Description = description
				}
			}
			if shippingData, ok := orderData["shipping"].(map[string]interface{}); ok {
				orderDetailsMessage.Order.Shipping = OrderAmountWithDescription{}
				if value, ok := shippingData["value"].(float64); ok {
					orderDetailsMessage.Order.Shipping.Value = int(value)
				}
				if description, ok := shippingData["description"].(string); ok {
					orderDetailsMessage.Order.Shipping.Description = description
				}
			}
			if discountData, ok := orderData["discount"].(map[string]interface{}); ok {
				orderDetailsMessage.Order.Discount = OrderDiscount{}
				if value, ok := discountData["value"].(float64); ok {
					orderDetailsMessage.Order.Discount.Value = int(value)
				}
				if description, ok := discountData["description"].(string); ok {
					orderDetailsMessage.Order.Discount.Description = description
				}
				if programName, ok := discountData["program_name"].(string); ok {
					orderDetailsMessage.Order.Discount.ProgramName = programName
				}
			}
		}
		return orderDetailsMessage
	}

	return nil
}

func (m *mockMsg) Carousel() *Carousel {
	if m.metadata == nil {
		return nil
	}

	var metadata map[string]interface{}
	err := json.Unmarshal(m.metadata, &metadata)
	if err != nil {
		return nil
	}

	interactionType, _ := metadata["interaction_type"].(string)
	if interactionType != "carousel" {
		return nil
	}

	cardsData, ok := metadata["carousel"].([]interface{})
	if !ok || len(cardsData) == 0 {
		return nil
	}

	carousel := &Carousel{Cards: make([]CarouselCard, len(cardsData))}
	for i, cardData := range cardsData {
		if cardMap, ok := cardData.(map[string]interface{}); ok {
			if body, ok := cardMap["body"].(string); ok {
				carousel.Cards[i].Body = body
			}
			if buttonsData, ok := cardMap["buttons"].([]interface{}); ok {
				carousel.Cards[i].Buttons = make([]CarouselCardButton, len(buttonsData))
				for j, btnData := range buttonsData {
					if btnMap, ok := btnData.(map[string]interface{}); ok {
						btn := CarouselCardButton{}
						if subType, ok := btnMap["sub_type"].(string); ok {
							btn.SubType = subType
						}
						if paramsMap, ok := btnMap["parameters"].(map[string]interface{}); ok {
							btn.Parameters = paramsMap
						} else if param, ok := btnMap["parameter"].(string); ok {
							btn.Parameters = map[string]interface{}{"id": param, "title": param}
						}
						carousel.Cards[i].Buttons[j] = btn
					}
				}
			}
		}
	}
	return carousel
}

func (m *mockMsg) Buttons() []ButtonComponent {
	return ButtonsFromMetadata(m.metadata)
}

func (m *mockMsg) ActionType() MsgActionType {
	if m.metadata == nil {
		return MsgActionNone
	}
	actionType, _, _, _ := jsonparser.Get(m.metadata, "action_type")
	return MsgActionType(actionType)
}

func (m *mockMsg) ActionExternalID() string {
	if m.metadata == nil {
		return ""
	}
	actionExternalID, _, _, _ := jsonparser.Get(m.metadata, "action_external_id")
	return string(actionExternalID)
}

func (m *mockMsg) BroadcastID() int64 { return m.broadcastID }

//-----------------------------------------------------------------------------
// Mock status implementation
//-----------------------------------------------------------------------------

type mockMsgStatus struct {
	channel      Channel
	id           MsgID
	oldURN       urns.URN
	newURN       urns.URN
	externalID   string
	status       MsgStatusValue
	failedReason string
	createdOn    time.Time
	metadata     json.RawMessage

	logs []*ChannelLog
}

func (m *mockMsgStatus) ChannelUUID() ChannelUUID { return m.channel.UUID() }
func (m *mockMsgStatus) ID() MsgID                { return m.id }
func (m *mockMsgStatus) EventID() int64           { return int64(m.id) }

func (m *mockMsgStatus) SetUpdatedURN(old, new urns.URN) error {
	m.oldURN = old
	m.newURN = new
	return nil
}
func (m *mockMsgStatus) UpdatedURN() (urns.URN, urns.URN) {
	return m.oldURN, m.newURN
}
func (m *mockMsgStatus) HasUpdatedURN() bool {
	if m.oldURN != urns.NilURN && m.newURN != urns.NilURN {
		return true
	}
	return false
}

func (m *mockMsgStatus) ExternalID() string      { return m.externalID }
func (m *mockMsgStatus) SetExternalID(id string) { m.externalID = id }

func (m *mockMsgStatus) Status() MsgStatusValue          { return m.status }
func (m *mockMsgStatus) SetStatus(status MsgStatusValue) { m.status = status }

func (m *mockMsgStatus) FailedReason() string          { return m.failedReason }
func (m *mockMsgStatus) SetFailedReason(reason string) { m.failedReason = reason }

func (m *mockMsgStatus) Metadata() json.RawMessage            { return m.metadata }
func (m *mockMsgStatus) SetMetadata(metadata json.RawMessage) { m.metadata = metadata }

func (m *mockMsgStatus) Logs() []*ChannelLog    { return m.logs }
func (m *mockMsgStatus) AddLog(log *ChannelLog) { m.logs = append(m.logs, log) }

//-----------------------------------------------------------------------------
// Mock channel event implementation
//-----------------------------------------------------------------------------

type mockChannelEvent struct {
	channel    Channel
	eventType  ChannelEventType
	urn        urns.URN
	createdOn  time.Time
	occurredOn time.Time

	contactName string
	extra       map[string]interface{}

	logs []*ChannelLog
}

func (e *mockChannelEvent) EventID() int64                { return 0 }
func (e *mockChannelEvent) ChannelUUID() ChannelUUID      { return e.channel.UUID() }
func (e *mockChannelEvent) EventType() ChannelEventType   { return e.eventType }
func (e *mockChannelEvent) CreatedOn() time.Time          { return e.createdOn }
func (e *mockChannelEvent) OccurredOn() time.Time         { return e.occurredOn }
func (e *mockChannelEvent) Extra() map[string]interface{} { return e.extra }
func (e *mockChannelEvent) ContactName() string           { return e.contactName }
func (e *mockChannelEvent) URN() urns.URN                 { return e.urn }

func (e *mockChannelEvent) WithExtra(extra map[string]interface{}) ChannelEvent {
	e.extra = extra
	return e
}
func (e *mockChannelEvent) WithContactName(name string) ChannelEvent {
	e.contactName = name
	return e
}
func (e *mockChannelEvent) WithOccurredOn(time time.Time) ChannelEvent {
	e.occurredOn = time
	return e
}

func (e *mockChannelEvent) Logs() []*ChannelLog    { return e.logs }
func (e *mockChannelEvent) AddLog(log *ChannelLog) { e.logs = append(e.logs, log) }

//-----------------------------------------------------------------------------
// Mock Contact implementation
//-----------------------------------------------------------------------------

type mockContact struct {
	channel Channel
	urn     urns.URN
	auth    string
	uuid    ContactUUID
}

func (c *mockContact) UUID() ContactUUID { return c.uuid }

func ReadFile(path string) []byte {
	d, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	return d
}

// PutMedia stores media contents and returns a deterministic public URL for tests.
func (mb *MockBackend) PutMedia(ctx context.Context, channel Channel, filename, contentType string, contents []byte) (string, error) {
	return fmt.Sprintf("https://localhost/media/%s", filename), nil
}

// UpdateChannelConfig updates the channel configuration
func (mb *MockBackend) UpdateChannelConfig(ctx context.Context, channel Channel, config map[string]interface{}) error {
	if mockChannel, ok := channel.(*MockChannel); ok {
		mockChannel.config = config
	}
	return nil
}

// FailUpdateChannelConfigByWabaID makes UpdateChannelConfigByWabaID return err for wabaID.
func (mb *MockBackend) FailUpdateChannelConfigByWabaID(wabaID string, err error) {
	if mb.updateChannelConfigByWabaIDErrors == nil {
		mb.updateChannelConfigByWabaIDErrors = map[string]error{}
	}
	mb.updateChannelConfigByWabaIDErrors[wabaID] = err
}

// UpdatedWabaIDs returns the waba IDs passed to UpdateChannelConfigByWabaID.
func (mb *MockBackend) UpdatedWabaIDs() []string {
	return append([]string(nil), mb.updatedWabaIDs...)
}

// UpdateChannelConfigByWabaID updates the channel configuration for all channels with matching waba_id
func (mb *MockBackend) UpdateChannelConfigByWabaID(ctx context.Context, wabaID string, configUpdates map[string]interface{}) error {
	mb.updatedWabaIDs = append(mb.updatedWabaIDs, wabaID)
	if err := mb.updateChannelConfigByWabaIDErrors[wabaID]; err != nil {
		return err
	}
	return nil
}

// SetAttachmentURLSigner seeds the function used by SignAttachmentURL
func (mb *MockBackend) SetAttachmentURLSigner(signer func(string) (string, error)) {
	mb.attachmentURLSigner = signer
}

// SignAttachmentURL returns the URL signed by the seeded signer, or unchanged if there is none
func (mb *MockBackend) SignAttachmentURL(ctx context.Context, url string) (string, error) {
	if mb.attachmentURLSigner == nil {
		return url, nil
	}
	return mb.attachmentURLSigner(url)
}
