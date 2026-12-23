package rapidpro

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/gomodule/redigo/redis"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/gocommon/urns"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMsgSeenIdentityMatch(t *testing.T) {
	uuid := "5e8b2a1c-0d4f-4a91-9c3e-7b6a5d4c3b2a"
	withID := &DBMsg{Text_: "Agregar"}
	withID.ExternalID_ = "wamid.banana"
	withID.UUID_ = courier.NewMsgUUIDFromString(uuid)

	encoded := encodeMsgSeen(withID)
	assert.Equal(t, uuid+"|id|wamid.banana", encoded)

	sighting, ok := parseMsgSeen(encoded)
	require.True(t, ok)
	matched, seenBy := msgSeenMatches(sighting, withID)
	assert.True(t, matched)
	assert.Equal(t, msgSeenByExternalID, seenBy)

	otherID := &DBMsg{Text_: "Agregar"}
	otherID.ExternalID_ = "wamid.platano"
	matched, _ = msgSeenMatches(sighting, otherID)
	assert.False(t, matched)

	textOnly := &DBMsg{Text_: "Agregar"}
	matched, _ = msgSeenMatches(sighting, textOnly)
	assert.False(t, matched)

	textMsg := &DBMsg{Text_: "retry me"}
	textMsg.UUID_ = courier.NewMsgUUIDFromString(uuid)
	textSighting, ok := parseMsgSeen(encodeMsgSeen(textMsg))
	require.True(t, ok)
	matched, seenBy = msgSeenMatches(textSighting, textMsg)
	assert.True(t, matched)
	assert.Equal(t, msgSeenByText, seenBy)

	legacy, ok := parseMsgSeen(uuid + "|Agregar")
	require.True(t, ok)
	assert.True(t, legacy.legacy)
	matched, _ = msgSeenMatches(legacy, otherID)
	assert.False(t, matched)
	matched, seenBy = msgSeenMatches(legacy, textOnly)
	assert.True(t, matched)
	assert.Equal(t, msgSeenByText, seenBy)

	fields := msgSeenLogFields(withID, msgSeenEventDuplicate)
	_, hasText := fields["msg_text"]
	_, hasURN := fields["msg_urn"]
	assert.False(t, hasText)
	assert.False(t, hasURN)
	assert.Equal(t, "wamid.banana", fields["external_id"])
}

func (ts *BackendTestSuite) writeIncoming(channel courier.Channel, urn urns.URN, text, externalID string) *DBMsg {
	msg := ts.b.NewIncomingMsg(channel, urn, text).(*DBMsg)
	if externalID != "" {
		msg = msg.WithExternalID(externalID).(*DBMsg)
	}
	ts.NoError(ts.b.WriteMsg(context.Background(), msg))
	return msg
}

func (ts *BackendTestSuite) countMsgsByExternalID(externalID string) int {
	var count int
	ts.NoError(ts.b.db.Get(&count, `SELECT count(*) FROM msgs_msg WHERE external_id = $1`, externalID))
	return count
}

func (ts *BackendTestSuite) TestWhatsAppCarouselAgregarTapsPersist() {
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, err := urns.NewWhatsAppURN("250788199001")
	ts.NoError(err)

	wamids := []string{"wamid.banana", "wamid.platano", "wamid.zanahoria"}
	written := make([]*DBMsg, 0, 3)
	for _, wamid := range wamids {
		msg := ts.writeIncoming(channel, urn, "Agregar", wamid)
		ts.False(msg.alreadyWritten)
		ts.NotZero(msg.ID())
		written = append(written, msg)
	}

	ts.NotEqual(written[0].UUID(), written[1].UUID())
	ts.NotEqual(written[1].UUID(), written[2].UUID())
	ts.NotEqual(written[0].UUID(), written[2].UUID())
	for _, wamid := range wamids {
		ts.Equal(1, ts.countMsgsByExternalID(wamid))
	}

	rc := ts.b.redisPool.Get()
	defer rc.Close()
	values, err := redis.Values(rc.Do("LRANGE", fmt.Sprintf("c:%d:%d", written[0].OrgID_, written[0].ContactID_), 0, -1))
	ts.NoError(err)
	found := map[string]bool{}
	for _, value := range values {
		raw, err := redis.Bytes(value, nil)
		ts.NoError(err)
		for _, msg := range written {
			if strings.Contains(string(raw), msg.UUID().String()) {
				found[msg.UUID().String()] = true
			}
		}
	}
	ts.Equal(3, len(found))
}

