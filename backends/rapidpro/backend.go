package rapidpro

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/gomodule/redigo/redis"
	"github.com/jmoiron/sqlx"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/batch"
	"github.com/nyaruka/courier/metrics"
	"github.com/nyaruka/courier/queue"
	"github.com/nyaruka/courier/utils"
	"github.com/nyaruka/gocommon/storage"
	"github.com/nyaruka/gocommon/urns"
	"github.com/nyaruka/librato"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
)

// the name for our message queue
const msgQueueName = "msgs"

// the name of our set for tracking sends
const sentSetName = "msgs_sent_%s"

// our timeout for backend operations
const backendTimeout = time.Second * 20

// number of messages for loop detection
const msgLoopThreshold = 20

func init() {
	courier.RegisterBackend("rapidpro", newBackend)
}

// GetChannel returns the channel for the passed in type and UUID
func (b *backend) GetChannel(ctx context.Context, ct courier.ChannelType, uuid courier.ChannelUUID) (courier.Channel, error) {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return getChannel(timeout, b.db, ct, uuid)
}

// GetChannelByAddress returns the channel with the passed in type and address
func (b *backend) GetChannelByAddress(ctx context.Context, ct courier.ChannelType, address courier.ChannelAddress) (courier.Channel, error) {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return getChannelByAddress(timeout, b.db, ct, address)
}

// GetChannelsByType returns all active channels with the passed in type.
func (b *backend) GetChannelsByType(ctx context.Context, ct courier.ChannelType) ([]courier.Channel, error) {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	channels, err := getChannelsByType(timeout, b.db, ct)
	if err != nil {
		return nil, err
	}
	out := make([]courier.Channel, len(channels))
	for i, ch := range channels {
		out[i] = ch
	}
	return out, nil
}

// GetChannelByAddressWithRouterToken returns the channel with the passed in type and address and a value from config by key
func (b *backend) GetChannelByAddressWithRouterToken(ctx context.Context, ct courier.ChannelType, address courier.ChannelAddress, routerToken string) (courier.Channel, error) {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return getChannelByAddressWithRouterToken(timeout, b.db, ct, address, routerToken)
}

// GetContact returns the contact for the passed in channel and URN
func (b *backend) GetContact(ctx context.Context, c courier.Channel, urn urns.URN, auth string, name string) (courier.Contact, error) {
	dbChannel := c.(*DBChannel)
	return contactForURN(ctx, b, dbChannel.OrgID_, dbChannel, urn, auth, name)
}

// FindContact looks up a contact by URN without creating one
func (b *backend) FindContact(ctx context.Context, c courier.Channel, urn urns.URN) (courier.Contact, error) {
	dbChannel := c.(*DBChannel)
	contact, err := findContactByURN(ctx, b, dbChannel.OrgID_, urn)
	if err != nil {
		return nil, err
	}
	return contact, nil
}

// GetContactFieldValue returns the current text value for a contact field key.
func (b *backend) GetContactFieldValue(ctx context.Context, c courier.Channel, contact courier.Contact, fieldKey string) (string, error) {
	dbChannel := c.(*DBChannel)
	dbContact := contact.(*DBContact)

	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return getContactFieldValue(timeout, b.db, dbChannel.OrgID_, dbContact.ID_, fieldKey)
}

// IsEmailMailboxBlocked reports whether any active blocked contact in the
// channel's org matches the real mailbox or a +wt- thread variant of it.
func (b *backend) IsEmailMailboxBlocked(ctx context.Context, c courier.Channel, address string) (bool, error) {
	dbChannel, ok := c.(*DBChannel)
	if !ok {
		return false, fmt.Errorf("IsEmailMailboxBlocked requires a *DBChannel, got %T", c)
	}
	return isEmailMailboxBlocked(ctx, b, dbChannel.OrgID_, address)
}

// AddURNtoContact adds a URN to the passed in contact
func (b *backend) AddURNtoContact(ctx context.Context, c courier.Channel, contact courier.Contact, urn urns.URN) (urns.URN, error) {
	tx, err := b.db.BeginTxx(ctx, nil)
	if err != nil {
		return urns.NilURN, err
	}
	dbChannel := c.(*DBChannel)
	dbContact := contact.(*DBContact)
	_, err = contactURNForURN(tx, dbChannel, dbContact.ID_, urn, "")
	if err != nil {
		return urns.NilURN, err
	}
	err = tx.Commit()
	if err != nil {
		return urns.NilURN, err
	}

	return urn, nil
}

const removeURNFromContact = `
UPDATE
	contacts_contacturn
SET
	contact_id = NULL
WHERE
	contact_id = $1 AND
	identity = $2
`

// RemoveURNFromcontact removes a URN from the passed in contact
func (b *backend) RemoveURNfromContact(ctx context.Context, c courier.Channel, contact courier.Contact, urn urns.URN) (urns.URN, error) {
	dbContact := contact.(*DBContact)
	_, err := b.db.ExecContext(ctx, removeURNFromContact, dbContact.ID_, urn.Identity().String())
	if err != nil {
		return urns.NilURN, err
	}
	return urn, nil
}

