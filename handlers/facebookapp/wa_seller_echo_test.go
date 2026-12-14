package facebookapp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/gocommon/urns"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReceiveWACSellerEcho(t *testing.T) {
	hook := handlers.CaptureLogs(t)
	sentOn := time.Unix(1454119029, 0).UTC()
	channel := testChannelsWAC[0]

	t.Run("text echo", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		body := handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoTextWAC.json")), nil, 200, nil, addValidSignatureWAC)
		assert.Contains(t, body, "seller echo recorded")
		assert.Contains(t, body, "Events Handled")
		assert.NotContains(t, body, "Order is ready")
		assert.NotContains(t, body, "5678")

		echoes := mb.SellerEchoes()
		require.Len(t, echoes, 1)
		assert.Equal(t, urns.URN("whatsapp:5678"), echoes[0].URN)
		assert.NotEqual(t, urns.URN("whatsapp:12345"), echoes[0].URN)
		assert.Equal(t, "Order is ready", echoes[0].Text)
		assert.Equal(t, "wamid.SELLER.TEXT", echoes[0].ExternalID)
		assert.True(t, sentOn.Equal(echoes[0].SentOn))
		assert.JSONEq(t, `{"origin":"whatsapp_business_app"}`, string(echoes[0].Metadata))
		assert.True(t, echoes[0].NewContact)
		assert.Equal(t, "", echoes[0].Msg.ContactName())
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		assert.Contains(t, mb.BackendCalls(), "seller_echo")
		assert.NotContains(t, mb.BackendCalls(), "msg")

		ctx := context.Background()
		phone, err := mb.FindContact(ctx, channel, urns.URN("whatsapp:5678"))
		require.NoError(t, err)
		bsuid, err := mb.FindContact(ctx, channel, urns.URN("whatsapp:US.13491208655302741918"))
		require.NoError(t, err)
		assert.Equal(t, phone.UUID(), bsuid.UUID())

		log, err := mb.GetLastChannelLog()
		require.NoError(t, err)
		assert.Contains(t, log.Request, "[standby body omitted]")
		assert.NotContains(t, log.Request, "Order is ready")
		assert.NotContains(t, log.Request, "5678")

		key := sellerEchoSeenKeyFor(channel, "wamid.SELLER.TEXT")
		assert.Equal(t, 1, redisDoInt(t, mb, "EXISTS", key))
		ttl := redisDoInt(t, mb, "TTL", key)
		assert.Greater(t, ttl, 0)
		assert.LessOrEqual(t, ttl, 86400)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoReactionWAC.json")), nil, 200, handlers.Sp("ignoring reaction seller echo"), addValidSignatureWAC)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoEditWAC.json")), nil, 200, handlers.Sp("ignoring edit seller echo"), addValidSignatureWAC)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoRevokeWAC.json")), nil, 200, handlers.Sp("ignoring revoke seller echo"), addValidSignatureWAC)
		require.Len(t, mb.SellerEchoes(), 1)
		assert.Equal(t, "Order is ready", mb.SellerEchoes()[0].Text)
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.REACTION")))
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.EDIT")))
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.REVOKE")))

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoTextWAC.json")), nil, 200, handlers.Sp("ignoring duplicate seller echo"), addValidSignatureWAC)
		assert.Len(t, mb.SellerEchoes(), 1)
		assert.Equal(t, 1, redisDoInt(t, mb, "EXISTS", key))

		other := courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ad", "WAC", "99999", "", map[string]interface{}{})
		mb.AddChannel(other)
		secondBody := strings.Replace(string(courier.ReadFile("./testdata/wac/sellerEchoTextWAC.json")), `"phone_number_id": "12345"`, `"phone_number_id": "99999"`, 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, secondBody, nil, 200, handlers.Sp("seller echo recorded"), addValidSignatureWAC)
		assert.Len(t, mb.SellerEchoes(), 2)
		assert.Equal(t, 1, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(other, "wamid.SELLER.TEXT")))
		assert.NotEqual(t, sellerEchoSeenKeyFor(channel, "wamid.SELLER.TEXT"), sellerEchoSeenKeyFor(other, "wamid.SELLER.TEXT"))
	})

	t.Run("image audio video document sticker", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"url":"https://example.test/seller.jpg"}`))
		}))
		t.Cleanup(server.Close)
		prev := graphURL
		graphURL = server.URL
		t.Cleanup(func() { graphURL = prev })

		cases := []struct {
			fixture string
			text    string
			id      string
		}{
			{"./testdata/wac/sellerEchoImageWAC.json", "See the photo", "wamid.SELLER.IMAGE"},
			{"./testdata/wac/sellerEchoAudioWAC.json", "Hear this", "wamid.SELLER.AUDIO"},
			{"./testdata/wac/sellerEchoVideoWAC.json", "Watch this", "wamid.SELLER.VIDEO"},
			{"./testdata/wac/sellerEchoDocumentWAC.json", "Read this", "wamid.SELLER.DOC"},
			{"./testdata/wac/sellerEchoStickerWAC.json", "", "wamid.SELLER.STICKER"},
		}
		for _, tc := range cases {
			mb, s := newWACStandbyHarness(t, false)
			handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile(tc.fixture)), nil, 200, handlers.Sp("seller echo recorded"), addValidSignatureWAC)
			echoes := mb.SellerEchoes()
			require.Len(t, echoes, 1, tc.fixture)
			assert.Equal(t, tc.text, echoes[0].Text, tc.fixture)
			assert.Equal(t, []string{"https://example.test/seller.jpg"}, echoes[0].Attachments, tc.fixture)
			assert.Equal(t, tc.id, echoes[0].ExternalID)
			assert.Equal(t, 0, mb.LenQueuedMsgs())
		}
	})

	t.Run("unknown type", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoVoiceWAC.json")), nil, 200, handlers.Sp("ignoring unknown seller echo type"), addValidSignatureWAC)
		assert.Empty(t, mb.SellerEchoes())
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.VOICE")))
		assert.Equal(t, 0, mb.LenQueuedMsgs())
	})

	t.Run("bsuid only", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoBSUIDWAC.json")), nil, 200, handlers.Sp("seller echo recorded"), addValidSignatureWAC)
		echoes := mb.SellerEchoes()
		require.Len(t, echoes, 1)
		assert.Equal(t, urns.URN("whatsapp:US.13491208655302741918"), echoes[0].URN)
		assert.True(t, echoes[0].NewContact)
		assert.Equal(t, "", echoes[0].Msg.ContactName())
	})

	t.Run("phone attaches to existing bsuid contact", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		bsuidURN, err := urns.NewWhatsAppURN("US.13491208655302741918")
		require.NoError(t, err)
		_, err = mb.GetContact(context.Background(), channel, bsuidURN, "", "")
		require.NoError(t, err)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoTextWAC.json")), nil, 200, nil, addValidSignatureWAC)
		echoes := mb.SellerEchoes()
		require.Len(t, echoes, 1)
		assert.Equal(t, urns.URN("whatsapp:5678"), echoes[0].URN)
		phone, err := mb.FindContact(context.Background(), channel, urns.URN("whatsapp:5678"))
		require.NoError(t, err)
		bsuid, err := mb.FindContact(context.Background(), channel, urns.URN("whatsapp:US.13491208655302741918"))
		require.NoError(t, err)
		assert.Equal(t, phone.UUID(), bsuid.UUID())
	})

	t.Run("history and app state sync", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/historyWithMessagesWAC.json")), nil, 200, handlers.Sp("ignoring history webhook"), addValidSignatureWAC)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		assert.Empty(t, mb.SellerEchoes())

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/smbAppStateSyncWAC.json")), nil, 200, handlers.Sp("ignoring smb_app_state_sync webhook"), addValidSignatureWAC)
		assert.Empty(t, mb.SellerEchoes())
		assert.Equal(t, 0, mb.LenQueuedMsgs())
	})

	t.Run("wcd falls through", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		wcd := courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "WCD", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123"})
		mb.AddChannel(wcd)
		newWACDemoHandler("WCD", "WhatsApp Cloud Demo").Initialize(s)

		handlers.TestHandlerRequest(t, s, "/c/wcd/8eb23e93-5ecb-45ba-b726-3b064e0c56ab/receive", nil, string(courier.ReadFile("./testdata/wac/sellerEchoTextWAC.json")), nil, 200, nil, nil)
		assert.Empty(t, mb.SellerEchoes())

		handlers.TestHandlerRequest(t, s, "/c/wcd/8eb23e93-5ecb-45ba-b726-3b064e0c56ab/receive", nil, string(courier.ReadFile("./testdata/wac/historyWithMessagesWAC.json")), nil, 200, nil, nil)
		assert.Equal(t, 1, mb.LenQueuedMsgs())
		assert.Empty(t, mb.SellerEchoes())
	})

	t.Run("missing signature", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoTextWAC.json")), nil, 400, nil, nil)
		assert.Empty(t, mb.SellerEchoes())
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.TEXT")))
	})

	t.Run("bad echo inputs", func(t *testing.T) {
		for _, fixture := range []string{"./testdata/wac/sellerEchoNoURNWAC.json", "./testdata/wac/sellerEchoBadTimestampWAC.json", "./testdata/wac/sellerEchoNoIDWAC.json"} {
			mb, s := newWACStandbyHarness(t, false)
			handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile(fixture)), nil, 400, nil, addValidSignatureWAC)
			assert.Empty(t, mb.SellerEchoes(), fixture)
			assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.NOURN")), fixture)
			assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.BADTS")), fixture)
		}
	})

	t.Run("write and queue failures release the claim", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		mb.SetErrorOnSellerEchoWrite(true)
		body := strings.Replace(string(courier.ReadFile("./testdata/wac/sellerEchoTextWAC.json")), "wamid.SELLER.TEXT", "wamid.SELLER.WRITE", 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 400, nil, addValidSignatureWAC)
		assert.Empty(t, mb.SellerEchoes())
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.WRITE")))

		mb.SetErrorOnSellerEchoWrite(false)
		mb.SetErrorOnSellerEchoQueue(true)
		body = strings.Replace(string(courier.ReadFile("./testdata/wac/sellerEchoTextWAC.json")), "wamid.SELLER.TEXT", "wamid.SELLER.QUEUE", 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 400, nil, addValidSignatureWAC)
		assert.Empty(t, mb.SellerEchoes())
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.QUEUE")))
	})

	t.Run("media failures", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{}`))
		}))
		t.Cleanup(server.Close)
		prev := graphURL
		graphURL = server.URL
		t.Cleanup(func() { graphURL = prev })

		mb, s := newWACStandbyHarness(t, false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoImageWAC.json")), nil, 400, nil, addValidSignatureWAC)
		assert.Empty(t, mb.SellerEchoes())
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.IMAGE")))

		mb, s = newWACStandbyHarness(t, false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoEmptyMediaWAC.json")), nil, 400, nil, addValidSignatureWAC)
		assert.Empty(t, mb.SellerEchoes())
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.NOMEDIA")))
	})

	t.Run("batch keeps the first echo", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/sellerEchoBatchWAC.json")), nil, 400, nil, addValidSignatureWAC)
		echoes := mb.SellerEchoes()
		require.Len(t, echoes, 1)
		assert.Equal(t, "wamid.SELLER.BATCH1", echoes[0].ExternalID)
		assert.Equal(t, 1, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.BATCH1")))
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", sellerEchoSeenKeyFor(channel, "wamid.SELLER.BATCH2")))
	})

	assertSellerEchoLogs(t, hook.Entries())
}

