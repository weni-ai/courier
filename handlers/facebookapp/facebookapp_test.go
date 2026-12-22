package facebookapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	. "github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/gocommon/urns"
	"github.com/nyaruka/gocommon/uuids"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testChannelsFBA = []courier.Channel{
	courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "FBA", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123"}),
}

var testChannelsIG = []courier.Channel{
	courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "IG", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123"}),
}

var testChannelsIGForwardComments = []courier.Channel{
	courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "IG", "12345", "", map[string]interface{}{
		courier.ConfigAuthToken:       "a123",
		courier.ConfigForwardComments: true,
	}),
}

var testChannelsIGReplyOnComment = []courier.Channel{
	courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "IG", "12345", "", map[string]interface{}{
		courier.ConfigAuthToken:       "a123",
		courier.ConfigForwardComments: true,
		courier.ConfigReplyOnComment:  true,
	}),
}

var testChannelsIGReplyOnCommentOnly = []courier.Channel{
	courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "IG", "12345", "", map[string]interface{}{
		courier.ConfigAuthToken:      "a123",
		courier.ConfigReplyOnComment: true,
	}),
}

var testChannelsWAC = []courier.Channel{
	courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "WAC", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123", "webhook": `{"url": "https://webhook.site", "method": "POST", "headers": {}}`, "wa_conversation_routing_enabled": true}),
}

var testChannelWACNotEnabled = courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c5700", "WAC", "67890", "", map[string]interface{}{courier.ConfigAuthToken: "a123", "webhook": `{"url": "https://webhook.site", "method": "POST", "headers": {}}`})

var testChannelWACEnabledOther = courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c5701", "WAC", "54321", "", map[string]interface{}{courier.ConfigAuthToken: "a123", "webhook": `{"url": "https://webhook.site", "method": "POST", "headers": {}}`, "wa_conversation_routing_enabled": true})

// wacFixtureFor reads a WAC fixture and points it at the channel with the given address.
func wacFixtureFor(path, address string) string {
	return strings.ReplaceAll(string(courier.ReadFile(path)), `"phone_number_id": "12345"`, fmt.Sprintf(`"phone_number_id": "%s"`, address))
}

var testCasesFBA = []ChannelHandleTestCase{
	{Label: "Receive Message FBA", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/helloMsgFBA.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("facebook:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},
	{Label: "Receive Invalid Signature", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/helloMsgFBA.json")), Status: 400, Response: "invalid request signature", PrepRequest: addInvalidSignature},

	{Label: "No Duplicate Receive Message", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/duplicateMsgFBA.json")), Status: 200, Response: "Handled",
		Text: Sp("Hello World"), URN: Sp("facebook:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},
	{Label: "Receive Attachment", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/attachmentFBA.json")), Status: 200, Response: "Handled",
		Text: Sp(""), Attachments: []string{"https://image-url/foo.png"}, URN: Sp("facebook:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},

	{Label: "Receive Location", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/locationAttachment.json")), Status: 200, Response: "Handled",
		Text: Sp(""), Attachments: []string{"geo:1.200000,-1.300000"}, URN: Sp("facebook:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},
	{Label: "Receive Thumbs Up", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/thumbsUp.json")), Status: 200, Response: "Handled",
		Text: Sp("👍"), URN: Sp("facebook:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},

	{Label: "Receive OptIn UserRef", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/optInUserRef.json")), Status: 200, Response: "Handled",
		URN: Sp("facebook:ref:optin_user_ref"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		ChannelEvent: Sp(courier.Referral), ChannelEventExtra: map[string]interface{}{"referrer_id": "optin_ref"},
		PrepRequest: addValidSignature},
	{Label: "Receive OptIn", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/optIn.json")), Status: 200, Response: "Handled",
		URN: Sp("facebook:5678"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		ChannelEvent: Sp(courier.Referral), ChannelEventExtra: map[string]interface{}{"referrer_id": "optin_ref"},
		PrepRequest: addValidSignature},

	{Label: "Receive Get Started", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/postbackGetStarted.json")), Status: 200, Response: "Handled",
		URN: Sp("facebook:5678"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)), ChannelEvent: Sp(courier.NewConversation),
		ChannelEventExtra: map[string]interface{}{"title": "postback title", "payload": "get_started"},
		PrepRequest:       addValidSignature},
	{Label: "Receive Referral Postback", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/postback.json")), Status: 200, Response: "Handled",
		URN: Sp("facebook:5678"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)), ChannelEvent: Sp(courier.Referral),
		ChannelEventExtra: map[string]interface{}{"title": "postback title", "payload": "postback payload", "referrer_id": "postback ref", "source": "postback source", "type": "postback type"},
		PrepRequest:       addValidSignature},
	{Label: "Receive Referral", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/postbackReferral.json")), Status: 200, Response: "Handled",
		URN: Sp("facebook:5678"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)), ChannelEvent: Sp(courier.Referral),
		ChannelEventExtra: map[string]interface{}{"title": "postback title", "payload": "get_started", "referrer_id": "postback ref", "source": "postback source", "type": "postback type", "ad_id": "ad id"},
		PrepRequest:       addValidSignature},

	{Label: "Receive Referral", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/referral.json")), Status: 200, Response: `"referrer_id":"referral id"`,
		URN: Sp("facebook:5678"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)), ChannelEvent: Sp(courier.Referral),
		ChannelEventExtra: map[string]interface{}{"referrer_id": "referral id", "source": "referral source", "type": "referral type", "ad_id": "ad id"},
		PrepRequest:       addValidSignature},

	{Label: "Receive DLR", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/dlr.json")), Status: 200, Response: "Handled",
		Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)), MsgStatus: Sp(courier.MsgDelivered), ExternalID: Sp("mid.1458668856218:ed81099e15d3f4f233"),
		PrepRequest: addValidSignature},

	{Label: "Different Page", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/differentPageFBA.json")), Status: 200, Response: `"data":[]`, PrepRequest: addValidSignature},
	{Label: "Echo", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/echoFBA.json")), Status: 200, Response: `ignoring echo`, PrepRequest: addValidSignature},
	{Label: "Not Page", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/notPage.json")), Status: 400, Response: "object expected 'page', 'instagram' or 'whatsapp_business_account', found notpage", PrepRequest: addValidSignature},
	{Label: "No Entries", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/noEntriesFBA.json")), Status: 400, Response: "no entries found", PrepRequest: addValidSignature},
	{Label: "No Messaging Entries", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/noMessagingEntriesFBA.json")), Status: 200, Response: "Handled", PrepRequest: addValidSignature},
	{Label: "Unknown Messaging Entry", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/unknownMessagingEntryFBA.json")), Status: 200, Response: "Handled", PrepRequest: addValidSignature},
	{Label: "Not JSON", URL: "/c/fba/receive", Data: "not JSON", Status: 400, Response: "Error", PrepRequest: addValidSignature},
	{Label: "Invalid URN", URL: "/c/fba/receive", Data: string(courier.ReadFile("./testdata/fba/invalidURNFBA.json")), Status: 400, Response: "invalid facebook id", PrepRequest: addValidSignature},
}
var testCasesIG = []ChannelHandleTestCase{
	{Label: "Receive Message", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/helloMsgIG.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},

	{Label: "Receive Invalid Signature", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/helloMsgIG.json")), Status: 400, Response: "invalid request signature", PrepRequest: addInvalidSignature},

	{Label: "No Duplicate Receive Message", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/duplicateMsgIG.json")), Status: 200, Response: "Handled",
		Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},

	{Label: "Receive Attachment", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/attachmentIG.json")), Status: 200, Response: "Handled",
		Text: Sp(""), Attachments: []string{"https://image-url/foo.png"}, URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},

	{Label: "Receive Like Heart", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/like_heart.json")), Status: 200, Response: "Handled",
		Text: Sp(""), URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},

	{Label: "Receive Icebreaker Get Started", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/icebreakerGetStarted.json")), Status: 200, Response: "Handled",
		URN: Sp("instagram:5678"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)), ChannelEvent: Sp(courier.NewConversation),
		ChannelEventExtra: map[string]interface{}{"title": "icebreaker question", "payload": "get_started"},
		PrepRequest:       addValidSignature},
	{Label: "Different Page", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/differentPageIG.json")), Status: 200, Response: `"data":[]`, PrepRequest: addValidSignature},
	{Label: "Echo", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/echoIG.json")), Status: 200, Response: `ignoring echo`, PrepRequest: addValidSignature},
	{Label: "No Entries", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/noEntriesIG.json")), Status: 400, Response: "no entries found", PrepRequest: addValidSignature},
	{Label: "Not Instagram", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/notInstagram.json")), Status: 400, Response: "object expected 'page', 'instagram' or 'whatsapp_business_account', found notinstagram", PrepRequest: addValidSignature},
	{Label: "No Messaging Entries", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/noMessagingEntriesIG.json")), Status: 200, Response: "Handled", PrepRequest: addValidSignature},
	{Label: "Unknown Messaging Entry", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/unknownMessagingEntryIG.json")), Status: 200, Response: "Handled", PrepRequest: addValidSignature},
	{Label: "Not JSON", URL: "/c/ig/receive", Data: "not JSON", Status: 400, Response: "Error", PrepRequest: addValidSignature},
	{Label: "Invalid URN", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/invalidURNIG.json")), Status: 400, Response: "invalid instagram id", PrepRequest: addValidSignature},
	{Label: "Story Mention", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/storyMentionIG.json")), Status: 200, Response: `ignoring story_mention`, PrepRequest: addValidSignature},
	{Label: "Message unsent", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/unsentMsgIG.json")), Status: 200, Response: `msg deleted`, PrepRequest: addValidSignature},
	{Label: "Story Reply", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/storyReplyIG.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Nice story!"), URN: Sp("instagram:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		Metadata: Jp(map[string]interface{}{
			"reply_to": map[string]interface{}{
				"story": map[string]interface{}{
					"url": "https://lookaside.fbsbx.com/ig_messaging_cdn/?asset_id=story123",
					"id":  "story-id-123",
				},
			},
			"overwrite_message": map[string]interface{}{
				"reply_to": map[string]interface{}{
					"story": map[string]interface{}{
						"url": "https://lookaside.fbsbx.com/ig_messaging_cdn/?asset_id=story123",
						"id":  "story-id-123",
					},
				},
			},
		}),
		PrepRequest: addValidSignature},
}

var testCasesIGComments = []ChannelHandleTestCase{
	{Label: "Receive Comment", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentIG.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("30065218"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		Metadata: Jp(map[string]interface{}{
			"ig_comment": map[string]interface{}{
				"id": "30065218",
				"media": map[string]interface{}{
					"ad_id":              "1280670063",
					"id":                 "180615383",
					"media_product_type": "AD",
					"original_media_id":  "179908467",
				},
			},
			"ig_response_type": "dm_comment",
			"overwrite_message": map[string]interface{}{
				"ig_comment": map[string]interface{}{
					"id": "30065218",
					"media": map[string]interface{}{
						"ad_id":              "1280670063",
						"id":                 "180615383",
						"media_product_type": "AD",
						"original_media_id":  "179908467",
					},
				},
				"ig_response_type": "dm_comment",
			},
		}),
		PrepRequest: addValidSignature},

	{Label: "Receive Comment With Caption", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentCaptionIG.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Nice post!"), URN: Sp("instagram:5678"), ExternalID: Sp("30065221"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		Metadata: Jp(map[string]interface{}{
			"ig_comment": map[string]interface{}{
				"id": "30065221",
				"media": map[string]interface{}{
					"ad_id":              "1280670063",
					"id":                 "180615383",
					"media_product_type": "FEED",
					"original_media_id":  "179908467",
					"caption":            "Summer sale post",
				},
			},
			"ig_response_type": "dm_comment",
			"overwrite_message": map[string]interface{}{
				"ig_comment": map[string]interface{}{
					"id": "30065221",
					"media": map[string]interface{}{
						"ad_id":              "1280670063",
						"id":                 "180615383",
						"media_product_type": "FEED",
						"original_media_id":  "179908467",
						"caption":            "Summer sale post",
					},
				},
				"ig_response_type": "dm_comment",
			},
		}),
		PrepRequest: addValidSignature},

	{Label: "Receive Comment Reply On Comment", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentIG.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("30065218"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		Metadata: Jp(map[string]interface{}{
			"ig_comment": map[string]interface{}{
				"id": "30065218",
				"media": map[string]interface{}{
					"ad_id":              "1280670063",
					"id":                 "180615383",
					"media_product_type": "AD",
					"original_media_id":  "179908467",
				},
			},
			"ig_response_type": "comment",
			"overwrite_message": map[string]interface{}{
				"ig_comment": map[string]interface{}{
					"id": "30065218",
					"media": map[string]interface{}{
						"ad_id":              "1280670063",
						"id":                 "180615383",
						"media_product_type": "AD",
						"original_media_id":  "179908467",
					},
				},
				"ig_response_type": "comment",
			},
		}),
		PrepRequest: addValidSignature},

	{Label: "Receive Comment Without Forward Config", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentIG.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("30065218"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		Metadata: Jp(map[string]interface{}{
			"ig_comment": map[string]interface{}{
				"id": "30065218",
				"media": map[string]interface{}{
					"ad_id":              "1280670063",
					"id":                 "180615383",
					"media_product_type": "AD",
					"original_media_id":  "179908467",
				},
			},
			"overwrite_message": map[string]interface{}{
				"ig_comment": map[string]interface{}{
					"id": "30065218",
					"media": map[string]interface{}{
						"ad_id":              "1280670063",
						"id":                 "180615383",
						"media_product_type": "AD",
						"original_media_id":  "179908467",
					},
				},
			},
		}),
		PrepRequest: addValidSignature},

	{Label: "Receive Comment Reply On Comment Without Forward", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentIG.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("30065218"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		Metadata: Jp(map[string]interface{}{
			"ig_comment": map[string]interface{}{
				"id": "30065218",
				"media": map[string]interface{}{
					"ad_id":              "1280670063",
					"id":                 "180615383",
					"media_product_type": "AD",
					"original_media_id":  "179908467",
				},
			},
			"overwrite_message": map[string]interface{}{
				"ig_comment": map[string]interface{}{
					"id": "30065218",
					"media": map[string]interface{}{
						"ad_id":              "1280670063",
						"id":                 "180615383",
						"media_product_type": "AD",
						"original_media_id":  "179908467",
					},
				},
			},
		}),
		PrepRequest: addValidSignature},

	{Label: "Receive Comment Missing ID", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentMissingIDIG.json")), Status: 200, Response: "missing identifier", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		PrepRequest: addValidSignature},

	{Label: "Receive Comment Story Skip", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentStoryIG.json")), Status: 200, Response: "ignoring story/live comment", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		PrepRequest: addValidSignature},

	{Label: "Receive Comment Self Skip", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentSelfIG.json")), Status: 200, Response: "ignoring comment from our own channel", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		PrepRequest: addValidSignature},

	{Label: "No Duplicate Receive Comment", URL: "/c/ig/receive", Data: string(courier.ReadFile("./testdata/ig/commentDuplicateIG.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("instagram:5678"), ExternalID: Sp("30065218"), Date: Tp(time.Date(2016, 4, 7, 1, 11, 27, 970000000, time.UTC)),
		PrepRequest: addValidSignature},
}

func TestInstagramComments(t *testing.T) {
	RunChannelTestCases(t, testChannelsIGForwardComments, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
		testCasesIGComments[0],
		testCasesIGComments[1],
		testCasesIGComments[6],
		testCasesIGComments[7],
		testCasesIGComments[8],
	})

	RunChannelTestCases(t, testChannelsIGReplyOnComment, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
		testCasesIGComments[2],
	})

	RunChannelTestCases(t, testChannelsIG, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
		testCasesIGComments[3],
	})

	RunChannelTestCases(t, testChannelsIGReplyOnCommentOnly, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
		testCasesIGComments[4],
	})

	RunChannelTestCases(t, testChannelsIGForwardComments, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
		testCasesIGComments[5],
	})
}

func TestIsSkippedInstagramCommentMediaType(t *testing.T) {
	assert.True(t, isSkippedInstagramCommentMediaType("STORY"))
	assert.True(t, isSkippedInstagramCommentMediaType("story"))
	assert.True(t, isSkippedInstagramCommentMediaType("LIVE"))
	assert.True(t, isSkippedInstagramCommentMediaType("live"))
	assert.False(t, isSkippedInstagramCommentMediaType("FEED"))
	assert.False(t, isSkippedInstagramCommentMediaType("AD"))
	assert.False(t, isSkippedInstagramCommentMediaType("REELS"))
}

func addValidSignature(r *http.Request) {
	body, _ := handlers.ReadBody(r, 100000)
	sig, _ := fbCalculateSignature("fb_app_secret", body)
	r.Header.Set(signatureHeader, fmt.Sprintf("sha1=%s", string(sig)))
}

func addValidSignatureWAC(r *http.Request) {
	body, _ := handlers.ReadBody(r, 100000)
	sig, _ := fbCalculateSignature("wac_app_secret", body)
	r.Header.Set(signatureHeader, fmt.Sprintf("sha1=%s", string(sig)))
}

func addInvalidSignature(r *http.Request) {
	r.Header.Set(signatureHeader, "invalidsig")
}

// mocks the call to the Facebook graph API
func buildMockFBGraphFBA(testCases []ChannelHandleTestCase) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accessToken := r.URL.Query().Get("access_token")
		defer r.Body.Close()

		// invalid auth token
		if accessToken != "a123" {
			http.Error(w, "invalid auth token", 403)
		}

		// user has a name
		if strings.HasSuffix(r.URL.Path, "1337") {
			w.Write([]byte(`{ "first_name": "John", "last_name": "Doe"}`))
			return
		}
		// no name
		w.Write([]byte(`{ "first_name": "", "last_name": ""}`))
	}))
	graphURL = server.URL

	return server
}

// mocks the call to the Facebook graph API
func buildMockFBGraphIG(testCases []ChannelHandleTestCase) *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accessToken := r.URL.Query().Get("access_token")
		defer r.Body.Close()

		// invalid auth token
		if accessToken != "a123" {
			http.Error(w, "invalid auth token", 403)
		}

		// user has a name
		if strings.HasSuffix(r.URL.Path, "1337") {
			w.Write([]byte(`{ "name": "John Doe"}`))
			return
		}

		// no name
		w.Write([]byte(`{ "name": ""}`))
	}))
	graphURL = server.URL

	return server
}

func TestDescribeFBA(t *testing.T) {
	fbGraph := buildMockFBGraphFBA(testCasesFBA)
	defer fbGraph.Close()

	handler := newHandler("FBA", "Facebook", false).(courier.URNDescriber)
	tcs := []struct {
		urn      urns.URN
		metadata map[string]string
	}{{"facebook:1337", map[string]string{"name": "John Doe"}},
		{"facebook:4567", map[string]string{"name": ""}},
		{"facebook:ref:1337", map[string]string{}}}

	for _, tc := range tcs {
		metadata, _ := handler.DescribeURN(context.Background(), testChannelsFBA[0], tc.urn)
		assert.Equal(t, metadata, tc.metadata)
	}
}

func TestDescribeIG(t *testing.T) {
	fbGraph := buildMockFBGraphIG(testCasesIG)
	defer fbGraph.Close()

	handler := newHandler("IG", "Instagram", false).(courier.URNDescriber)
	tcs := []struct {
		urn      urns.URN
		metadata map[string]string
	}{{"instagram:1337", map[string]string{"name": "John Doe"}},
		{"instagram:4567", map[string]string{"name": ""}}}

	for _, tc := range tcs {
		metadata, _ := handler.DescribeURN(context.Background(), testChannelsIG[0], tc.urn)
		assert.Equal(t, metadata, tc.metadata)
	}
}

func TestDescribeWAC(t *testing.T) {
	handler := newHandler("WAC", "Cloud API WhatsApp", false).(courier.URNDescriber)

	tcs := []struct {
		urn      urns.URN
		metadata map[string]string
	}{{"whatsapp:1337", map[string]string{}},
		{"whatsapp:4567", map[string]string{}}}

	for _, tc := range tcs {
		metadata, _ := handler.DescribeURN(context.Background(), testChannelsWAC[0], tc.urn)
		assert.Equal(t, metadata, tc.metadata)
	}
}

func TestReceiveWACHandover(t *testing.T) {
	tcs := []struct {
		label       string
		fixture     string
		response    string
		status      int
		eventCount  int
		contextType string
		contextText string
		contactName string
		contactURN  string
		wantState   string
		wantTS      string
		repost      bool
	}{
		{
			label:       "Summary handover with recipient phone_number_id",
			fixture:     "./testdata/wac/handoverSummaryWAC.json",
			response:    "wa conversation handover persisted",
			eventCount:  1,
			contextType: courier.WAHandoverContextSummary,
			contextText: "Customer asked about pricing and delivery.",
			contactName: "Kerry Fisher",
			wantState:   wacThreadOwnerStateOwner,
			wantTS:      "1454119029",
		},
		{
			label:       "History handover",
			fixture:     "./testdata/wac/handoverHistoryWAC.json",
			response:    "wa conversation handover persisted",
			eventCount:  1,
			contextType: courier.WAHandoverContextHistory,
			contextText: "[user] Hi\n[business] Hello, how can I help?\n[user] <image>",
			contactName: "Kerry Fisher",
			wantState:   wacThreadOwnerStateOwner,
			wantTS:      "1454119029",
		},
		{
			label:      "Control passed without context",
			fixture:    "./testdata/wac/handoverNoContextWAC.json",
			response:   "control_passed without conversation context",
			eventCount: 0,
			wantState:  wacThreadOwnerStateOwner,
			wantTS:     "1454119029",
			repost:     true,
		},
		{
			label:       "Summary handover nested in control_passed with phone_number sender",
			fixture:     "./testdata/wac/handoverSummaryNestedWAC.json",
			response:    "wa conversation handover persisted",
			eventCount:  1,
			contextType: courier.WAHandoverContextSummary,
			contextText: "* The business sent a template and the customer tapped a button.\n* The business acknowledged the response by saying \"ok\".",
			contactURN:  "whatsapp:558893565901",
			wantState:   wacThreadOwnerStateOwner,
			wantTS:      "1789502043",
		},
		{
			label:      "Control taken",
			fixture:    "./testdata/wac/handoverTakenWAC.json",
			response:   "control_taken recorded",
			eventCount: 0,
			wantState:  wacThreadOwnerStateNone,
			wantTS:     "1454119029",
		},
		{
			label:      "Control taken without timestamp uses entry.time",
			fixture:    "./testdata/wac/handoverTakenNoTimestampWAC.json",
			response:   "control_taken recorded",
			eventCount: 0,
			wantState:  wacThreadOwnerStateNone,
			wantTS:     "1454119029",
		},
		{
			label:    "Control passed without sender",
			fixture:  "./testdata/wac/handoverNoSenderWAC.json",
			response: "no sender identifier in handover",
			status:   400,
		},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			mb := courier.NewMockBackend()
			s := handlers.NewTestServer(mb)
			for _, ch := range testChannelsWAC {
				mb.AddChannel(ch)
			}
			handler := newHandler("WAC", "Cloud API WhatsApp", false)
			handler.Initialize(s)

			status := 200
			if tc.status != 0 {
				status = tc.status
			}
			handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile(tc.fixture)), nil, status, Sp(tc.response), addValidSignatureWAC)

			if status != 200 {
				assert.Equal(t, 0, mb.LenQueuedMsgs())
				return
			}

			// a persisted context leaves a pending row, so WAC also writes the empty handover message
			assert.Equal(t, tc.eventCount, mb.LenQueuedMsgs())
			events := mb.WAHandoverEvents()
			assert.Len(t, events, tc.eventCount)

			expectedURN := tc.contactURN
			if expectedURN == "" {
				expectedURN = "whatsapp:5678"
			}
			if tc.eventCount > 0 {
				assert.Equal(t, tc.contextType, events[0].ContextType)
				assert.Equal(t, tc.contextText, events[0].ContextText)
				assert.Equal(t, expectedURN, events[0].ContactURN.String())
				assert.Equal(t, tc.contactName, events[0].ContactName)
			}

			got := threadOwnerHash(t, mb, testChannelsWAC[0], expectedURN)
			assert.Equal(t, tc.wantState, got["state"])
			assert.Equal(t, tc.wantTS, got["ts"])

			if tc.repost {
				// same channel, URN and timestamp: Meta's redelivery is ignored but ownership stays applied
				handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile(tc.fixture)), nil, 200, Sp(wacHandoverInfoDuplicate), addValidSignatureWAC)
				again := threadOwnerHash(t, mb, testChannelsWAC[0], expectedURN)
				assert.Equal(t, tc.wantState, again["state"])
				assert.Equal(t, tc.wantTS, again["ts"])
			}
		})
	}

	t.Run("writer error fails the webhook", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(testChannelsWAC[0])
		mb.SetErrorOnWAHandover(true)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/handoverSummaryWAC.json")), nil, 400, Sp("Error"), addValidSignatureWAC)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
	})
}

func TestReceiveWACThreadOwnerMessages(t *testing.T) {
	channel := testChannelsWAC[0]
	urn := "whatsapp:5678"

	t.Run("no existing key does not create", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/helloWAC.json")), nil, 200, Sp("Handled"), addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, urn)
		assert.Empty(t, got)
	})

	t.Run("existing key updates to owner", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)
		seedThreadOwner(t, mb, channel, urn, wacThreadOwnerStateNone, "1")

		hook := handlers.CaptureLogs(t)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/helloWAC.json")), nil, 200, Sp("Handled"), addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, urn)
		assert.Equal(t, wacThreadOwnerStateOwner, got["state"])
		assert.Equal(t, "1454119029", got["ts"])
		for _, entry := range hook.Entries() {
			assert.NotEqual(t, "wac_thread_owner_update_failed", entry.Data["event"])
		}
		assertNoWACOwnershipPII(t, hook.Entries())
	})

	t.Run("invalid timestamp does not write redis", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)
		invalidURN := "whatsapp:bla"
		seedThreadOwner(t, mb, channel, invalidURN, wacThreadOwnerStateNone, "1")

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/invalidTimestamp.json")), nil, 400, Sp("invalid timestamp"), addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, invalidURN)
		assert.Equal(t, wacThreadOwnerStateNone, got["state"])
		assert.Equal(t, "1", got["ts"])
	})
}

func TestReceiveWACStandbyTranscript(t *testing.T) {
	channel := testChannelsWAC[0]
	occurredOn := time.Unix(1454119029, 0).UTC()
	const flowLine = "[outro atendimento] Book Appointment — Schedule your visit with us. — Tap below to continue — Book Now"
	const templateLine = "[outro atendimento] <image>\nHi Maria, enjoy 25% off!\nLimited time\nShop Now: https://example.com/summer2026"
	const bareLine = "[outro atendimento] template:summer_sale_2026 <image> | Maria | 25% | summer2026"

	t.Run("shopper text", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, courier.WAHandoverContextHistory, events[0].ContextType)
		assert.Equal(t, "[shopper] Test standby message", events[0].ContextText)
		assert.Equal(t, "whatsapp:5678", events[0].ContactURN.String())
		assert.True(t, events[0].OccurredOn.Equal(occurredOn))
		assert.Nil(t, events[0].ContextPayload)
		assertStandbyDidNotQueue(t, mb)
		assert.Contains(t, mb.BackendCalls(), "wa_handover")
		assertStandbyBodyOmitted(t, mb, "Test standby message", "5678")
	})

	t.Run("echo text", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := string(courier.ReadFile("./testdata/wac/standbyEchoTextWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, "[outro atendimento] Hello! Your order #12345 has shipped.", events[0].ContextText)
		assertStandbyDidNotQueue(t, mb)
	})

	t.Run("flow echo", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := string(courier.ReadFile("./testdata/wac/standbyEchoFlowWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, flowLine, events[0].ContextText)
		assertStandbyDidNotQueue(t, mb)
	})

	t.Run("template with structure", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := string(courier.ReadFile("./testdata/wac/standbyEchoTemplateWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, templateLine, events[0].ContextText)
		assertStandbyDidNotQueue(t, mb)
	})

	t.Run("template without structure", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := string(courier.ReadFile("./testdata/wac/standbyEchoTemplateNoStructureWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, bareLine, events[0].ContextText)
		assertStandbyDidNotQueue(t, mb)
	})

	t.Run("image and audio markers", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/standbyShopperImageWAC.json")), nil, 200, nil, addValidSignatureWAC)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, "[shopper] <image>", events[0].ContextText)

		mb, s = newWACStandbyHarness(t, true)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/standbyShopperAudioWAC.json")), nil, 200, nil, addValidSignatureWAC)
		events = mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, "[shopper] <audio>", events[0].ContextText)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
	})

	t.Run("flag off ignores shopper text", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		body := string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, Sp("ignoring standby webhook"), addValidSignatureWAC)
		assert.Empty(t, mb.WAHandoverEvents())
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		assertStandbyBodyOmitted(t, mb, "Test standby message", "5678")
	})

	t.Run("messages field still logs the body", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/helloWAC.json")), nil, 200, Sp("Handled"), addValidSignatureWAC)
		log, err := mb.GetLastChannelLog()
		require.NoError(t, err)
		assert.Contains(t, log.Request, "Hello World")
	})

	t.Run("WCD does not append transcript lines", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		s.Config().EnableWACStandbyContext = true
		wcd := courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "WCD", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123"})
		mb.AddChannel(wcd)
		handler := newWACDemoHandler("WCD", "WhatsApp Cloud Demo")
		handler.Initialize(s)

		body := string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json"))
		handlers.TestHandlerRequest(t, s, "/c/wcd/8eb23e93-5ecb-45ba-b726-3b064e0c56ab/receive", nil, body, nil, 200, nil, nil)
		assert.Empty(t, mb.WAHandoverEvents())
		assert.Equal(t, 0, mb.LenQueuedMsgs())
	})

	t.Run("older timestamp does not replace owner", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		seedThreadOwner(t, mb, channel, "whatsapp:5678", wacThreadOwnerStateOwner, "200")
		body := strings.Replace(string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json")), `"timestamp": "1454119029"`, `"timestamp": "100"`, 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, "whatsapp:5678")
		assert.Equal(t, wacThreadOwnerStateOwner, got["state"])
		assert.Equal(t, "200", got["ts"])
		require.Len(t, mb.WAHandoverEvents(), 1)
	})

	t.Run("missing key becomes not_owner", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := strings.Replace(string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json")), `"timestamp": "1454119029"`, `"timestamp": "150"`, 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, "whatsapp:5678")
		assert.Equal(t, wacThreadOwnerStateNone, got["state"])
		assert.Equal(t, "150", got["ts"])
	})

	t.Run("newer timestamp sets not_owner", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		seedThreadOwner(t, mb, channel, "whatsapp:5678", wacThreadOwnerStateOwner, "100")
		body := strings.Replace(string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json")), `"timestamp": "1454119029"`, `"timestamp": "150"`, 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, "whatsapp:5678")
		assert.Equal(t, wacThreadOwnerStateNone, got["state"])
		assert.Equal(t, "150", got["ts"])
	})

	t.Run("equal timestamp keeps state and appends the second id", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		seedThreadOwner(t, mb, channel, "whatsapp:5678", wacThreadOwnerStateOwner, "100")
		body := strings.Replace(string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json")), `"timestamp": "1454119029"`, `"timestamp": "150"`, 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		second := strings.Replace(body, "wamid.SHOPPER", "wamid.SHOPPER2", 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, second, nil, 200, nil, addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, "whatsapp:5678")
		assert.Equal(t, wacThreadOwnerStateNone, got["state"])
		assert.Equal(t, "150", got["ts"])
		require.Len(t, mb.WAHandoverEvents(), 2)
	})

	t.Run("duplicate id does not append", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		require.Len(t, mb.WAHandoverEvents(), 1)
		ttl := redisDoInt(t, mb, "TTL", fmt.Sprintf("%s:%s:%s", wacStandbySeenKeyPrefix, channel.UUID(), "wamid.SHOPPER"))
		assert.Greater(t, ttl, 0)
		assert.LessOrEqual(t, ttl, 86400)
	})

	t.Run("dedup key is per channel", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		other := courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c5699", "WAC", "99999", "", map[string]interface{}{courier.ConfigAuthToken: "a123", "wa_conversation_routing_enabled": true})
		mb.AddChannel(other)
		body := strings.Replace(string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json")), `"phone_number_id": "12345"`, `"phone_number_id": "99999"`, 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, other.UUID(), events[0].ChannelUUID)
		assert.Equal(t, 1, redisDoInt(t, mb, "EXISTS", fmt.Sprintf("%s:%s:%s", wacStandbySeenKeyPrefix, other.UUID(), "wamid.SHOPPER")))
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", fmt.Sprintf("%s:%s:%s", wacStandbySeenKeyPrefix, channel.UUID(), "wamid.SHOPPER")))
	})

	t.Run("status records not_owner without a line", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := string(courier.ReadFile("./testdata/wac/standbyStatusWAC.json"))
		response := handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, Sp("standby status recorded"), addValidSignatureWAC)
		assert.NotContains(t, response, "standby without conversation context")
		assert.Empty(t, mb.WAHandoverEvents())
		got := threadOwnerHash(t, mb, channel, "whatsapp:5678")
		assert.Equal(t, wacThreadOwnerStateNone, got["state"])
		_, err := mb.GetLastMsgStatus()
		assert.Error(t, err)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", fmt.Sprintf("%s:%s:%s", wacStandbySeenKeyPrefix, channel.UUID(), "wamid.STATUS")))
	})

	t.Run("writer error releases the seen key", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		mb.SetErrorOnWAHandover(true)
		body := string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json"))
		hook := handlers.CaptureLogs(t)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 400, nil, addValidSignatureWAC)
		assert.Empty(t, mb.WAHandoverEvents())
		seenKey := fmt.Sprintf("%s:%s:%s", wacStandbySeenKeyPrefix, channel.UUID(), "wamid.SHOPPER")
		assert.Equal(t, 0, redisDoInt(t, mb, "EXISTS", seenKey))

		var failed *logrus.Entry
		var requestLogged bool
		for _, entry := range hook.Entries() {
			if entry.Data["event"] == "wac_standby_context_write_failed" {
				failed = entry
			}
			request, _ := entry.Data["request"].(string)
			if strings.Contains(request, "[standby body omitted]") {
				requestLogged = true
				assert.NotContains(t, request, "Test standby message")
			}
		}
		require.NotNil(t, failed)
		assert.Equal(t, channel.UUID(), failed.Data["channel_uuid"])
		assert.Equal(t, "wamid.SHOPPER", failed.Data["external_id"])
		_, hasText := failed.Data["context_text"]
		assert.False(t, hasText)
		assertNoWACOwnershipPII(t, hook.Entries())
		assert.True(t, requestLogged)

		mb.SetErrorOnWAHandover(false)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		require.Len(t, mb.WAHandoverEvents(), 1)
	})

	t.Run("closed redis pool fails the webhook", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		mb.RedisPool().Close()
		body := string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 400, nil, addValidSignatureWAC)
		assert.Empty(t, mb.WAHandoverEvents())
	})

	t.Run("unparseable timestamp still appends", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		seedThreadOwner(t, mb, channel, "whatsapp:5678", wacThreadOwnerStateOwner, "200")
		body := strings.Replace(string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json")), `"timestamp": "1454119029"`, `"timestamp": "not-a-number"`, 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, "whatsapp:5678")
		assert.Equal(t, wacThreadOwnerStateOwner, got["state"])
		assert.Equal(t, "200", got["ts"])
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.True(t, events[0].OccurredOn.Equal(occurredOn))
	})

	t.Run("blank text does not append", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, true)
		body := strings.Replace(string(courier.ReadFile("./testdata/wac/standbyShopperTextWAC.json")), "Test standby message", "   ", 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, nil, addValidSignatureWAC)
		assert.Empty(t, mb.WAHandoverEvents())
	})

	t.Run("flag off does not change a seeded owner", func(t *testing.T) {
		mb, s := newWACStandbyHarness(t, false)
		seedThreadOwner(t, mb, channel, "whatsapp:5678", wacThreadOwnerStateOwner, "200")
		body := string(courier.ReadFile("./testdata/wac/handoverStandbyContextWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, Sp("ignoring standby webhook"), addValidSignatureWAC)
		got := threadOwnerHash(t, mb, channel, "whatsapp:5678")
		assert.Equal(t, wacThreadOwnerStateOwner, got["state"])
		assert.Equal(t, "200", got["ts"])
	})
}

func newWACStandbyHarness(t *testing.T, flag bool) (*courier.MockBackend, courier.Server) {
	t.Helper()
	mb := courier.NewMockBackend()
	s := handlers.NewTestServer(mb)
	if flag {
		s.Config().EnableWACStandbyContext = true
	}
	mb.AddChannel(testChannelsWAC[0])
	handler := newHandler("WAC", "Cloud API WhatsApp", false)
	handler.Initialize(s)
	return mb, s
}

func assertStandbyDidNotQueue(t *testing.T, mb *courier.MockBackend) {
	t.Helper()
	assert.Equal(t, 0, mb.LenQueuedMsgs())
	assert.NotContains(t, mb.BackendCalls(), "msg")
	_, err := mb.GetLastMsgStatus()
	assert.Error(t, err)
	_, err = mb.GetLastChannelEvent()
	assert.Error(t, err)
}

func assertStandbyBodyOmitted(t *testing.T, mb *courier.MockBackend, absent ...string) {
	t.Helper()
	log, err := mb.GetLastChannelLog()
	require.NoError(t, err)
	assert.Contains(t, log.Request, "[standby body omitted]")
	for _, part := range absent {
		assert.NotContains(t, log.Request, part)
	}
}

func TestReceiveWACStandbyContext(t *testing.T) {
	channel := testChannelsWAC[0]
	urn := "whatsapp:5678"
	body := string(courier.ReadFile("./testdata/wac/handoverStandbyContextWAC.json"))

	t.Run("flag off ignores standby", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, Sp("ignoring standby webhook"), addValidSignatureWAC)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		assert.Empty(t, mb.WAHandoverEvents())
		assert.Empty(t, threadOwnerHash(t, mb, channel, urn))
		assertStandbyBodyOmitted(t, mb, "Standby summary of the conversation.")
	})

	t.Run("flag on persists context without redis or inbound msg", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		s.Config().EnableWACStandbyContext = true
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, Sp("wa conversation handover persisted"), addValidSignatureWAC)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, courier.WAHandoverContextSummary, events[0].ContextType)
		assert.Equal(t, "Standby summary of the conversation.", events[0].ContextText)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		got := threadOwnerHash(t, mb, channel, urn)
		assert.Equal(t, wacThreadOwnerStateNone, got["state"])
		assert.Equal(t, "1454119029", got["ts"])
	})

	t.Run("flag on writer error fails the webhook", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		s.Config().EnableWACStandbyContext = true
		mb.AddChannel(channel)
		mb.SetErrorOnWAHandover(true)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		hook := handlers.CaptureLogs(t)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 400, Sp("Error"), addValidSignatureWAC)
		assert.Equal(t, 0, mb.LenQueuedMsgs())
		for _, entry := range hook.Entries() {
			assert.NotEqual(t, "wac_pending_context_write_failed", entry.Data["event"])
		}
	})
}