// ReplaceWhatsAppBSUIDOnContact removes existing WhatsApp BSUID URNs in the same category
// as newURN (regular or parent) on the contact and associates newURN with it.
// Phone number URNs and BSUIDs in other categories are left unchanged.
func (b *backend) ReplaceWhatsAppBSUIDOnContact(ctx context.Context, c courier.Channel, contact courier.Contact, newURN urns.URN) (urns.URN, error) {
	if newURN.Scheme() != urns.WhatsAppScheme || !courier.IsWhatsAppBSUIDOrParentPath(newURN.Path()) {
		return urns.NilURN, fmt.Errorf("ReplaceWhatsAppBSUIDOnContact requires a whatsapp BSUID URN")
	}

	tx, err := b.db.BeginTxx(ctx, nil)
	if err != nil {
		return urns.NilURN, err
	}
	defer tx.Rollback()

	dbChannel := c.(*DBChannel)
	dbContact := contact.(*DBContact)

	contactURNs, err := contactURNsForContact(tx, dbContact.ID_)
	if err != nil {
		return urns.NilURN, err
	}

	newIdentity := string(newURN.Identity())
	newPath := newURN.Path()
	for _, contactURN := range contactURNs {
		if contactURN.Scheme != urns.WhatsAppScheme || !courier.IsWhatsAppBSUIDOrParentPath(contactURN.Path) {
			continue
		}
		if !courier.SameWhatsAppBSUIDCategory(contactURN.Path, newPath) {
			continue
		}
		if contactURN.Identity == newIdentity {
			continue
		}
		if _, err := tx.ExecContext(ctx, removeURNFromContact, dbContact.ID_, contactURN.Identity); err != nil {
			return urns.NilURN, err
		}
	}

	if _, err := contactURNForURN(tx, dbChannel, dbContact.ID_, newURN, ""); err != nil {
		return urns.NilURN, err
	}

	if err := tx.Commit(); err != nil {
		return urns.NilURN, err
	}

	return newURN, nil
}

const updateMsgVisibilityDeleted = `
UPDATE
	msgs_msg
SET
	visibility = 'D'
WHERE
	msgs_msg.id = (SELECT m."id" FROM "msgs_msg" m INNER JOIN "channels_channel" c ON (m."channel_id" = c."id") WHERE (c."uuid" = $1 AND m."external_id" = $2 AND m."direction" = 'I')
RETURNING
	msgs_msg.id
`

// DeleteMsgWithExternalID delete a message we receive an event that it should be deleted
func (b *backend) DeleteMsgWithExternalID(ctx context.Context, channel courier.Channel, externalID string) error {
	_, err := b.db.ExecContext(ctx, updateMsgVisibilityDeleted, channel.UUID().String(), externalID)
	if err != nil {
		return err
	}
	return nil
}

// NewIncomingMsg creates a new message from the given params
func (b *backend) NewIncomingMsg(channel courier.Channel, urn urns.URN, text string) courier.Msg {
	// remove any control characters
	text = utils.CleanString(text)

	// create our msg
	msg := newMsg(MsgIncoming, channel, urn, text)

	// set received on to now
	msg.WithReceivedOn(time.Now().UTC())

	// have we seen this msg in the past period?
	prevUUID := checkMsgSeen(b, msg)
	if prevUUID != courier.NilMsgUUID {
		// if so, use its UUID and that we've been written
		msg.UUID_ = prevUUID
		msg.alreadyWritten = true
	}
	return msg
}

// NewOutgoingMsg creates a new outgoing message from the given params
func (b *backend) NewOutgoingMsg(channel courier.Channel, urn urns.URN, text string) courier.Msg {
	return newMsg(MsgOutgoing, channel, urn, text)
}

// PopNextOutgoingMsg pops the next message that needs to be sent
func (b *backend) PopNextOutgoingMsg(ctx context.Context) (courier.Msg, error) {
	// pop the next message off our queue
	rc := b.redisPool.Get()
	defer rc.Close()

	token, msgJSON, err := queue.PopFromQueue(rc, msgQueueName)
	for token == queue.Retry {
		token, msgJSON, err = queue.PopFromQueue(rc, msgQueueName)
	}

	if msgJSON != "" {
		dbMsg := &DBMsg{}
		err = json.Unmarshal([]byte(msgJSON), dbMsg)
		if err != nil {
			queue.MarkComplete(rc, msgQueueName, token)
			return nil, fmt.Errorf("unable to unmarshal message '%s': %s", msgJSON, err)
		}
		// populate the channel on our db msg
		channel, err := b.GetChannel(ctx, courier.AnyChannelType, dbMsg.ChannelUUID_)
		if err != nil {
			queue.MarkComplete(rc, msgQueueName, token)
			return nil, err
		}
		dbMsg.channel = channel.(*DBChannel)
		dbMsg.workerToken = token

		// clear out our seen incoming messages
		clearMsgSeen(rc, dbMsg)

		return dbMsg, nil
	}

	return nil, nil
}

var luaSent = redis.NewScript(3,
	`-- KEYS: [TodayKey, YesterdayKey, MsgID]
     local found = redis.call("sismember", KEYS[1], KEYS[3])
     if found == 1 then
	   return 1
     end

     return redis.call("sismember", KEYS[2], KEYS[3])
`)

// WasMsgSent returns whether the passed in message has already been sent
func (b *backend) WasMsgSent(ctx context.Context, id courier.MsgID) (bool, error) {
	rc := b.redisPool.Get()
	defer rc.Close()

	todayKey := fmt.Sprintf(sentSetName, time.Now().UTC().Format("2006_01_02"))
	yesterdayKey := fmt.Sprintf(sentSetName, time.Now().Add(time.Hour*-24).UTC().Format("2006_01_02"))
	return redis.Bool(luaSent.Do(rc, todayKey, yesterdayKey, id.String()))
}

