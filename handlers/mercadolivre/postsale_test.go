package mercadolivre

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testMessageText = "Olá, quando meu pedido será enviado?"

func TestParseMLMessage(t *testing.T) {
	t.Run("current shape", func(t *testing.T) {
		msg, err := parseMLMessage([]byte(fixture(t, "message_current.json")), testMessageID)
		require.NoError(t, err)
		assert.Equal(t, testMessageID, msg.ID)
		assert.Equal(t, testAgentID, msg.FromUserID)
		assert.Equal(t, "available", msg.Status)
		assert.Equal(t, testMessageText, msg.Text)
		assert.Equal(t, "2026-12-04T13:44:32.000Z", msg.ReceivedOn)
		assert.Equal(t, "clean", msg.Moderation)
		assert.Equal(t, "MLB", msg.SiteID)
		assert.Equal(t, testPackID, msg.PackID)
		assert.Equal(t, "", msg.OrderID)
		assert.Empty(t, msg.Attachments)
	})

	t.Run("current shape with empty pack", func(t *testing.T) {
		msg, err := parseMLMessage([]byte(fixture(t, "message_current_empty_pack.json")), testMessageID)
		require.NoError(t, err)
		assert.Equal(t, "", msg.PackID)
		assert.Equal(t, testPackID, msg.OrderID)
	})

	t.Run("current shape with attachments", func(t *testing.T) {
		msg, err := parseMLMessage([]byte(fixture(t, "message_attachments.json")), testMessageID)
		require.NoError(t, err)
		require.Len(t, msg.Attachments, 4)
		assert.Equal(t, "471826944_ba20cdf4-26b4-4c21-a689-5eabe271ddb3.png", msg.Attachments[0].Filename)
		assert.False(t, msg.Attachments[0].PotentialSecurityThreat)
		assert.True(t, msg.Attachments[2].PotentialSecurityThreat)
		assert.Equal(t, "../x", msg.Attachments[3].Filename)
	})

	t.Run("legacy shape", func(t *testing.T) {
		msg, err := parseMLMessage([]byte(fixture(t, "message_legacy.json")), testMessageID)
		require.NoError(t, err)
		assert.Equal(t, testMessageID, msg.ID)
		assert.Equal(t, testAgentID, msg.FromUserID)
		assert.Equal(t, "available", msg.Status)
		assert.Equal(t, testMessageText, msg.Text)
		assert.Equal(t, "2026-12-04T13:44:32.000Z", msg.ReceivedOn)
		assert.Equal(t, "clean", msg.Moderation)
		assert.Equal(t, "MLB", msg.SiteID)
		assert.Equal(t, "", msg.PackID)
		assert.Equal(t, testPackID, msg.OrderID)
		assert.Empty(t, msg.Attachments)
	})

	t.Run("legacy attachment without filename", func(t *testing.T) {
		body := `{"message_id":"` + testMessageID + `","text":{"plain":""},"attachments":[{}],"status":"available"}`
		msg, err := parseMLMessage([]byte(body), testMessageID)
		require.NoError(t, err)
		require.Len(t, msg.Attachments, 1)
		assert.Equal(t, "", msg.Attachments[0].Filename)
	})

	t.Run("another message in the response", func(t *testing.T) {
		_, err := parseMLMessage([]byte(fixture(t, "message_current.json")), "anotherMessage")
		assert.True(t, errors.Is(err, errMessageNotInResponse))

		_, err = parseMLMessage([]byte(`{"messages":[]}`), testMessageID)
		assert.True(t, errors.Is(err, errMessageNotInResponse))
	})

	t.Run("malformed", func(t *testing.T) {
		_, err := parseMLMessage([]byte(`{`), testMessageID)
		assert.Error(t, err)
		assert.False(t, errors.Is(err, errMessageNotInResponse))

		_, err = parseMLMessage([]byte(`[1, 2]`), testMessageID)
		assert.Error(t, err)
	})
}
