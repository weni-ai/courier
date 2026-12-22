package facebookapp

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	. "github.com/nyaruka/courier/handlers"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func igChannelWith(config map[string]interface{}) courier.Channel {
	cfg := map[string]interface{}{courier.ConfigAuthToken: "a123"}
	for k, v := range config {
		cfg[k] = v
	}
	return courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "IG", "12345", "", cfg)
}

func newIGHandoffHarness(t *testing.T, channel courier.Channel) (*courier.MockBackend, courier.Server) {
	t.Helper()
	mb := courier.NewMockBackend()
	s := handlers.NewTestServer(mb)
	mb.AddChannel(channel)
	handler := newHandler("IG", "Instagram", false)
	handler.Initialize(s)
	return mb, s
}

func assertNoAIPath(t *testing.T, mb *courier.MockBackend) {
	t.Helper()
	assert.Equal(t, 0, mb.LenQueuedMsgs())
	assert.NotContains(t, mb.BackendCalls(), "msg")
	_, err := mb.GetLastChannelEvent()
	assert.Error(t, err)
}

type igSecondaryCase struct {
	fixture string
	trigger string
	text    string
}

func igSecondaryCases() []igSecondaryCase {
	return []igSecondaryCase{
		{"./testdata/ig/storyMentionIG.json", "story_mention", ""},
		{"./testdata/ig/storyReplyIG.json", "story_reply", "Nice story!"},
		{"./testdata/ig/like_heart.json", "like_heart", ""},
		{"./testdata/ig/messageReactionIG.json", "message_reaction", "👍"},
		{"./testdata/ig/icebreakerGetStarted.json", "postback", "icebreaker question"},
		{"./testdata/ig/optInIG.json", "optin", ""},
		{"./testdata/ig/referralIG.json", "referral", ""},
		{"./testdata/ig/messagingFeedbackIG.json", "messaging_feedback", "5"},
		{"./testdata/ig/unknownMessagingEntryIG.json", "unknown", ""},
	}
}