var luaClearSent = redis.NewScript(3,
	`-- KEYS: [TodayKey, YesterdayKey, MsgID]
	 redis.call("srem", KEYS[1], KEYS[3])
     redis.call("srem", KEYS[2], KEYS[3])
`)

func (b *backend) ClearMsgSent(ctx context.Context, id courier.MsgID) error {
	rc := b.redisPool.Get()
	defer rc.Close()

	todayKey := fmt.Sprintf(sentSetName, time.Now().UTC().Format("2006_01_02"))
	yesterdayKey := fmt.Sprintf(sentSetName, time.Now().Add(time.Hour*-24).UTC().Format("2006_01_02"))
	_, err := luaClearSent.Do(rc, todayKey, yesterdayKey, id.String())
	return err
}

var luaMsgLoop = redis.NewScript(3, `-- KEYS: [key, contact_id, text]
	local key = KEYS[1]
	local contact_id = KEYS[2]
	local text = KEYS[3]
	local count = 1

    -- try to look up in window
	local record = redis.call("hget", key, contact_id)
	if record then
		local record_count = tonumber(string.sub(record, 1, 2))
		local record_text = string.sub(record, 4, -1)

		if record_text == text then 
			count = math.min(record_count + 1, 99)
		else
			count = 1
		end		
	end

	-- create our new record with our updated count
	record = string.format("%02d:%s", count, text)

	-- write our new record with updated count
	redis.call("hset", key, contact_id, record)

	-- sets its expiration
	redis.call("expire", key, 300)

	return count
`)

// IsMsgLoop checks whether the passed in message is part of a loop
func (b *backend) IsMsgLoop(ctx context.Context, msg courier.Msg) (bool, error) {
	m := msg.(*DBMsg)

	// things that aren't replies can't be loops, neither do we count retries
	if m.ResponseToID_ == courier.NilMsgID || m.ErrorCount_ > 0 {
		return false, nil
	}

	// otherwise run our script to check whether this is a loop in the past 5 minutes
	rc := b.redisPool.Get()
	defer rc.Close()

	keyTime := time.Now().UTC().Round(time.Minute * 5)
	key := fmt.Sprintf(sentSetName, fmt.Sprintf("loop_msgs:%s", keyTime.Format("2006-01-02-15:04")))
	count, err := redis.Int(luaMsgLoop.Do(rc, key, m.ContactID_, m.Text_))
	if err != nil {
		return false, errors.Wrapf(err, "error while checking for msg loop")
	}

	if count >= msgLoopThreshold {
		return true, nil
	}
	return false, nil
}

// MarkOutgoingMsgComplete marks the passed in message as having completed processing, freeing up a worker for that channel
func (b *backend) MarkOutgoingMsgComplete(ctx context.Context, msg courier.Msg, status courier.MsgStatus) {
	rc := b.redisPool.Get()
	defer rc.Close()

	dbMsg := msg.(*DBMsg)

	queue.MarkComplete(rc, msgQueueName, dbMsg.workerToken)

	// mark as sent in redis as well if this was actually wired or sent
	if status != nil && (status.Status() == courier.MsgSent || status.Status() == courier.MsgWired) {
		dateKey := fmt.Sprintf(sentSetName, time.Now().UTC().Format("2006_01_02"))
		rc.Send("sadd", dateKey, msg.ID().String())
		rc.Send("expire", dateKey, 60*60*24*2)
		_, err := rc.Do("")
		if err != nil {
			logrus.WithError(err).WithField("sent_msgs_key", dateKey).Error("unable to add new unsent message")
		}

		// if our msg has an associated session and timeout, update that
		if dbMsg.SessionWaitStartedOn_ != nil {
			err = updateSessionTimeout(ctx, b, dbMsg.SessionID_, *dbMsg.SessionWaitStartedOn_, dbMsg.SessionTimeout_)
			if err != nil {
				logrus.WithError(err).WithField("session_id", dbMsg.SessionID_).Error("unable to update session timeout")
			}
		}
	}
}

// WriteSellerEcho inserts a seller echo and queues seller_msg_event under the backend timeout.
func (b *backend) WriteSellerEcho(ctx context.Context, channel courier.Channel, urn urns.URN, text string, attachments []string, externalID string, sentOn time.Time) (courier.Msg, bool, error) {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return writeSellerEcho(timeout, b, channel, urn, text, attachments, externalID, sentOn)
}

// WriteIGDMHandoff inserts an incoming Instagram secondary DM and queues ig_dm_handoff under the backend timeout.
func (b *backend) WriteIGDMHandoff(ctx context.Context, msg courier.Msg, trigger string, extra map[string]interface{}) (courier.Msg, bool, error) {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return writeIGDMHandoff(timeout, b, msg, trigger, extra)
}

// WriteMsg writes the passed in message to our store
func (b *backend) WriteMsg(ctx context.Context, m courier.Msg) error {
	// Check if this is an action from context
	if isAction, ok := ctx.Value("is_action").(bool); ok && isAction {
		// Skip message writing for actions
		return nil
	}

	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return writeMsg(timeout, b, m)
}