func TestReceiveWACMessagesContext(t *testing.T) {
	channel := testChannelsWAC[0]
	summaryBody := string(courier.ReadFile("./testdata/wac/messagesContextSummaryWAC.json"))
	occurredOn := time.Unix(1454119029, 0).UTC()

	t.Run("summary persists before the inbound msg", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, summaryBody, nil, 200, Sp("Handled"), addValidSignatureWAC)
		assert.False(t, s.Config().EnableWACStandbyContext)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 1)
		assert.Equal(t, courier.WAHandoverContextSummary, events[0].ContextType)
		assert.Equal(t, "AI summary of the conversation.", events[0].ContextText)
		assert.Equal(t, "whatsapp:5678", events[0].ContactURN.String())
		assert.True(t, events[0].OccurredOn.Equal(occurredOn))
		assert.Equal(t, 1, mb.LenQueuedMsgs())
		assert.Equal(t, []string{"wac_routing_read", "wa_handover", "msg"}, mb.BackendCalls())
	})

	t.Run("no conversation context queues the msg", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, string(courier.ReadFile("./testdata/wac/helloWAC.json")), nil, 200, Sp("Handled"), addValidSignatureWAC)
		assert.Empty(t, mb.WAHandoverEvents())
		assert.Equal(t, 1, mb.LenQueuedMsgs())
	})

	t.Run("whitespace summary does not persist", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		body := strings.Replace(summaryBody, "AI summary of the conversation.", "   ", 1)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, Sp("Handled"), addValidSignatureWAC)
		assert.Empty(t, mb.WAHandoverEvents())
		assert.Equal(t, 1, mb.LenQueuedMsgs())
	})

	t.Run("writer error still queues the msg", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		mb.SetErrorOnWAHandover(true)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		hook := handlers.CaptureLogs(t)
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, summaryBody, nil, 200, Sp("Handled"), addValidSignatureWAC)
		assert.Equal(t, 1, mb.LenQueuedMsgs())
		var found bool
		for _, entry := range hook.Entries() {
			if entry.Data["event"] != "wac_pending_context_write_failed" {
				continue
			}
			found = true
			assert.Equal(t, channel.UUID(), entry.Data["channel_uuid"])
			assert.Equal(t, "external_id", entry.Data["external_id"])
			_, hasText := entry.Data["context_text"]
			assert.False(t, hasText)
			assertNoWACOwnershipPII(t, []*logrus.Entry{entry})
		}
		assert.True(t, found)
	})

	t.Run("WCD does not persist conversation context", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		wcd := courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "WCD", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123"})
		mb.AddChannel(wcd)
		handler := newWACDemoHandler("WCD", "WhatsApp Cloud Demo")
		handler.Initialize(s)

		// WCD receive is registered with the channel UUID in the path.
		handlers.TestHandlerRequest(t, s, "/c/wcd/8eb23e93-5ecb-45ba-b726-3b064e0c56ab/receive", nil, summaryBody, nil, 200, nil, nil)
		assert.Empty(t, mb.WAHandoverEvents())
		assert.Equal(t, 1, mb.LenQueuedMsgs())
	})

	t.Run("two messages each persist before their write", func(t *testing.T) {
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)

		body := string(courier.ReadFile("./testdata/wac/messagesContextSummaryTwoWAC.json"))
		handlers.TestHandlerRequest(t, s, wacReceiveURL, nil, body, nil, 200, Sp("Handled"), addValidSignatureWAC)
		events := mb.WAHandoverEvents()
		require.Len(t, events, 2)
		for _, event := range events {
			assert.Equal(t, courier.WAHandoverContextSummary, event.ContextType)
			assert.Equal(t, "AI summary of the conversation.", event.ContextText)
		}
		assert.Equal(t, 2, mb.LenQueuedMsgs())
		assert.Equal(t, []string{"wac_routing_read", "wa_handover", "msg", "wa_handover", "msg"}, mb.BackendCalls())
	})
}