func (ts *BackendTestSuite) TestSeenWindowDistinctExternalIDsSameText() {
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	cases := []struct {
		name     string
		urn      urns.URN
		text     string
		firstID  string
		secondID string
	}{
		{"wac button_reply", urns.URN("whatsapp:250788199002"), "Agregar", "wamid.wac.btn.1", "wamid.wac.btn.2"},
		{"wac text", urns.URN("whatsapp:250788199003"), "same body", "wamid.wac.txt.1", "wamid.wac.txt.2"},
		{"wac list_reply", urns.URN("whatsapp:250788199004"), "Yes", "wamid.wac.list.1", "wamid.wac.list.2"},
		{"wa button_reply", urns.URN("whatsapp:250788199005"), "Agregar", "wamid.wa.btn.1", "wamid.wa.btn.2"},
		{"wwc", urns.URN("ext:wwc-user-1"), "Agregar", "wwc-msg-1", "wwc-msg-2"},
		{"telegram", urns.URN("telegram:10001"), "hello", "101", "102"},
		{"fba", urns.URN("facebook:20001"), "Agregar", "mid.fba.1", "mid.fba.2"},
		{"fb", urns.URN("facebook:20002"), "Agregar", "mid.fb.1", "mid.fb.2"},
		{"ig", urns.URN("instagram:30001"), "Agregar", "mid.ig.1", "mid.ig.2"},
		{"email", urns.URN("mailto:user@example.com"), "same body", "<one@example.com>", "<two@example.com>"},
	}

	for _, tc := range cases {
		ts.Run(tc.name, func() {
			first := ts.writeIncoming(channel, tc.urn, tc.text, tc.firstID)
			second := ts.writeIncoming(channel, tc.urn, tc.text, tc.secondID)
			ts.False(second.alreadyWritten)
			ts.NotEqual(first.UUID(), second.UUID())
			ts.NotZero(first.ID())
			ts.NotZero(second.ID())
			ts.Equal(1, ts.countMsgsByExternalID(tc.firstID))
			ts.Equal(1, ts.countMsgsByExternalID(tc.secondID))
		})
	}
}

func (ts *BackendTestSuite) TestSeenWindowSameExternalIDIsDuplicate() {
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, err := urns.NewWhatsAppURN("250788199006")
	ts.NoError(err)

	first := ts.writeIncoming(channel, urn, "Agregar", "wamid.same")
	ts.b.WriteExternalIDSeen(first)
	second := ts.b.NewIncomingMsg(channel, urn, "Agregar").WithExternalID("wamid.same").(*DBMsg)
	second = ts.b.CheckExternalIDSeen(second).(*DBMsg)
	ts.True(second.alreadyWritten)
	ts.NoError(ts.b.WriteMsg(context.Background(), second))
	ts.Equal(first.UUID(), second.UUID())
	ts.Equal(1, ts.countMsgsByExternalID("wamid.same"))

	retry := ts.writeIncoming(channel, urn, "hello", "tg-retry-1")
	again := ts.writeIncoming(channel, urn, "hello", "tg-retry-1")
	ts.True(again.alreadyWritten)
	ts.Equal(retry.UUID(), again.UUID())
	ts.Equal(1, ts.countMsgsByExternalID("tg-retry-1"))
}

func (ts *BackendTestSuite) TestSeenWindowEmptyExternalIDCollapsesOnText() {
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn := urns.URN("ext:wwc-no-id")

	first := ts.writeIncoming(channel, urn, "same text", "")
	second := ts.writeIncoming(channel, urn, "same text", "")
	ts.True(second.alreadyWritten)
	ts.Equal(first.UUID(), second.UUID())
	ts.Zero(second.ID())

	other := ts.writeIncoming(channel, urn, "different text", "")
	ts.False(other.alreadyWritten)
	ts.NotEqual(first.UUID(), other.UUID())
	ts.NotZero(other.ID())
}

func (ts *BackendTestSuite) TestIGDMHandoffSeenWindow() {
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, err := urns.NewInstagramURN("39991")
	ts.NoError(err)
	ctx := context.Background()

	first := ts.b.NewIncomingMsg(channel, urn, "feedback|ok")
	_, _, err = ts.b.WriteIGDMHandoff(ctx, first, "messaging_feedback", nil)
	ts.NoError(err)

	second := ts.b.NewIncomingMsg(channel, urn, "feedback|ok")
	_, _, err = ts.b.WriteIGDMHandoff(ctx, second, "messaging_feedback", nil)
	ts.NoError(err)
	ts.True(second.(*DBMsg).alreadyWritten)
	ts.Equal(first.UUID(), second.UUID())

	withMid1 := ts.b.NewIncomingMsg(channel, urn, "Nice story!").WithExternalID("ig.mid.a")
	_, _, err = ts.b.WriteIGDMHandoff(ctx, withMid1, "story_reply", nil)
	ts.NoError(err)
	withMid2 := ts.b.NewIncomingMsg(channel, urn, "Nice story!").WithExternalID("ig.mid.b")
	_, _, err = ts.b.WriteIGDMHandoff(ctx, withMid2, "story_reply", nil)
	ts.NoError(err)
	ts.False(withMid2.(*DBMsg).alreadyWritten)
	ts.NotEqual(withMid1.UUID(), withMid2.UUID())
	ts.Equal(1, ts.countMsgsByExternalID("ig.mid.a"))
	ts.Equal(1, ts.countMsgsByExternalID("ig.mid.b"))
}