// NewStatusUpdateForID creates a new Status object for the given message id
func (b *backend) NewMsgStatusForID(channel courier.Channel, id courier.MsgID, status courier.MsgStatusValue) courier.MsgStatus {
	return newMsgStatus(channel, id, "", status)
}

// NewStatusUpdateForID creates a new Status object for the given message id
func (b *backend) NewMsgStatusForExternalID(channel courier.Channel, externalID string, status courier.MsgStatusValue) courier.MsgStatus {
	return newMsgStatus(channel, courier.NilMsgID, externalID, status)
}

// WriteMsgStatus writes the passed in MsgStatus to our store
func (b *backend) WriteMsgStatus(ctx context.Context, status courier.MsgStatus) error {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	if status.HasUpdatedURN() {
		err := b.updateContactURN(ctx, status)
		if err != nil {
			return errors.Wrap(err, "error updating contact URN")
		}
	}
	// if we have an ID, we can have our batch commit for us
	if status.ID() != courier.NilMsgID {
		b.statusCommitter.Queue(status.(*DBMsgStatus))
	} else {
		// otherwise, write normally (synchronously)
		err := writeMsgStatus(timeout, b, status)
		if err != nil {
			return err
		}
	}

	// if we have an id and are marking an outgoing msg as errored, then clear our sent flag
	if status.ID() != courier.NilMsgID && status.Status() == courier.MsgErrored {
		err := b.ClearMsgSent(ctx, status.ID())
		if err != nil {
			logrus.WithError(err).WithField("msg", status.ID().String()).Error("error clearing sent flags")
		}
	}

	return nil
}

// updateContactURN updates contact URN according to the old/new URNs from status
func (b *backend) updateContactURN(ctx context.Context, status courier.MsgStatus) error {
	old, new := status.UpdatedURN()

	// retrieve channel
	channel, err := b.GetChannel(ctx, courier.AnyChannelType, status.ChannelUUID())
	if err != nil {
		return errors.Wrap(err, "error retrieving channel")
	}
	dbChannel := channel.(*DBChannel)
	tx, err := b.db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	// retrieve the old URN
	oldContactURN, err := selectContactURN(tx, dbChannel.OrgID(), old)
	if err != nil {
		return errors.Wrap(err, "error retrieving old contact URN")
	}
	// retrieve the new URN
	newContactURN, err := selectContactURN(tx, dbChannel.OrgID(), new)
	if err != nil {
		// only update the old URN path if the new URN doesn't exist
		if err == sql.ErrNoRows {
			oldContactURN.Path = new.Path()
			oldContactURN.Identity = string(new.Identity())

			err = fullyUpdateContactURN(tx, oldContactURN)
			if err != nil {
				tx.Rollback()
				return errors.Wrap(err, "error updating old contact URN")
			}
			return tx.Commit()
		}
		return errors.Wrap(err, "error retrieving new contact URN")
	}

	// only update the new URN if it doesn't have an associated contact
	if newContactURN.ContactID == NilContactID {
		newContactURN.ContactID = oldContactURN.ContactID
	}
	// remove contact association from old URN
	oldContactURN.ContactID = NilContactID

	// update URNs
	err = fullyUpdateContactURN(tx, newContactURN)
	if err != nil {
		tx.Rollback()
		return errors.Wrap(err, "error updating new contact URN")
	}
	err = fullyUpdateContactURN(tx, oldContactURN)
	if err != nil {
		tx.Rollback()
		return errors.Wrap(err, "error updating old contact URN")
	}
	return tx.Commit()
}

// NewChannelEvent creates a new channel event with the passed in parameters
func (b *backend) NewChannelEvent(channel courier.Channel, eventType courier.ChannelEventType, urn urns.URN) courier.ChannelEvent {
	return newChannelEvent(channel, eventType, urn)
}

// WriteChannelEvent writes the passed in channel even returning any error
func (b *backend) WriteChannelEvent(ctx context.Context, event courier.ChannelEvent) error {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return writeChannelEvent(timeout, b, event)
}

// WriteChannelLogs persists the passed in logs to our database, for rapidpro we swallow all errors, logging isn't critical
func (b *backend) WriteChannelLogs(ctx context.Context, logs []*courier.ChannelLog) error {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	for _, l := range logs {
		err := writeChannelLog(timeout, b, l)
		if err != nil {
			logrus.WithError(err).Error("error writing channel log")
		}
	}
	return nil
}

// WriteContactLastSeen writes the passed in contact last seen to our backend
func (b *backend) WriteContactLastSeen(ctx context.Context, msg courier.Msg, lastSeenOn time.Time) error {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	dbChannel := msg.Channel().(*DBChannel)
	contact, err := contactForURN(ctx, b, dbChannel.OrgID(), dbChannel, msg.URN(), "", msg.ContactName())
	if err != nil {
		return errors.Wrap(err, "error getting contact")
	}

	contactLastSeen := &DBContactLastSeen{
		ID_:         contact.ID(),
		LastSeenOn_: lastSeenOn,
	}

	// if we have an id, we can have our batch commit for us
	if contactLastSeen.ID_ != NilContactID {
		b.contactLastSeenCommitter.Queue(contactLastSeen)
	} else {
		// otherwise, write normally (synchronously)
		err := writeContactLastSeen(timeout, b, contact, lastSeenOn)
		if err != nil {
			return err
		}
	}

	return nil
}