func TestSendWACThreadOwner(t *testing.T) {
	channel := testChannelsWAC[0]
	urn := "whatsapp:250788123123"

	templateMeta := func(category string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"templating":{"template":{"name":"t","uuid":"171f8a4d-f725-46d7-85a6-11aceff0bfe3","category":"%s"},"language":"eng"}}`, category))
	}

	runSendGraph := func(t *testing.T, enableBlock bool, seedState, seedTS string, closeRedis bool, metadata json.RawMessage, graphStatus int, graphBody string) (courier.MsgStatus, int, *handlers.LogCaptureHook, *courier.MockBackend) {
		t.Helper()
		mb := courier.NewMockBackend()
		s := handlers.NewTestServer(mb)
		s.Config().EnableWACSendOwnershipBlock = enableBlock
		mb.AddChannel(channel)
		handler := newHandler("WAC", "Cloud API WhatsApp", false)
		handler.Initialize(s)
		if seedState != "" {
			seedThreadOwner(t, mb, channel, urn, seedState, seedTS)
		}
		if closeRedis {
			require.NoError(t, mb.RedisPool().Close())
		}

		graphHits := 0
		if graphStatus == 0 {
			graphStatus = 201
		}
		if graphBody == "" {
			graphBody = `{ "messages": [{"id": "157b5e14568e8"}] }`
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			graphHits++
			w.WriteHeader(graphStatus)
			w.Write([]byte(graphBody))
		}))
		t.Cleanup(server.Close)
		prevGraph := graphURL
		graphURL = server.URL
		t.Cleanup(func() { graphURL = prevGraph })

		hook := handlers.CaptureLogs(t)
		msg := mb.NewOutgoingMsg(channel, courier.NewMsgID(10), urns.URN(urn), "Simple Message", false, nil, "", 0, "", "")
		if metadata != nil {
			msg.WithMetadata(metadata)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		status, err := handler.SendMsg(ctx, msg)
		require.NoError(t, err)
		return status, graphHits, hook, mb
	}

	runSend := func(t *testing.T, enableBlock bool, seedState, seedTS string, closeRedis bool) (courier.MsgStatus, int, *handlers.LogCaptureHook) {
		status, hits, hook, _ := runSendGraph(t, enableBlock, seedState, seedTS, closeRedis, nil, 0, "")
		return status, hits, hook
	}

	t.Run("flag off sends even if not_owner", func(t *testing.T) {
		status, hits, _ := runSend(t, false, wacThreadOwnerStateNone, "1", false)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgWired, status.Status())
	})

	t.Run("flag on not_owner blocks", func(t *testing.T) {
		status, hits, hook := runSend(t, true, wacThreadOwnerStateNone, "1", false)
		assert.Equal(t, 0, hits)
		assert.Equal(t, courier.MsgFailed, status.Status())
		assert.Equal(t, courier.FailedReasonOtherOwner, status.FailedReason())
		found := false
		for _, entry := range hook.Entries() {
			if entry.Data["event"] == "wac_send_blocked" {
				found = true
				assert.Equal(t, "not_owner", entry.Data["reason"])
			}
		}
		assert.True(t, found)
		assertNoWACOwnershipPII(t, hook.Entries())
	})

	t.Run("flag on missing key sends", func(t *testing.T) {
		status, hits, _ := runSend(t, true, "", "", false)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgWired, status.Status())
	})

	t.Run("flag on owner sends", func(t *testing.T) {
		status, hits, _ := runSend(t, true, wacThreadOwnerStateOwner, "1", false)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgWired, status.Status())
	})

	t.Run("flag on redis read error sends", func(t *testing.T) {
		status, hits, hook := runSend(t, true, "", "", true)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgWired, status.Status())
		found := false
		for _, entry := range hook.Entries() {
			if entry.Data["event"] == "wac_send_ownership_read_failed" {
				found = true
			}
		}
		assert.True(t, found)
		assertNoWACOwnershipPII(t, hook.Entries())
	})

	for _, cat := range []string{"MARKETING", "UTILITY", "AUTHENTICATION"} {
		t.Run("flag on not_owner allows "+cat, func(t *testing.T) {
			status, hits, _, _ := runSendGraph(t, true, wacThreadOwnerStateNone, "1", false, templateMeta(cat), 0, "")
			assert.Equal(t, 1, hits)
			assert.Equal(t, courier.MsgWired, status.Status())
			assert.Equal(t, "", status.FailedReason())
		})
	}

	t.Run("flag on not_owner allows DirectSend", func(t *testing.T) {
		status, hits, _, _ := runSendGraph(t, true, wacThreadOwnerStateNone, "1", false, json.RawMessage(`{"direct_send":true,"direct_send_template_name":"util_t"}`), 0, "")
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgWired, status.Status())
	})

	t.Run("flag on not_owner empty category blocks", func(t *testing.T) {
		status, hits, _, _ := runSendGraph(t, true, wacThreadOwnerStateNone, "1", false, templateMeta(""), 0, "")
		assert.Equal(t, 0, hits)
		assert.Equal(t, courier.MsgFailed, status.Status())
		assert.Equal(t, courier.FailedReasonOtherOwner, status.FailedReason())
	})

	t.Run("flag off 131070 stays errored", func(t *testing.T) {
		status, hits, _, mb := runSendGraph(t, false, wacThreadOwnerStateOwner, "1", false, nil, 400, `{"error":{"code":131070,"message":"x"}}`)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgErrored, status.Status())
		assert.Equal(t, "", status.FailedReason())
		assert.Equal(t, wacThreadOwnerStateOwner, threadOwnerHash(t, mb, channel, urn)["state"])
	})

	t.Run("flag on 131070 fails terminal", func(t *testing.T) {
		status, hits, hook, mb := runSendGraph(t, true, "", "", false, nil, 400, `{"error":{"code":131070,"message":"x"}}`)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgFailed, status.Status())
		assert.Equal(t, courier.FailedReasonOtherOwner, status.FailedReason())
		assert.Equal(t, wacThreadOwnerStateNone, threadOwnerHash(t, mb, channel, urn)["state"])
		found := false
		for _, entry := range hook.Entries() {
			if entry.Data["event"] == "wac_send_blocked" {
				found = true
				assert.Equal(t, "131070", entry.Data["reason"])
			}
		}
		assert.True(t, found)
		assertNoWACOwnershipPII(t, hook.Entries())
	})

	t.Run("flag on other graph code stays errored", func(t *testing.T) {
		status, hits, _, mb := runSendGraph(t, true, wacThreadOwnerStateOwner, "1", false, nil, 400, `{"error":{"code":131047}}`)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgErrored, status.Status())
		assert.Equal(t, wacThreadOwnerStateOwner, threadOwnerHash(t, mb, channel, urn)["state"])
	})

	t.Run("flag on non-json graph body stays errored", func(t *testing.T) {
		status, hits, _, _ := runSendGraph(t, true, "", "", false, nil, 400, `not-json`)
		assert.Equal(t, 1, hits)
		assert.Equal(t, courier.MsgErrored, status.Status())
	})
}

func TestResolveMediaURL(t *testing.T) {

	tcs := []struct {
		id    string
		token string
		url   string
		err   string
	}{{"id_media", "", "", "missing token for WAC channel"},
		{"id_media", "token", "", `unsupported protocol scheme ""`}}

	graphURL = "url"

	for _, tc := range tcs {
		_, err := resolveMediaURL(testChannelsWAC[0], tc.id, tc.token)
		assert.Equal(t, err.Error(), tc.err)
	}
}

var wacReceiveURL = "/c/wac/receive"

var testCasesWAC = []ChannelHandleTestCase{
	{Label: "Receive Message WAC", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Duplicate Valid Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/duplicateWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},

	{Label: "Receive Valid Voice Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/voiceWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp(""), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Attachment: Sp("https://foo.bar/attachmentURL_Voice"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},

	{Label: "Receive Valid Button Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/buttonWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("No"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		Metadata: Jp(map[string]interface{}{
			"button": map[string]interface{}{
				"payload": "No-Button-Payload",
				"text":    "No",
			},
			"context": map[string]interface{}{
				"from":                 "5678",
				"id":                   "gBGGFmkiWVVPAgkgQkwi7IORac0",
				"forwarded":            false,
				"frequently_forwarded": false,
			},
			"overwrite_message": map[string]interface{}{
				"button": map[string]interface{}{
					"payload": "No-Button-Payload",
					"text":    "No",
				},
			},
		}),
		PrepRequest: addValidSignatureWAC},

	{Label: "Receive Referral WAC", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/referralWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)), Metadata: Jp(map[string]interface{}{
			"referral": map[string]interface{}{
				"headline":    "Our new product",
				"body":        "This is a great product",
				"source_type": "SOURCE_TYPE",
				"source_id":   "SOURCE_ID",
				"source_url":  "SOURCE_URL",
				"ctwa_clid":   "",
				"image":       nil,
				"video":       nil,
			},
			"overwrite_message": map[string]interface{}{
				"referral": map[string]interface{}{
					"headline":    "Our new product",
					"body":        "This is a great product",
					"source_type": "SOURCE_TYPE",
					"source_id":   "SOURCE_ID",
					"source_url":  "SOURCE_URL",
					"ctwa_clid":   "",
					"image":       nil,
					"video":       nil,
				},
			},
		}),
		PrepRequest: addValidSignatureWAC},

	{Label: "Receive Order WAC", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/orderWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)), Metadata: Jp(map[string]interface{}{
			"order": map[string]interface{}{
				"text": "",
				"product_items": []map[string]interface{}{
					{
						"product_retailer_id": "1031",
						"quantity":            1,
						"item_price":          599.9,
						"currency":            "BRL",
					},
					{
						"product_retailer_id": "10320",
						"quantity":            1,
						"item_price":          2399,
						"currency":            "BRL",
					},
				},
			},
			"overwrite_message": map[string]interface{}{
				"order": map[string]interface{}{
					"text": "",
					"product_items": []map[string]interface{}{
						{
							"product_retailer_id": "1031",
							"quantity":            1,
							"item_price":          599.9,
							"currency":            "BRL",
						},
						{
							"product_retailer_id": "10320",
							"quantity":            1,
							"item_price":          2399,
							"currency":            "BRL",
						},
					},
				},
			},
		}),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive NFM Reply WAC", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/flowWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)), Metadata: Jp(map[string]interface{}{
			"nfm_reply": map[string]interface{}{
				"name":          "Flow Wpp",
				"response_json": map[string]interface{}{"flow_token": "<FLOW_TOKEN>", "optional_param1": "<value1>", "optional_param2": "<value2>"},
			},
			"overwrite_message": map[string]interface{}{
				"nfm_reply": map[string]interface{}{
					"name":          "Flow Wpp",
					"response_json": map[string]interface{}{"flow_token": "<FLOW_TOKEN>", "optional_param1": "<value1>", "optional_param2": "<value2>"},
				},
			},
		}),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Document Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/documentWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("80skaraokesonglistartist"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Attachment: Sp("https://foo.bar/attachmentURL_Document"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Image Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/imageWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Check out my new phone!"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Attachment: Sp("https://foo.bar/attachmentURL_Image"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Sticker Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/stickerWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp(""), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Attachment: Sp("https://foo.bar/attachmentURL_Sticker"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Video Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/videoWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Check out my new phone!"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Attachment: Sp("https://foo.bar/attachmentURL_Video"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Audio Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/audioWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Check out my new phone!"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Attachment: Sp("https://foo.bar/attachmentURL_Audio"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Location Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/locationWAC.json")), Status: 200, Response: `"type":"msg"`,
		Text: Sp(""), Attachment: Sp("geo:0.000000,1.000000;name:Main Street Beach;address:Main Street Beach, Santa Cruz, CA"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Interactive Button Reply Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/buttonReplyWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Yes"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Interactive List Reply Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/listReplyWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Yes"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Contact Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/contactWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("+1 415-858-6273, +1 415-858-6274"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)), PrepRequest: addValidSignatureWAC},
	{Label: "Receive Invalid JSON", URL: wacReceiveURL, Data: "not json", Status: 400, Response: "unable to parse", PrepRequest: addValidSignatureWAC},
	{Label: "Receive Invalid JSON", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/invalidFrom.json")), Status: 400, Response: "invalid whatsapp id", PrepRequest: addValidSignatureWAC},
	{Label: "Receive Invalid JSON", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/invalidTimestamp.json")), Status: 400, Response: "invalid timestamp", PrepRequest: addValidSignatureWAC},

	{Label: "Receive Valid Status", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/validStatusWAC.json")), Status: 200, Response: `"type":"status"`,
		MsgStatus: Sp("S"), ExternalID: Sp("external_id"), PrepRequest: addValidSignatureWAC},
	{Label: "Receive Valid Delivered Status", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/validDeliveredStatusWAC.json")), Status: 200, Response: `"type":"status"`,
		MsgStatus: Sp("D"), ExternalID: Sp("external_id"), PrepRequest: addValidSignatureWAC},
	{Label: "Receive Invalid Status", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/invalidStatusWAC.json")), Status: 400, Response: `"unknown status: in_orbit"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Ignore Status", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/ignoreStatusWAC.json")), Status: 200, Response: `"ignoring status: deleted"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Not Changes", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/notchangesWAC.json")), Status: 400, Response: `"no changes found"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Not Channel Address", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/notchanneladdressWAC.json")), Status: 400, Response: `"no channel address found"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Empty Entry", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/emptyEntryWAC.json")), Status: 400, Response: `"no entries found"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Empty Changes", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/emptyChangesWAC.json")), Status: 200, Response: `"Events Handled"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Empty Contacts", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/emptyContactsWAC.json")), Status: 400, Response: `"no shared contact"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Unsupported Message Type", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/invalidTypeMsgWAC.json")), Status: 200, Response: `"Events Handled"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Message WAC with Context", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloWithContextWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)), Metadata: Jp(map[string]interface{}{
			"context": map[string]interface{}{
				"forwarded":            false,
				"frequently_forwarded": false,
				"from":                 "5678",
				"id":                   "9876",
			},
		}),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive NFM Reply With Context WAC", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/flowWithContextWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)), Metadata: Jp(map[string]interface{}{
			"context": map[string]interface{}{
				"forwarded":            false,
				"frequently_forwarded": false,
				"from":                 "5678",
				"id":                   "9876",
			},
			"nfm_reply": map[string]interface{}{
				"name":          "Flow Wpp",
				"response_json": map[string]interface{}{"flow_token": "<FLOW_TOKEN>", "optional_param1": "<value1>", "optional_param2": "<value2>"},
			},
			"overwrite_message": map[string]interface{}{
				"nfm_reply": map[string]interface{}{
					"name":          "Flow Wpp",
					"response_json": map[string]interface{}{"flow_token": "<FLOW_TOKEN>", "optional_param1": "<value1>", "optional_param2": "<value2>"},
				},
			},
		}),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Unsupported Message Type", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/unsupportedMessageWAC.json")), Status: 200, Response: `"Events Handled"`, PrepRequest: addValidSignatureWAC},
	{Label: "Receive Payment Method WAC", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/paymentMethodWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)), Metadata: Jp(map[string]interface{}{
			"payment_method": map[string]interface{}{
				"credential_id":     "cred_123456789",
				"last_four_digits":  "1234",
				"reference_id":      "ref_987654321",
				"payment_timestamp": int64(1640995200),
				"payment_method":    "credit_card",
			},
			"overwrite_message": map[string]interface{}{
				"payment_method": map[string]interface{}{
					"credential_id":     "cred_123456789",
					"last_four_digits":  "1234",
					"reference_id":      "ref_987654321",
					"payment_timestamp": int64(1640995200),
					"payment_method":    "credit_card",
				},
			},
		}),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Payment Notification WAC", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/paymentNotificationWAC.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)), Metadata: Jp(map[string]interface{}{
			"payment_notification": map[string]interface{}{
				"reference_id":   "ref_123456",
				"transaction_id": "txn_abc789",
				"payment_status": "captured",
				"payer_name":     "Kerry Fisher",
			},
			"overwrite_message": map[string]interface{}{
				"payment_notification": map[string]interface{}{
					"reference_id":   "ref_123456",
					"transaction_id": "txn_abc789",
					"payment_status": "captured",
					"payer_name":     "Kerry Fisher",
				},
			},
		}),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Reaction Message", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/reactionWAC.json")), Status: 200, Response: `"ignoring echo reaction message"`, PrepRequest: addValidSignatureWAC},

	{Label: "Receive Message BSUID Only", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloBSUID.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:US.13491208655302741918"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Message Phone and BSUID", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloBSUIDWithPhone.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		ContactURNs: map[string]bool{
			"whatsapp:US.13491208655302741918": true,
			"whatsapp:5678":                    true,
		},
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Message Phone and BSUID Existing BSUID Contact", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloBSUIDWithPhone.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		ContactURNs: map[string]bool{
			"whatsapp:US.13491208655302741918": true,
			"whatsapp:5678":                    true,
		},
		PrepBackend: func(mb *courier.MockBackend) {
			bsuidURN, _ := urns.NewWhatsAppURN("US.13491208655302741918")
			mb.GetContact(context.Background(), testChannelsWAC[0], bsuidURN, "", "")
		},
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Message Phone and BSUID Existing Phone Contact", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloBSUIDWithPhone.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		ContactURNs: map[string]bool{
			"whatsapp:US.13491208655302741918": true,
			"whatsapp:5678":                    true,
		},
		PrepBackend: func(mb *courier.MockBackend) {
			phoneURN, _ := urns.NewWhatsAppURN("5678")
			mb.GetContact(context.Background(), testChannelsWAC[0], phoneURN, "", "")
		},
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Contact Request Response Phone and BSUID Existing BSUID Contact", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloBSUIDWithPhoneContactRequest.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("+250 788 123 456"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		ContactURNs: map[string]bool{
			"whatsapp:US.13491208655302741918": true,
			"whatsapp:5678":                    true,
		},
		PrepBackend: func(mb *courier.MockBackend) {
			// reproduces the reported incident: contact previously existed with only the BSUID
			// (no phone number known yet), then the user responds to a request_contact_info
			// message by sharing their own contact, revealing the phone number for the first time.
			bsuidURN, _ := urns.NewWhatsAppURN("US.13491208655302741918")
			mb.GetContact(context.Background(), testChannelsWAC[0], bsuidURN, "", "")
		},
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Message BSUID with Username", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloBSUIDUsername.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:US.13491208655302741918"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Status BSUID", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/statusBSUID.json")), Status: 200, Response: `"type":"status"`,
		MsgStatus: Sp("S"), ExternalID: Sp("external_id"), PrepRequest: addValidSignatureWAC},
	{Label: "Receive User ID Update", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/userIDUpdateWAC.json")), Status: 200, Response: `"user_id_update: BSUID updated from US.13491208655302741918 to US.98765432100000000001"`,
		PrepBackend: func(mb *courier.MockBackend) {
			oldBSUID, _ := urns.NewWhatsAppURN("US.13491208655302741918")
			mb.GetContact(context.Background(), testChannelsWAC[0], oldBSUID, "", "")
		},
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Message Phone and BSUID Replaces Old BSUID", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloBSUIDWithPhoneNewBSUID.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		ContactURNs: map[string]bool{
			"whatsapp:US.98765432100000000001": true,
			"whatsapp:5678":                    true,
			"whatsapp:US.13491208655302741918": false,
		},
		PrepBackend: func(mb *courier.MockBackend) {
			phoneURN, _ := urns.NewWhatsAppURN("5678")
			oldBSUID, _ := urns.NewWhatsAppURN("US.13491208655302741918")
			contact, _ := mb.GetContact(context.Background(), testChannelsWAC[0], phoneURN, "", "")
			mb.AddURNtoContact(context.Background(), testChannelsWAC[0], contact, oldBSUID)
		},
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Message Phone BSUID and Parent BSUID", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloParentBSUID.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:5678"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		ContactURNs: map[string]bool{
			"whatsapp:US.13491208655302741918": true,
			"whatsapp:5678":                    true,
		},
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive Message BSUID and Parent BSUID Only", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/helloParentBSUIDOnly.json")), Status: 200, Response: "Handled", NoQueueErrorCheck: true, NoInvalidChannelCheck: true,
		Text: Sp("Hello World"), URN: Sp("whatsapp:US.13491208655302741918"), ExternalID: Sp("external_id"), Date: Tp(time.Date(2016, 1, 30, 1, 57, 9, 0, time.UTC)),
		PrepRequest: addValidSignatureWAC},
	{Label: "Receive User ID Update with Parent BSUID", URL: wacReceiveURL, Data: string(courier.ReadFile("./testdata/wac/userIDUpdateParentBSUID.json")), Status: 200, Response: `"user_id_update: parent BSUID updated from US.ENT.11815799212886844830 to US.ENT.99999999999999999999"`,
		PrepBackend: func(mb *courier.MockBackend) {
			oldBSUID, _ := urns.NewWhatsAppURN("US.13491208655302741918")
			oldParentBSUID, _ := urns.NewWhatsAppURN("US.ENT.11815799212886844830")
			contact, _ := mb.GetContact(context.Background(), testChannelsWAC[0], oldBSUID, "", "")
			mb.AddURNtoContact(context.Background(), testChannelsWAC[0], contact, oldParentBSUID)
		},
		PrepRequest: addValidSignatureWAC},
}

func TestHandler(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accessToken := r.Header.Get("Authorization")
		defer r.Body.Close()

		// invalid auth token
		if accessToken != "Bearer a123" && accessToken != "Bearer wac_admin_system_user_token" {
			fmt.Printf("Access token: %s\n", accessToken)
			http.Error(w, "invalid auth token", 403)
			return
		}

		if strings.HasSuffix(r.URL.Path, "image") {
			w.Write([]byte(`{"url": "https://foo.bar/attachmentURL_Image"}`))
			return
		}

		if strings.HasSuffix(r.URL.Path, "audio") {
			w.Write([]byte(`{"url": "https://foo.bar/attachmentURL_Audio"}`))
			return
		}

		if strings.HasSuffix(r.URL.Path, "voice") {
			w.Write([]byte(`{"url": "https://foo.bar/attachmentURL_Voice"}`))
			return
		}

		if strings.HasSuffix(r.URL.Path, "video") {
			w.Write([]byte(`{"url": "https://foo.bar/attachmentURL_Video"}`))
			return
		}

		if strings.HasSuffix(r.URL.Path, "document") {
			w.Write([]byte(`{"url": "https://foo.bar/attachmentURL_Document"}`))
			return
		}

		if strings.HasSuffix(r.URL.Path, "sticker") {
			w.Write([]byte(`{"url": "https://foo.bar/attachmentURL_Sticker"}`))
		}

		// valid token
		w.Write([]byte(`{"url": "https://foo.bar/attachmentURL"}`))

	}))
	graphURL = server.URL

	RunChannelTestCases(t, testChannelsWAC, newHandler("WAC", "Cloud API WhatsApp", false), testCasesWAC)
	RunChannelTestCases(t, testChannelsFBA, newHandler("FBA", "Facebook", false), testCasesFBA)
	RunChannelTestCases(t, testChannelsIG, newHandler("IG", "Instagram", false), testCasesIG)
}

func BenchmarkHandler(b *testing.B) {
	fbService := buildMockFBGraphFBA(testCasesFBA)

	RunChannelBenchmarks(b, testChannelsFBA, newHandler("FBA", "Facebook", false), testCasesFBA)
	fbService.Close()

	fbServiceIG := buildMockFBGraphIG(testCasesIG)

	RunChannelBenchmarks(b, testChannelsIG, newHandler("IG", "Instagram", false), testCasesIG)
	fbServiceIG.Close()
}

func TestVerify(t *testing.T) {

	RunChannelTestCases(t, testChannelsFBA, newHandler("FBA", "Facebook", false), []ChannelHandleTestCase{
		{Label: "Valid Secret", URL: "/c/fba/receive?hub.mode=subscribe&hub.verify_token=fb_webhook_secret&hub.challenge=yarchallenge", Status: 200,
			Response: "yarchallenge", NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
		{Label: "Verify No Mode", URL: "/c/fba/receive", Status: 400, Response: "unknown request"},
		{Label: "Verify No Secret", URL: "/c/fba/receive?hub.mode=subscribe", Status: 400, Response: "token does not match secret"},
		{Label: "Invalid Secret", URL: "/c/fba/receive?hub.mode=subscribe&hub.verify_token=blah", Status: 400, Response: "token does not match secret"},
		{Label: "Valid Secret", URL: "/c/fba/receive?hub.mode=subscribe&hub.verify_token=fb_webhook_secret&hub.challenge=yarchallenge", Status: 200, Response: "yarchallenge"},
	})

	RunChannelTestCases(t, testChannelsIG, newHandler("IG", "Instagram", false), []ChannelHandleTestCase{
		{Label: "Valid Secret", URL: "/c/ig/receive?hub.mode=subscribe&hub.verify_token=fb_webhook_secret&hub.challenge=yarchallenge", Status: 200,
			Response: "yarchallenge", NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
		{Label: "Verify No Mode", URL: "/c/ig/receive", Status: 400, Response: "unknown request"},
		{Label: "Verify No Secret", URL: "/c/ig/receive?hub.mode=subscribe", Status: 400, Response: "token does not match secret"},
		{Label: "Invalid Secret", URL: "/c/ig/receive?hub.mode=subscribe&hub.verify_token=blah", Status: 400, Response: "token does not match secret"},
		{Label: "Valid Secret", URL: "/c/ig/receive?hub.mode=subscribe&hub.verify_token=fb_webhook_secret&hub.challenge=yarchallenge", Status: 200, Response: "yarchallenge"},
	})

	RunChannelTestCases(t, testChannelsWAC, newHandler("WAC", "WhatsApp Cloud", false), []ChannelHandleTestCase{
		{Label: "Valid Secret", URL: "/c/wac/receive?hub.mode=subscribe&hub.verify_token=wac_webhook_secret&hub.challenge=yarchallenge", Status: 200,
			Response: "yarchallenge", NoQueueErrorCheck: true, NoInvalidChannelCheck: true},
		{Label: "Verify No Mode", URL: "/c/wac/receive", Status: 400, Response: "unknown request"},
		{Label: "Verify No Secret", URL: "/c/wac/receive?hub.mode=subscribe", Status: 400, Response: "token does not match secret"},
		{Label: "Invalid Secret", URL: "/c/wac/receive?hub.mode=subscribe&hub.verify_token=blah", Status: 400, Response: "token does not match secret"},
		{Label: "Valid Secret", URL: "/c/wac/receive?hub.mode=subscribe&hub.verify_token=wac_webhook_secret&hub.challenge=yarchallenge", Status: 200, Response: "yarchallenge"},
	})
}

// setSendURL takes care of setting the send_url to our test server host
func setSendURL(s *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
	sendURL = s.URL
	graphURL = s.URL
}

var SendTestCasesFBA = []ChannelSendTestCase{
	{Label: "Plain Send",
		Text: "Simple Message", URN: "facebook:12345",
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"text":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Plain Response",
		Text: "Simple Message", URN: "facebook:12345",
		Status: "W", ExternalID: "mid.133", ResponseToExternalID: "23526",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"RESPONSE","recipient":{"id":"12345"},"message":{"text":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Plain Send using ref URN",
		Text: "Simple Message", URN: "facebook:ref:67890",
		ContactURNs: map[string]bool{"facebook:12345": true, "ext:67890": true, "facebook:ref:67890": false},
		Status:      "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133", "recipient_id": "12345"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"user_ref":"67890"},"message":{"text":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Quick Reply",
		Text: "Are you happy?", URN: "facebook:12345", QuickReplies: []string{"Yes", "No"},
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"text":"Are you happy?","quick_replies":[{"title":"Yes","payload":"Yes","content_type":"text"},{"title":"No","payload":"No","content_type":"text"}]}}`,
		SendPrep:    setSendURL},
	{Label: "Long Message",
		Text: "This is a long message which spans more than one part, what will actually be sent in the end if we exceed the max length?",
		URN:  "facebook:12345", QuickReplies: []string{"Yes", "No"}, Topic: "account",
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"MESSAGE_TAG","tag":"ACCOUNT_UPDATE","recipient":{"id":"12345"},"message":{"text":"we exceed the max length?","quick_replies":[{"title":"Yes","payload":"Yes","content_type":"text"},{"title":"No","payload":"No","content_type":"text"}]}}`,
		SendPrep:    setSendURL},
	{Label: "Send Photo",
		URN: "facebook:12345", Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"attachment":{"type":"image","payload":{"url":"https://foo.bar/image.jpg","is_reusable":true}}}}`,
		SendPrep:    setSendURL},
	{Label: "Send caption and photo with Quick Reply",
		Text: "This is some text.",
		URN:  "facebook:12345", Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		QuickReplies: []string{"Yes", "No"}, Topic: "event",
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"MESSAGE_TAG","tag":"CONFIRMED_EVENT_UPDATE","recipient":{"id":"12345"},"message":{"text":"This is some text.","quick_replies":[{"title":"Yes","payload":"Yes","content_type":"text"},{"title":"No","payload":"No","content_type":"text"}]}}`,
		SendPrep:    setSendURL},
	{Label: "Send Document",
		URN: "facebook:12345", Attachments: []string{"application/pdf:https://foo.bar/document.pdf"},
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"attachment":{"type":"file","payload":{"url":"https://foo.bar/document.pdf","is_reusable":true}}}}`,
		SendPrep:    setSendURL},
	{Label: "ID Error",
		Text: "ID Error", URN: "facebook:12345",
		Status:       "E",
		ResponseBody: `{ "is_error": true }`, ResponseStatus: 200,
		SendPrep: setSendURL},
	{Label: "Error",
		Text: "Error", URN: "facebook:12345",
		Status:       "E",
		ResponseBody: `{ "is_error": true }`, ResponseStatus: 403,
		SendPrep: setSendURL},
}

