package courier

import (
	"strconv"
	"strings"

	"github.com/sirupsen/logrus"
)

const (
	failureReasonMaxLen        = 512
	failureReasonSeparator     = ": "
	failedStatusPublishedEvent = "failed_status_published"
)

// FailureReasonFromParts joins the first provider error into one capped string.
// A zero code and empty title or details are left out. An empty result means the
// metadata key is omitted.
func FailureReasonFromParts(code int, title, details string) string {
	parts := make([]string, 0, 3)
	if code != 0 {
		parts = append(parts, strconv.Itoa(code))
	}
	if title = strings.TrimSpace(title); title != "" {
		parts = append(parts, title)
	}
	if details = strings.TrimSpace(details); details != "" {
		parts = append(parts, details)
	}
	return capFailureReason(strings.Join(parts, failureReasonSeparator))
}

// failureReasonFromChannelLogs returns the first non-empty channel-log error.
// Request and response bodies are not read.
func failureReasonFromChannelLogs(logs []*ChannelLog) string {
	for _, log := range logs {
		if log == nil {
			continue
		}
		if reason := strings.TrimSpace(log.Error); reason != "" {
			return capFailureReason(reason)
		}
	}
	return ""
}

func capFailureReason(reason string) string {
	runes := []rune(reason)
	if len(runes) <= failureReasonMaxLen {
		return reason
	}
	return string(runes[:failureReasonMaxLen])
}

// LogFailedStatusPublished records that a failed status was published.
// The reason text, URN, contact name, and message text are not fields.
func LogFailedStatusPublished(channelUUID, messageID, msgUUID, destination, routingKey string, reasonPresent bool) {
	fields := logrus.Fields{
		"event":          failedStatusPublishedEvent,
		"channel_uuid":   channelUUID,
		"message_id":     messageID,
		"destination":    destination,
		"routing_key":    routingKey,
		"reason_present": reasonPresent,
	}
	if msgUUID != "" {
		fields["msg_uuid"] = msgUUID
	}
	logrus.WithFields(fields).Info(failedStatusPublishedEvent)
}