// WriteCtwaToDB writes the passed in ctwa event to our backend
func (b *backend) WriteCtwaToDB(ctx context.Context, event courier.CtwaEvent) error {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return writeCtwa(timeout, b, event)
}

// WriteWAConversationHandover writes the passed in WA conversation handover to our backend
func (b *backend) WriteWAConversationHandover(ctx context.Context, event courier.WAConversationHandoverEvent) error {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	return writeWAConversationHandover(timeout, b, event)
}

// Check if external ID has been seen in a period
func (b *backend) CheckExternalIDSeen(msg courier.Msg) courier.Msg {
	var prevUUID = checkExternalIDSeen(b, msg)
	m := msg.(*DBMsg)
	if prevUUID != courier.NilMsgUUID {
		// if so, use its UUID and that we've been written
		m.UUID_ = prevUUID
		m.alreadyWritten = true
	}
	return m
}

// Mark a external ID as seen for a period
func (b *backend) WriteExternalIDSeen(msg courier.Msg) {
	writeExternalIDSeen(b, msg)
}

// Health returns the health of this backend as a string, returning "" if all is well
func (b *backend) Health() string {
	// test redis
	rc := b.redisPool.Get()
	defer rc.Close()
	_, redisErr := rc.Do("PING")

	// test our db
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	dbErr := b.db.PingContext(ctx)
	cancel()

	health := bytes.Buffer{}
	if redisErr != nil {
		health.WriteString(fmt.Sprintf("\n% 16s: %v", "redis err", redisErr))
	}
	if dbErr != nil {
		health.WriteString(fmt.Sprintf("\n% 16s: %v", "db err", dbErr))
	}

	return health.String()
}

// Heartbeat is called every minute, we log our queue depth to librato
func (b *backend) Heartbeat() error {
	rc := b.redisPool.Get()
	defer rc.Close()

	active, err := redis.Strings(rc.Do("zrange", fmt.Sprintf("%s:active", msgQueueName), "0", "-1"))
	if err != nil {
		return errors.Wrapf(err, "error getting active queues")
	}
	throttled, err := redis.Strings(rc.Do("zrange", fmt.Sprintf("%s:throttled", msgQueueName), "0", "-1"))
	if err != nil {
		return errors.Wrapf(err, "error getting throttled queues")
	}
	queues := append(active, throttled...)

	prioritySize := 0
	bulkSize := 0
	for _, queue := range queues {
		q := fmt.Sprintf("%s/1", queue)
		count, err := redis.Int(rc.Do("zcard", q))
		if err != nil {
			return errors.Wrapf(err, "error getting size of priority queue: %s", q)
		}
		prioritySize += count

		q = fmt.Sprintf("%s/0", queue)
		count, err = redis.Int(rc.Do("zcard", q))
		if err != nil {
			return errors.Wrapf(err, "error getting size of bulk queue: %s", q)
		}
		bulkSize += count
	}

	// log our total
	librato.Gauge("courier.bulk_queue", float64(bulkSize))
	librato.Gauge("courier.priority_queue", float64(prioritySize))
	metrics.SetBulkQueueSize(float64(bulkSize))
	metrics.SetPriorityQueueSize(float64(prioritySize))
	logrus.WithField("bulk_queue", bulkSize).WithField("priority_queue", prioritySize).Info("heartbeat queue sizes calculated")

	return nil
}

// Status returns information on our queue sizes, number of workers etc..
func (b *backend) Status() string {
	rc := b.redisPool.Get()
	defer rc.Close()

	status := bytes.Buffer{}
	status.WriteString("------------------------------------------------------------------------------------\n")
	status.WriteString("     Size | Bulk Size | Workers | TPS | Type | Channel              \n")
	status.WriteString("------------------------------------------------------------------------------------\n")

	var queue string
	var workers float64

	// get all our queues
	rc.Send("zrevrangebyscore", fmt.Sprintf("%s:active", msgQueueName), "+inf", "-inf", "withscores")
	rc.Send("zrevrangebyscore", fmt.Sprintf("%s:throttled", msgQueueName), "+inf", "-inf", "withscores")
	rc.Flush()

	active, err := redis.Values(rc.Receive())
	if err != nil {
		return fmt.Sprintf("unable to read active queues: %v", err)
	}
	throttled, err := redis.Values(rc.Receive())
	if err != nil {
		return fmt.Sprintf("unable to read throttled queues: %v", err)
	}
	values := append(active, throttled...)

	for len(values) > 0 {
		values, err = redis.Scan(values, &queue, &workers)
		if err != nil {
			return fmt.Sprintf("error reading active queues: %v", err)
		}

		// our queue name is in the format msgs:uuid|tps, break it apart
		queue = strings.TrimPrefix(queue, "msgs:")
		parts := strings.Split(queue, "|")
		if len(parts) != 2 {
			return fmt.Sprintf("error parsing queue name '%s'", queue)
		}
		uuid := parts[0]
		tps := parts[1]

		// try to look up our channel
		channelUUID, _ := courier.NewChannelUUID(uuid)
		channel, err := getChannel(context.Background(), b.db, courier.AnyChannelType, channelUUID)
		channelType := "!!"
		if err == nil {
			channelType = channel.ChannelType().String()
		}

		// get # of items in our normal queue
		size, err := redis.Int64(rc.Do("zcard", fmt.Sprintf("%s:%s/1", msgQueueName, queue)))
		if err != nil {
			return fmt.Sprintf("error reading queue size: %v", err)
		}

		// get # of items in the bulk queue
		bulkSize, err := redis.Int64(rc.Do("zcard", fmt.Sprintf("%s:%s/0", msgQueueName, queue)))
		if err != nil {
			return fmt.Sprintf("error reading bulk queue size: %v", err)
		}

		status.WriteString(fmt.Sprintf("% 9d   % 9d   % 7d   % 3s   % 4s   %s\n", size, bulkSize, int(workers), tps, channelType, uuid))
	}

	return status.String()
}