var SendTestCasesIG = []ChannelSendTestCase{
	{Label: "Plain Send",
		Text: "Simple Message", URN: "instagram:12345",
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"text":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Plain Response",
		Text: "Simple Message", URN: "instagram:12345",
		Status: "W", ExternalID: "mid.133", ResponseToExternalID: "23526",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"RESPONSE","recipient":{"id":"12345"},"message":{"text":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Instagram Comment Reply",
		Text: "Reply to comment", URN: "instagram:12345",
		Status: "W", ExternalID: "30065218",
		Metadata:     json.RawMessage(`{"ig_comment_id": "30065218","ig_response_type": "comment"}`),
		ResponseBody: `{"id": "30065218"}`, ResponseStatus: 200,
		SendPrep: func(server *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
			graphURL = buildMockIGCommentReplyServer().URL + "/"
		},
	},
	{Label: "Instagram Comment Reply Legacy",
		Text: "Reply to comment", URN: "instagram:12345",
		Status: "W", ExternalID: "30065218",
		Metadata:     json.RawMessage(`{"ig_comment_id": "30065218"}`),
		ResponseBody: `{"id": "30065218"}`, ResponseStatus: 200,
		SendPrep: func(server *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
			graphURL = buildMockIGCommentReplyServer().URL + "/"
		},
	},
	{Label: "Instagram DM Comment Reply",
		Text: "Reply to comment", URN: "instagram:12345",
		Status: "W", ExternalID: "mid.133",
		Metadata:     json.RawMessage(`{"ig_comment_id": "30065218","ig_response_type": "dm_comment"}`),
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		SendPrep: func(server *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
			mockServer := buildMockIGCommentReplyServer()
			sendURL = mockServer.URL
			graphURL = mockServer.URL + "/"
		},
	},
	{Label: "Quick Reply",
		Text: "Are you happy?", URN: "instagram:12345", QuickReplies: []string{"Yes", "No"},
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"text":"Are you happy?","quick_replies":[{"title":"Yes","payload":"Yes","content_type":"text"},{"title":"No","payload":"No","content_type":"text"}]}}`,
		SendPrep:    setSendURL},
	{Label: "Long Message",
		Text: "This is a long message which spans more than one part, what will actually be sent in the end if we exceed the max length?",
		URN:  "instagram:12345", QuickReplies: []string{"Yes", "No"}, Topic: "agent",
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"MESSAGE_TAG","tag":"HUMAN_AGENT","recipient":{"id":"12345"},"message":{"text":"we exceed the max length?","quick_replies":[{"title":"Yes","payload":"Yes","content_type":"text"},{"title":"No","payload":"No","content_type":"text"}]}}`,
		SendPrep:    setSendURL},
	{Label: "Send Photo",
		URN: "instagram:12345", Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"attachment":{"type":"image","payload":{"url":"https://foo.bar/image.jpg","is_reusable":true}}}}`,
		SendPrep:    setSendURL},
	{Label: "Send caption and photo with Quick Reply",
		Text: "This is some text.",
		URN:  "instagram:12345", Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		QuickReplies: []string{"Yes", "No"},
		Status:       "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"text":"This is some text.","quick_replies":[{"title":"Yes","payload":"Yes","content_type":"text"},{"title":"No","payload":"No","content_type":"text"}]}}`,
		SendPrep:    setSendURL},
	{Label: "Tag Human Agent",
		Text: "Simple Message", URN: "instagram:12345",
		Status: "W", ExternalID: "mid.133", Topic: "agent",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"MESSAGE_TAG","tag":"HUMAN_AGENT","recipient":{"id":"12345"},"message":{"text":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Send Document",
		URN: "instagram:12345", Attachments: []string{"application/pdf:https://foo.bar/document.pdf"},
		Status: "W", ExternalID: "mid.133",
		ResponseBody: `{"message_id": "mid.133"}`, ResponseStatus: 200,
		RequestBody: `{"messaging_type":"UPDATE","recipient":{"id":"12345"},"message":{"attachment":{"type":"file","payload":{"url":"https://foo.bar/document.pdf","is_reusable":true}}}}`,
		SendPrep:    setSendURL},
	{Label: "ID Error",
		Text: "ID Error", URN: "instagram:12345",
		Status:       "E",
		ResponseBody: `{ "is_error": true }`, ResponseStatus: 200,
		SendPrep: setSendURL},
	{Label: "Error",
		Text: "Error", URN: "instagram:12345",
		Status:       "E",
		ResponseBody: `{ "is_error": true }`, ResponseStatus: 403,
		SendPrep: setSendURL},
}

