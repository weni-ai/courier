package rapidpro

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/gocommon/urns"
	"github.com/nyaruka/null"
	"github.com/sirupsen/logrus"
)

// maxWAConversationHandoverContextRunes matches handlers/facebookapp.maxWAHandoverContextTextLen.
// The prefix "[truncated]" sits outside the cap, same as truncateWAHandoverContextText.
const maxWAConversationHandoverContextRunes = 32000

var upsertWAConversationHandoverSQL = fmt.Sprintf(`
INSERT INTO wa_conversation_handover
	(org_id, channel_id, contact_id, contact_urn, context_type, context_text, context_payload,
	 previous_owner_app_id, previous_owner_app_role, previous_owner_business_id, handover_metadata,
	 occurred_on, created_on)
VALUES
	(:org_id, :channel_id, :contact_id, :contact_urn, :context_type, :context_text, :context_payload,
	 :previous_owner_app_id, :previous_owner_app_role, :previous_owner_business_id, :handover_metadata,
	 :occurred_on, NOW())
ON CONFLICT (channel_id, contact_id) WHERE consumed_on IS NULL DO UPDATE SET
	contact_urn = EXCLUDED.contact_urn,
	context_type = CASE
		WHEN wa_conversation_handover.context_type = 'history' OR EXCLUDED.context_type = 'history' THEN 'history'
		ELSE 'summary'
	END,
	context_text = (
		SELECT CASE
			WHEN char_length(c.txt) <= %[1]d THEN c.txt
			ELSE '[truncated]' || right(c.txt, %[1]d)
		END
		FROM (
			SELECT CASE
				WHEN wa_conversation_handover.context_text = '' THEN EXCLUDED.context_text
				WHEN EXCLUDED.context_text = '' THEN wa_conversation_handover.context_text
				ELSE wa_conversation_handover.context_text || chr(10) || EXCLUDED.context_text
			END AS txt
		) AS c
	),
	context_payload = EXCLUDED.context_payload,
	previous_owner_app_id = COALESCE(EXCLUDED.previous_owner_app_id, wa_conversation_handover.previous_owner_app_id),
	previous_owner_app_role = COALESCE(EXCLUDED.previous_owner_app_role, wa_conversation_handover.previous_owner_app_role),
	previous_owner_business_id = COALESCE(EXCLUDED.previous_owner_business_id, wa_conversation_handover.previous_owner_business_id),
	handover_metadata = COALESCE(EXCLUDED.handover_metadata, wa_conversation_handover.handover_metadata),
	occurred_on = EXCLUDED.occurred_on,
	created_on = NOW()
`, maxWAConversationHandoverContextRunes)

type DBWAConversationHandover struct {
	OrgID                   OrgID             `db:"org_id"`
	ChannelID               courier.ChannelID `db:"channel_id"`
	ContactID               ContactID         `db:"contact_id"`
	ContactURN              string            `db:"contact_urn"`
	ContextType             string            `db:"context_type"`
	ContextText             string            `db:"context_text"`
	ContextPayload          null.String       `db:"context_payload"`
	PreviousOwnerAppID      null.String       `db:"previous_owner_app_id"`
	PreviousOwnerAppRole    null.String       `db:"previous_owner_app_role"`
	PreviousOwnerBusinessID null.String       `db:"previous_owner_business_id"`
	HandoverMetadata        null.String       `db:"handover_metadata"`
	OccurredOn              time.Time         `db:"occurred_on"`
}

func writeWAConversationHandover(ctx context.Context, b *backend, event courier.WAConversationHandoverEvent) error {
	err := writeWAConversationHandoverToDB(ctx, b, event)
	if err != nil {
		logrus.WithError(err).WithField("contact_urn", event.ContactURN.Identity()).Error("error writing wa conversation handover to db")
		err = courier.WriteToSpool(b.config.SpoolDir, "wa_conversation_handover", event)
	}

	return err
}