// Start starts our RapidPro backend, this tests our various connections and starts our spool flushers
func (b *backend) Start() error {
	// parse and test our redis config
	log := logrus.WithFields(logrus.Fields{
		"comp":  "backend",
		"state": "starting",
	})
	log.Info("starting backend")

	// parse and test our db config
	dbURL, err := url.Parse(b.config.DB)
	if err != nil {
		return fmt.Errorf("unable to parse DB URL '%s': %s", b.config.DB, err)
	}

	if dbURL.Scheme != "postgres" {
		return fmt.Errorf("invalid DB URL: '%s', only postgres is supported", b.config.DB)
	}

	// build our db
	db, err := sqlx.Open("postgres", b.config.DB)
	if err != nil {
		return fmt.Errorf("unable to open DB with config: '%s': %s", b.config.DB, err)
	}

	// configure our pool
	b.db = db
	b.db.SetMaxIdleConns(4)
	b.db.SetMaxOpenConns(16)

	// try connecting
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	err = b.db.PingContext(ctx)
	cancel()
	if err != nil {
		log.WithError(err).Error("db not reachable")
	} else {
		log.Info("db ok")
	}

	// parse and test our redis config
	redisURL, err := url.Parse(b.config.Redis)
	if err != nil {
		return fmt.Errorf("unable to parse Redis URL '%s': %s", b.config.Redis, err)
	}

	// create our pool
	redisPool := &redis.Pool{
		Wait:        true,              // makes callers wait for a connection
		MaxActive:   8,                 // only open this many concurrent connections at once
		MaxIdle:     4,                 // only keep up to this many idle
		IdleTimeout: 240 * time.Second, // how long to wait before reaping a connection
		Dial: func() (redis.Conn, error) {
			conn, err := redis.Dial("tcp", fmt.Sprintf("%s", redisURL.Host))
			if err != nil {
				return nil, err
			}

			// send auth if required
			if redisURL.User != nil {
				pass, authRequired := redisURL.User.Password()
				if authRequired {
					if _, err := conn.Do("AUTH", pass); err != nil {
						conn.Close()
						return nil, err
					}
				}
			}

			// switch to the right DB
			_, err = conn.Do("SELECT", strings.TrimLeft(redisURL.Path, "/"))
			return conn, err
		},
	}
	b.redisPool = redisPool

	// test our redis connection
	conn := redisPool.Get()
	defer conn.Close()
	_, err = conn.Do("PING")
	if err != nil {
		log.WithError(err).Error("redis not reachable")
	} else {
		log.Info("redis ok")
	}

	// start our dethrottler if we are going to be doing some sending
	if b.config.MaxWorkers > 0 {
		queue.StartDethrottler(redisPool, b.stopChan, b.waitGroup, msgQueueName)
	}

	// create our storage (S3 or file system)
	if b.config.AWSAccessKeyID != "" || b.config.S3UseIamRole {
		s3Opts := &storage.S3Options{
			AWSAccessKeyID:     b.config.AWSAccessKeyID,     // can be empty for IAM role
			AWSSecretAccessKey: b.config.AWSSecretAccessKey, // can be empty for IAM role
			Region:             b.config.S3Region,
			DisableSSL:         b.config.S3DisableSSL,
			ForcePathStyle:     b.config.S3ForcePathStyle,
			MaxRetries:         3,
		}
		// Only set endpoint if explicitly configured (non-empty)
		// Empty endpoint allows SDK to auto-discover endpoints (required for IAM role/WebIdentity)
		if b.config.S3Endpoint != "" {
			s3Opts.Endpoint = b.config.S3Endpoint
		}
		s3Client, err := storage.NewS3Client(s3Opts)
		if err != nil {
			return err
		}
		b.storage = storage.NewS3(s3Client, b.config.S3MediaBucket, b.config.S3Region, 32)

		b.attachmentURLSigner, err = newAttachmentURLSigner(b.config, s3Opts)
		if err != nil {
			return err
		}
	} else {
		b.storage = storage.NewFS("_storage")
	}

	// test our storage
	ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
	err = b.storage.Test(ctx)
	cancel()
	if err != nil {
		log.WithError(err).Error(b.storage.Name() + " storage not available")
	} else {
		log.Info(b.storage.Name() + " storage ok")
	}

	// make sure our spool dirs are writable
	err = courier.EnsureSpoolDirPresent(b.config.SpoolDir, "msgs")
	if err == nil {
		err = courier.EnsureSpoolDirPresent(b.config.SpoolDir, "statuses")
	}
	if err == nil {
		err = courier.EnsureSpoolDirPresent(b.config.SpoolDir, "events")
	}
	if err == nil {
		err = courier.EnsureSpoolDirPresent(b.config.SpoolDir, "ctwa")
	}
	if err == nil {
		err = courier.EnsureSpoolDirPresent(b.config.SpoolDir, "conversion_events")
	}
	if err != nil {
		log.WithError(err).Error("spool directories not writable")
	} else {
		log.Info("spool directories ok")
	}

	// create our status committer and start it
	b.statusCommitter = batch.NewCommitter("status committer", b.db, bulkUpdateMsgStatusSQL, time.Millisecond*500, b.committerWG,
		func(err error, value batch.Value) {
			logrus.WithField("comp", "status committer").WithError(err).Error("error writing status")
			err = courier.WriteToSpool(b.config.SpoolDir, "statuses", value)
			if err != nil {
				logrus.WithField("comp", "status committer").WithError(err).Error("error writing status to spool")
			}
		})
	b.statusCommitter.Start()

	// create our log committer and start it
	b.logCommitter = batch.NewCommitter("log committer", b.db, insertLogSQL, time.Millisecond*500, b.committerWG,
		func(err error, value batch.Value) {
			logrus.WithField("comp", "log committer").WithError(err).Error("error writing channel log")
		})
	b.logCommitter.Start()

	// create our contact last seen committer and start it
	b.contactLastSeenCommitter = batch.NewCommitter("contact last seen committer", b.db, updateContactLastSeenSQL, time.Millisecond*500, b.committerWG,
		func(err error, value batch.Value) {
			logrus.WithField("comp", "contact last seen committer").WithError(err).Error("error writing contact last seen")
			err = courier.WriteToSpool(b.config.SpoolDir, "contact_last_seens", value)
			if err != nil {
				logrus.WithField("comp", "contact last seen committer").WithError(err).Error("error writing contact last seen to spool")
			}
		})
	b.contactLastSeenCommitter.Start()

	b.templateLastDispatchWorker = newTemplateLastDispatchWorker(b.db)
	b.templateLastDispatchWorker.start()

	// register and start our spool flushers
	courier.RegisterFlusher(path.Join(b.config.SpoolDir, "msgs"), b.flushMsgFile)
	courier.RegisterFlusher(path.Join(b.config.SpoolDir, "statuses"), b.flushStatusFile)
	courier.RegisterFlusher(path.Join(b.config.SpoolDir, "events"), b.flushChannelEventFile)
	courier.RegisterFlusher(path.Join(b.config.SpoolDir, "contact_last_seens"), b.flushContactLastSeenFile)
	courier.RegisterFlusher(path.Join(b.config.SpoolDir, "ctwa"), b.flushCtwaFile)
	courier.RegisterFlusher(path.Join(b.config.SpoolDir, "wa_conversation_handover"), b.flushWAConversationHandoverFile)
	courier.RegisterFlusher(path.Join(b.config.SpoolDir, "conversion_events"), b.flushConversationStartedFile)
	logrus.WithFields(logrus.Fields{
		"comp":  "backend",
		"state": "started",
	}).Info("backend started")

	return nil
}

