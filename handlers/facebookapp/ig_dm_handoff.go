package facebookapp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
)

// Instagram secondary DM triggers and the non-secondary kinds that still use
// today's branches when require_user_initiated_dm is on.
type igDMKind string

const (
	igDMTriggerOptIn             igDMKind = "optin"
	igDMTriggerPostback          igDMKind = "postback"
	igDMTriggerReferral          igDMKind = "referral"
	igDMTriggerStoryMention      igDMKind = "story_mention"
	igDMTriggerStoryReply        igDMKind = "story_reply"
	igDMTriggerLikeHeart         igDMKind = "like_heart"
	igDMTriggerMessageReaction   igDMKind = "message_reaction"
	igDMTriggerMessagingFeedback igDMKind = "messaging_feedback"
	igDMTriggerUnknown           igDMKind = "unknown"
	igDMKindEcho                 igDMKind = "echo"
	igDMKindDeleted              igDMKind = "deleted"
	igDMKindDelivery             igDMKind = "delivery"
	igDMKindUser                 igDMKind = "user"

	igDMSuppressStoryMention      = "ignoring story_mention"
	igDMSuppressStoryReply        = "ignoring story_reply"
	igDMSuppressLikeHeart         = "ignoring like_heart"
	igDMSuppressMessageReaction   = "ignoring message_reaction"
	igDMSuppressPostback          = "ignoring postback"
	igDMSuppressOptIn             = "ignoring optin"
	igDMSuppressReferral          = "ignoring referral"
	igDMSuppressMessagingFeedback = "ignoring messaging_feedback"
	igDMSuppressUnknown           = "ignoring unknown entry type"
	igDMHandoffInfoPrefix         = "ig dm handoff recorded: "
)

func classifyIGMessaging(msg moMessaging) igDMKind {
	if msg.OptIn != nil {
		return igDMTriggerOptIn
	}
	if msg.Postback != nil {
		return igDMTriggerPostback
	}
	if msg.Referral != nil {
		return igDMTriggerReferral
	}
	if msg.Message != nil {
		if msg.Message.IsEcho {
			return igDMKindEcho
		}
		if msg.Message.IsDeleted {
			return igDMKindDeleted
		}
		for _, att := range msg.Message.Attachments {
			if att.Type == "story_mention" {
				return igDMTriggerStoryMention
			}
		}
		if msg.Message.ReplyTo != nil && msg.Message.ReplyTo.Story != nil {
			return igDMTriggerStoryReply
		}
		for _, att := range msg.Message.Attachments {
			if att.Type == "like_heart" {
				return igDMTriggerLikeHeart
			}
		}
		for _, att := range msg.Message.Attachments {
			if att.Payload != nil && att.Payload.StickerID != 0 {
				return igDMTriggerMessageReaction
			}
		}
		return igDMKindUser
	}
	if msg.Delivery != nil {
		return igDMKindDelivery
	}
	if msg.MessagingFeedback != nil {
		return igDMTriggerMessagingFeedback
	}
	return igDMTriggerUnknown
}

func isIGDMSecondary(kind igDMKind) bool {
	switch kind {
	case igDMTriggerOptIn, igDMTriggerPostback, igDMTriggerReferral,
		igDMTriggerStoryMention, igDMTriggerStoryReply, igDMTriggerLikeHeart,
		igDMTriggerMessageReaction, igDMTriggerMessagingFeedback, igDMTriggerUnknown:
		return true
	default:
		return false
	}
}

func igDMSuppressInfo(kind igDMKind) string {
	switch kind {
	case igDMTriggerStoryMention:
		return igDMSuppressStoryMention
	case igDMTriggerStoryReply:
		return igDMSuppressStoryReply
	case igDMTriggerLikeHeart:
		return igDMSuppressLikeHeart
	case igDMTriggerMessageReaction:
		return igDMSuppressMessageReaction
	case igDMTriggerPostback:
		return igDMSuppressPostback
	case igDMTriggerOptIn:
		return igDMSuppressOptIn
	case igDMTriggerReferral:
		return igDMSuppressReferral
	case igDMTriggerMessagingFeedback:
		return igDMSuppressMessagingFeedback
	default:
		return igDMSuppressUnknown
	}
}

func igDMHandoffInfo(kind igDMKind) string {
	return igDMHandoffInfoPrefix + string(kind)
}

func logIGDM(level logrus.Level, event string, channel courier.Channel, kind igDMKind, fields logrus.Fields) {
	if fields == nil {
		fields = logrus.Fields{}
	}
	fields["event"] = event
	fields["channel_uuid"] = channel.UUID()
	fields["ig_dm_trigger"] = string(kind)
	logrus.WithFields(fields).Log(level, event)
}