func sellerEchoSeenKeyFor(channel courier.Channel, echoID string) string {
	return fmt.Sprintf("%s:%s:%s", wacSellerEchoSeenKeyPrefix, channel.UUID(), echoID)
}

func assertSellerEchoLogs(t *testing.T, entries []*logrus.Entry) {
	t.Helper()
	var persisted, ignoredReaction, ignoredEdit, ignoredRevoke, ignoredUnknown, ignoredDuplicate, writeFailed bool
	for _, entry := range entries {
		event, _ := entry.Data["event"].(string)
		switch event {
		case "wac_seller_echo_persisted":
			persisted = true
			assert.Contains(t, entry.Data, "channel_uuid")
			assert.Contains(t, entry.Data, "org_id")
			assert.Contains(t, entry.Data, "external_id")
			assert.Contains(t, entry.Data, "msg_uuid")
			assert.Contains(t, entry.Data, "contact_uuid")
			assert.Contains(t, entry.Data, "new_contact")
		case "wac_seller_echo_ignored":
			assert.Contains(t, entry.Data, "reason")
			switch entry.Data["reason"] {
			case "reaction":
				ignoredReaction = true
			case "edit":
				ignoredEdit = true
			case "revoke":
				ignoredRevoke = true
			case "unknown_type":
				ignoredUnknown = true
			case "duplicate":
				ignoredDuplicate = true
			}
		case "wac_seller_echo_write_failed":
			writeFailed = true
			assert.Contains(t, entry.Data, "channel_uuid")
			if _, ok := entry.Data["external_id"]; ok {
				assert.NotEmpty(t, entry.Data["external_id"])
			}
		default:
			continue
		}
		blob := entry.Message
		for key, value := range entry.Data {
			blob += fmt.Sprint(key, value)
		}
		assert.NotContains(t, blob, "5678")
		assert.NotContains(t, blob, "Order is ready")
		assert.NotContains(t, blob, "US.13491208655302741918")
		assert.NotContains(t, blob, "whatsapp:")
	}
	assert.True(t, persisted, "wac_seller_echo_persisted")
	assert.True(t, ignoredReaction, "reaction")
	assert.True(t, ignoredEdit, "edit")
	assert.True(t, ignoredRevoke, "revoke")
	assert.True(t, ignoredUnknown, "unknown_type")
	assert.True(t, ignoredDuplicate, "duplicate")
	assert.True(t, writeFailed, "wac_seller_echo_write_failed")
}