// Stop stops our RapidPro backend, closing our db and redis connections
func (b *backend) Stop() error {
	// close our stop channel
	close(b.stopChan)

	// wait for our threads to exit
	b.waitGroup.Wait()
	return nil
}

func (b *backend) Cleanup() error {
	// stop our status committer
	if b.statusCommitter != nil {
		b.statusCommitter.Stop()
	}

	// stop our log committer
	if b.logCommitter != nil {
		b.logCommitter.Stop()
	}

	// stop our contact last seen committer
	if b.contactLastSeenCommitter != nil {
		b.contactLastSeenCommitter.Stop()
	}

	if b.templateLastDispatchWorker != nil {
		b.templateLastDispatchWorker.stop()
	}

	// wait for them to flush fully
	b.committerWG.Wait()

	// close our db and redis pool
	if b.db != nil {
		b.db.Close()
	}
	return b.redisPool.Close()
}

// RedisPool returns the redisPool for this backend
func (b *backend) RedisPool() *redis.Pool {
	return b.redisPool
}

// NewBackend creates a new RapidPro backend
func newBackend(config *courier.Config) courier.Backend {
	return &backend{
		config: config,

		stopChan:  make(chan bool),
		waitGroup: &sync.WaitGroup{},

		committerWG: &sync.WaitGroup{},
	}
}

type backend struct {
	config *courier.Config

	statusCommitter          batch.Committer
	logCommitter             batch.Committer
	contactLastSeenCommitter batch.Committer
	templateLastDispatchWorker *templateLastDispatchWorker
	committerWG              *sync.WaitGroup

	db        *sqlx.DB
	redisPool *redis.Pool
	storage   storage.Storage
	awsCreds  *credentials.Credentials

	// nil when attachments are stored on the file system
	attachmentURLSigner *storage.S3URLSigner

	popScript *redis.Script

	stopChan  chan bool
	waitGroup *sync.WaitGroup
}

func (b *backend) GetRunEventsByMsgUUIDFromDB(ctx context.Context, msgUUID string) ([]courier.RunEvent, error) {
	events := []courier.RunEvent{}
	jsonEvents, err := GetRunEventsJSONByMsgUUIDFromDB(ctx, b.db, msgUUID)
	if err != nil {
		return nil, err
	}
	if jsonEvents == "" {
		return events, nil
	}
	err = json.Unmarshal([]byte(jsonEvents), &events)
	if err != nil {
		return nil, err
	}
	return events, nil
}