// handleIGRequireUserInitiatedDM runs only when require_user_initiated_dm is
// true on an IG channel. Secondary items are suppressed or handed off; echo,
// deleted, delivery, and user-initiated DMs fall through to the legacy branches.
func (h *handler) handleIGRequireUserInitiatedDM(ctx context.Context, channel courier.Channel, msg moMessaging, urn urns.URN, date time.Time) (bool, interface{}, error) {
	kind := classifyIGMessaging(msg)
	if !isIGDMSecondary(kind) {
		return false, nil, nil
	}

	if !channel.BoolConfigForKey(courier.ConfigRouteSecondaryDMToHuman, false) {
		logIGDM(logrus.InfoLevel, "ig_dm_secondary_suppressed", channel, kind, nil)
		return true, courier.NewInfoData(igDMSuppressInfo(kind)), nil
	}

	if kind == igDMTriggerOptIn && msg.OptIn != nil && msg.OptIn.UserRef != "" {
		remapped, err := urns.NewFacebookURN(urns.FacebookRefPrefix + msg.OptIn.UserRef)
		if err != nil {
			return true, nil, err
		}
		urn = remapped
	}

	text, attachments, extra, externalID := igDMHandoffContent(msg, kind)
	ev := h.Backend().NewIncomingMsg(channel, urn, text).WithReceivedOn(date)
	if externalID != "" {
		ev = ev.WithExternalID(externalID)
	}
	for _, att := range attachments {
		ev.WithAttachment(att)
	}
	event := h.Backend().CheckExternalIDSeen(ev)

	msgOut, _, err := h.Backend().WriteIGDMHandoff(ctx, event, string(kind), extra)
	if err != nil {
		fields := logrus.Fields{"error": err, "external_id": externalID}
		if uuid := event.UUID(); uuid != courier.NilMsgUUID {
			fields["msg_uuid"] = uuid
		}
		logIGDM(logrus.ErrorLevel, "ig_dm_handoff_write_failed", channel, kind, fields)
		return true, nil, err
	}

	if externalID != "" {
		h.Backend().WriteExternalIDSeen(event)
	}

	fields := logrus.Fields{"external_id": externalID}
	if msgOut != nil {
		fields["msg_uuid"] = msgOut.UUID()
	}
	logIGDM(logrus.InfoLevel, "ig_dm_handoff_recorded", channel, kind, fields)
	return true, courier.NewInfoData(igDMHandoffInfo(kind)), nil
}

func igDMHandoffContent(msg moMessaging, kind igDMKind) (text string, attachments []string, extra map[string]interface{}, externalID string) {
	switch kind {
	case igDMTriggerOptIn:
		if msg.OptIn != nil && msg.OptIn.Ref != "" {
			extra = map[string]interface{}{referrerIDKey: msg.OptIn.Ref}
		}
		return "", nil, extra, ""
	case igDMTriggerPostback:
		extra = map[string]interface{}{
			titleKey:   msg.Postback.Title,
			payloadKey: msg.Postback.Payload,
		}
		if msg.Postback.Referral.Ref != "" {
			extra[referrerIDKey] = msg.Postback.Referral.Ref
			extra[sourceKey] = msg.Postback.Referral.Source
			extra[typeKey] = msg.Postback.Referral.Type
			if msg.Postback.Referral.AdID != "" {
				extra[adIDKey] = msg.Postback.Referral.AdID
			}
		}
		return msg.Postback.Title, nil, extra, msg.Postback.MID
	case igDMTriggerReferral:
		extra = map[string]interface{}{
			sourceKey: msg.Referral.Source,
			typeKey:   msg.Referral.Type,
		}
		if msg.Referral.Ref != "" {
			extra[referrerIDKey] = msg.Referral.Ref
		}
		if msg.Referral.AdID != "" {
			extra[adIDKey] = msg.Referral.AdID
		}
		return "", nil, extra, ""
	case igDMTriggerMessagingFeedback:
		if msg.MessagingFeedback != nil && len(msg.MessagingFeedback.FeedbackScreens) > 0 {
			payloads := make([]string, 0, 2)
			for _, v := range msg.MessagingFeedback.FeedbackScreens[0].Questions {
				payloads = append(payloads, v.Payload)
				if v.FollowUp != nil {
					payloads = append(payloads, v.FollowUp.Payload)
				}
			}
			text = strings.Join(payloads, "|")
		}
		return text, nil, nil, ""
	case igDMTriggerUnknown:
		return "", nil, nil, ""
	}

	if msg.Message == nil {
		return "", nil, nil, ""
	}
	externalID = msg.Message.MID
	text = msg.Message.Text
	var stickerID int64

	for _, att := range msg.Message.Attachments {
		if att.Type == "image" && att.Payload != nil && att.Payload.StickerID != 0 {
			text = stickerIDToEmoji[att.Payload.StickerID]
			stickerID = att.Payload.StickerID
		}
		if att.Type == "location" && att.Payload != nil && att.Payload.Coordinates != nil {
			attachments = append(attachments, fmt.Sprintf("geo:%f,%f", att.Payload.Coordinates.Lat, att.Payload.Coordinates.Long))
			continue
		}
		if att.Payload != nil && att.Payload.URL != "" {
			attachments = append(attachments, att.Payload.URL)
		}
	}

	if kind == igDMTriggerMessageReaction && stickerID != 0 {
		extra = map[string]interface{}{"sticker_id": stickerID}
	}
	if kind == igDMTriggerStoryReply && msg.Message.ReplyTo != nil && msg.Message.ReplyTo.Story != nil {
		storyURL := strings.ReplaceAll(msg.Message.ReplyTo.Story.URL, "\\/", "/")
		extra = map[string]interface{}{
			"reply_to": map[string]interface{}{
				"story": map[string]interface{}{
					"url": storyURL,
					"id":  msg.Message.ReplyTo.Story.ID,
				},
			},
		}
	}
	return text, attachments, extra, externalID
}