var SendTestCasesWAC = []ChannelSendTestCase{
	{Label: "Plain Send",
		Text: "Simple Message", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Plain Send as Contextual Reply",
		Text: "Simple Message", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"response_to_external_id":"wamid.HBgLMTY0NjcwNDM1OTUVAgASGBQzQTdCNTg5RjY1MEMyRjlGMjRGNgA="}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","context":{"message_id":"wamid.HBgLMTY0NjcwNDM1OTUVAgASGBQzQTdCNTg5RjY1MEMyRjlGMjRGNgA="},"text":{"body":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Unicode Send",
		Text: "☺", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"☺"}}`,
		SendPrep:    setSendURL},
	{Label: "Audio Send",
		Text:   "audio caption",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"audio/mpeg:https://foo.bar/audio.mp3"},
		Responses: map[MockedRequest]MockedResponse{
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"audio","audio":{"link":"https://foo.bar/audio.mp3"}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"audio caption"}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Sticker Send",
		Text:   "sticker caption",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"image/webp:https://foo.bar/sticker.webp"},
		Responses: map[MockedRequest]MockedResponse{
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"sticker","sticker":{"link":"https://foo.bar/sticker.webp"}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"sticker caption"}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Document Send",
		Text:   "document caption",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"application/pdf:https://foo.bar/document.pdf"}, ResponseStatus: 201,
		ResponseBody: `{ "contacts":[{"input":"5511987654321", "wa_id":"551187654321"}], "messages": [{"id": "157b5e14568e8"}] }`,
		RequestBody:  `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"document","document":{"link":"https://foo.bar/document.pdf","caption":"document caption","filename":"document.pdf"}}`,
		SendPrep:     setSendURL},
	{Label: "Image Send",
		Text:   "image caption",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/image.jpg"},
		ResponseBody: `{ "contacts":[{"input":"5511987654321", "wa_id":"551187654321"}], "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/image.jpg","caption":"image caption"}}`,
		SendPrep:    setSendURL},
	{Label: "Video Send",
		Text:   "video caption",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"video/mp4:https://foo.bar/video.mp4"},
		ResponseBody: `{ "contacts":[{"input":"5511987654321", "wa_id":"551187654321"}], "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"video","video":{"link":"https://foo.bar/video.mp4","caption":"video caption"}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send",
		Text:   "templated message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "variables": ["Chef", "tomorrow"]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]}]}}`,
		SendPrep:    setSendURL,
	},
	{Label: "Named Template Send",
		Text:   "templated message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "cobranca_bf4", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "parameter_format": "named", "named_variables": {"nome": "João", "cota": "045"}}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"cobranca_bf4","language":{"policy":"deterministic","code":"en"},"components":[{"type":"body","parameters":[{"type":"text","parameter_name":"cota","text":"045"},{"type":"text","parameter_name":"nome","text":"João"}]}]}}`,
		SendPrep:    setSendURL,
	},
	{Label: "Template Country Language",
		Text:   "templated message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en_US"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]}]}}`,
		SendPrep:    setSendURL,
	},
	{Label: "Template Invalid Language",
		Text: "templated message", URN: "whatsapp:250788123123",
		Error:    `unable to decode template: {"templating": { "template": { "name": "revive_issue", "uuid": "8ca114b4-bee2-4d3b-aaf1-9aa6b48d41e8" }, "language": "bnt", "variables": ["Chef", "tomorrow"]}} for channel: 8eb23e93-5ecb-45ba-b726-3b064e0c56ab: unable to find mapping for language: bnt`,
		Metadata: json.RawMessage(`{"templating": { "template": { "name": "revive_issue", "uuid": "8ca114b4-bee2-4d3b-aaf1-9aa6b48d41e8" }, "language": "bnt", "variables": ["Chef", "tomorrow"]}}`),
	},
	{Label: "Interactive Button Message Send",
		Text: "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON1"},
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","body":{"text":"Interactive Button Msg"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON1"}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Button Message Send with Slashes",
		Text: "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"\\\\BUTTON1", "/BUTTON2", "\\/BUTTON3"},
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","body":{"text":"Interactive Button Msg"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"\\BUTTON1"}},{"type":"reply","reply":{"id":"1","title":"/BUTTON2"}},{"type":"reply","reply":{"id":"2","title":"/BUTTON3"}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive List Message Send",
		Text: "Interactive List Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"ROW1", "ROW2", "ROW3", "ROW4"},
		Status: "W", ExternalID: "157b5e14568e8", TextLanguage: "en-US",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"list","body":{"text":"Interactive List Msg"},"action":{"button":"Menu","sections":[{"rows":[{"id":"0","title":"ROW1"},{"id":"1","title":"ROW2"},{"id":"2","title":"ROW3"},{"id":"3","title":"ROW4"}]}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Button Message Send with attachment",
		Text: "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON1"},
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/image.jpg"},
		RequestBody:  `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","header":{"type":"image","image":{"link":"https://foo.bar/image.jpg"}},"body":{"text":"Interactive Button Msg"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON1"}}]}}}`,
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		SendPrep: setSendURL},
	{Label: "Interactive List Message Send with attachment",
		Text: "Interactive List Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"ROW1", "ROW2", "ROW3", "ROW4"},
		Status: "W", ExternalID: "157b5e14568e8", TextLanguage: "en-US",
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Responses: map[MockedRequest]MockedResponse{
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/image.jpg"}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"list","body":{"text":"Interactive List Msg"},"action":{"button":"Menu","sections":[{"rows":[{"id":"0","title":"ROW1"},{"id":"1","title":"ROW2"},{"id":"2","title":"ROW3"},{"id":"3","title":"ROW4"}]}]}}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Interactive Button Message Send with audio attachment",
		Text: "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON0", "BUTTON1", "BUTTON2"},
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"audio/mp3:https://foo.bar/audio.mp3"},
		Responses: map[MockedRequest]MockedResponse{
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"audio","audio":{"link":"https://foo.bar/audio.mp3"}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","body":{"text":"Interactive Button Msg"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON0"}},{"type":"reply","reply":{"id":"1","title":"BUTTON1"}},{"type":"reply","reply":{"id":"2","title":"BUTTON2"}}]}}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Media Message Template Send - Image",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Attachments:  []string{"image/jpeg:https://foo.bar/image.jpg"},
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en_US"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]},{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/image.jpg"}}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Media Message Template Send - Video",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Attachments:  []string{"video/mp4:https://foo.bar/video.mp4"},
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en_US"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]},{"type":"header","parameters":[{"type":"video","video":{"link":"https://foo.bar/video.mp4"}}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Media Message Template Send - Document",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Attachments:  []string{"application/pdf:https://foo.bar/document.pdf"},
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en_US"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]},{"type":"header","parameters":[{"type":"document","document":{"link":"https://foo.bar/document.pdf","filename":"document.pdf"}}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send",
		Text: "Carousel template message", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "carousel_promo", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "variables": ["Welcome", "Summer Sale"], "carousel_cards": [{"body": ["Card 1 Text"], "buttons": [{"sub_type": "quick_reply", "index": 0, "parameter": "card1_qr"}, {"sub_type": "url", "index": 1, "parameter": "promo1"}]}, {"body": ["Card 2 Text"], "buttons": [{"sub_type": "quick_reply", "index": 0, "parameter": "card2_qr"}, {"sub_type": "url", "index": 1, "parameter": "promo2"}]}]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"carousel_promo","language":{"policy":"deterministic","code":"en"},"components":[{"type":"body","parameters":[{"type":"text","text":"Welcome"},{"type":"text","text":"Summer Sale"}]},{"type":"carousel","cards":[{"card_index":0,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}}]},{"type":"body","parameters":[{"type":"text","text":"Card 1 Text"}]},{"type":"button","sub_type":"quick_reply","index":0,"parameters":[{"type":"payload","payload":"card1_qr"}]},{"type":"button","sub_type":"url","index":1,"parameters":[{"type":"text","text":"promo1"}]}]},{"card_index":1,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}}]},{"type":"body","parameters":[{"type":"text","text":"Card 2 Text"}]},{"type":"button","sub_type":"quick_reply","index":0,"parameters":[{"type":"payload","payload":"card2_qr"}]},{"type":"button","sub_type":"url","index":1,"parameters":[{"type":"text","text":"promo2"}]}]}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Video Cards",
		Text: "Carousel with videos", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"video/mp4:https://foo.bar/card1.mp4", "video/mp4:https://foo.bar/card2.mp4"},
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "video_carousel", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"body": ["Video 1 Desc"], "buttons": [{"sub_type": "quick_reply", "index": 0, "parameter": "video1_qr"}]}, {"body": ["Video 2 Desc"], "buttons": [{"sub_type": "quick_reply", "index": 0, "parameter": "video2_qr"}]}]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"video_carousel","language":{"policy":"deterministic","code":"en"},"components":[{"type":"carousel","cards":[{"card_index":0,"components":[{"type":"header","parameters":[{"type":"video","video":{"link":"https://foo.bar/card1.mp4"}}]},{"type":"body","parameters":[{"type":"text","text":"Video 1 Desc"}]},{"type":"button","sub_type":"quick_reply","index":0,"parameters":[{"type":"payload","payload":"video1_qr"}]}]},{"card_index":1,"components":[{"type":"header","parameters":[{"type":"video","video":{"link":"https://foo.bar/card2.mp4"}}]},{"type":"body","parameters":[{"type":"text","text":"Video 2 Desc"}]},{"type":"button","sub_type":"quick_reply","index":0,"parameters":[{"type":"payload","payload":"video2_qr"}]}]}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Without Body Variables",
		Text: "Carousel without body", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "simple_carousel", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"buttons": [{"sub_type": "url", "index": 0, "parameter": "link1"}]}, {"buttons": [{"sub_type": "url", "index": 0, "parameter": "link2"}]}]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"simple_carousel","language":{"policy":"deterministic","code":"en"},"components":[{"type":"carousel","cards":[{"card_index":0,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}}]},{"type":"button","sub_type":"url","index":0,"parameters":[{"type":"text","text":"link1"}]}]},{"card_index":1,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}}]},{"type":"button","sub_type":"url","index":0,"parameters":[{"type":"text","text":"link2"}]}]}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Without Buttons",
		Text: "Carousel without buttons", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "info_carousel", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"body": ["Product info"]}]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"info_carousel","language":{"policy":"deterministic","code":"en"},"components":[{"type":"carousel","cards":[{"card_index":0,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}}]},{"type":"body","parameters":[{"type":"text","text":"Product info"}]}]},{"card_index":1,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}}]}]}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send - No Variables",
		Text:   "templated message without variables",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "simple_greeting", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng"}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"simple_greeting","language":{"policy":"deterministic","code":"en"},"components":null}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send - Multiple Buttons",
		Text:   "templated message with multiple buttons",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "multi_button", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "variables": ["John"]},"buttons":[{"sub_type":"url","parameters":[{"type":"text","text":"btn1_param"}]},{"sub_type":"url","parameters":[{"type":"text","text":"btn2_param"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"multi_button","language":{"policy":"deterministic","code":"en"},"components":[{"type":"body","parameters":[{"type":"text","text":"John"}]},{"type":"button","sub_type":"url","index":0,"parameters":[{"type":"text","text":"btn1_param"}]},{"type":"button","sub_type":"url","index":1,"parameters":[{"type":"text","text":"btn2_param"}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send - Coupon Copy Code",
		Text:   "coupon template",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/png:https://foo.bar/header.png"},
		Metadata:     json.RawMessage(`{"templating":{"template":{"name":"coupon_offer","uuid":"171f8a4d-f725-46d7-85a6-11aceff0bfe3"},"language":"por_BR","variables":["Gabriel","1234"]},"buttons":[{"sub_type":"copy_code","parameters":[{"type":"coupon_code","text":"1234"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"coupon_offer","language":{"policy":"deterministic","code":"pt_BR"},"components":[{"type":"body","parameters":[{"type":"text","text":"Gabriel"},{"type":"text","text":"1234"}]},{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/header.png"}}]},{"type":"button","sub_type":"copy_code","index":0,"parameters":[{"type":"coupon_code","coupon_code":"1234"}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send - Coupon Copy Code Alias SubType",
		Text:   "coupon template alias",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"templating":{"template":{"name":"coupon_offer","uuid":"171f8a4d-f725-46d7-85a6-11aceff0bfe3"},"language":"por_BR","variables":["Gabriel"]},"buttons":[{"sub_type":"coupon_code","parameters":[{"type":"coupon_code","text":"SAVE10"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"coupon_offer","language":{"policy":"deterministic","code":"pt_BR"},"components":[{"type":"body","parameters":[{"type":"text","text":"Gabriel"}]},{"type":"button","sub_type":"copy_code","index":0,"parameters":[{"type":"coupon_code","coupon_code":"SAVE10"}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send - Coupon Copy Code Missing Code",
		Text:     "coupon template missing code",
		URN:      "whatsapp:250788123123",
		Metadata: json.RawMessage(`{"templating":{"template":{"name":"coupon_offer","uuid":"171f8a4d-f725-46d7-85a6-11aceff0bfe3"},"language":"por_BR"},"buttons":[{"sub_type":"copy_code","parameters":[{"type":"coupon_code","text":""}]}]}`),
		Error:    "missing coupon_code for copy_code button",
		SendPrep: setSendURL},
	{Label: "Template Send - Payment Request PIX",
		Text:   "pix payment template",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"templating":{"template":{"name":"payment_pix","uuid":"171f8a4d-f725-46d7-85a6-11aceff0bfe3"},"language":"por_BR","variables":["Robi"]},"buttons":[{"sub_type":"payment_request","parameters":[{"type":"pix_dynamic_code","text":"00020126360014BR.GOV.BCB.PIX"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"payment_pix","language":{"policy":"deterministic","code":"pt_BR"},"components":[{"type":"body","parameters":[{"type":"text","text":"Robi"}]},{"type":"button","sub_type":"payment_request","index":0,"parameters":[{"type":"action","action":{"payment_request":{"payment_setting":{"type":"pix_dynamic_code","pix_dynamic_code":{"code":"00020126360014BR.GOV.BCB.PIX"}}}}}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send - Payment Request Boleto",
		Text:   "boleto payment template",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"templating":{"template":{"name":"payment_boleto","uuid":"171f8a4d-f725-46d7-85a6-11aceff0bfe3"},"language":"por_BR","variables":["Robi"]},"buttons":[{"sub_type":"payment_request","parameters":[{"type":"boleto","text":"03399026944140000002628346101018898510000008848"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"payment_boleto","language":{"policy":"deterministic","code":"pt_BR"},"components":[{"type":"body","parameters":[{"type":"text","text":"Robi"}]},{"type":"button","sub_type":"payment_request","index":0,"parameters":[{"type":"action","action":{"payment_request":{"payment_setting":{"type":"boleto","boleto":{"digitable_line":"03399026944140000002628346101018898510000008848"}}}}}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send - Payment Request Multiple",
		Text:   "multiple payment template",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"templating":{"template":{"name":"payment_recovery_2","uuid":"171f8a4d-f725-46d7-85a6-11aceff0bfe3"},"language":"por_BR","variables":["Robi"]},"buttons":[{"sub_type":"payment_request","parameters":[{"type":"pix_dynamic_code","text":"00020126360014BR.GOV.BCB.PIX"}]},{"sub_type":"payment_request","parameters":[{"type":"boleto","text":"03399026944140000002628346101018898510000008848"}]},{"sub_type":"payment_request","parameters":[{"type":"payment_link","text":"http://weni.ai"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"payment_recovery_2","language":{"policy":"deterministic","code":"pt_BR"},"components":[{"type":"body","parameters":[{"type":"text","text":"Robi"}]},{"type":"button","sub_type":"payment_request","index":0,"parameters":[{"type":"action","action":{"payment_request":{"payment_setting":{"type":"pix_dynamic_code","pix_dynamic_code":{"code":"00020126360014BR.GOV.BCB.PIX"}}}}}]},{"type":"button","sub_type":"payment_request","index":1,"parameters":[{"type":"action","action":{"payment_request":{"payment_setting":{"type":"boleto","boleto":{"digitable_line":"03399026944140000002628346101018898510000008848"}}}}}]},{"type":"button","sub_type":"payment_request","index":2,"parameters":[{"type":"action","action":{"payment_request":{"payment_setting":{"type":"payment_link","payment_link":{"uri":"http://weni.ai"}}}}}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Link Sending",
		Text: "Link Sending https://link.com", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Link Sending https://link.com","preview_url":true}}`,
		SendPrep:    setSendURL},
	{Label: "Attachment with Caption",
		Text: "Simple Message", URN: "whatsapp:5511987654321", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/image.jpg"},
		ResponseBody: `{ "contacts":[{"input":"5511987654321", "wa_id":"551187654321"}], "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"5511987654321","type":"image","image":{"link":"https://foo.bar/image.jpg","caption":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Catalog Message Send 1 product",
		Metadata: json.RawMessage(`{"body":"Catalog Body Msg", "products":[{"product": "Product1","product_retailer_ids":["p90duct-23t41l32-1D"]}], "action": "View Products", "send_catalog":false}`),
		Text:     "Catalog Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"product","body":{"text":"Catalog Body Msg"},"action":{"catalog_id":"c4t4l0g-1D","product_retailer_id":"p90duct-23t41l32-1D","name":"View Products"}}}`,
		SendPrep:    setSendURL},
	{Label: "Catalog Message Send 2 products",
		Metadata: json.RawMessage(`{"body":"Catalog Body Msg", "products": [{"product": "product1","product_retailer_ids":["p1"]},{"product": "long product name greate than 24","product_retailer_ids":["p2"]}], "action": "View Products", "send_catalog":false}`),
		Text:     "Catalog Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"product_list","body":{"text":"Catalog Body Msg"},"action":{"sections":[{"title":"product1","product_items":[{"product_retailer_id":"p1"}]},{"title":"long product name greate","product_items":[{"product_retailer_id":"p2"}]}],"catalog_id":"c4t4l0g-1D","name":"View Products"}}}`,
		SendPrep:    setSendURL},
	{Label: "Catalog Message Send 2 products - With slashes",
		Metadata: json.RawMessage(`{"body":"Catalog Body Msg \\\\slashes1, /slashes2, \\/slashes3", "products": [{"product": "product1","product_retailer_ids":["p1"]},{"product": "long product name greate than 24","product_retailer_ids":["p2"]}], "action": "View Products", "send_catalog":false}`),
		Text:     "Catalog Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"product_list","body":{"text":"Catalog Body Msg slashes1, /slashes2, /slashes3"},"action":{"sections":[{"title":"product1","product_items":[{"product_retailer_id":"p1"}]},{"title":"long product name greate","product_items":[{"product_retailer_id":"p2"}]}],"catalog_id":"c4t4l0g-1D","name":"View Products"}}}`,
		SendPrep:    setSendURL},
	{Label: "Catalog Message Send 2 products - With Header - With Footer",
		Metadata: json.RawMessage(`{"header": "header text", "footer": "footer text", "body":"Catalog Body Msg", "products": [{"product": "product1","product_retailer_ids":["p1"]},{"product": "long product name greate than 24","product_retailer_ids":["p2"]}], "action": "View Products", "send_catalog":false}`),
		Text:     "Catalog Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"product_list","header":{"type":"text","text":"header text"},"body":{"text":"Catalog Body Msg"},"footer":{"text":"footer text"},"action":{"sections":[{"title":"product1","product_items":[{"product_retailer_id":"p1"}]},{"title":"long product name greate","product_items":[{"product_retailer_id":"p2"}]}],"catalog_id":"c4t4l0g-1D","name":"View Products"}}}`,
		SendPrep:    setSendURL},
	{Label: "Send Product Catalog",
		Metadata: json.RawMessage(`{"body":"Catalog Body Msg", "action": "View Products", "send_catalog":true}`),
		Text:     "Catalog Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"catalog_message","body":{"text":"Catalog Body Msg"},"action":{"name":"catalog_message"}}}`,
		SendPrep:    setSendURL},
	{Label: "Send CTA Url",
		Metadata: json.RawMessage(`{"cta_message":{"display_text":"link button","url":"https://foo.bar"},"footer":"footer text","header_text":"header text","header_type":"text","interaction_type":"cta_url","text":"msgs text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"cta_url","header":{"type":"text","text":"header text"},"body":{"text":"msg text"},"footer":{"text":"footer text"},"action":{"name":"cta_url","parameters":{"display_text":"link button","url":"https://foo.bar"}}}}`,
		SendPrep:    setSendURL},
	{Label: "Send Flow Message",
		Metadata: json.RawMessage(`{"flow_message":{"flow_id": "29287124123", "flow_screen": "WELCOME_SCREEN", "flow_cta": "Start Flow", "flow_data": {"name": "John Doe", "list": [1, 2]},"flow_mode":"published"},"footer":"footer text","header_text":"header text","header_type":"text","interaction_type":"flow_msg","text":"msgs text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"flow","header":{"type":"text","text":"header text"},"body":{"text":"msg text"},"footer":{"text":"footer text"},"action":{"name":"flow","parameters":{"flow_action":"navigate","flow_action_payload":{"data":{"list":[1,2],"name":"John Doe"},"screen":"WELCOME_SCREEN"},"flow_cta":"Start Flow","flow_id":"29287124123","flow_message_version":"3","flow_token":"9b955e36-ac16-4c6b-8ab6-9b9af5cd042a","mode":"published"}}}}`,
		SendPrep:    setSendURL},
	{Label: "Send Flow Message without flow data",
		Metadata: json.RawMessage(`{"flow_message":{"flow_id": "29287124123", "flow_screen": "WELCOME_SCREEN", "flow_cta": "Start Flow", "flow_data": {}, "flow_mode":"published"},"footer":"footer text","header_text":"header text","header_type":"text","interaction_type":"flow_msg","text":"msgs text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"flow","header":{"type":"text","text":"header text"},"body":{"text":"msg text"},"footer":{"text":"footer text"},"action":{"name":"flow","parameters":{"flow_action":"navigate","flow_action_payload":{"screen":"WELCOME_SCREEN"},"flow_cta":"Start Flow","flow_id":"29287124123","flow_message_version":"3","flow_token":"37c5fddb-8512-4a80-8c21-38b6e22ef940","mode":"published"}}}}`,
		SendPrep:    setSendURL},
	{Label: "Send Flow Message with flow_token provided",
		Metadata: json.RawMessage(`{"flow_message":{"flow_id": "29287124123", "flow_screen": "WELCOME_SCREEN", "flow_cta": "Start Flow", "flow_data": {"name": "John Doe", "list": [1, 2]},"flow_mode":"published","flow_token":"my-custom-flow-token-123"},"footer":"footer text","header_text":"header text","header_type":"text","interaction_type":"flow_msg","text":"msgs text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"flow","header":{"type":"text","text":"header text"},"body":{"text":"msg text"},"footer":{"text":"footer text"},"action":{"name":"flow","parameters":{"flow_action":"navigate","flow_action_payload":{"data":{"list":[1,2],"name":"John Doe"},"screen":"WELCOME_SCREEN"},"flow_cta":"Start Flow","flow_id":"29287124123","flow_message_version":"3","flow_token":"my-custom-flow-token-123","mode":"published"}}}}`,
		SendPrep:    setSendURL},
	{Label: "Send Order Details Message - With Attachment",
		Metadata: json.RawMessage(`{"order_details_message":{"reference_id":"220788123125","total_amount":18200,"order":{"catalog_id":"14578923723","items":[{"retailer_id":"789236789","name":"item 1","amount":{"offset":100,"value":200},"quantity":2},{"retailer_id":"59016733","name":"item 2","amount":{"offset":100,"value":4000},"quantity":9,"sale_amount":{"offset":100,"value":2000}}],"subtotal":36400,"tax":{"value":500,"description":"tax description"},"shipping":{"value":900,"description":"shipping description"},"discount":{"value":1000,"description":"discount description","program_name":"discount program name"}},"payment_settings":{"type":"digital-goods","payment_link":"https://foo.bar","pix_config":{"key":"pix-key","key_type":"EMAIL","merchant_name":"merchant name","code":"pix-code"}}},"footer":"footer text","header_type":"media","interaction_type":"order_details","text":"msgs text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/image.jpg"},
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"order_details","header":{"type":"image","image":{"link":"https://foo.bar/image.jpg"}},"body":{"text":"msg text"},"footer":{"text":"footer text"},"action":{"name":"review_and_pay","parameters":{"currency":"BRL","order":{"catalog_id":"c4t4l0g-1D","discount":{"description":"discount description","discount_program_name":"discount program name","offset":100,"value":1000},"items":[{"amount":{"offset":100,"value":200},"name":"item 1","quantity":2,"retailer_id":"789236789"},{"amount":{"offset":100,"value":4000},"name":"item 2","quantity":9,"retailer_id":"59016733","sale_amount":{"offset":100,"value":2000}}],"shipping":{"description":"shipping description","offset":100,"value":900},"status":"pending","subtotal":{"offset":100,"value":36400},"tax":{"description":"tax description","offset":100,"value":500}},"payment_settings":[{"payment_link":{"uri":"https://foo.bar"},"type":"payment_link"},{"pix_dynamic_code":{"code":"pix-code","key":"pix-key","key_type":"EMAIL","merchant_name":"merchant name"},"type":"pix_dynamic_code"}],"payment_type":"br","reference_id":"220788123125","total_amount":{"offset":100,"value":18200},"type":"digital-goods"}}}}`,
		SendPrep:    setSendURL},
	{Label: "Send Order Details Message",
		Metadata: json.RawMessage(`{"order_details_message":{"reference_id":"220788123125","total_amount":18200,"order":{"catalog_id":"14578923723","items":[{"retailer_id":"789236789","name":"item 1","amount":{"offset":100,"value":200},"quantity":2},{"retailer_id":"59016733","name":"item 2","amount":{"offset":100,"value":4000},"quantity":9,"sale_amount":{"offset":100,"value":2000}}],"subtotal":36400,"tax":{"value":500,"description":"tax description"},"shipping":{"value":900,"description":"shipping description"},"discount":{"value":1000,"description":"discount description","program_name":"discount program name"}},"payment_settings":{"type":"digital-goods","payment_link":"https://foo.bar","pix_config":{"key":"pix-key","key_type":"EMAIL","merchant_name":"merchant name","code":"pix-code"}}},"footer":"footer text","interaction_type":"order_details","text":"msgs text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"order_details","body":{"text":"msg text"},"footer":{"text":"footer text"},"action":{"name":"review_and_pay","parameters":{"currency":"BRL","order":{"catalog_id":"c4t4l0g-1D","discount":{"description":"discount description","discount_program_name":"discount program name","offset":100,"value":1000},"items":[{"amount":{"offset":100,"value":200},"name":"item 1","quantity":2,"retailer_id":"789236789"},{"amount":{"offset":100,"value":4000},"name":"item 2","quantity":9,"retailer_id":"59016733","sale_amount":{"offset":100,"value":2000}}],"shipping":{"description":"shipping description","offset":100,"value":900},"status":"pending","subtotal":{"offset":100,"value":36400},"tax":{"description":"tax description","offset":100,"value":500}},"payment_settings":[{"payment_link":{"uri":"https://foo.bar"},"type":"payment_link"},{"pix_dynamic_code":{"code":"pix-code","key":"pix-key","key_type":"EMAIL","merchant_name":"merchant name"},"type":"pix_dynamic_code"}],"payment_type":"br","reference_id":"220788123125","total_amount":{"offset":100,"value":18200},"type":"digital-goods"}}}}`,
		SendPrep:    setSendURL},
	{Label: "Message Template - Order Details",
		Text:   "templated message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "variables": ["Chef", "tomorrow"]},"order_details_message":{"reference_id":"220788123125","total_amount":18200,"order":{"catalog_id":"14578923723","items":[{"retailer_id":"789236789","name":"item 1","amount":{"offset":100,"value":200},"quantity":2},{"retailer_id":"59016733","name":"item 2","amount":{"offset":100,"value":4000},"quantity":9,"sale_amount":{"offset":100,"value":2000}}],"subtotal":36400,"tax":{"value":500,"description":"tax description"},"shipping":{"value":900,"description":"shipping description"},"discount":{"value":1000,"description":"discount description","program_name":"discount program name"}},"payment_settings":{"type":"digital-goods","payment_link":"https://foo.bar","pix_config":{"key":"pix-key","key_type":"EMAIL","merchant_name":"merchant name","code":"pix-code"}}}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]},{"type":"button","sub_type":"order_details","index":0,"parameters":[{"type":"action","action":{"order_details":{"reference_id":"220788123125","type":"digital-goods","payment_type":"br","payment_settings":[{"type":"payment_link","payment_link":{"uri":"https://foo.bar"}},{"type":"pix_dynamic_code","pix_dynamic_code":{"code":"pix-code","merchant_name":"merchant name","key":"pix-key","key_type":"EMAIL"}}],"currency":"BRL","total_amount":{"value":18200,"offset":100},"order":{"status":"pending","catalog_id":"c4t4l0g-1D","items":[{"retailer_id":"789236789","name":"item 1","quantity":2,"amount":{"value":200,"offset":100}},{"retailer_id":"59016733","name":"item 2","quantity":9,"amount":{"value":4000,"offset":100},"sale_amount":{"value":2000,"offset":100}}],"subtotal":{"value":36400,"offset":100},"tax":{"value":500,"offset":100,"description":"tax description"},"shipping":{"value":900,"offset":100,"description":"shipping description"},"discount":{"value":1000,"offset":100,"description":"discount description","discount_program_name":"discount program name"}}}}}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Message Template - Buttons",
		Text:   "templated message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "variables": ["Chef", "tomorrow"]},"buttons":[{"sub_type":"url","parameters":[{"type":"text","text":"first param"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]},{"type":"button","sub_type":"url","index":0,"parameters":[{"type":"text","text":"first param"}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Media Message Template Send - Image with WebP attachment",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Status:      "W",
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Attachments: []string{"image/webp:https://foo.bar/image.webp"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/messages",
				BodyContains: `"type":"template"`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Plain Send - Link preview on a long message",
		Text: "https://link.com Lorem ipsum dolor sit amet, consectetuer adipiscing elit. Aenean commodo ligula eget dolor. Aenean m",
		URN:  "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Responses: map[MockedRequest]MockedResponse{
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"https://link.com Lorem ipsum dolor sit amet, consectetuer adipiscing elit. Aenean commodo ligula","preview_url":true}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"eget dolor. Aenean m"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Plain Send - Long message",
		Text: "Lorem ipsum dolor sit amet, consectetuer adipiscing elit. Aenean commodo ligula eget dolor. Aenean massa. Cum sociis natoque.",
		URN:  "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Responses: map[MockedRequest]MockedResponse{
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Lorem ipsum dolor sit amet, consectetuer adipiscing elit. Aenean commodo ligula eget dolor. Aenean"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"massa. Cum sociis natoque."}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Interactive Button Message Send - With Footer - With Header",
		Metadata: json.RawMessage(`{"footer":"footer text","header_text":"header text","header_type":"text"}`),
		Text:     "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON1"},
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","header":{"type":"text","text":"header text"},"body":{"text":"Interactive Button Msg"},"footer":{"text":"footer text"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON1"}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Button Message Send - With Attachment - With Footer",
		Metadata: json.RawMessage(`{"footer":"footer text"}`),
		Text:     "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON1"},
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/image.jpg"},
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","header":{"type":"image","image":{"link":"https://foo.bar/image.jpg"}},"body":{"text":"Interactive Button Msg"},"footer":{"text":"footer text"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON1"}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Button Message Send - With Attachment Video - With Footer",
		Metadata: json.RawMessage(`{"footer":"footer text"}`),
		Text:     "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON1"},
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"video/mp4:https://foo.bar/video.mp4"},
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","header":{"type":"video","video":{"link":"https://foo.bar/video.mp4"}},"body":{"text":"Interactive Button Msg"},"footer":{"text":"footer text"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON1"}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Button Message Send - With unknown attachment - With Footer",
		Metadata: json.RawMessage(`{"footer":"footer text"}`),
		Text:     "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON1"},
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"unknown/unknown:https://foo.bar/video.unknown"},
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","body":{"text":"Interactive Button Msg"},"footer":{"text":"footer text"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON1"}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive List Message Send - With list items - With Header - With Footer",
		Metadata: json.RawMessage(`{"footer":"footer text","header_text":"header text","header_type":"text","interaction_type":"list","list_message":{"button_text":"button text","list_items":[{"uuid":"123","title":"title1","description":"description1"},{"uuid":"456","title":"title2"}]}}`),
		Text:     "Interactive List Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8", TextLanguage: "en-US",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"list","header":{"type":"text","text":"header text"},"body":{"text":"Interactive List Msg"},"footer":{"text":"footer text"},"action":{"button":"button text","sections":[{"rows":[{"id":"123","title":"title1","description":"description1"},{"id":"456","title":"title2"}]}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive List Message Send - With list items - With Attachments - With Footer",
		Metadata: json.RawMessage(`{"footer":"footer text","interaction_type":"list","list_message":{"button_text":"button text","list_items":[{"uuid":"123","title":"title1","description":"description1"},{"uuid":"456","title":"title2"}]}}`),
		Text:     "Interactive List Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8", TextLanguage: "en-US",
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/image.jpg"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"list","body":{"text":"Interactive List Msg"},"footer":{"text":"footer text"},"action":{"button":"button text","sections":[{"rows":[{"id":"123","title":"title1","description":"description1"},{"id":"456","title":"title2"}]}]}}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Interactive Location Request",
		Metadata: json.RawMessage(`{"interaction_type":"location"}`),
		Text:     "Interactive Location Request", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8", TextLanguage: "en-US",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"location_request_message","body":{"text":"Interactive Location Request"},"action":{"name":"send_location"}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Request Contact Info",
		Metadata: json.RawMessage(`{"interaction_type":"request_contact_info"}`),
		Text:     "Share your contact info", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"request_contact_info","body":{"text":"Share your contact info"},"action":{"name":"request_contact_info"}}}`,
		SendPrep:    setSendURL},
	{Label: "[VERIFY] Interactive Location Request - With attachment - Sending only the attachment (is this ok? shouldn't the location request be a priority?)", // TODO: Verify, is Location + Attachment a valid combination? I believe that the Send WhatsApp Message card does not allow this
		Metadata: json.RawMessage(`{"interaction_type":"location"}`),
		Text:     "Interactive Location Request With Attachment", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8", TextLanguage: "en-US",
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/image.jpg","caption":"Interactive Location Request With Attachment"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "[VERIFY] Send CTA Url - With Attachment - Sending only the attachment (is this ok too?)", // TODO: Verify, is CTA + Attachment a valid combination? I believe that the Send WhatsApp Message card does not allow this
		Metadata: json.RawMessage(`{"cta_message":{"display_text":"link button","url":"https://foo.bar"},"footer":"footer text","header_text":"header text","header_type":"text","interaction_type":"cta_url","text":"msgs text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/image.jpg","caption":"msg text"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Send Flow Message - With Attachment - Sending only the attachment (is this ok too?)", // TODO: Verify, is Flow + Attachment a valid combination? I believe that the Send WhatsApp Message card does not allow this
		Metadata: json.RawMessage(`{"flow_message":{"flow_id": "29287124123", "flow_screen": "WELCOME_SCREEN", "flow_cta": "Start Flow", "flow_data": {"name": "John Doe", "list": [1, 2]},"flow_mode":"published"},"footer":"footer text","header_text":"header text","header_type":"text","interaction_type":"flow_msg","text":"msgs text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/image.jpg","caption":"msg text"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Media Message Template Send - Unknown attachment type",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Attachments: []string{"unknown/unknown:https://foo.bar/unknown.unknown"},
		Error:       "unknown attachment mime type: unknown",
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Unknown attachment type",
		Text: "Carousel with unknown attachment", URN: "whatsapp:250788123123",
		Attachments: []string{"unknown/unknown:https://foo.bar/unknown.file", "unknown/unknown:https://foo.bar/unknown.file2"},
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "carousel_promo", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"body": ["Test Body"]}]}}`),
		Error:       "unsupported attachment type for carousel card header: unknown (only image and video are supported)",
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Document Cards (unsupported)",
		Text: "Carousel with documents", URN: "whatsapp:250788123123",
		Attachments: []string{"application/pdf:https://foo.bar/card1.pdf", "application/pdf:https://foo.bar/card2.pdf"},
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "doc_carousel", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"body": ["Doc 1 Info"]}]}}`),
		Error:       "unsupported attachment type for carousel card header: application (only image and video are supported)",
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Less than 2 cards",
		Text: "Carousel with only 1 attachment", URN: "whatsapp:250788123123",
		Attachments: []string{"image/jpeg:https://foo.bar/card1.jpg"},
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "carousel_promo", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"body": ["Card 1 Text"]}]}}`),
		Error:       "carousel templates require at least 2 media attachments, got 1",
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - More than 10 cards",
		Text: "Carousel with 11 attachments", URN: "whatsapp:250788123123",
		Attachments: []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg", "image/jpeg:https://foo.bar/card3.jpg", "image/jpeg:https://foo.bar/card4.jpg", "image/jpeg:https://foo.bar/card5.jpg", "image/jpeg:https://foo.bar/card6.jpg", "image/jpeg:https://foo.bar/card7.jpg", "image/jpeg:https://foo.bar/card8.jpg", "image/jpeg:https://foo.bar/card9.jpg", "image/jpeg:https://foo.bar/card10.jpg", "image/jpeg:https://foo.bar/card11.jpg"},
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "carousel_promo", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true}}`),
		Error:       "carousel templates allow at most 10 media attachments, got 11",
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - More than 2 buttons per card",
		Text: "Carousel with 3 buttons on card", URN: "whatsapp:250788123123",
		Attachments: []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "carousel_promo", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"buttons": [{"sub_type": "quick_reply", "index": 0, "parameter": "btn1"}, {"sub_type": "quick_reply", "index": 1, "parameter": "btn2"}, {"sub_type": "url", "index": 2, "parameter": "btn3"}]}]}}`),
		Error:       "carousel card 0 has 3 buttons, maximum allowed is 2",
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Only URL Buttons",
		Text: "Carousel with only url buttons", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "url_carousel", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"buttons": [{"sub_type": "url", "index": 0, "parameter": "url1"}, {"sub_type": "url", "index": 1, "parameter": "url2"}]}]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"url_carousel","language":{"policy":"deterministic","code":"en"},"components":[{"type":"carousel","cards":[{"card_index":0,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}}]},{"type":"button","sub_type":"url","index":0,"parameters":[{"type":"text","text":"url1"}]},{"type":"button","sub_type":"url","index":1,"parameters":[{"type":"text","text":"url2"}]}]},{"card_index":1,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}}]}]}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Only Quick Reply Buttons",
		Text: "Carousel with only quick reply buttons", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "qr_carousel", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true, "carousel_cards": [{"buttons": [{"sub_type": "quick_reply", "index": 0, "parameter": "qr1"}, {"sub_type": "quick_reply", "index": 1, "parameter": "qr2"}]},{"buttons": [{"sub_type": "quick_reply", "index": 0, "parameter": "qr1"}, {"sub_type": "quick_reply", "index": 1, "parameter": "qr2"}]}]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"qr_carousel","language":{"policy":"deterministic","code":"en"},"components":[{"type":"carousel","cards":[{"card_index":0,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}}]},{"type":"button","sub_type":"quick_reply","index":0,"parameters":[{"type":"payload","payload":"qr1"}]},{"type":"button","sub_type":"quick_reply","index":1,"parameters":[{"type":"payload","payload":"qr2"}]}]},{"card_index":1,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}}]},{"type":"button","sub_type":"quick_reply","index":0,"parameters":[{"type":"payload","payload":"qr1"}]},{"type":"button","sub_type":"quick_reply","index":1,"parameters":[{"type":"payload","payload":"qr2"}]}]}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Carousel Template Send - Only Media (No Body/Buttons)",
		Text: "Carousel with only media", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "media_carousel", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"media_carousel","language":{"policy":"deterministic","code":"en"},"components":[{"type":"carousel","cards":[{"card_index":0,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}}]}]},{"card_index":1,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}}]}]}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Carousel Send - CTA URL buttons",
		Text: "Browse our collection", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:     json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Card 1","buttons":[{"sub_type":"url","parameters":{"display_text":"Visit","url":"https://example.com/1"}}]},{"body":"Card 2","buttons":[{"sub_type":"url","parameters":{"display_text":"Visit","url":"https://example.com/1"}}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"carousel","body":{"text":"Browse our collection"},"action":{"cards":[{"card_index":0,"type":"cta_url","header":{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}},"body":{"text":"Card 1"},"action":{"name":"cta_url","parameters":{"display_text":"Visit","url":"https://example.com/1"}}},{"card_index":1,"type":"cta_url","header":{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}},"body":{"text":"Card 2"},"action":{"name":"cta_url","parameters":{"display_text":"Visit","url":"https://example.com/1"}}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Carousel Send - Quick reply buttons",
		Text: "Choose an option", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:     json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Option A","buttons":[{"sub_type":"quick_reply","parameter":"opt_a"}]},{"body":"Option B","buttons":[{"sub_type":"quick_reply","parameter":"opt_b"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"carousel","body":{"text":"Choose an option"},"action":{"cards":[{"card_index":0,"type":"cta_url","header":{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}},"body":{"text":"Option A"},"action":{"buttons":[{"type":"quick_reply","quick_reply":{"id":"opt_a","title":"opt_a"}}]}},{"card_index":1,"type":"cta_url","header":{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}},"body":{"text":"Option B"},"action":{"buttons":[{"type":"quick_reply","quick_reply":{"id":"opt_b","title":"opt_b"}}]}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Carousel Send - Encodes non-ASCII image URL",
		Text: "Choose an option", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{
			"image/jpeg:https://foo.bar/1ª-edicao.jpg",
			"image/jpeg:https://foo.bar/card2.jpg",
		},
		Metadata:     json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Option A","buttons":[{"sub_type":"quick_reply","parameter":"opt_a"}]},{"body":"Option B","buttons":[{"sub_type":"quick_reply","parameter":"opt_b"}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"carousel","body":{"text":"Choose an option"},"action":{"cards":[{"card_index":0,"type":"cta_url","header":{"type":"image","image":{"link":"https://foo.bar/1%C2%AA-edicao.jpg"}},"body":{"text":"Option A"},"action":{"buttons":[{"type":"quick_reply","quick_reply":{"id":"opt_a","title":"opt_a"}}]}},{"card_index":1,"type":"cta_url","header":{"type":"image","image":{"link":"https://foo.bar/card2.jpg"}},"body":{"text":"Option B"},"action":{"buttons":[{"type":"quick_reply","quick_reply":{"id":"opt_b","title":"opt_b"}}]}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Carousel - Single card with CTA URL",
		Text: "Main text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg"},
		Metadata:     json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Card 1","buttons":[{"sub_type":"url","parameters":{"display_text":"Link","url":"https://x.com"}}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"cta_url","header":{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}},"body":{"text":"Card 1"},"action":{"name":"cta_url","parameters":{"display_text":"Link","url":"https://x.com"}}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Carousel - Single card with quick replies",
		Text: "Main text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg"},
		Metadata:     json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Pick one","buttons":[{"sub_type":"quick_reply","parameters":{"id":"opt_a","title":"Option A"}}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","header":{"type":"image","image":{"link":"https://foo.bar/card1.jpg"}},"body":{"text":"Pick one"},"action":{"buttons":[{"type":"reply","reply":{"id":"opt_a","title":"Option A"}}]}}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Carousel - Single card without buttons",
		Text: "Main text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments:  []string{"image/jpeg:https://foo.bar/card1.jpg"},
		Metadata:     json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Card 1"}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/card1.jpg","caption":"Card 1"}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Carousel - Missing body",
		Text: "", URN: "whatsapp:250788123123",
		Attachments: []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:    json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Card 1","buttons":[{"sub_type":"url","parameters":{"display_text":"Link","url":"https://x.com"}}]},{"body":"Card 2","buttons":[{"sub_type":"url","parameters":{"display_text":"Link","url":"https://x.com"}}]}]}`),
		Error:       "interactive carousel requires main body text",
		SendPrep:    setSendURL},
	{Label: "Interactive Carousel - Card without buttons",
		Text: "Main", URN: "whatsapp:250788123123",
		Attachments: []string{"image/jpeg:https://foo.bar/card1.jpg", "image/jpeg:https://foo.bar/card2.jpg"},
		Metadata:    json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Card 1","buttons":[]},{"body":"Card 2","buttons":[{"sub_type":"url","parameters":{"display_text":"Link","url":"https://x.com"}}]}]}`),
		Error:       "carousel card 0 must have at least one button",
		SendPrep:    setSendURL},
	{Label: "Interactive Button Message Send with too many replies",
		Text: "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11"},
		Error:    "too many quick replies WAC supports only up to 10 quick replies",
		SendPrep: setSendURL},
	{Label: "Interactive Button Message Send with too many replies and attachments", // TODO: attachment is sent, but the list message fails, is this correct?
		Text: "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "11"},
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Error:       "too many quick replies WAC supports only up to 10 quick replies",
		Responses: map[MockedRequest]MockedResponse{
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/image.jpg"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Mesage without text and with quick replies and attachments should not be sent",
		Text: "", URN: "whatsapp:250788123123",
		QuickReplies: []string{"Yes", "No"},
		Attachments:  []string{"video/mp4:https://foo.bar/video.mp4"},
		Error:        `message body cannot be empty`,
	},
	{Label: "Plain Send with Direct Send and TTL",
		Text: "Simple Message", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"direct_send":true,"ttl_seconds":3600}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Simple Message"},"category":"utility","ttl_seconds":3600}`,
		SendPrep:    setSendURL},
	{Label: "Plain Send with Direct Send without TTL",
		Text: "Simple Message", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"direct_send":true}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Simple Message"},"category":"utility"}`,
		SendPrep:    setSendURL},
	{Label: "Plain Send with Direct Send and Template Name",
		Text: "Simple Message", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"direct_send":true,"direct_send_template_name":"template_name"}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Simple Message"},"category":"utility","direct_send_config":{"template_name":"template_name"}}`,
		SendPrep:    setSendURL},
	{Label: "Plain Send with Direct Send and Template Name and TTL",
		Text: "Simple Message", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"direct_send":true,"direct_send_template_name":"template_name","ttl_seconds":3600}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Simple Message"},"category":"utility","ttl_seconds":3600,"direct_send_config":{"template_name":"template_name"}}`,
		SendPrep:    setSendURL},
	{Label: "Plain Send with TTL only should not include category and ttl",
		Text: "Simple Message", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"ttl_seconds":3600}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Template Send should not include Direct Send fields",
		Text:   "templated message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "variables": ["Chef", "tomorrow"]}, "direct_send": true, "ttl_seconds": 3600}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]}]}}`,
		SendPrep:    setSendURL},
	{Label: "Interactive Button Message Send with Direct Send and TTL",
		Text: "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON1"},
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"direct_send":true,"ttl_seconds":3600}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","body":{"text":"Interactive Button Msg"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON1"}}]}},"category":"utility","ttl_seconds":3600}`,
		SendPrep:    setSendURL},
	{Label: "Image Send with Direct Send and TTL",
		Text:   "image caption",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{"direct_send":true,"ttl_seconds":3600}`),
		Attachments:  []string{"image/jpeg:https://foo.bar/image.jpg"},
		ResponseBody: `{ "contacts":[{"input":"5511987654321", "wa_id":"551187654321"}], "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"link":"https://foo.bar/image.jpg","caption":"image caption"},"category":"utility","ttl_seconds":3600}`,
		SendPrep:    setSendURL},
	{Label: "Audio Send with Direct Send and TTL",
		Text:   "audio caption",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:    json.RawMessage(`{"direct_send":true,"ttl_seconds":3600}`),
		Attachments: []string{"audio/mpeg:https://foo.bar/audio.mp3"},
		Responses: map[MockedRequest]MockedResponse{
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"audio","audio":{"link":"https://foo.bar/audio.mp3"},"category":"utility","ttl_seconds":3600}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"audio caption"},"category":"utility","ttl_seconds":3600}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Add additional URN from wa_id returned",
		Text: "Simple Message", URN: "whatsapp:5511987654321", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "contacts":[{"input":"5511987654321", "wa_id":"551187654321"}], "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"5511987654321","type":"text","text":{"body":"Simple Message"}}`,
		SendPrep:    setSendURL,
		ContactURNs: map[string]bool{"whatsapp:5511987654321": true, "whatsapp:551187654321": true},
	},
	{Label: "Replace BSUID from send response",
		Text: "Simple Message", URN: "whatsapp:5678", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "contacts":[{"input":"5678", "wa_id":"5678", "user_id":"US.98765432100000000001"}], "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"5678","type":"text","text":{"body":"Simple Message"}}`,
		SendPrep:    setSendURL,
		ContactURNs: map[string]bool{
			"whatsapp:5678":                    true,
			"whatsapp:US.98765432100000000001": true,
			"whatsapp:US.13491208655302741918": false,
		},
		PrepBackend: func(mb *courier.MockBackend) {
			phoneURN, _ := urns.NewWhatsAppURN("5678")
			oldBSUID, _ := urns.NewWhatsAppURN("US.13491208655302741918")
			contact, _ := mb.GetContact(context.Background(), testChannelsWAC[0], phoneURN, "", "")
			mb.AddURNtoContact(context.Background(), testChannelsWAC[0], contact, oldBSUID)
		},
	},
	{Label: "Marketing Template Send - mmlite disabled",
		Text:   "marketing template message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "marketing_promo", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3", "category": "MARKETING" }, "language": "eng", "variables": ["Customer", "50%"]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"message_activity_sharing":true,"messaging_product":"whatsapp","recipient_type":"individual","template":{"components":[{"parameters":[{"text":"Customer","type":"text"},{"text":"50%","type":"text"}],"type":"body"}],"language":{"code":"en","policy":"deterministic"},"name":"marketing_promo"},"to":"250788123123","type":"template"}`,
		SendPrep:    setSendURL,
	},
	{
		Label: "Catalog Message Split 35 Products",
		Metadata: json.RawMessage(`{
			"body": "Body test - multiple sections and over 30 products",
			"products": [
				{
					"product": "Camisetas",
					"product_retailer_ids": [
						"p1","p2","p3","p4","p5","p6","p7","p8","p9","p10",
						"p11","p12","p13","p14","p15"
					]
				},
				{
					"product": "Tênis",
					"product_retailer_ids": [
						"p16","p17","p18","p19","p20","p21","p22","p23","p24","p25"
					]
				},
				{
					"product": "Mochilas",
					"product_retailer_ids": [
						"p26","p27","p28","p29","p30","p31","p32","p33","p34","p35"
					]
				}
			],
			"action": "View Products",
			"send_catalog": false
		}`),
		Text:       "Catalog Msg",
		URN:        "whatsapp:250788123123",
		Status:     "W",
		ExternalID: "157b5e14568e8",
		Responses: map[MockedRequest]MockedResponse{
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"product_list","body":{"text":"Body test - multiple sections and over 30 products"},"action":{"sections":[{"title":"Mochilas","product_items":[{"product_retailer_id":"p31"},{"product_retailer_id":"p32"},{"product_retailer_id":"p33"},{"product_retailer_id":"p34"},{"product_retailer_id":"p35"}]}],"catalog_id":"c4t4l0g-1D","name":"View Products"}}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL,
	},
	{Label: "Plain Send BSUID",
		Text: "Simple Message", URN: "whatsapp:US.13491208655302741918", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","recipient":"US.13491208655302741918","type":"text","text":{"body":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Plain Send Phone Number Regression",
		Text: "Simple Message", URN: "whatsapp:250788123123", Path: "/12345_ID/messages",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"Simple Message"}}`,
		SendPrep:    setSendURL},
	{Label: "Audio Send BSUID",
		Text:   "audio caption",
		URN:    "whatsapp:US.13491208655302741918",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"audio/mpeg:https://foo.bar/audio.mp3"},
		Responses: map[MockedRequest]MockedResponse{
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","recipient":"US.13491208655302741918","type":"audio","audio":{"link":"https://foo.bar/audio.mp3"}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			MockedRequest{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","recipient":"US.13491208655302741918","type":"text","text":{"body":"audio caption"}}`,
			}: MockedResponse{
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
}