func TestClassifyIGMessaging(t *testing.T) {
	assert.Equal(t, igDMTriggerStoryMention, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/storyMentionIG.json")))
	assert.Equal(t, igDMTriggerStoryReply, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/storyReplyIG.json")))
	assert.Equal(t, igDMTriggerLikeHeart, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/like_heart.json")))
	assert.Equal(t, igDMTriggerMessageReaction, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/messageReactionIG.json")))
	assert.Equal(t, igDMTriggerPostback, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/icebreakerGetStarted.json")))
	assert.Equal(t, igDMTriggerOptIn, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/optInIG.json")))
	assert.Equal(t, igDMTriggerReferral, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/referralIG.json")))
	assert.Equal(t, igDMTriggerMessagingFeedback, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/messagingFeedbackIG.json")))
	assert.Equal(t, igDMTriggerUnknown, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/unknownMessagingEntryIG.json")))
	assert.Equal(t, igDMKindUser, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/helloMsgIG.json")))
	assert.Equal(t, igDMKindEcho, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/echoIG.json")))
	assert.Equal(t, igDMKindDeleted, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/unsentMsgIG.json")))
	assert.Equal(t, igDMKindDelivery, classifyIGMessaging(mustDecodeMessaging("./testdata/ig/dlrIG.json")))
}

func mustDecodeMessaging(path string) moMessaging {
	var payload moPayload
	if err := json.Unmarshal(courier.ReadFile(path), &payload); err != nil {
		panic(err)
	}
	return payload.Entry[0].Messaging[0]
}

func TestIGDMHandoffFlags(t *testing.T) {
	igReceive := "/c/ig/receive"
	fbaReceive := "/c/fba/receive"

	t.Run("AC-01 flag2 without flag1 is legacy", func(t *testing.T) {
		ch := igChannelWith(map[string]interface{}{
			courier.ConfigRequireUserInitiatedDM:  false,
			courier.ConfigRouteSecondaryDMToHuman: true,
		})
		RunChannelTestCases(t, []courier.Channel{ch}, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
			{Label: "Hello", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/helloMsgIG.json")), Status: 200, Response: "Handled",
				Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			{Label: "Story mention ignored", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/storyMentionIG.json")), Status: 200, Response: `ignoring story_mention`, PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			{Label: "Like heart written", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/like_heart.json")), Status: 200, Response: "Handled",
				Text: Sp(""), URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
		})
	})

	t.Run("AC-02 user DM with flag1", func(t *testing.T) {
		ch := igChannelWith(map[string]interface{}{courier.ConfigRequireUserInitiatedDM: true})
		RunChannelTestCases(t, []courier.Channel{ch}, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
			{Label: "Hello", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/helloMsgIG.json")), Status: 200, Response: "Handled",
				Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			{Label: "Attachment", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/attachmentIG.json")), Status: 200, Response: "Handled",
				Text: Sp(""), Attachments: []string{"https://image-url/foo.png"}, URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
		})
	})

	t.Run("AC-03 secondary suppressed", func(t *testing.T) {
		channels := []courier.Channel{
			igChannelWith(map[string]interface{}{courier.ConfigRequireUserInitiatedDM: true}),
			igChannelWith(map[string]interface{}{
				courier.ConfigRequireUserInitiatedDM:  true,
				courier.ConfigRouteSecondaryDMToHuman: false,
			}),
		}
		for _, ch := range channels {
			for _, tc := range igSecondaryCases() {
				mb, s := newIGHandoffHarness(t, ch)
				body := handlers.TestHandlerRequest(t, s, igReceive, nil, string(courier.ReadFile(tc.fixture)), nil, 200, handlers.Sp(igDMSuppressInfo(igDMKind(tc.trigger))), addValidSignature)
				assert.Contains(t, body, "Events Handled", tc.fixture)
				assertNoAIPath(t, mb)
				assert.Empty(t, mb.IGDMHandoffs(), tc.fixture)
			}
		}
	})

	t.Run("AC-04 secondary handoff", func(t *testing.T) {
		ch := igChannelWith(map[string]interface{}{
			courier.ConfigRequireUserInitiatedDM:  true,
			courier.ConfigRouteSecondaryDMToHuman: true,
		})
		for _, tc := range igSecondaryCases() {
			mb, s := newIGHandoffHarness(t, ch)
			want := igDMHandoffInfo(igDMKind(tc.trigger))
			body := handlers.TestHandlerRequest(t, s, igReceive, nil, string(courier.ReadFile(tc.fixture)), nil, 200, handlers.Sp(want), addValidSignature)
			assert.Contains(t, body, "Events Handled", tc.fixture)
			assert.NotContains(t, body, "5678", tc.fixture)
			assertNoAIPath(t, mb)
			handoffs := mb.IGDMHandoffs()
			require.Len(t, handoffs, 1, tc.fixture)
			assert.Equal(t, tc.trigger, handoffs[0].Trigger, tc.fixture)
			assert.Equal(t, tc.text, handoffs[0].Text, tc.fixture)
			assert.Contains(t, mb.BackendCalls(), "ig_dm_handoff")
			var meta map[string]interface{}
			require.NoError(t, json.Unmarshal(handoffs[0].Metadata, &meta), tc.fixture)
			assert.Equal(t, true, meta["ig_dm_handoff"], tc.fixture)
			assert.Equal(t, tc.trigger, meta["ig_dm_trigger"], tc.fixture)
			if tc.trigger == "story_mention" {
				require.NotEmpty(t, handoffs[0].Attachments, tc.fixture)
			}
			if tc.trigger == "story_reply" {
				assert.NotNil(t, meta["reply_to"], tc.fixture)
				assert.NotContains(t, string(handoffs[0].Metadata), "overwrite_message")
			}
			if tc.trigger == "message_reaction" {
				assert.EqualValues(t, 369239263222822, meta["sticker_id"], tc.fixture)
			}
		}

		t.Run("duplicate mid is a no-op", func(t *testing.T) {
			mb, s := newIGHandoffHarness(t, ch)
			handlers.TestHandlerRequest(t, s, igReceive, nil, string(courier.ReadFile("./testdata/ig/like_heart.json")), nil, 200, handlers.Sp("ig dm handoff recorded: like_heart"), addValidSignature)
			handlers.TestHandlerRequest(t, s, igReceive, nil, string(courier.ReadFile("./testdata/ig/like_heart.json")), nil, 200, handlers.Sp("ig dm handoff recorded: like_heart"), addValidSignature)
			assert.Len(t, mb.IGDMHandoffs(), 1)
		})

		t.Run("write error is HTTP 400", func(t *testing.T) {
			mb, s := newIGHandoffHarness(t, ch)
			mb.SetErrorOnIGDMHandoffWrite(true)
			hook := handlers.CaptureLogs(t)
			handlers.TestHandlerRequest(t, s, igReceive, nil, string(courier.ReadFile("./testdata/ig/like_heart.json")), nil, 400, handlers.Sp("unable to write ig dm handoff"), addValidSignature)
			assert.Empty(t, mb.IGDMHandoffs())
			assertIGDMHandoffWriteFailedLog(t, hook, ch, "like_heart", "external_id")
		})

		t.Run("queue error is HTTP 400", func(t *testing.T) {
			mb, s := newIGHandoffHarness(t, ch)
			mb.SetErrorOnIGDMHandoffQueue(true)
			hook := handlers.CaptureLogs(t)
			handlers.TestHandlerRequest(t, s, igReceive, nil, string(courier.ReadFile("./testdata/ig/like_heart.json")), nil, 400, handlers.Sp("unable to queue ig dm handoff"), addValidSignature)
			assert.Empty(t, mb.IGDMHandoffs())
			assertIGDMHandoffWriteFailedLog(t, hook, ch, "like_heart", "external_id")
		})
	})

	t.Run("AC-05 comments unchanged with both flags", func(t *testing.T) {
		ch := igChannelWith(map[string]interface{}{
			courier.ConfigRequireUserInitiatedDM:  true,
			courier.ConfigRouteSecondaryDMToHuman: true,
			courier.ConfigForwardComments:         true,
		})
		RunChannelTestCases(t, []courier.Channel{ch}, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
			testCasesIGComments[0],
		})
	})

	t.Run("AC-06 FBA unchanged with keys set", func(t *testing.T) {
		ch := courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "FBA", "12345", "", map[string]interface{}{
			courier.ConfigAuthToken:               "a123",
			courier.ConfigRequireUserInitiatedDM:  true,
			courier.ConfigRouteSecondaryDMToHuman: true,
		})
		RunChannelTestCases(t, []courier.Channel{ch}, newHandler("FBA", "Facebook", false), []ChannelHandleTestCase{
			{Label: "Hello FBA", URL: fbaReceive, Data: string(courier.ReadFile("./testdata/fba/helloMsgFBA.json")), Status: 200, Response: "Handled",
				Text: Sp("Hello World"), URN: Sp("facebook:5678"), ExternalID: Sp("external_id"), PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			{Label: "Postback FBA", URL: fbaReceive, Data: string(courier.ReadFile("./testdata/fba/postback.json")), Status: 200, Response: "Handled",
				URN: Sp("facebook:5678"), ChannelEvent: Sp(courier.Referral), PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
				ChannelEventExtra: map[string]interface{}{"title": "postback title", "payload": "postback payload", "referrer_id": "postback ref", "source": "postback source", "type": "postback type"}},
			{Label: "Thumbs up FBA", URL: fbaReceive, Data: string(courier.ReadFile("./testdata/fba/thumbsUp.json")), Status: 200, Response: "Handled",
				Text: Sp("👍"), URN: Sp("facebook:5678"), ExternalID: Sp("external_id"), PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
		})
	})

	t.Run("AC-07 delivery unchanged", func(t *testing.T) {
		combos := []map[string]interface{}{
			nil,
			{courier.ConfigRequireUserInitiatedDM: true},
			{courier.ConfigRequireUserInitiatedDM: true, courier.ConfigRouteSecondaryDMToHuman: true},
		}
		for _, cfg := range combos {
			ch := igChannelWith(cfg)
			RunChannelTestCases(t, []courier.Channel{ch}, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
				{Label: "DLR", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/dlrIG.json")), Status: 200, Response: "Handled",
					MsgStatus: Sp(courier.MsgDelivered), ExternalID: Sp("mid.1458668856218:ed81099e15d3f4f233"),
					PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			})
		}
	})

	t.Run("AC-08 echo deleted signature urn", func(t *testing.T) {
		ch := igChannelWith(map[string]interface{}{
			courier.ConfigRequireUserInitiatedDM:  true,
			courier.ConfigRouteSecondaryDMToHuman: true,
		})
		RunChannelTestCases(t, []courier.Channel{ch}, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
			{Label: "Echo", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/echoIG.json")), Status: 200, Response: `ignoring echo`, PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			{Label: "Deleted", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/unsentMsgIG.json")), Status: 200, Response: `msg deleted`, PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			{Label: "Bad signature", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/helloMsgIG.json")), Status: 400, Response: "invalid request signature", PrepRequest: addInvalidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			{Label: "Invalid URN", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/invalidURNIG.json")), Status: 400, Response: "invalid instagram id", PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
		})
		mb, s := newIGHandoffHarness(t, ch)
		handlers.TestHandlerRequest(t, s, igReceive, nil, string(courier.ReadFile("./testdata/ig/echoIG.json")), nil, 200, handlers.Sp("ignoring echo"), addValidSignature)
		assert.Empty(t, mb.IGDMHandoffs())
	})

	t.Run("AC-09 non-boolean does not enable", func(t *testing.T) {
		for _, val := range []interface{}{"true", 1, "yes"} {
			ch := igChannelWith(map[string]interface{}{courier.ConfigRequireUserInitiatedDM: val})
			RunChannelTestCases(t, []courier.Channel{ch}, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
				{Label: "Like heart legacy", URL: igReceive, Data: string(courier.ReadFile("./testdata/ig/like_heart.json")), Status: 200, Response: "Handled",
					Text: Sp(""), URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), PrepRequest: addValidSignature, NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
			})
		}
	})
}

func assertIGDMHandoffWriteFailedLog(t *testing.T, hook *handlers.LogCaptureHook, ch courier.Channel, trigger, externalID string) {
	t.Helper()
	var failed *logrus.Entry
	for _, entry := range hook.Entries() {
		if entry.Data["event"] == "ig_dm_handoff_write_failed" {
			failed = entry
			break
		}
	}
	require.NotNil(t, failed)
	assert.Equal(t, logrus.ErrorLevel, failed.Level)
	assert.Equal(t, ch.UUID(), failed.Data["channel_uuid"])
	assert.Equal(t, trigger, failed.Data["ig_dm_trigger"])
	assert.Equal(t, externalID, failed.Data["external_id"])
	assert.NotNil(t, failed.Data["error"])
	blob := failed.Message
	for key, value := range failed.Data {
		blob += fmt.Sprint(key, value)
	}
	assert.NotContains(t, blob, "5678")
	assert.NotContains(t, blob, "instagram:")
}