func writeWAConversationHandoverToDB(ctx context.Context, b *backend, event courier.WAConversationHandoverEvent) error {
	channel, err := b.GetChannel(ctx, courier.AnyChannelType, event.ChannelUUID)
	if err != nil {
		return err
	}
	dbChannel := channel.(*DBChannel)

	contact, err := contactForURN(ctx, b, dbChannel.OrgID_, dbChannel, event.ContactURN, "", event.ContactName)
	if err != nil {
		return err
	}

	row := &DBWAConversationHandover{
		OrgID:          dbChannel.OrgID_,
		ChannelID:      dbChannel.ID_,
		ContactID:      contact.ID_,
		ContactURN:     event.ContactURN.String(),
		ContextType:    event.ContextType,
		ContextText:    event.ContextText,
		OccurredOn:     event.OccurredOn,
		ContextPayload: nullStringFromValue(string(event.ContextPayload)),
	}

	if event.PreviousOwnerAppID != "" {
		row.PreviousOwnerAppID = null.String(event.PreviousOwnerAppID)
	}
	if event.PreviousOwnerAppRole != "" {
		row.PreviousOwnerAppRole = null.String(event.PreviousOwnerAppRole)
	}
	if event.PreviousOwnerBusinessID != "" {
		row.PreviousOwnerBusinessID = null.String(event.PreviousOwnerBusinessID)
	}
	if event.HandoverMetadata != "" {
		row.HandoverMetadata = null.String(event.HandoverMetadata)
	}

	_, err = b.db.NamedExecContext(ctx, upsertWAConversationHandoverSQL, row)
	return err
}

// hasPendingWAConversationHandoverSQL is read-only: it resolves the contact through the URN identity
// (the same key the upsert resolves through) and never creates a contact.
const hasPendingWAConversationHandoverSQL = `
SELECT EXISTS (
	SELECT 1
	  FROM wa_conversation_handover h
	  JOIN channels_channel ch ON ch.id = h.channel_id
	  JOIN contacts_contacturn u ON u.contact_id = h.contact_id AND u.org_id = h.org_id
	 WHERE ch.uuid = $1
	   AND u.identity = $2
	   AND h.consumed_on IS NULL
	   AND h.context_text <> ''
)`

// HasPendingWAConversationHandover returns whether an unconsumed row with non-empty context exists for the channel and URN
func (b *backend) HasPendingWAConversationHandover(ctx context.Context, channelUUID courier.ChannelUUID, urn urns.URN) (bool, error) {
	timeout, cancel := context.WithTimeout(ctx, backendTimeout)
	defer cancel()

	var pending bool
	err := b.db.GetContext(timeout, &pending, hasPendingWAConversationHandoverSQL, channelUUID.String(), string(urn.Identity()))
	return pending, err
}

// waHandoverPendingDeleteBatch is the most rows one DELETE statement removes.
const waHandoverPendingDeleteBatch = 1000

const deletePendingWAConversationHandoversSQL = `
DELETE FROM wa_conversation_handover
 WHERE id IN (
	SELECT h.id
	  FROM wa_conversation_handover h
	  JOIN channels_channel ch ON ch.id = h.channel_id
	 WHERE ch.uuid = $1
	   AND h.consumed_on IS NULL
	 LIMIT $2
)`

// DeletePendingWAConversationHandovers deletes the channel's unconsumed rows in batches and returns how many were deleted
func (b *backend) DeletePendingWAConversationHandovers(ctx context.Context, channelUUID courier.ChannelUUID) (int64, error) {
	return deletePendingWAConversationHandovers(ctx, b.db, channelUUID, waHandoverPendingDeleteBatch)
}

func deletePendingWAConversationHandovers(ctx context.Context, db *sqlx.DB, channelUUID courier.ChannelUUID, batchSize int) (int64, error) {
	var total int64
	for ctx.Err() == nil {
		res, err := db.ExecContext(ctx, deletePendingWAConversationHandoversSQL, channelUUID.String(), batchSize)
		if err != nil {
			return total, err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += affected
		if affected < int64(batchSize) {
			return total, nil
		}
	}
	return total, ctx.Err()
}

func (b *backend) flushWAConversationHandoverFile(filename string, contents []byte) error {
	event := courier.WAConversationHandoverEvent{}
	err := json.Unmarshal(contents, &event)
	if err != nil {
		logrus.WithError(err).WithField("filename", filename).Error("error unmarshalling spool file, renaming")
		if renameErr := os.Rename(filename, fmt.Sprintf("%s.error", filename)); renameErr != nil {
			return renameErr
		}
		return nil
	}

	if event.ChannelUUID == courier.NilChannelUUID {
		return fmt.Errorf("missing channel uuid in spooled wa conversation handover event")
	}

	return writeWAConversationHandoverToDB(context.Background(), b, event)
}