var CachedSendTestCasesWAC = []ChannelSendTestCase{
	{Label: "Interactive Button Message Send with attachment with cached attachment",
		Text: "Interactive Button Msg", URN: "whatsapp:250788123123", QuickReplies: []string{"BUTTON1"},
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{`application/pdf:https://foo.bar/document.pdf`},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/media",
				BodyContains: "media bytes",
			}: {
				Status: 201,
				Body:   `{"id":"157b5e14568e8"}`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","header":{"type":"document","document":{"id":"157b5e14568e8","filename":"document.pdf"}},"body":{"text":"Interactive Button Msg"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"BUTTON1"}}]}}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Media Message Template Send - Image with cached attachment",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Status:      "W",
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/media",
				BodyContains: "media bytes",
			}: {
				Status: 201,
				Body:   `{"id":"157b5e14568e8"}`,
			},
			{
				Method:       "POST",
				Path:         "/12345_ID/messages",
				BodyContains: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en_US"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]},{"type":"header","parameters":[{"type":"image","image":{"id":"157b5e14568e8"}}]}]}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Media Message Template Send - Image with cached attachment failing to upload",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Status:      "E",
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Attachments: []string{"image/jpeg:https://foo.bar/image2.jpg"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/media",
				BodyContains: "media bytes",
			}: {
				Status: 400,
				Body:   `error`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Media Message Template Send - Document (Cached)",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"application/pdf:https://foo.bar/document2.pdf"},
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/media",
				BodyContains: "media bytes",
			}: {
				Status: 201,
				Body:   `{"id":"268c6f24679f9"}`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en_US"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]},{"type":"header","parameters":[{"type":"document","document":{"id":"268c6f24679f9","filename":"document2.pdf"}}]}]}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
	{Label: "Image Send with URL query params - filename should not contain params",
		Text:   "image caption",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg?token=abc123&expires=9999"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/media",
				BodyContains: `filename="image.jpg"`,
			}: {
				Status: 201,
				Body:   `{"id":"157b5e14568e8"}`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"id":"157b5e14568e8","caption":"image caption"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
}

var FailingCachedSendTestCasesWAC = []ChannelSendTestCase{
	{Label: "Media Message Template Send - Image with failing cached attachment should send the default attachment URL",
		Text: "Media Message Msg", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:    json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`),
		Attachments: []string{"image/jpeg:https://foo.bar/image.jpg"},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/messages",
				BodyContains: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"revive_issue","language":{"policy":"deterministic","code":"en_US"},"components":[{"type":"body","parameters":[{"type":"text","text":"Chef"},{"type":"text","text":"tomorrow"}]},{"type":"header","parameters":[{"type":"image","image":{"link":"`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL},
}

func mockAttachmentURLs(mediaServer *httptest.Server, testCases []ChannelSendTestCase) []ChannelSendTestCase {
	casesWithMockedUrls := make([]ChannelSendTestCase, len(testCases))

	for i, testCase := range testCases {
		mockedCase := testCase

		for j, attachment := range testCase.Attachments {
			mockedCase.Attachments[j] = strings.Replace(attachment, "https://foo.bar", mediaServer.URL, 1)
		}
		casesWithMockedUrls[i] = mockedCase
	}
	return casesWithMockedUrls
}

func isCarouselSendTestCase(testCase ChannelSendTestCase) bool {
	meta := string(testCase.Metadata)
	return strings.Contains(meta, `"is_carousel": true`) || strings.Contains(meta, `"interaction_type":"carousel"`)
}

func mockCarouselAttachmentURLs(mediaServer *httptest.Server, testCases []ChannelSendTestCase) []ChannelSendTestCase {
	casesWithMockedUrls := make([]ChannelSendTestCase, len(testCases))

	for i, testCase := range testCases {
		mockedCase := testCase
		if !isCarouselSendTestCase(testCase) {
			casesWithMockedUrls[i] = mockedCase
			continue
		}

		for j, attachment := range testCase.Attachments {
			mockedCase.Attachments[j] = strings.Replace(attachment, "https://foo.bar", mediaServer.URL, 1)
		}
		if testCase.RequestBody != "" {
			mockedCase.RequestBody = strings.Replace(testCase.RequestBody, "https://foo.bar", mediaServer.URL, -1)
		}
		casesWithMockedUrls[i] = mockedCase
	}
	return casesWithMockedUrls
}

func mockPublicMediaURL(mediaURL string) string {
	return "https://localhost/media/" + handlers.PngFilenameForURL(mediaURL)
}

func buildMockIGCommentReplyServer() *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		if strings.Contains(r.URL.Path, "/replies") {
			err := r.ParseForm()
			if err != nil {
				http.Error(w, "Bad request", http.StatusBadRequest)
				return
			}

			w.Write([]byte(`{ "id": "30065218" }`))
			return
		}

		if strings.Contains(r.URL.Path, "/messages") || r.URL.Path == "/" {
			var payload map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, "Bad request", http.StatusBadRequest)
				return
			}

			recipient, ok := payload["recipient"].(map[string]interface{})
			if !ok || recipient["comment_id"] == nil {
				http.Error(w, "missing recipient.comment_id", http.StatusBadRequest)
				return
			}

			w.Write([]byte(`{ "message_id": "mid.133" }`))
			return
		}

		http.Error(w, "Unexpected endpoint", http.StatusNotFound)
	}))

	return server
}

