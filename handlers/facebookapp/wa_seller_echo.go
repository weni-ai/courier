package facebookapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/backends/rapidpro"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
)

const (
	wacHistoryField            = "history"
	wacAppStateSyncField       = "smb_app_state_sync"
	wacSellerEchoField         = "smb_message_echoes"
	wacSellerEchoSeenKeyPrefix = "wac:seller:echo:seen"
	wacSellerEchoSeenTTL       = 24 * time.Hour
)

type wacSellerEcho struct {
	ID        string `json:"id"`
	To        string `json:"to"`
	ToUserID  string `json:"to_user_id"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Text      struct {
		Body string `json:"body"`
	} `json:"text"`
	Image    *wacMedia   `json:"image"`
	Audio    *wacMedia   `json:"audio"`
	Video    *wacMedia   `json:"video"`
	Document *wacMedia   `json:"document"`
	Sticker  *wacSticker `json:"sticker"`
}

func (h *handler) processWACSellerEchoes(ctx context.Context, channel courier.Channel, echoes []wacSellerEcho, r *http.Request) ([]string, error) {
	token := h.Server().Config().WhatsappAdminSystemUserToken
	infos := make([]string, 0, len(echoes))

	for _, echo := range echoes {
		if reason, info, ignored := sellerEchoIgnore(echo.Type); ignored {
			logWACSellerEchoIgnored(channel, echo.ID, reason)
			infos = append(infos, info)
			continue
		}

		if echo.ID == "" {
			err := errors.New("missing seller echo id")
			logWACSellerEchoWriteFailed(channel, "", nil, nil)
			return nil, err
		}

		ts, err := strconv.ParseInt(echo.Timestamp, 10, 64)
		if err != nil {
			logWACSellerEchoWriteFailed(channel, echo.ID, nil, nil)
			return nil, fmt.Errorf("invalid timestamp: %s", echo.Timestamp)
		}
		sentOn := time.Unix(ts, 0).UTC()

		urn, secondary, err := h.resolveWhatsAppContactURNs(ctx, channel, r, echo.To, echo.ToUserID)
		if err != nil {
			logWACSellerEchoWriteFailed(channel, echo.ID, nil, nil)
			return nil, err
		}

		text, mediaID, err := sellerEchoContent(echo)
		if err != nil {
			logWACSellerEchoWriteFailed(channel, echo.ID, nil, nil)
			return nil, err
		}

		var attachments []string
		if mediaID != "" {
			mediaURL, mediaErr := resolveMediaURL(channel, mediaID, token)
			if mediaErr != nil {
				logWACSellerEchoWriteFailed(channel, echo.ID, nil, nil)
				return nil, mediaErr
			}
			attachments = []string{mediaURL}
		}

		claimed, err := h.claimWACSellerEcho(channel, echo.ID)
		if err != nil {
			logWACSellerEchoWriteFailed(channel, echo.ID, nil, nil)
			return nil, err
		}
		if !claimed {
			logWACSellerEchoIgnored(channel, echo.ID, "duplicate")
			infos = append(infos, "ignoring duplicate seller echo")
			continue
		}

		msg, isNew, err := h.Backend().WriteSellerEcho(ctx, channel, urn, text, attachments, echo.ID, sentOn)
		if err != nil {
			h.deleteWACSellerEchoSeen(channel, echo.ID)
			var contact courier.Contact
			if found, findErr := h.Backend().FindContact(ctx, channel, urn); findErr == nil {
				contact = found
			}
			logWACSellerEchoWriteFailed(channel, echo.ID, msg, contact)
			return nil, err
		}

		var contact courier.Contact
		if found, findErr := h.Backend().FindContact(ctx, channel, urn); findErr == nil {
			contact = found
			if secondary != urns.NilURN {
				h.replaceWhatsAppBSUIDOnContact(ctx, channel, contact, secondary)
			}
		}
		logWACSellerEchoPersisted(channel, echo.ID, msg, contact, isNew)
		infos = append(infos, "seller echo recorded")
	}

	return infos, nil
}

func sellerEchoIgnore(echoType string) (reason, info string, ignored bool) {
	switch echoType {
	case "text", "image", "audio", "video", "document", "sticker":
		return "", "", false
	case "reaction":
		return "reaction", "ignoring reaction seller echo", true
	case "edit":
		return "edit", "ignoring edit seller echo", true
	case "revoke":
		return "revoke", "ignoring revoke seller echo", true
	default:
		return "unknown_type", "ignoring unknown seller echo type", true
	}
}

func sellerEchoContent(echo wacSellerEcho) (string, string, error) {
	switch echo.Type {
	case "text":
		return echo.Text.Body, "", nil
	case "image":
		return sellerEchoMedia(echo.Image)
	case "audio":
		return sellerEchoMedia(echo.Audio)
	case "video":
		return sellerEchoMedia(echo.Video)
	case "document":
		return sellerEchoMedia(echo.Document)
	case "sticker":
		if echo.Sticker == nil || echo.Sticker.ID == "" {
			return "", "", errors.New("missing media id")
		}
		return "", echo.Sticker.ID, nil
	default:
		return "", "", fmt.Errorf("unsupported seller echo type %s", echo.Type)
	}
}

func sellerEchoMedia(media *wacMedia) (string, string, error) {
	if media == nil || media.ID == "" {
		return "", "", errors.New("missing media id")
	}
	return media.Caption, media.ID, nil
}

func sellerEchoSeenKey(channelUUID courier.ChannelUUID, echoID string) string {
	return fmt.Sprintf("%s:%s:%s", wacSellerEchoSeenKeyPrefix, channelUUID, echoID)
}

func (h *handler) claimWACSellerEcho(channel courier.Channel, echoID string) (bool, error) {
	rc := h.Backend().RedisPool().Get()
	defer rc.Close()

	reply, err := redis.String(rc.Do("SET", sellerEchoSeenKey(channel.UUID(), echoID), "1", "NX", "EX", int(wacSellerEchoSeenTTL.Seconds())))
	if err == redis.ErrNil {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if reply != "OK" {
		return false, fmt.Errorf("unexpected claim reply")
	}
	return true, nil
}

func (h *handler) deleteWACSellerEchoSeen(channel courier.Channel, echoID string) {
	rc := h.Backend().RedisPool().Get()
	defer rc.Close()
	_, _ = rc.Do("DEL", sellerEchoSeenKey(channel.UUID(), echoID))
}

func sellerEchoOrgID(channel courier.Channel) int64 {
	db, ok := channel.(*rapidpro.DBChannel)
	if !ok {
		return 0
	}
	return int64(db.OrgID())
}

func logWACSellerEchoPersisted(channel courier.Channel, externalID string, msg courier.Msg, contact courier.Contact, isNew bool) {
	fields := logrus.Fields{
		"event":        "wac_seller_echo_persisted",
		"channel_uuid": channel.UUID(),
		"org_id":       sellerEchoOrgID(channel),
		"external_id":  externalID,
		"new_contact":  isNew,
	}
	if msg != nil {
		fields["msg_uuid"] = msg.UUID()
	}
	if contact != nil {
		fields["contact_uuid"] = contact.UUID()
	}
	logrus.WithFields(fields).Info("wac_seller_echo_persisted")
}

func logWACSellerEchoIgnored(channel courier.Channel, externalID, reason string) {
	fields := logrus.Fields{
		"event":        "wac_seller_echo_ignored",
		"channel_uuid": channel.UUID(),
		"reason":       reason,
	}
	if externalID != "" {
		fields["external_id"] = externalID
	}
	logrus.WithFields(fields).Info("wac_seller_echo_ignored")
}

func logWACSellerEchoWriteFailed(channel courier.Channel, externalID string, msg courier.Msg, contact courier.Contact) {
	fields := logrus.Fields{
		"event":        "wac_seller_echo_write_failed",
		"channel_uuid": channel.UUID(),
		"org_id":       sellerEchoOrgID(channel),
	}
	if externalID != "" {
		fields["external_id"] = externalID
	}
	if msg != nil {
		fields["msg_uuid"] = msg.UUID()
	}
	if contact != nil {
		fields["contact_uuid"] = contact.UUID()
	}
	logrus.WithFields(fields).Error("wac_seller_echo_write_failed")
}