func (b *backend) GetMessage(ctx context.Context, msgUUID string) (courier.Msg, error) {
	return GetMsgByUUID(b, msgUUID)
}

const selectContactURNByExternalIDSQL = `
SELECT
	u.identity
FROM
	msgs_msg m
JOIN contacts_contacturn u ON u.id = m.contact_urn_id
WHERE
	m.channel_id = $1 AND
	m.external_id = $2
ORDER BY
	m.id DESC
LIMIT 1
`

// LookupContactURNByExternalID returns the contact URN attached to the most
// recent message on the channel with the given external_id. Missing rows
// return NilURN so the caller can try another Message-ID.
func (b *backend) LookupContactURNByExternalID(ctx context.Context, channel courier.Channel, externalID string) (urns.URN, error) {
	if externalID == "" {
		return urns.NilURN, nil
	}
	dbChannel, ok := channel.(*DBChannel)
	if !ok {
		return urns.NilURN, fmt.Errorf("LookupContactURNByExternalID requires a *DBChannel, got %T", channel)
	}

	var identity string
	err := b.db.GetContext(ctx, &identity, selectContactURNByExternalIDSQL, dbChannel.ID(), externalID)
	if err == sql.ErrNoRows {
		return urns.NilURN, nil
	}
	if err != nil {
		return urns.NilURN, err
	}
	return urns.Parse(identity)
}

// LookupMsgByExternalID resolves a channel + external_id pair to the message
// row, used to thread replies (e.g. email Message-ID -> In-Reply-To).
func (b *backend) LookupMsgByExternalID(ctx context.Context, channel courier.Channel, externalID string) (courier.Msg, error) {
	if externalID == "" {
		return nil, courier.ErrMsgNotFound
	}
	dbChannel, ok := channel.(*DBChannel)
	if !ok {
		return nil, fmt.Errorf("LookupMsgByExternalID requires a *DBChannel, got %T", channel)
	}
	return GetMsgByExternalID(ctx, b, dbChannel.ID(), externalID)
}

// LookupMsgByID resolves a Temba message id to its row, including metadata.
func (b *backend) LookupMsgByID(ctx context.Context, id courier.MsgID) (courier.Msg, error) {
	if id == courier.NilMsgID {
		return nil, courier.ErrMsgNotFound
	}
	return GetMsgByIDWithMetadata(ctx, b, id)
}

// LookupLastMsgWithExternalID returns the latest visible message on the channel
// for the contact that carries an external_id (e.g. email Message-ID).
func (b *backend) LookupLastMsgWithExternalID(ctx context.Context, channel courier.Channel, urn urns.URN) (courier.Msg, error) {
	if urn == urns.NilURN {
		return nil, courier.ErrMsgNotFound
	}
	dbChannel, ok := channel.(*DBChannel)
	if !ok {
		return nil, fmt.Errorf("LookupLastMsgWithExternalID requires a *DBChannel, got %T", channel)
	}
	return GetLastMsgWithExternalID(ctx, b, dbChannel.ID(), string(urn.Identity()))
}

// LookupLastMsgByContactURN returns the latest visible message on the channel
// for the contact URN, including rows with an empty external_id.
func (b *backend) LookupLastMsgByContactURN(ctx context.Context, channel courier.Channel, urn urns.URN) (courier.Msg, error) {
	if urn == urns.NilURN {
		return nil, courier.ErrMsgNotFound
	}
	dbChannel, ok := channel.(*DBChannel)
	if !ok {
		return nil, fmt.Errorf("LookupLastMsgByContactURN requires a *DBChannel, got %T", channel)
	}
	return GetLastMsgByContactURN(ctx, b, dbChannel.ID(), string(urn.Identity()))
}

func (b *backend) GetProjectUUIDFromChannelUUID(ctx context.Context, channelUUID courier.ChannelUUID) (string, error) {
	return getProjectUUIDFromChannelUUID(ctx, b.db, channelUUID.String())
}

// newAttachmentURLSigner creates a signer for our media bucket plus the extra buckets in S3SignedBuckets
func newAttachmentURLSigner(config *courier.Config, s3Opts *storage.S3Options) (*storage.S3URLSigner, error) {
	expiration := time.Duration(config.S3PresignedURLExpiration) * time.Hour
	if expiration <= 0 || expiration > storage.MaxPresignExpiration {
		return nil, fmt.Errorf("S3PresignedURLExpiration must be between 1 and %d hours, got %d", int(storage.MaxPresignExpiration.Hours()), config.S3PresignedURLExpiration)
	}

	buckets := append([]string{config.S3MediaBucket}, strings.Split(config.S3SignedBuckets, ",")...)
	return storage.NewS3URLSigner(s3Opts, buckets)
}

// SignAttachmentURL returns a presigned URL for attachments stored in our S3 buckets, other URLs are returned unchanged
func (b *backend) SignAttachmentURL(ctx context.Context, attachmentURL string) (string, error) {
	if b.attachmentURLSigner == nil {
		return attachmentURL, nil
	}

	signedURL, _, err := b.attachmentURLSigner.Sign(attachmentURL, time.Duration(b.config.S3PresignedURLExpiration)*time.Hour)
	return signedURL, err
}