func buildMockWACActionServer() *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/messages") {
			err := r.ParseForm()
			if err != nil {
				http.Error(w, "Bad request", http.StatusBadRequest)
				return
			}

			w.Write([]byte(`"success": true`))
			return
		}

		http.Error(w, "Unexpected endpoint", http.StatusNotFound)
	}))

	return server
}

func updateWebPTestCase(sendTestCases []ChannelSendTestCase, webpServerURL string) {
	for i, testCase := range sendTestCases {
		if testCase.Label == "Media Message Template Send - Image with WebP attachment" {
			for j, att := range testCase.Attachments {
				if strings.Contains(att, "https://foo.bar") {
					testCase.Attachments[j] = strings.Replace(att, "https://foo.bar", webpServerURL, 1)
				}
			}
			sendTestCases[i] = testCase
			break
		}
	}
}

func TestSending(t *testing.T) {
	uuids.SetGenerator(uuids.NewSeededGenerator(1234))
	defer uuids.SetGenerator(uuids.DefaultGenerator)

	mediaServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		res.WriteHeader(200)
		res.Write([]byte("media bytes"))
	}))

	failingMediaServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		res.WriteHeader(400)
		res.Write([]byte("error"))
	}))

	// WebP media server - returns valid WebP image data (non-sticker dimensions)
	webpMediaServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		res.WriteHeader(200)
		res.Write(handlers.MinimalWebPBytes())
	}))

	stickerMediaServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		res.WriteHeader(200)
		res.Write(handlers.Sticker512WebPBytes())
	}))

	defer mediaServer.Close()
	defer webpMediaServer.Close()
	defer stickerMediaServer.Close()
	SendTestCasesWAC = mockCarouselAttachmentURLs(mediaServer, SendTestCasesWAC)
	CachedSendTestCasesWAC := mockAttachmentURLs(mediaServer, CachedSendTestCasesWAC)
	FailingCachedSendTestCasesWAC := mockAttachmentURLs(failingMediaServer, FailingCachedSendTestCasesWAC)

	updateWebPTestCase(SendTestCasesWAC, webpMediaServer.URL)
	webpProductURL := webpMediaServer.URL + "/product.webp"
	webpProductCaptionURL := webpMediaServer.URL + "/product-caption.webp"
	sticker512URL := stickerMediaServer.URL + "/sticker.webp"
	SendTestCasesWAC = append(SendTestCasesWAC, ChannelSendTestCase{
		Label:        "Interactive Button Message Send with WebP attachment",
		Text:         "Product description",
		URN:          "whatsapp:250788123123",
		Status:       "W",
		ExternalID:   "157b5e14568e8",
		QuickReplies: []string{"Lo quiero"},
		Attachments:  []string{"image/webp:" + webpProductURL},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/media",
				BodyContains: "product.png",
			}: {
				Status: 201,
				Body:   `{"id":"157b5e14568e8"}`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"button","header":{"type":"image","image":{"id":"157b5e14568e8"}},"body":{"text":"Product description"},"action":{"buttons":[{"type":"reply","reply":{"id":"0","title":"Lo quiero"}}]}}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL,
	})
	SendTestCasesWAC = append(SendTestCasesWAC, ChannelSendTestCase{
		Label:       "Image Send - WebP product photo",
		Text:        "image caption",
		URN:         "whatsapp:250788123123",
		Status:      "W",
		ExternalID:  "157b5e14568e8",
		Attachments: []string{"image/webp:" + webpProductCaptionURL},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/media",
				BodyContains: "product-caption.png",
			}: {
				Status: 201,
				Body:   `{"id":"157b5e14568e8"}`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"id":"157b5e14568e8","caption":"image caption"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL,
	})
	SendTestCasesWAC = append(SendTestCasesWAC, ChannelSendTestCase{
		Label:       "Sticker Send - 512 WebP with media upload",
		Text:        "sticker caption",
		URN:         "whatsapp:250788123123",
		Status:      "W",
		ExternalID:  "157b5e14568e8",
		Attachments: []string{"image/webp:" + sticker512URL},
		Responses: map[MockedRequest]MockedResponse{
			{
				Method:       "POST",
				Path:         "/12345_ID/media",
				BodyContains: "sticker.webp",
			}: {
				Status: 201,
				Body:   `{"id":"268c6f24679f9"}`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"sticker","sticker":{"id":"268c6f24679f9"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
			{
				Method: "POST",
				Path:   "/12345_ID/messages",
				Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"text","text":{"body":"sticker caption"}}`,
			}: {
				Status: 201,
				Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
			},
		},
		SendPrep: setSendURL,
	})
	card1URL := webpMediaServer.URL + "/card1.webp"
	card2URL := webpMediaServer.URL + "/card2.webp"
	SendTestCasesWAC = append(SendTestCasesWAC, ChannelSendTestCase{
		Label:  "Interactive Carousel Send - WebP images",
		Text:   "Browse our collection",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{
			"image/webp:" + card1URL,
			"image/webp:" + card2URL,
		},
		Metadata:     json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Card 1","buttons":[{"sub_type":"url","parameters":{"display_text":"Visit","url":"https://example.com/1"}}]},{"body":"Card 2","buttons":[{"sub_type":"url","parameters":{"display_text":"Visit","url":"https://example.com/2"}}]}]}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: fmt.Sprintf(`{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"carousel","body":{"text":"Browse our collection"},"action":{"cards":[{"card_index":0,"type":"cta_url","header":{"type":"image","image":{"link":"%s"}},"body":{"text":"Card 1"},"action":{"name":"cta_url","parameters":{"display_text":"Visit","url":"https://example.com/1"}}},{"card_index":1,"type":"cta_url","header":{"type":"image","image":{"link":"%s"}},"body":{"text":"Card 2"},"action":{"name":"cta_url","parameters":{"display_text":"Visit","url":"https://example.com/2"}}}]}}}`, mockPublicMediaURL(card1URL), mockPublicMediaURL(card2URL)),
		SendPrep:    setSendURL,
	})
	SendTestCasesWAC = append(SendTestCasesWAC, ChannelSendTestCase{
		Label:  "Carousel Template Send - WebP images",
		Text:   "Carousel with webp images",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Attachments: []string{
			"image/webp:" + card1URL,
			"image/webp:" + card2URL,
		},
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "webp_carousel", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "language": "eng", "is_carousel": true}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: fmt.Sprintf(`{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"webp_carousel","language":{"policy":"deterministic","code":"en"},"components":[{"type":"carousel","cards":[{"card_index":0,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"%s"}}]}]},{"card_index":1,"components":[{"type":"header","parameters":[{"type":"image","image":{"link":"%s"}}]}]}]}]}}`, mockPublicMediaURL(card1URL), mockPublicMediaURL(card2URL)),
		SendPrep:    setSendURL,
	})
	SendTestCasesWAC = append(SendTestCasesWAC, CachedSendTestCasesWAC...)
	SendTestCasesWAC = append(SendTestCasesWAC, FailingCachedSendTestCasesWAC...)

	// shorter max msg length for testing
	maxMsgLengthFBA = 100
	maxMsgLengthIG = 100
	maxMsgLengthWAC = 100
	var ChannelFBA = courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "FBA", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123"})
	var ChannelIG = courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "IG", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123"})
	var ChannelWAC = courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "WAC", "12345_ID", "", map[string]interface{}{courier.ConfigAuthToken: "a123", "catalog_id": "c4t4l0g-1D"})
	var ChannelWACMarketing = courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "WAC", "12345_ID", "", map[string]interface{}{courier.ConfigAuthToken: "a123", "mmlite": true})
	RunChannelSendTestCases(t, ChannelFBA, newHandler("FBA", "Facebook", false), SendTestCasesFBA, nil)
	RunChannelSendTestCases(t, ChannelIG, newHandler("IG", "Instagram", false), SendTestCasesIG, nil)
	RunChannelSendTestCases(t, ChannelWAC, newHandler("WAC", "Cloud API WhatsApp", false), SendTestCasesWAC, nil)
	RunChannelSendTestCases(t, ChannelWACMarketing, newHandler("WAC", "Cloud API WhatsApp", false), MarketingMessageSendTestCasesWAC, nil)
	RunChannelActionTestCases(t, ChannelWAC, newHandler("WAC", "Cloud API WhatsApp", false), ActionTestCasesWAC, nil)
}

func TestSendingPresignedMedia(t *testing.T) {
	mediaServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		res.WriteHeader(200)
		res.Write([]byte("media bytes"))
	}))
	defer mediaServer.Close()

	webpMediaServer := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		defer req.Body.Close()
		res.WriteHeader(200)
		res.Write(handlers.MinimalWebPBytes())
	}))
	defer webpMediaServer.Close()

	imageURL := mediaServer.URL + "/presigned-image.jpg"
	headerURL := webpMediaServer.URL + "/presigned-header.webp"
	card1URL := webpMediaServer.URL + "/presigned-card1.webp"
	card2URL := webpMediaServer.URL + "/presigned-card2.webp"
	firstSignature := "?X-Amz-Date=20261021T120000Z&X-Amz-Signature=aaa"
	secondSignature := "?X-Amz-Date=20261022T090000Z&X-Amz-Signature=bbb"
	templateMetadata := json.RawMessage(`{ "templating": { "template": { "name": "revive_issue", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3" }, "namespace": "wa_template_namespace", "language": "eng", "country": "US", "variables": ["Chef", "tomorrow"]}}`)
	signPublicMedia := func(mb *courier.MockBackend) {
		mb.SetAttachmentURLSigner(func(url string) (string, error) {
			return url + "?X-Amz-Signature=signed", nil
		})
	}

	testCases := []ChannelSendTestCase{
		{Label: "Image Send with presigned URL uploads media",
			Text: "image caption", URN: "whatsapp:250788123123",
			Status: "W", ExternalID: "157b5e14568e8",
			Attachments: []string{"image/jpeg:" + imageURL + firstSignature},
			Responses: map[MockedRequest]MockedResponse{
				{
					Method:       "POST",
					Path:         "/12345_ID/media",
					BodyContains: `filename="presigned-image.jpg"`,
				}: {
					Status: 201,
					Body:   `{"id":"presigned-image-id"}`,
				},
				{
					Method: "POST",
					Path:   "/12345_ID/messages",
					Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"id":"presigned-image-id","caption":"image caption"}}`,
				}: {
					Status: 201,
					Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
				},
			},
			SendPrep: setSendURL},
		{Label: "Image Send with a new signature for the same media uses the cached media id",
			Text: "image caption", URN: "whatsapp:250788123123",
			Status: "W", ExternalID: "157b5e14568e8",
			Attachments: []string{"image/jpeg:" + imageURL + secondSignature},
			Responses: map[MockedRequest]MockedResponse{
				{
					Method: "POST",
					Path:   "/12345_ID/messages",
					Body:   `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"image","image":{"id":"presigned-image-id","caption":"image caption"}}`,
				}: {
					Status: 201,
					Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
				},
			},
			SendPrep: setSendURL},
		{Label: "Template Send with presigned WebP header uploads it as PNG",
			Text: "Media Message Msg", URN: "whatsapp:250788123123",
			Status: "W", ExternalID: "157b5e14568e8",
			Metadata:    templateMetadata,
			Attachments: []string{"image/webp:" + headerURL + firstSignature},
			Responses: map[MockedRequest]MockedResponse{
				{
					Method:       "POST",
					Path:         "/12345_ID/media",
					BodyContains: `filename="presigned-header.png"`,
				}: {
					Status: 201,
					Body:   `{"id":"presigned-header-id"}`,
				},
				{
					Method:       "POST",
					Path:         "/12345_ID/messages",
					BodyContains: `{"type":"header","parameters":[{"type":"image","image":{"id":"presigned-header-id"}}]}`,
				}: {
					Status: 201,
					Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
				},
			},
			SendPrep: setSendURL},
		{Label: "Template Send with a new signature for the same WebP header uses the cached media id",
			Text: "Media Message Msg", URN: "whatsapp:250788123123",
			Status: "W", ExternalID: "157b5e14568e8",
			Metadata:    templateMetadata,
			Attachments: []string{"image/webp:" + headerURL + secondSignature},
			Responses: map[MockedRequest]MockedResponse{
				{
					Method:       "POST",
					Path:         "/12345_ID/messages",
					BodyContains: `{"type":"header","parameters":[{"type":"image","image":{"id":"presigned-header-id"}}]}`,
				}: {
					Status: 201,
					Body:   `{ "messages": [{"id": "157b5e14568e8"}] }`,
				},
			},
			SendPrep: setSendURL},
		{Label: "Interactive Carousel Send with presigned WebP images links to the signed PNGs",
			Text: "Browse our collection", URN: "whatsapp:250788123123",
			Status: "W", ExternalID: "157b5e14568e8",
			Attachments: []string{
				"image/webp:" + card1URL + firstSignature,
				"image/webp:" + card2URL + secondSignature,
			},
			Metadata:     json.RawMessage(`{"interaction_type":"carousel","carousel":[{"body":"Card 1","buttons":[{"sub_type":"url","parameters":{"display_text":"Visit","url":"https://example.com/1"}}]},{"body":"Card 2","buttons":[{"sub_type":"url","parameters":{"display_text":"Visit","url":"https://example.com/2"}}]}]}`),
			ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
			RequestBody: fmt.Sprintf(`{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"carousel","body":{"text":"Browse our collection"},"action":{"cards":[{"card_index":0,"type":"cta_url","header":{"type":"image","image":{"link":"%s"}},"body":{"text":"Card 1"},"action":{"name":"cta_url","parameters":{"display_text":"Visit","url":"https://example.com/1"}}},{"card_index":1,"type":"cta_url","header":{"type":"image","image":{"link":"%s"}},"body":{"text":"Card 2"},"action":{"name":"cta_url","parameters":{"display_text":"Visit","url":"https://example.com/2"}}}]}}}`, mockPublicMediaURL(card1URL)+"?X-Amz-Signature=signed", mockPublicMediaURL(card2URL)+"?X-Amz-Signature=signed"),
			SendPrep:    setSendURL},
	}

	channel := courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "WAC", "12345_ID", "", map[string]interface{}{courier.ConfigAuthToken: "a123"})
	RunChannelSendTestCases(t, channel, newHandler("WAC", "Cloud API WhatsApp", false), testCases, signPublicMedia)
}

func TestReplaceWebPExtension(t *testing.T) {
	tcs := []struct {
		label    string
		mediaURL string
		expected string
	}{
		{
			label:    "webp extension is replaced",
			mediaURL: "https://foo.bar/media/image.webp",
			expected: "https://foo.bar/media/image.png",
		},
		{
			label:    "missing extension is appended",
			mediaURL: "https://foo.bar/media/image",
			expected: "https://foo.bar/media/image.png",
		},
		{
			label:    "presign query is kept after the new extension",
			mediaURL: "https://bucket.s3.amazonaws.com/media/image.webp?X-Amz-Date=20261021T120000Z&X-Amz-Signature=aaa",
			expected: "https://bucket.s3.amazonaws.com/media/image.png?X-Amz-Date=20261021T120000Z&X-Amz-Signature=aaa",
		},
		{
			label:    "encoded path is kept",
			mediaURL: "https://foo.bar/media/foo%2F1%C2%AA-edicao.webp?X-Amz-Signature=aaa",
			expected: "https://foo.bar/media/foo%2F1%C2%AA-edicao.png?X-Amz-Signature=aaa",
		},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			got, err := replaceWebPExtension(tc.mediaURL, ".png")
			assert.NoError(t, err)
			assert.Equal(t, tc.expected, got)
		})
	}

	_, err := replaceWebPExtension("http://[::1", ".png")
	assert.Error(t, err)
}

func TestSigning(t *testing.T) {
	tcs := []struct {
		Body      string
		Signature string
	}{
		{
			"hello world",
			"308de7627fe19e92294c4572a7f831bc1002809d",
		},
		{
			"hello world2",
			"ab6f902b58b9944032d4a960f470d7a8ebfd12b7",
		},
	}

	for i, tc := range tcs {
		sig, err := fbCalculateSignature("sesame", []byte(tc.Body))
		assert.NoError(t, err)
		assert.Equal(t, tc.Signature, sig, "%d: mismatched signature", i)
	}
}

var MarketingMessageSendTestCasesWAC = []ChannelSendTestCase{
	{Label: "Marketing Template Send - mmlite enabled",
		Text:   "marketing template message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "marketing_promo", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3", "category": "MARKETING" }, "language": "eng", "variables": ["Customer", "50%"]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"message_activity_sharing":true,"messaging_product":"whatsapp","recipient_type":"individual","template":{"components":[{"parameters":[{"text":"Customer","type":"text"},{"text":"50%","type":"text"}],"type":"body"}],"language":{"code":"en","policy":"deterministic"},"name":"marketing_promo"},"to":"250788123123","type":"template"}`,
		SendPrep:    setSendURL,
	},
	{Label: "Non-Marketing Template Send - mmlite enabled",
		Text:   "normal template message",
		URN:    "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		Metadata:     json.RawMessage(`{ "templating": { "template": { "name": "normal_template", "uuid": "171f8a4d-f725-46d7-85a6-11aceff0bfe3", "category": "NORMAL" }, "language": "eng", "variables": ["Customer", "Info"]}}`),
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 200,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"template","template":{"name":"normal_template","language":{"policy":"deterministic","code":"en"},"components":[{"type":"body","parameters":[{"type":"text","text":"Customer"},{"type":"text","text":"Info"}]}]}}`,
		SendPrep:    setSendURL,
	},
}

var ActionTestCasesWAC = []ChannelSendTestCase{
	{Label: "Send Typing Indicator",
		URN:            "whatsapp:250788123123",
		ExternalID:     "external_id",
		ResponseBody:   `{"success": true}`,
		ResponseStatus: 200,
		RequestBody:    `{"messaging_product":"whatsapp","status":"read","message_id":"external_id","typing_indicator":{"type":"text"}}`,
		SendPrep: func(s *httptest.Server, h courier.ChannelHandler, c courier.Channel, m courier.Msg) {
			graphURL = buildMockWACActionServer().URL + "/"
		},
	},
}

// Test cases for WCD (WhatsApp Cloud Demo) channel - offsite_card_pay without catalog_id
var SendTestCasesWCD = []ChannelSendTestCase{
	{Label: "Send Order Details Message - Offsite Card Pay without Catalog ID",
		Metadata: json.RawMessage(`{"order_details_message":{"reference_id":"220788123125","total_amount":18200,"order":{"items":[{"retailer_id":"789236789","name":"item 1","amount":{"offset":100,"value":200},"quantity":2},{"retailer_id":"59016733","name":"item 2","amount":{"offset":100,"value":4000},"quantity":9,"sale_amount":{"offset":100,"value":2000}}],"subtotal":36400,"tax":{"value":500,"description":"tax description"},"shipping":{"value":900,"description":"shipping description"},"discount":{"value":1000,"description":"discount description","program_name":"discount program name"}},"payment_settings":{"type":"digital-goods","offsite_card_pay":{"credential_id":"cred123","last_four_digits":"1234"}}},"footer":"footer text","interaction_type":"order_details","text":"msg text"}`),
		Text:     "msg text", URN: "whatsapp:250788123123",
		Status: "W", ExternalID: "157b5e14568e8",
		ResponseBody: `{ "messages": [{"id": "157b5e14568e8"}] }`, ResponseStatus: 201,
		RequestBody: `{"messaging_product":"whatsapp","recipient_type":"individual","to":"250788123123","type":"interactive","interactive":{"type":"order_details","body":{"text":"msg text"},"footer":{"text":"footer text"},"action":{"name":"review_and_pay","parameters":{"currency":"BRL","order":{"discount":{"description":"discount description","discount_program_name":"discount program name","offset":100,"value":1000},"items":[{"amount":{"offset":100,"value":200},"name":"item 1","quantity":2,"retailer_id":"789236789"},{"amount":{"offset":100,"value":4000},"name":"item 2","quantity":9,"retailer_id":"59016733","sale_amount":{"offset":100,"value":2000}}],"shipping":{"description":"shipping description","offset":100,"value":900},"status":"pending","subtotal":{"offset":100,"value":36400},"tax":{"description":"tax description","offset":100,"value":500}},"payment_settings":[{"offsite_card_pay":{"credential_id":"cred123","last_four_digits":"1234"},"type":"offsite_card_pay"}],"payment_type":"br","reference_id":"220788123125","total_amount":{"offset":100,"value":18200},"type":"digital-goods"}}}}`,
		SendPrep:    setSendURL},
}

func TestSendingWCD(t *testing.T) {
	// WCD channel without catalog_id - for testing offsite_card_pay
	// Note: setSendURL sets graphURL to the test server URL, so we don't need demo_url here
	var ChannelWCD = courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c56ab", "WCD", "12345_ID", "", map[string]interface{}{courier.ConfigAuthToken: "a123"})

	RunChannelSendTestCases(t, ChannelWCD, newWACDemoHandler("WCD", "WhatsApp Cloud Demo"), SendTestCasesWCD, nil)
}

func TestWaTemplateTypeFromMetadata(t *testing.T) {
	cases := []struct {
		label    string
		metadata string
		expected string
	}{
		// happy paths
		{"category MARKETING", `{"templating":{"template":{"name":"hi","uuid":"abc","category":"MARKETING"},"language":"eng"}}`, "marketing"},
		{"category Utility mixed-case", `{"templating":{"template":{"name":"hi","uuid":"abc","category":"Utility"}}}`, "utility"},
		{"category authentication lowercase", `{"templating":{"template":{"name":"otp","uuid":"abc","category":"authentication"}}}`, "authentication"},
		{"object with leading whitespace", "  \t\n{\"templating\":{\"template\":{\"name\":\"hi\",\"uuid\":\"abc\",\"category\":\"MARKETING\"}}}", "marketing"},

		// known no-publish cases
		{"non-template metadata", `{"topic":"event","text_language":"eng"}`, ""},
		{"templating without category", `{"templating":{"template":{"name":"hi","uuid":"abc"},"language":"eng"}}`, ""},
		{"unknown category", `{"templating":{"template":{"name":"hi","uuid":"abc","category":"SERVICE"}}}`, ""},
		{"empty category string", `{"templating":{"template":{"name":"hi","uuid":"abc","category":""}}}`, ""},

		// metadata column that isn't a JSON object — must skip without error
		{"empty metadata", ``, ""},
		{"whitespace only", `   `, ""},
		{"literal null", `null`, ""},
		{"literal true", `true`, ""},
		{"literal number", `42`, ""},
		{"json string", `"hello"`, ""},
		{"json array", `[{"templating":{"template":{"category":"MARKETING"}}}]`, ""},
		{"raw plain text", `hello world`, ""},

		// malformed json inside an object — must not panic, must skip
		{"malformed JSON truncated", `{"templating":`, ""},
		{"malformed JSON unbalanced", `{"templating":{"template":{}`, ""},
		{"malformed JSON garbage after object", `{} not json`, ""},
		{"category not a string", `{"templating":{"template":{"category":123}}}`, ""},
		{"category as object", `{"templating":{"template":{"category":{"name":"MARKETING"}}}}`, ""},
	}

	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			got := waTemplateTypeFromMetadata(json.RawMessage(c.metadata))
			assert.Equal(t, c.expected, got)
		})
	}
}

func TestRouteWhatsAppChanges(t *testing.T) {
	cases := []struct {
		label              string
		payload            string
		wantHasChanges     bool
		wantToIntegrations bool
		wantToFlows        bool
		wantChannelAddress string
		wantMultipleAddrs  bool
	}{
		{
			label: "template status update alone",
			payload: `{
				"entry":[{"changes":[{"field":"message_template_status_update","value":{}}]}]
			}`,
			wantHasChanges:     true,
			wantToIntegrations: true,
		},
		{
			label: "messages change alone",
			payload: `{
				"entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"}}}]}]
			}`,
			wantHasChanges:     true,
			wantChannelAddress: "12345",
		},
		{
			label: "messages then template status in same entry",
			payload: `{
				"entry":[{
					"changes":[
						{"field":"messages","value":{"metadata":{"phone_number_id":"12345"}}},
						{"field":"message_template_status_update","value":{}}
					]
				}]
			}`,
			wantHasChanges:     true,
			wantToIntegrations: true,
			wantChannelAddress: "12345",
		},
		{
			label: "template status in entry 0 and messages in entry 1",
			payload: `{
				"entry":[
					{"changes":[{"field":"message_template_status_update","value":{}}]},
					{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"}}}]}
				]
			}`,
			wantHasChanges:     true,
			wantToIntegrations: true,
			wantChannelAddress: "12345",
		},
		{
			label: "nil metadata does not panic",
			payload: `{
				"entry":[{"changes":[{"field":"messages","value":{}}]}]
			}`,
			wantHasChanges: true,
		},
		{
			label: "handover uses recipient phone_number_id when metadata is absent",
			payload: `{
				"entry":[{"changes":[{"field":"messaging_handovers","value":{"recipient":{"phone_number_id":"12345"}}}]}]
			}`,
			wantHasChanges:     true,
			wantChannelAddress: "12345",
		},
		{
			label: "two different phone_number_ids",
			payload: `{
				"entry":[{
					"changes":[
						{"field":"messages","value":{"metadata":{"phone_number_id":"111"}}},
						{"field":"messages","value":{"metadata":{"phone_number_id":"222"}}}
					]
				}]
			}`,
			wantHasChanges:     true,
			wantChannelAddress: "111",
			wantMultipleAddrs:  true,
		},
		{
			label:          "empty entries",
			payload:        `{"entry":[]}`,
			wantHasChanges: false,
		},
		{
			label: "entries with no changes",
			payload: `{
				"entry":[{"id":"1","changes":[]}]
			}`,
			wantHasChanges: false,
		},
		{
			label: "flows mixed with template status update",
			payload: `{
				"entry":[{
					"changes":[
						{"field":"flows","value":{}},
						{"field":"message_template_status_update","value":{}}
					]
				}]
			}`,
			wantHasChanges:     true,
			wantToIntegrations: true,
			wantToFlows:        true,
		},
	}

	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			payload := &moPayload{}
			err := json.Unmarshal([]byte(c.payload), payload)
			assert.NoError(t, err)

			got := routeWhatsAppChanges(payload)
			assert.Equal(t, c.wantHasChanges, got.hasChanges)
			assert.Equal(t, c.wantToIntegrations, got.toIntegrations)
			assert.Equal(t, c.wantToFlows, got.toFlows)
			assert.Equal(t, c.wantChannelAddress, got.channelAddress)
			assert.Equal(t, c.wantMultipleAddrs, got.multipleAddrs)
		})
	}
}

func TestHandleMMLiteTermsSignedContinuesAfterError(t *testing.T) {
	payloadJSON := `{
		"entry": [
			{"changes": [{"field": "account_update", "value": {"event": "MM_LITE_TERMS_SIGNED", "waba_info": {"waba_id": "waba-fail"}}}]},
			{"changes": [
				{"field": "messages", "value": {}},
				{"field": "account_update", "value": {"event": "MM_LITE_TERMS_SIGNED", "waba_info": {"waba_id": "waba-ok"}}}
			]}
		]
	}`

	t.Run("processes remaining waba ids after an update error", func(t *testing.T) {
		mb := &courier.MockBackend{}
		mb.FailUpdateChannelConfigByWabaID("waba-fail", fmt.Errorf("db down"))

		h := newHandler("WAC", "WhatsApp Cloud", false).(*handler)
		h.SetServer(courier.NewServer(&courier.Config{}, mb))

		payload := &moPayload{}
		assert.NoError(t, json.Unmarshal([]byte(payloadJSON), payload))

		err := h.handleMMLiteTermsSigned(context.Background(), payload)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "waba-fail")
		assert.Equal(t, []string{"waba-fail", "waba-ok"}, mb.UpdatedWabaIDs())
	})

	t.Run("returns nil when every update succeeds", func(t *testing.T) {
		mb := &courier.MockBackend{}
		h := newHandler("WAC", "WhatsApp Cloud", false).(*handler)
		h.SetServer(courier.NewServer(&courier.Config{}, mb))

		payload := &moPayload{}
		assert.NoError(t, json.Unmarshal([]byte(payloadJSON), payload))

		assert.NoError(t, h.handleMMLiteTermsSigned(context.Background(), payload))
		assert.Equal(t, []string{"waba-fail", "waba-ok"}, mb.UpdatedWabaIDs())
	})
}

const (
	testIntegrationsToken    = "test-integrations-token"
	testIntegrationsPath     = "/api/v1/webhook/facebook/api/notification/"
	testTemplateStatusUpdate = `{"object":"whatsapp_business_account","entry":[{"id":"waba-1","time":1,"changes":[{"field":"message_template_status_update","value":{"event":"APPROVED","message_template_id":42,"message_template_name":"welcome"}}]}]}`
	testFlowsStatusUpdate    = `{"object":"whatsapp_business_account","entry":[{"id":"waba-1","time":1,"changes":[{"field":"flows","value":{"event":"FLOW_STATUS_CHANGE","flow_id":"77"}}]}]}`
	testTemplateWithMessage  = `{"object":"whatsapp_business_account","entry":[{"id":"waba-1","changes":[
		{"field":"message_template_status_update","value":{"event":"APPROVED","message_template_id":42}},
		{"field":"messages","value":{"messaging_product":"whatsapp","metadata":{"phone_number_id":"12345"},
			"contacts":[{"profile":{"name":"Kerry Fisher"},"wa_id":"5678"}],
			"messages":[{"from":"5678","id":"external_id","timestamp":"1454119029","text":{"body":"Hello World"},"type":"text"}]}}
	]}]}`
)

type forwardedRequest struct {
	path          string
	authorization string
	contentType   string
	body          string
}

type forwardTarget struct {
	server   *httptest.Server
	statuses []int
	requests []forwardedRequest
}

func newForwardTarget(t *testing.T, statuses ...int) *forwardTarget {
	target := &forwardTarget{statuses: statuses}
	target.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		status := http.StatusOK
		if attempt := len(target.requests); attempt < len(target.statuses) {
			status = target.statuses[attempt]
		}
		target.requests = append(target.requests, forwardedRequest{
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization"),
			contentType:   r.Header.Get("Content-Type"),
			body:          string(body),
		})
		w.WriteHeader(status)
	}))
	t.Cleanup(target.server.Close)
	return target
}

type wacForwardFixture struct {
	server       courier.Server
	backend      *courier.MockBackend
	integrations *forwardTarget
	flows        *forwardTarget
}

func newWACForwardFixture(t *testing.T, token string, integrationsStatuses ...int) *wacForwardFixture {
	fixture := &wacForwardFixture{
		backend:      courier.NewMockBackend(),
		integrations: newForwardTarget(t, integrationsStatuses...),
		flows:        newForwardTarget(t),
	}
	fixture.server = handlers.NewTestServer(fixture.backend)
	config := fixture.server.Config()
	config.WhatsappCloudWebhooksUrl = fixture.integrations.server.URL
	config.WhatsappCloudWebhooksToken = token
	config.WhatsappCloudWebhooksUrlFlows = fixture.flows.server.URL
	config.WhatsappCloudWebhooksTokenFlows = "flows-token"

	fixture.backend.AddChannel(courier.NewMockChannel("8eb23e93-5ecb-45ba-b726-3b064e0c568c", "WAC", "12345", "", map[string]interface{}{courier.ConfigAuthToken: "a123"}))
	newHandler("WAC", "Cloud API WhatsApp", false).Initialize(fixture.server)
	return fixture
}

func (f *wacForwardFixture) post(t *testing.T, body string, expectedStatus int, prep RequestPrepFunc) string {
	return handlers.TestHandlerRequest(t, f.server, wacReceiveURL, nil, body, nil, expectedStatus, nil, prep)
}

func assertNoTokenLeak(t *testing.T, logs *handlers.LogCaptureHook, response string) {
	assert.NotContains(t, response, testIntegrationsToken)
	for _, line := range logs.Lines(t) {
		assert.NotContains(t, line, testIntegrationsToken)
	}
}

func TestWACIntegrationsForwardSendsBearerToken(t *testing.T) {
	logs := handlers.CaptureLogs(t)
	f := newWACForwardFixture(t, testIntegrationsToken, http.StatusOK)

	response := f.post(t, testTemplateStatusUpdate, http.StatusOK, addValidSignatureWAC)

	require.Len(t, f.integrations.requests, 1)
	forwarded := f.integrations.requests[0]
	assert.Equal(t, testIntegrationsPath, forwarded.path)
	assert.Equal(t, "Bearer "+testIntegrationsToken, forwarded.authorization)
	assert.Equal(t, "application/json", forwarded.contentType)
	assert.JSONEq(t, `{"object":"whatsapp_business_account","entry":[{"id":"waba-1","time":1,"changes":[{"field":"message_template_status_update","value":{"ban_info":{},"event":"APPROVED","message_template_id":42,"message_template_name":"welcome","waba_info":{}}}]}]}`, forwarded.body)
	assert.Empty(t, f.flows.requests)
	assertNoTokenLeak(t, logs, response)
}

func TestWACIntegrationsForwardWithoutTokenIsRedelivered(t *testing.T) {
	logs := handlers.CaptureLogs(t)
	f := newWACForwardFixture(t, "")

	response := f.post(t, testTemplateStatusUpdate, http.StatusBadRequest, addValidSignatureWAC)

	assert.Empty(t, f.integrations.requests)
	assert.Contains(t, response, "integrations webhook forward failed")
	assertNoTokenLeak(t, logs, response)
}

func TestWACIntegrationsForwardRecoversFromTransientFailure(t *testing.T) {
	f := newWACForwardFixture(t, testIntegrationsToken, http.StatusServiceUnavailable, http.StatusOK)

	f.post(t, testTemplateStatusUpdate, http.StatusOK, addValidSignatureWAC)

	assert.Len(t, f.integrations.requests, 2)
}

func TestWACIntegrationsForwardUnauthorizedIsRedelivered(t *testing.T) {
	logs := handlers.CaptureLogs(t)
	f := newWACForwardFixture(t, testIntegrationsToken, http.StatusUnauthorized)

	response := f.post(t, testTemplateStatusUpdate, http.StatusBadRequest, addValidSignatureWAC)

	assert.Len(t, f.integrations.requests, 1)
	assert.Contains(t, response, "integrations webhook forward failed")
	assert.NotContains(t, response, "401")
	assertNoTokenLeak(t, logs, response)
}

func TestWACForwardRequiresValidSignature(t *testing.T) {
	cases := []struct {
		label    string
		body     string
		prep     RequestPrepFunc
		response string
	}{
		{"integrations payload with invalid signature", testTemplateStatusUpdate, addInvalidSignature, "invalid request signature"},
		{"integrations payload without signature", testTemplateStatusUpdate, nil, "missing request signature"},
		{"flows payload with invalid signature", testFlowsStatusUpdate, addInvalidSignature, "invalid request signature"},
		{"flows payload without signature", testFlowsStatusUpdate, nil, "missing request signature"},
	}

	for _, c := range cases {
		t.Run(c.label, func(t *testing.T) {
			logs := handlers.CaptureLogs(t)
			f := newWACForwardFixture(t, testIntegrationsToken)

			response := f.post(t, c.body, http.StatusBadRequest, c.prep)

			assert.Contains(t, response, c.response)
			assert.Empty(t, f.integrations.requests)
			assert.Empty(t, f.flows.requests)

			var skipped bool
			for _, entry := range logs.Entries() {
				if entry.Data["event"] == "wac_webhook_forward_skipped" {
					skipped = true
					assert.Equal(t, logrus.WarnLevel, entry.Level)
					assert.Equal(t, "invalid_signature", entry.Data["reason"])
				}
			}
			assert.True(t, skipped, "expected a wac_webhook_forward_skipped log entry")
		})
	}
}

func TestWACFlowsForwardWithValidSignature(t *testing.T) {
	f := newWACForwardFixture(t, testIntegrationsToken)

	f.post(t, testFlowsStatusUpdate, http.StatusOK, addValidSignatureWAC)

	require.Len(t, f.flows.requests, 1)
	assert.Equal(t, "/whatsapp_flows/", f.flows.requests[0].path)
	assert.Empty(t, f.integrations.requests)
}

func TestWACMixedPayloadWithInvalidSignatureIsNotForwarded(t *testing.T) {
	f := newWACForwardFixture(t, testIntegrationsToken)

	f.post(t, testTemplateWithMessage, http.StatusBadRequest, addInvalidSignature)

	assert.Empty(t, f.integrations.requests)
	assert.Equal(t, 0, f.backend.LenQueuedMsgs())
}

func TestWACMixedPayloadProcessesMessagesWhenForwardFails(t *testing.T) {
	logs := handlers.CaptureLogs(t)
	f := newWACForwardFixture(t, testIntegrationsToken, http.StatusUnauthorized)

	response := f.post(t, testTemplateWithMessage, http.StatusOK, addValidSignatureWAC)

	assert.Len(t, f.integrations.requests, 1)
	assert.Equal(t, 1, f.backend.LenQueuedMsgs())
	assertNoTokenLeak(t, logs, response)
	channelLog, err := f.backend.GetLastChannelLog()
	require.NoError(t, err)
	assert.NotContains(t, fmt.Sprintf("%+v", channelLog), testIntegrationsToken)
}

func TestInvalidSignatureResponseHidesExpectedSignature(t *testing.T) {
	cases := []struct {
		channelType string
		url         string
		channels    []courier.Channel
		body        string
	}{
		{"FBA", "/c/fba/receive", testChannelsFBA, string(courier.ReadFile("./testdata/fba/helloMsgFBA.json"))},
		{"IG", "/c/ig/receive", testChannelsIG, string(courier.ReadFile("./testdata/ig/helloMsgIG.json"))},
		{"WAC", wacReceiveURL, testChannelsWAC, string(courier.ReadFile("./testdata/wac/helloWAC.json"))},
	}

	for _, c := range cases {
		t.Run(c.channelType, func(t *testing.T) {
			logs := handlers.CaptureLogs(t)
			mb := courier.NewMockBackend()
			s := handlers.NewTestServer(mb)
			for _, ch := range c.channels {
				mb.AddChannel(ch)
			}
			newHandler(courier.ChannelType(c.channelType), "Test", false).Initialize(s)

			response := handlers.TestHandlerRequest(t, s, c.url, nil, c.body, nil, http.StatusBadRequest, Sp("invalid request signature"), addInvalidSignature)

			assert.NotContains(t, response, "expected")
			assert.NotContains(t, response, "Hello")
			for _, line := range logs.Lines(t) {
				assert.NotContains(t, line, "expected:")
				assert.NotContains(t, line, "Hello")
			}
		})
	}
}

func TestValidateSignatureErrorCarriesNoDetail(t *testing.T) {
	h := newHandler("WAC", "Cloud API WhatsApp", false).(*handler)
	h.SetServer(handlers.NewTestServer(courier.NewMockBackend()))

	req := httptest.NewRequest(http.MethodPost, wacReceiveURL, strings.NewReader(`{"secret":"body"}`))
	addInvalidSignature(req)

	err := h.validateSignature(req)

	require.Error(t, err)
	assert.Equal(t, "invalid request signature", err.Error())
}

func TestContactUsernameUpdate(t *testing.T) {
	channel := courier.NewMockChannel(
		"8eb23e93-5ecb-45ba-b726-3b064e0c568c",
		"WAC",
		"12345",
		"",
		map[string]interface{}{courier.ConfigAuthToken: "a123"},
	)

	RunChannelTestCases(t, []courier.Channel{channel}, newHandler("WAC", "WhatsApp Cloud", false), []ChannelHandleTestCase{
		{
			Label:                 "Receive Message BSUID Username Update",
			URL:                   wacReceiveURL,
			Data:                  string(courier.ReadFile("./testdata/wac/helloBSUIDUsername.json")),
			Status:                200,
			Response:              `"username_update: username updated from olduser to @kerryfisher"`,
			NoQueueErrorCheck:     true,
			NoInvalidChannelCheck: true,
			PrepRequest:           addValidSignatureWAC,
			PrepBackend: func(mb *courier.MockBackend) {
				bsuidURN, err := urns.NewWhatsAppURN("US.13491208655302741918")
				assert.NoError(t, err)
				mb.GetContact(context.Background(), channel, bsuidURN, "", "")
				mb.SetContactFieldValue(bsuidURN, "whatsapp_username", "olduser")
			},
		},
	})
}

func TestBusinessUsernameUpdatesApproved(t *testing.T) {
	channel := courier.NewMockChannel(
		"8eb23e93-5ecb-45ba-b726-3b064e0c568c",
		"WAC",
		"12345",
		"",
		map[string]interface{}{
			courier.ConfigAuthToken: "a123",
			"wa_username":           "oldusername",
		},
	)

	RunChannelTestCases(t, []courier.Channel{channel}, newHandler("WAC", "WhatsApp Cloud", false), []ChannelHandleTestCase{
		{
			Label:                 "Receive Business Username Update Approved",
			URL:                   wacReceiveURL,
			Data:                  string(courier.ReadFile("./testdata/wac/businessUsernameUpdatesWAC.json")),
			Status:                200,
			Response:              `"business_username_updates: username updated from oldusername to jaspersmarket"`,
			NoQueueErrorCheck:     true,
			NoInvalidChannelCheck: true,
			PrepRequest:           addValidSignatureWAC,
		},
	})

	assert.Equal(t, "jaspersmarket", channel.StringConfigForKey("wa_username", ""))
}

func TestBusinessUsernameUpdatesReserved(t *testing.T) {
	channel := courier.NewMockChannel(
		"8eb23e93-5ecb-45ba-b726-3b064e0c568c",
		"WAC",
		"12345",
		"",
		map[string]interface{}{
			courier.ConfigAuthToken: "a123",
			"wa_username":           "oldusername",
		},
	)

	RunChannelTestCases(t, []courier.Channel{channel}, newHandler("WAC", "WhatsApp Cloud", false), []ChannelHandleTestCase{
		{
			Label:                 "Ignore Business Username Update Reserved",
			URL:                   wacReceiveURL,
			Data:                  string(courier.ReadFile("./testdata/wac/businessUsernameUpdatesReservedWAC.json")),
			Status:                200,
			Response:              `"business_username_updates: ignoring status \"reserved\""`,
			NoQueueErrorCheck:     true,
			NoInvalidChannelCheck: true,
			PrepRequest:           addValidSignatureWAC,
		},
	})

	assert.Equal(t, "oldusername", channel.StringConfigForKey("wa_username", ""))
}
