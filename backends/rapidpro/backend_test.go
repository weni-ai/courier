package rapidpro

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/queue"
	"github.com/nyaruka/gocommon/storage"
	"github.com/nyaruka/gocommon/urns"
	"github.com/nyaruka/null"

	"github.com/gomodule/redigo/redis"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/suite"
)

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

const storageDir = "_test_storage"

type BackendTestSuite struct {
	suite.Suite
	b *backend
}

func testConfig() *courier.Config {
	config := courier.NewConfig()
	config.DB = "postgres://courier:courier@" + envOr("POSTGRES_HOST", "localhost") + ":5432/courier_test?sslmode=disable"
	config.Redis = "redis://" + envOr("REDIS_HOST", "localhost") + ":6379/0"
	return config
}

func (ts *BackendTestSuite) SetupSuite() {
	// turn off logging
	logrus.SetOutput(ioutil.Discard)

	b, err := courier.NewBackend(testConfig())
	if err != nil {
		log.Fatalf("unable to create rapidpro backend: %v", err)
	}
	ts.b = b.(*backend)

	err = ts.b.Start()
	if err != nil {
		log.Fatalf("unable to start backend for testing: %v", err)
	}

	// read our schema sql
	sqlSchema, err := ioutil.ReadFile("schema.sql")
	if err != nil {
		panic(fmt.Errorf("Unable to read schema.sql: %s", err))
	}
	ts.b.db.MustExec(string(sqlSchema))

	// read our testdata sql
	sql, err := ioutil.ReadFile("testdata.sql")
	if err != nil {
		panic(fmt.Errorf("Unable to read testdata.sql: %s", err))
	}
	ts.b.db.MustExec(string(sql))

	// clear redis
	r := ts.b.redisPool.Get()
	defer r.Close()
	r.Do("FLUSHDB")

	// use file storage instead of S3
	ts.b.storage = storage.NewFS(storageDir)
}

func (ts *BackendTestSuite) TearDownSuite() {
	ts.b.Stop()
	ts.b.Cleanup()

	if err := os.RemoveAll(storageDir); err != nil {
		panic(err)
	}
}

func (ts *BackendTestSuite) getChannel(cType string, cUUID string) *DBChannel {
	channelUUID, err := courier.NewChannelUUID(cUUID)
	ts.NoError(err, "error building channel uuid")

	channel, err := ts.b.GetChannel(context.Background(), courier.ChannelType(cType), channelUUID)
	ts.NoError(err, "error getting channel")
	ts.NotNil(channel)

	return channel.(*DBChannel)
}

func (ts *BackendTestSuite) TestMsgUnmarshal() {
	msgJSON := `{
		"status": "P",
		"direction": "O",
		"attachments": ["https://foo.bar/image.jpg"],
		"queued_on": null,
		"text": "Test message 21",
		"contact_id": 30,
		"contact_urn_id": 14,
		"error_count": 0,
		"modified_on": "2017-07-21T19:22:23.254133Z",
		"id": 204,
		"channel_uuid": "f3ad3eb6-d00d-4dc3-92e9-9f34f32940ba",
		"uuid": "54c893b9-b026-44fc-a490-50aed0361c3f",
		"next_attempt": "2017-07-21T19:22:23.254182Z",
		"urn": "telegram:3527065",
		"urn_auth": "5ApPVsFDcFt:RZdK9ne7LgfvBYdtCYg7tv99hC9P2",
		"org_id": 1,
		"created_on": "2017-07-21T19:22:23.242757Z",
		"sent_on": null,
		"high_priority": true,
		"channel_id": 11,
		"response_to_id": 15,
		"response_to_external_id": "external-id",
		"external_id": null,
		"is_resend": true,
		"metadata": {"quick_replies": ["Yes", "No"], "topic": "event"}
	}`

	msg := DBMsg{}
	err := json.Unmarshal([]byte(msgJSON), &msg)
	ts.NoError(err)
	ts.Equal(msg.ChannelUUID_.String(), "f3ad3eb6-d00d-4dc3-92e9-9f34f32940ba")
	ts.Equal(msg.ChannelID_, courier.NewChannelID(11))
	ts.Equal([]string{"https://foo.bar/image.jpg"}, msg.Attachments())
	ts.Equal(msg.URNAuth_, "5ApPVsFDcFt:RZdK9ne7LgfvBYdtCYg7tv99hC9P2")
	ts.Equal(msg.ExternalID(), "")
	ts.Equal([]string{"Yes", "No"}, msg.QuickReplies())
	ts.Equal("event", msg.Topic())
	ts.Equal(courier.NewMsgID(15), msg.ResponseToID())
	ts.Equal("external-id", msg.ResponseToExternalID())
	ts.True(msg.HighPriority())
	ts.True(msg.IsResend())

	// Test NewContactFields is nil when not set
	ts.Nil(msg.NewContactFields())

	msgJSONNoQR := `{
		"status": "P",
		"direction": "O",
		"attachments": ["https://foo.bar/image.jpg"],
		"queued_on": null,
		"text": "Test message 21",
		"contact_id": 30,
		"contact_urn_id": 14,
		"error_count": 0,
		"modified_on": "2017-07-21T19:22:23.254133Z",
		"id": 204,
		"channel_uuid": "f3ad3eb6-d00d-4dc3-92e9-9f34f32940ba",
		"uuid": "54c893b9-b026-44fc-a490-50aed0361c3f",
		"next_attempt": "2017-07-21T19:22:23.254182Z",
		"urn": "telegram:3527065",
		"org_id": 1,
		"created_on": "2017-07-21T19:22:23.242757Z",
		"sent_on": null,
		"high_priority": true,
		"channel_id": 11,
		"response_to_id": null,
		"response_to_external_id": "",
		"external_id": null,
		"metadata": null
	}`

	msg = DBMsg{}
	err = json.Unmarshal([]byte(msgJSONNoQR), &msg)
	ts.NoError(err)
	ts.Equal([]string{}, msg.QuickReplies())
	ts.Equal("", msg.Topic())
	ts.Equal(courier.NilMsgID, msg.ResponseToID())
	ts.Equal("", msg.ResponseToExternalID())
	ts.False(msg.IsResend())

	// Test NewContactFields when present in JSON
	msgJSONWithContactFields := `{
		"status": "P",
		"direction": "O",
		"attachments": null,
		"queued_on": null,
		"text": "Test message with contact fields",
		"contact_id": 30,
		"contact_urn_id": 14,
		"error_count": 0,
		"modified_on": "2017-07-21T19:22:23.254133Z",
		"id": 204,
		"channel_uuid": "f3ad3eb6-d00d-4dc3-92e9-9f34f32940ba",
		"uuid": "54c893b9-b026-44fc-a490-50aed0361c3f",
		"next_attempt": "2017-07-21T19:22:23.254182Z",
		"urn": "telegram:3527065",
		"org_id": 1,
		"created_on": "2017-07-21T19:22:23.242757Z",
		"sent_on": null,
		"high_priority": false,
		"channel_id": 11,
		"response_to_id": null,
		"response_to_external_id": "",
		"external_id": null,
		"metadata": null,
		"new_contact_fields": {"name": "John Doe", "email": "john@example.com"}
	}`

	msg = DBMsg{}
	err = json.Unmarshal([]byte(msgJSONWithContactFields), &msg)
	ts.NoError(err)
	ts.NotNil(msg.NewContactFields())
	ts.Equal("John Doe", msg.NewContactFields()["name"])
	ts.Equal("john@example.com", msg.NewContactFields()["email"])

	// Test NewContactFields when null in JSON
	msgJSONWithNullContactFields := `{
		"status": "P",
		"direction": "O",
		"attachments": null,
		"queued_on": null,
		"text": "Test message with null contact fields",
		"contact_id": 30,
		"contact_urn_id": 14,
		"error_count": 0,
		"modified_on": "2017-07-21T19:22:23.254133Z",
		"id": 204,
		"channel_uuid": "f3ad3eb6-d00d-4dc3-92e9-9f34f32940ba",
		"uuid": "54c893b9-b026-44fc-a490-50aed0361c3f",
		"next_attempt": "2017-07-21T19:22:23.254182Z",
		"urn": "telegram:3527065",
		"org_id": 1,
		"created_on": "2017-07-21T19:22:23.242757Z",
		"sent_on": null,
		"high_priority": false,
		"channel_id": 11,
		"response_to_id": null,
		"response_to_external_id": "",
		"external_id": null,
		"metadata": null,
		"new_contact_fields": null
	}`

	msg = DBMsg{}
	err = json.Unmarshal([]byte(msgJSONWithNullContactFields), &msg)
	ts.NoError(err)
	ts.Nil(msg.NewContactFields())

	// Test NewContactFields when empty object in JSON
	msgJSONWithEmptyContactFields := `{
		"status": "P",
		"direction": "O",
		"attachments": null,
		"queued_on": null,
		"text": "Test message with empty contact fields",
		"contact_id": 30,
		"contact_urn_id": 14,
		"error_count": 0,
		"modified_on": "2017-07-21T19:22:23.254133Z",
		"id": 204,
		"channel_uuid": "f3ad3eb6-d00d-4dc3-92e9-9f34f32940ba",
		"uuid": "54c893b9-b026-44fc-a490-50aed0361c3f",
		"next_attempt": "2017-07-21T19:22:23.254182Z",
		"urn": "telegram:3527065",
		"org_id": 1,
		"created_on": "2017-07-21T19:22:23.242757Z",
		"sent_on": null,
		"high_priority": false,
		"channel_id": 11,
		"response_to_id": null,
		"response_to_external_id": "",
		"external_id": null,
		"metadata": null,
		"new_contact_fields": {}
	}`

	msg = DBMsg{}
	err = json.Unmarshal([]byte(msgJSONWithEmptyContactFields), &msg)
	ts.NoError(err)
	ts.NotNil(msg.NewContactFields())
	ts.Equal(0, len(msg.NewContactFields()))
}

func (ts *BackendTestSuite) TestWithNewContactFields() {
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, _ := urns.NewTelURNForCountry("12065551212", knChannel.Country())

	// Test WithNewContactFields method
	msg := ts.b.NewIncomingMsg(knChannel, urn, "test message").(*DBMsg)
	ts.Nil(msg.NewContactFields())

	// Add contact fields
	fields := map[string]string{
		"name":  "Jane Doe",
		"phone": "+1234567890",
	}
	msg.WithNewContactFields(fields)
	ts.NotNil(msg.NewContactFields())
	ts.Equal("Jane Doe", msg.NewContactFields()["name"])
	ts.Equal("+1234567890", msg.NewContactFields()["phone"])

	// Test with nil fields
	msg2 := ts.b.NewIncomingMsg(knChannel, urn, "test message 2").(*DBMsg)
	msg2.WithNewContactFields(nil)
	ts.Nil(msg2.NewContactFields())

	// Test with empty fields
	msg3 := ts.b.NewIncomingMsg(knChannel, urn, "test message 3").(*DBMsg)
	msg3.WithNewContactFields(map[string]string{})
	ts.NotNil(msg3.NewContactFields())
	ts.Equal(0, len(msg3.NewContactFields()))
}

func (ts *BackendTestSuite) TestCheckMsgExists() {
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	// check with invalid message id
	err := checkMsgExists(ts.b, ts.b.NewMsgStatusForID(knChannel, courier.NewMsgID(-1), courier.MsgStatusValue("S")))
	ts.Equal(err, courier.ErrMsgNotFound)

	// check with valid message id
	err = checkMsgExists(ts.b, ts.b.NewMsgStatusForID(knChannel, courier.NewMsgID(10000), courier.MsgStatusValue("S")))
	ts.Nil(err)

	// only outgoing messages are matched
	err = checkMsgExists(ts.b, ts.b.NewMsgStatusForID(knChannel, courier.NewMsgID(10002), courier.MsgStatusValue("S")))
	ts.Equal(err, courier.ErrMsgNotFound)

	// check with invalid external id
	err = checkMsgExists(ts.b, ts.b.NewMsgStatusForExternalID(knChannel, "ext-invalid", courier.MsgStatusValue("S")))
	ts.Equal(err, courier.ErrMsgNotFound)

	// only outgoing messages are matched
	err = checkMsgExists(ts.b, ts.b.NewMsgStatusForExternalID(knChannel, "ext2", courier.MsgStatusValue("S")))
	ts.Equal(err, courier.ErrMsgNotFound)

	// check with valid external id
	status := ts.b.NewMsgStatusForExternalID(knChannel, "ext1", courier.MsgStatusValue("S"))
	err = checkMsgExists(ts.b, status)
	ts.Nil(err)
}

func (ts *BackendTestSuite) TestContactForURN() {

	db := sqlx.MustConnect("postgres", "postgres://courier:courier@"+envOr("POSTGRES_HOST", "localhost")+":5432/courier_test?sslmode=disable")
	db.MustExec(`
	INSERT INTO public.channels_channel
(is_active, created_on, modified_on, "uuid", channel_type, "name", schemes, address, country, config, "role", org_id)
VALUES(true, '2025-03-25 16:37:05.397', '2025-03-25 16:37:05.397', 'a863af77-9aaf-4845-9f95-af9288e6cb31', 'WAC', NULL, '{whatsapp}', NULL, 'US', NULL, '', 1);
	`)

	whatsappCloudChannel := ts.getChannel("WAC", "a863af77-9aaf-4845-9f95-af9288e6cb31")
	urn, _ := urns.NewWhatsAppURN("5582999887766") // new urn with extra 9

	var countCttWpp int
	db.Get(&countCttWpp, `SELECT count(*) FROM contacts_contact as c, contacts_contacturn as u WHERE u.scheme = 'whatsapp' AND c.id = u.contact_id`)
	ts.Equal(0, countCttWpp)

	ctx := context.Background()

	// a new contact is created
	_, err := contactForURN(ctx, ts.b, whatsappCloudChannel.OrgID(), whatsappCloudChannel, urn, "", "")
	ts.NoError(err)

	db.Get(&countCttWpp, `SELECT count(*) FROM contacts_contact as c, contacts_contacturn as u WHERE u.scheme = 'whatsapp' AND c.id = u.contact_id`)
	ts.Equal(1, countCttWpp)

	urnVariation, _ := urns.NewWhatsAppURN("558299887766") // now using new variation without extra 9

	// no new contact is created here, only is getting the same previous contact
	_, err = contactForURN(ctx, ts.b, whatsappCloudChannel.OrgID(), whatsappCloudChannel, urnVariation, "", "")
	ts.NoError(err)

	db.Get(&countCttWpp, `SELECT count(*) FROM contacts_contact as c, contacts_contacturn as u WHERE u.scheme = 'whatsapp' AND c.id = u.contact_id`)
	ts.Equal(1, countCttWpp)
}

func (ts *BackendTestSuite) TestContact() {
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, _ := urns.NewTelURNForCountry("12065551518", "US")

	ctx := context.Background()
	now := time.Now()

	// create our new contact
	contact, err := contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urn, "", "Ryan Lewis")
	ts.NoError(err)

	now2 := time.Now()

	// load this contact again by URN, should be same contact, name unchanged
	contact2, err := contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urn, "", "Other Name")
	ts.NoError(err)

	ts.Equal(contact.UUID_, contact2.UUID_)
	ts.Equal(contact.ID_, contact2.ID_)
	ts.Equal(knChannel.OrgID(), contact2.OrgID_)
	ts.Equal(null.String("Ryan Lewis"), contact2.Name_)
	ts.True(contact2.ModifiedOn_.After(now))
	ts.True(contact2.CreatedOn_.After(now))
	ts.True(contact2.ModifiedOn_.Before(now2))
	ts.True(contact2.CreatedOn_.Before(now2))

	// load a contact by URN instead (this one is in our testdata)
	cURN, _ := urns.NewTelURNForCountry("+12067799192", "US")
	contact, err = contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, cURN, "", "")
	ts.NoError(err)
	ts.NotNil(contact)

	ts.Equal(null.String(""), contact.Name_)
	ts.Equal("a984069d-0008-4d8c-a772-b14a8a6acccc", contact.UUID_.String())

	// contact created without a name, then looked up with a name should get updated
	urnNoName, _ := urns.NewTelURNForCountry("12065551520", "US")
	contactNoName, err := contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urnNoName, "", "")
	ts.NoError(err)
	ts.Equal(null.String(""), contactNoName.Name_)

	contactUpdated, err := contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urnNoName, "", "New Push Name")
	ts.NoError(err)
	ts.Equal(contactNoName.ID_, contactUpdated.ID_)
	ts.Equal(null.String("New Push Name"), contactUpdated.Name_)

	// once name is set, it should not be overwritten by a different name
	contactNotOverwritten, err := contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urnNoName, "", "Another Name")
	ts.NoError(err)
	ts.Equal(contactNoName.ID_, contactNotOverwritten.ID_)
	ts.Equal(null.String("New Push Name"), contactNotOverwritten.Name_)

	urn, _ = urns.NewTelURNForCountry("12065551519", "US")

	// long name are truncated

	longName := "LongRandomNameHPGBRDjZvkz7y58jI2UPkio56IKGaMvaeDTvF74Q5SUkIHozFn1MLELfjX7vRrFto8YG2KPVaWzekgmFbkuxujIotFAgfhHqoHKW5c177FUtKf5YK9KbY8hp0x7PxIFY3MS5lMyMA5ELlqIgikThpr"
	contact3, err := contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urn, "", longName)
	ts.NoError(err)

	ts.Equal(null.String(longName[0:127]), contact3.Name_)

	// long name should also be truncated when updating an existing contact with empty name
	urnLongUpdate, _ := urns.NewTelURNForCountry("12065551521", "US")
	_, err = contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urnLongUpdate, "", "")
	ts.NoError(err)
	contactLongUpdate, err := contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urnLongUpdate, "", longName)
	ts.NoError(err)
	ts.Equal(null.String(longName[0:127]), contactLongUpdate.Name_)

}

func (ts *BackendTestSuite) TestContactRace() {
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, _ := urns.NewTelURNForCountry("12065551518", "US")

	urnSleep = true
	defer func() { urnSleep = false }()

	ctx := context.Background()

	// create our contact twice
	var contact1, contact2 *DBContact
	var err1, err2 error

	go func() {
		contact1, err1 = contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urn, "", "Ryan Lewis")
	}()
	go func() {
		contact2, err2 = contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urn, "", "Ryan Lewis")
	}()

	time.Sleep(time.Second)

	ts.NoError(err1)
	ts.NoError(err2)
	ts.Equal(contact1.ID_, contact2.ID_)
}

func (ts *BackendTestSuite) TestAddAndRemoveContactURN() {
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	ctx := context.Background()

	cURN, err := urns.NewTelURNForCountry("+12067799192", "US")
	ts.NoError(err)

	contact, err := contactForURN(ctx, ts.b, knChannel.OrgID_, knChannel, cURN, "", "")
	ts.NoError(err)
	ts.NotNil(contact)

	tx, err := ts.b.db.Beginx()
	ts.NoError(err)

	contactURNs, err := contactURNsForContact(tx, contact.ID_)
	ts.NoError(err)
	ts.Equal(len(contactURNs), 1)

	urn, _ := urns.NewTelURNForCountry("12065551518", "US")
	addedURN, err := ts.b.AddURNtoContact(ctx, knChannel, contact, urn)
	ts.NoError(err)
	ts.NotNil(addedURN)

	tx, err = ts.b.db.Beginx()
	ts.NoError(err)

	contactURNs, err = contactURNsForContact(tx, contact.ID_)
	ts.NoError(err)
	ts.Equal(len(contactURNs), 2)

	removedURN, err := ts.b.RemoveURNfromContact(ctx, knChannel, contact, urn)
	ts.NoError(err)
	ts.NotNil(removedURN)

	tx, err = ts.b.db.Beginx()
	ts.NoError(err)
	contactURNs, err = contactURNsForContact(tx, contact.ID_)
	ts.NoError(err)
	ts.Equal(len(contactURNs), 1)
}

func (ts *BackendTestSuite) TestReplaceWhatsAppBSUIDOnContact() {
	wacChannel := ts.getChannel("WAC", "a863af77-9aaf-4845-9f95-af9288e6cb31")
	ctx := context.Background()

	phoneURN, err := urns.NewWhatsAppURN("5678")
	ts.NoError(err)
	oldBSUID, err := urns.NewWhatsAppURN("US.13491208655302741918")
	ts.NoError(err)
	newBSUID, err := urns.NewWhatsAppURN("US.98765432100000000001")
	ts.NoError(err)

	contact, err := contactForURN(ctx, ts.b, wacChannel.OrgID_, wacChannel, phoneURN, "", "")
	ts.NoError(err)

	_, err = ts.b.AddURNtoContact(ctx, wacChannel, contact, oldBSUID)
	ts.NoError(err)

	_, err = ts.b.ReplaceWhatsAppBSUIDOnContact(ctx, wacChannel, contact, newBSUID)
	ts.NoError(err)

	tx, err := ts.b.db.Beginx()
	ts.NoError(err)

	contactURNs, err := contactURNsForContact(tx, contact.ID_)
	ts.NoError(err)
	ts.Equal(2, len(contactURNs))

	identities := make([]string, len(contactURNs))
	for i, contactURN := range contactURNs {
		identities[i] = contactURN.Identity
	}
	ts.Contains(identities, string(phoneURN.Identity()))
	ts.Contains(identities, string(newBSUID.Identity()))
	ts.NotContains(identities, string(oldBSUID.Identity()))
	ts.NoError(tx.Commit())
}

func (ts *BackendTestSuite) TestContactURN() {
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	twChannel := ts.getChannel("TW", "dbc126ed-66bc-4e28-b67b-81dc3327c96a")
	urn, _ := urns.NewTelURNForCountry("12065551515", "US")

	ctx := context.Background()

	contact, err := contactForURN(ctx, ts.b, knChannel.OrgID_, knChannel, urn, "", "")
	ts.NoError(err)

	tx, err := ts.b.db.Beginx()
	ts.NoError(err)

	contact, err = contactForURN(ctx, ts.b, twChannel.OrgID_, twChannel, urn, "chestnut", "")
	ts.NoError(err)

	contactURNs, err := contactURNsForContact(tx, contact.ID_)
	ts.NoError(err)
	ts.Equal(null.String("chestnut"), contactURNs[0].Auth)

	// now build a URN for our number with the kannel channel
	knURN, err := contactURNForURN(tx, knChannel, contact.ID_, urn, "sesame")
	ts.NoError(err)
	ts.NoError(tx.Commit())
	ts.Equal(knURN.OrgID, knChannel.OrgID_)
	ts.Equal(null.String("sesame"), knURN.Auth)

	tx, err = ts.b.db.Beginx()
	ts.NoError(err)

	// then with our twilio channel
	twURN, err := contactURNForURN(tx, twChannel, contact.ID_, urn, "")
	ts.NoError(err)
	ts.NoError(tx.Commit())

	// should be the same URN
	ts.Equal(knURN.ID, twURN.ID)

	// same contact
	ts.Equal(knURN.ContactID, twURN.ContactID)

	// and channel should be set to twitter
	ts.Equal(twURN.ChannelID, twChannel.ID())

	// auth should be unchanged
	ts.Equal(null.String("sesame"), twURN.Auth)

	tx, err = ts.b.db.Beginx()
	ts.NoError(err)

	// again with different auth
	twURN, err = contactURNForURN(tx, twChannel, contact.ID_, urn, "peanut")
	ts.NoError(err)
	ts.NoError(tx.Commit())
	ts.Equal(null.String("peanut"), twURN.Auth)

	// test that we don't use display when looking up URNs
	tgChannel := ts.getChannel("TG", "dbc126ed-66bc-4e28-b67b-81dc3327c98a")
	tgURN, _ := urns.NewTelegramURN(12345, "")

	tgContact, err := contactForURN(ctx, ts.b, tgChannel.OrgID_, tgChannel, tgURN, "", "")
	ts.NoError(err)

	tgURNDisplay, _ := urns.NewTelegramURN(12345, "Jane")
	displayContact, err := contactForURN(ctx, ts.b, tgChannel.OrgID_, tgChannel, tgURNDisplay, "", "")

	ts.Equal(tgContact.URNID_, displayContact.URNID_)
	ts.Equal(tgContact.ID_, displayContact.ID_)

	tx, err = ts.b.db.Beginx()
	ts.NoError(err)

	tgContactURN, err := contactURNForURN(tx, tgChannel, tgContact.ID_, tgURNDisplay, "")
	ts.NoError(err)
	ts.NoError(tx.Commit())
	ts.Equal(tgContact.URNID_, tgContactURN.ID)
	ts.Equal(null.String("Jane"), tgContactURN.Display)

	// try to create two contacts at the same time in goroutines, this tests our transaction rollbacks
	urn2, _ := urns.NewTelURNForCountry("12065551616", "US")
	var wait sync.WaitGroup
	var contact2, contact3 *DBContact
	wait.Add(2)
	go func() {
		var err2 error
		contact2, err2 = contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urn2, "", "")
		ts.NoError(err2)
		wait.Done()
	}()
	go func() {
		var err3 error
		contact3, err3 = contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urn2, "", "")
		ts.NoError(err3)
		wait.Done()
	}()
	wait.Wait()
	ts.NotNil(contact2)
	ts.NotNil(contact3)
	ts.Equal(contact2.ID_, contact3.ID_)
	ts.Equal(contact2.URNID_, contact3.URNID_)
}

func (ts *BackendTestSuite) TestContactURNPriority() {
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	twChannel := ts.getChannel("TW", "dbc126ed-66bc-4e28-b67b-81dc3327c96a")
	knURN, _ := urns.NewTelURNForCountry("12065551111", "US")
	twURN, _ := urns.NewTelURNForCountry("12065552222", "US")

	ctx := context.Background()

	knContact, err := contactForURN(ctx, ts.b, knChannel.OrgID_, knChannel, knURN, "", "")
	ts.NoError(err)

	tx, err := ts.b.db.Beginx()
	ts.NoError(err)

	_, err = contactURNForURN(tx, twChannel, knContact.ID_, twURN, "")
	ts.NoError(err)
	ts.NoError(tx.Commit())

	// ok, now looking up our contact should reset our URNs and their affinity..
	// TwitterURN should be first all all URNs should now use Twitter channel
	twContact, err := contactForURN(ctx, ts.b, twChannel.OrgID_, twChannel, twURN, "", "")
	ts.NoError(err)

	ts.Equal(twContact.ID_, knContact.ID_)

	// get all the URNs for this contact
	tx, err = ts.b.db.Beginx()
	ts.NoError(err)

	urns, err := contactURNsForContact(tx, twContact.ID_)
	ts.NoError(err)
	ts.NoError(tx.Commit())

	ts.Equal("tel:+12065552222", urns[0].Identity)
	ts.Equal(twChannel.ID(), urns[0].ChannelID)

	ts.Equal("tel:+12065551111", urns[1].Identity)
	ts.Equal(twChannel.ID(), urns[1].ChannelID)
}

func (ts *BackendTestSuite) TestMsgStatus() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	now := time.Now().In(time.UTC)
	time.Sleep(2 * time.Millisecond)

	// put test message back into queued state
	ts.b.db.MustExec(`UPDATE msgs_msg SET status = 'Q', sent_on = NULL WHERE id = $1`, 10001)

	// update to WIRED using id and provide new external ID
	status := ts.b.NewMsgStatusForID(channel, courier.NewMsgID(10001), courier.MsgWired)
	status.SetExternalID("ext0")
	err := ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m := readMsgFromDB(ts.b, courier.NewMsgID(10001))
	ts.Equal(courier.MsgWired, m.Status_)
	ts.Equal(null.String("ext0"), m.ExternalID_)
	ts.True(m.ModifiedOn_.After(now))
	ts.True(m.SentOn_.After(now))

	sentOn := *m.SentOn_

	// update to SENT using id
	status = ts.b.NewMsgStatusForID(channel, courier.NewMsgID(10001), courier.MsgSent)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10001))
	ts.Equal(courier.MsgSent, m.Status_)
	ts.Equal(null.String("ext0"), m.ExternalID_) // no change
	ts.True(m.ModifiedOn_.After(now))
	ts.True(m.SentOn_.Equal(sentOn)) // no change

	// update to DELIVERED using id
	status = ts.b.NewMsgStatusForID(channel, courier.NewMsgID(10001), courier.MsgDelivered)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10001))
	ts.Equal(m.Status_, courier.MsgDelivered)
	ts.True(m.ModifiedOn_.After(now))
	ts.True(m.SentOn_.Equal(sentOn)) // no change

	// update to READ using id
	status = ts.b.NewMsgStatusForID(channel, courier.NewMsgID(10001), courier.MsgRead)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10001))
	ts.Equal(m.Status_, courier.MsgRead)
	ts.True(m.ModifiedOn_.After(now))
	ts.True(m.SentOn_.Equal(sentOn)) // no change

	// no change for incoming messages
	status = ts.b.NewMsgStatusForID(channel, courier.NewMsgID(10002), courier.MsgSent)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10002))
	ts.Equal(courier.MsgPending, m.Status_)
	ts.Equal(m.ExternalID_, null.String("ext2"))

	// update to FAILED using external id
	status = ts.b.NewMsgStatusForExternalID(channel, "ext1", courier.MsgFailed)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10000))
	ts.Equal(courier.MsgFailed, m.Status_)
	ts.True(m.ModifiedOn_.After(now))
	ts.Nil(m.SentOn_)

	now = time.Now().In(time.UTC)
	time.Sleep(2 * time.Millisecond)

	// update to WIRED using external id
	status = ts.b.NewMsgStatusForExternalID(channel, "ext1", courier.MsgWired)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10000))
	ts.Equal(courier.MsgWired, m.Status_)
	ts.True(m.ModifiedOn_.After(now))
	ts.True(m.SentOn_.After(now))

	sentOn = *m.SentOn_

	// update to SENT using external id
	status = ts.b.NewMsgStatusForExternalID(channel, "ext1", courier.MsgSent)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10000))
	ts.Equal(courier.MsgSent, m.Status_)
	ts.True(m.ModifiedOn_.After(now))
	ts.True(m.SentOn_.Equal(sentOn)) // no change

	// no such external id for outgoing message
	status = ts.b.NewMsgStatusForExternalID(channel, "ext2", courier.MsgSent)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.Error(err)

	// no such external id
	status = ts.b.NewMsgStatusForExternalID(channel, "ext3", courier.MsgSent)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.Error(err)

	// reset our status to sent
	status = ts.b.NewMsgStatusForExternalID(channel, "ext1", courier.MsgSent)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	// error our msg
	now = time.Now().In(time.UTC)
	time.Sleep(2 * time.Millisecond)
	status = ts.b.NewMsgStatusForExternalID(channel, "ext1", courier.MsgErrored)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10000))
	ts.Equal(m.Status_, courier.MsgErrored)
	ts.Equal(m.ErrorCount_, 1)
	ts.True(m.ModifiedOn_.After(now))
	ts.True(m.NextAttempt_.After(now))

	// second go
	status = ts.b.NewMsgStatusForExternalID(channel, "ext1", courier.MsgErrored)
	err = ts.b.WriteMsgStatus(ctx, status)
	ts.NoError(err)
	time.Sleep(time.Second)

	m = readMsgFromDB(ts.b, courier.NewMsgID(10000))
	ts.Equal(m.Status_, courier.MsgErrored)
	ts.Equal(m.ErrorCount_, 2)

	// third go
	status = ts.b.NewMsgStatusForExternalID(channel, "ext1", courier.MsgErrored)
	err = ts.b.WriteMsgStatus(ctx, status)
	time.Sleep(time.Second)

	ts.NoError(err)
	m = readMsgFromDB(ts.b, courier.NewMsgID(10000))
	ts.Equal(m.Status_, courier.MsgFailed)
	ts.Equal(m.ErrorCount_, 3)

	ts.b.db.MustExec(`UPDATE msgs_msg SET status = 'Q', failed_reason = NULL WHERE id = $1`, 10001)
	var prevErrorCount int
	ts.NoError(ts.b.db.Get(&prevErrorCount, `SELECT error_count FROM msgs_msg WHERE id = 10001`))
	status = ts.b.NewMsgStatusForID(channel, courier.NewMsgID(10001), courier.MsgFailed)
	status.SetFailedReason("H")
	ts.NoError(ts.b.WriteMsgStatus(ctx, status))
	time.Sleep(time.Second)
	var failedReason sql.NullString
	var errorCount int
	ts.NoError(ts.b.db.QueryRow(`SELECT failed_reason, error_count FROM msgs_msg WHERE id = 10001`).Scan(&failedReason, &errorCount))
	ts.True(failedReason.Valid)
	ts.Equal("H", failedReason.String)
	ts.Equal(prevErrorCount, errorCount)
	status = ts.b.NewMsgStatusForID(channel, courier.NewMsgID(10001), courier.MsgWired)
	ts.NoError(ts.b.WriteMsgStatus(ctx, status))
	time.Sleep(time.Second)
	ts.NoError(ts.b.db.QueryRow(`SELECT failed_reason FROM msgs_msg WHERE id = 10001`).Scan(&failedReason))
	ts.True(failedReason.Valid)
	ts.Equal("H", failedReason.String)

	// update URN when the new doesn't exist
	tx, _ := ts.b.db.BeginTxx(ctx, nil)
	oldURN, _ := urns.NewWhatsAppURN("55988776655")
	_ = insertContactURN(tx, newDBContactURN(channel.OrgID_, channel.ID_, NilContactID, oldURN, ""))

	ts.NoError(tx.Commit())

	newURN, _ := urns.NewWhatsAppURN("5588776655")
	status = ts.b.NewMsgStatusForID(channel, courier.MsgID(10000), courier.MsgSent)
	status.SetUpdatedURN(oldURN, newURN)

	ts.NoError(ts.b.WriteMsgStatus(ctx, status))

	tx, _ = ts.b.db.BeginTxx(ctx, nil)
	contactURN, err := selectContactURN(tx, channel.OrgID_, newURN)

	ts.NoError(err)
	ts.Equal(contactURN.Identity, newURN.Identity().String())
	ts.NoError(tx.Commit())

	// new URN already exits but don't have an associated contact
	oldURN, _ = urns.NewWhatsAppURN("55999887766")
	newURN, _ = urns.NewWhatsAppURN("5599887766")
	tx, _ = ts.b.db.BeginTxx(ctx, nil)
	contact, _ := contactForURN(ctx, ts.b, channel.OrgID_, channel, oldURN, "", "")
	_ = insertContactURN(tx, newDBContactURN(channel.OrgID_, channel.ID_, NilContactID, newURN, ""))

	ts.NoError(tx.Commit())

	status = ts.b.NewMsgStatusForID(channel, courier.MsgID(10007), courier.MsgSent)
	status.SetUpdatedURN(oldURN, newURN)

	ts.NoError(ts.b.WriteMsgStatus(ctx, status))

	tx, _ = ts.b.db.BeginTxx(ctx, nil)
	newContactURN, _ := selectContactURN(tx, channel.OrgID_, newURN)
	oldContactURN, _ := selectContactURN(tx, channel.OrgID_, oldURN)

	ts.Equal(newContactURN.ContactID, contact.ID_)
	ts.Equal(oldContactURN.ContactID, NilContactID)
	ts.NoError(tx.Commit())

	// new URN already exits and have an associated contact
	oldURN, _ = urns.NewWhatsAppURN("55988776655")
	newURN, _ = urns.NewWhatsAppURN("5588776655")
	tx, _ = ts.b.db.BeginTxx(ctx, nil)
	_, _ = contactForURN(ctx, ts.b, channel.OrgID_, channel, oldURN, "", "")
	otherContact, _ := contactForURN(ctx, ts.b, channel.OrgID_, channel, newURN, "", "")

	ts.NoError(tx.Commit())

	status = ts.b.NewMsgStatusForID(channel, courier.MsgID(10007), courier.MsgSent)
	status.SetUpdatedURN(oldURN, newURN)

	ts.NoError(ts.b.WriteMsgStatus(ctx, status))

	tx, _ = ts.b.db.BeginTxx(ctx, nil)
	oldContactURN, _ = selectContactURN(tx, channel.OrgID_, oldURN)
	newContactURN, _ = selectContactURN(tx, channel.OrgID_, newURN)

	ts.Equal(oldContactURN.ContactID, NilContactID)
	ts.Equal(newContactURN.ContactID, otherContact.ID_)
	ts.NoError(tx.Commit())
}

func (ts *BackendTestSuite) TestStatusMetadataReturning() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	expectedMetadata := `{"templating":{"template":{"name":"hi","uuid":"abc","category":"MARKETING"}}}`

	// seed metadata on the existing test message (id 10000, external_id ext1)
	_, err := ts.b.db.ExecContext(ctx, `UPDATE msgs_msg SET metadata = $1 WHERE id = 10000`, expectedMetadata)
	ts.NoError(err)

	// hit the external-id path so the new RETURNING clause runs
	status := ts.b.NewMsgStatusForExternalID(channel, "ext1", courier.MsgDelivered)
	ts.NoError(ts.b.WriteMsgStatus(ctx, status))

	ts.JSONEq(expectedMetadata, string(status.Metadata()))

	// id-path statuses should still work and leave Metadata nil (no RETURNING change there)
	statusByID := ts.b.NewMsgStatusForID(channel, courier.NewMsgID(10000), courier.MsgRead)
	ts.NoError(ts.b.WriteMsgStatus(ctx, statusByID))
	ts.Nil(statusByID.Metadata())
}

// TestLookupMsgByExternalIDWithProductionSchema reproduces the production
// column types and NULL patterns from msgs_msg in Mailroom, which differ from
// our test schema: uuid is the native uuid type (not varchar), and several
// columns (high_priority, modified_on, queued_on, channel_id, contact_urn_id)
// are nullable. This test guarantees the email reply-in-thread lookup is
// resilient to the real production schema; without it the unit tests pass
// while production silently fails the scan and degrades thread metadata.
func (ts *BackendTestSuite) TestLookupMsgByExternalIDWithProductionSchema() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	// promote uuid column to the native uuid type used by Django's UUIDField
	_, err := ts.b.db.ExecContext(ctx, `ALTER TABLE msgs_msg ALTER COLUMN uuid TYPE uuid USING uuid::uuid`)
	ts.Require().NoError(err, "failed to migrate uuid column to native type")
	defer func() {
		// restore the test schema so subsequent tests see the original type
		_, _ = ts.b.db.ExecContext(ctx, `ALTER TABLE msgs_msg ALTER COLUMN uuid TYPE character varying(36) USING uuid::text`)
	}()

	expectedMetadata := `{"email":{"in_reply_to":"<5b9b0e83-78ca-41de-b04b-517a3328d23d@gmail.com>","references":["<5b9b0e83-78ca-41de-b04b-517a3328d23d@gmail.com>"],"subject":"Re: say anything"}}`

	cases := []struct {
		name       string
		uuid       string
		externalID string
		extraSQL   string // additional SET fragment applied after the INSERT
	}{
		{
			name:       "all_fields_populated",
			uuid:       "a984069d-0008-4d8c-a772-b14a8a6acc01",
			externalID: "<905446112.6374467.1780007334110@mail.yahoo.com>",
		},
		{
			name:       "null_queued_on",
			uuid:       "a984069d-0008-4d8c-a772-b14a8a6acc02",
			externalID: "<a2@mail.yahoo.com>",
			extraSQL:   "queued_on = NULL",
		},
		{
			name:       "null_sent_on",
			uuid:       "a984069d-0008-4d8c-a772-b14a8a6acc03",
			externalID: "<a3@mail.yahoo.com>",
			extraSQL:   "sent_on = NULL",
		},
		{
			name:       "null_modified_on",
			uuid:       "a984069d-0008-4d8c-a772-b14a8a6acc04",
			externalID: "<a4@mail.yahoo.com>",
			extraSQL:   "modified_on = NULL",
		},
		{
			name:       "null_high_priority",
			uuid:       "a984069d-0008-4d8c-a772-b14a8a6acc05",
			externalID: "<a5@mail.yahoo.com>",
			extraSQL:   "high_priority = NULL",
		},
		{
			name:       "null_attachments",
			uuid:       "a984069d-0008-4d8c-a772-b14a8a6acc06",
			externalID: "<a6@mail.yahoo.com>",
			extraSQL:   "attachments = NULL",
		},
	}

	for _, tc := range cases {
		ts.Run(tc.name, func() {
			_, err := ts.b.db.ExecContext(ctx, `
				INSERT INTO msgs_msg (
					uuid, text, high_priority, created_on, modified_on, sent_on, queued_on,
					direction, status, visibility, msg_count, error_count, next_attempt,
					external_id, channel_id, contact_id, contact_urn_id, org_id, metadata
				) VALUES (
					$1, 'parent body', true, now(), now(), now(), now(),
					'I', 'H', 'V', 1, 0, now(),
					$2, $3, 100, 1000, 1, $4
				)`,
				tc.uuid, tc.externalID, channel.ID(), expectedMetadata,
			)
			ts.Require().NoError(err, "failed to seed parent message")

			if tc.extraSQL != "" {
				_, err = ts.b.db.ExecContext(ctx, fmt.Sprintf(`UPDATE msgs_msg SET %s WHERE uuid::text = $1`, tc.extraSQL), tc.uuid)
				ts.Require().NoError(err, "failed to apply nullable column override")
			}

			msg, err := ts.b.LookupMsgByExternalID(ctx, channel, tc.externalID)
			ts.NoError(err, "LookupMsgByExternalID should not error against production-like schema")
			if !ts.NotNil(msg, "msg should be returned") {
				return
			}
			ts.Equal(tc.externalID, msg.ExternalID())
			ts.JSONEq(expectedMetadata, string(msg.Metadata()), "metadata should round-trip unchanged")
		})
	}
}

func (ts *BackendTestSuite) TestLookupContactURNByExternalID() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	ts.b.db.MustExec(`
		INSERT INTO contacts_contact(id, is_active, status, created_on, modified_on, uuid, ticket_count, created_by_id, modified_by_id, org_id)
		VALUES(503, TRUE, 'A', NOW(), NOW(), 'a984069d-0008-4d8c-a772-b14a8a6ac503', 0, 1, 1, 1)
	`)
	ts.b.db.MustExec(`
		INSERT INTO contacts_contacturn(id, identity, path, scheme, priority, channel_id, contact_id, org_id)
		VALUES(5003, 'mailto:fulano123@gmail.com', 'fulano123@gmail.com', 'mailto', 50, $1, 503, 1)
	`, channel.ID())
	ts.b.db.MustExec(`
		INSERT INTO msgs_msg (
			uuid, text, high_priority, created_on, modified_on, sent_on, queued_on,
			direction, status, visibility, msg_count, error_count, next_attempt,
			external_id, channel_id, contact_id, contact_urn_id, org_id
		) VALUES (
			'a984069d-0008-4d8c-a772-b14a8a6acc03', 'outbound', true, now(), now(), now(), now(),
			'O', 'S', 'V', 1, 0, now(),
			'<agent-legacy@ourdomain.com>', $1, 503, 5003, 1
		)`, channel.ID())

	urn, err := ts.b.LookupContactURNByExternalID(ctx, channel, "<agent-legacy@ourdomain.com>")
	ts.NoError(err)
	ts.Equal("mailto:fulano123@gmail.com", string(urn))

	missing, err := ts.b.LookupContactURNByExternalID(ctx, channel, "<missing@ourdomain.com>")
	ts.NoError(err)
	ts.Equal(urns.NilURN, missing)
}

// TestLookupLastMsgByContactURN reads the latest visible row even when
// external_id is NULL. LookupLastMsgWithExternalID must keep ignoring that row.
func (ts *BackendTestSuite) TestLookupLastMsgByContactURN() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	ts.b.db.MustExec(`
		INSERT INTO contacts_contact(id, is_active, status, created_on, modified_on, uuid, ticket_count, created_by_id, modified_by_id, org_id)
		VALUES(504, TRUE, 'A', NOW(), NOW(), 'a984069d-0008-4d8c-a772-b14a8a6ac504', 0, 1, 1, 1)
	`)
	ts.b.db.MustExec(`
		INSERT INTO contacts_contacturn(id, identity, path, scheme, priority, channel_id, contact_id, org_id)
		VALUES(5004, 'mailto:cc-latest-empty-ext@example.com', 'cc-latest-empty-ext@example.com', 'mailto', 50, $1, 504, 1)
	`, channel.ID())

	expectedMetadata := `{"email":{"subject":"Pedido","cc":["fulano_de_tal@email.com"]}}`
	ts.b.db.MustExec(`
		INSERT INTO msgs_msg (
			uuid, text, high_priority, created_on, modified_on, sent_on, queued_on,
			direction, status, visibility, msg_count, error_count, next_attempt,
			external_id, channel_id, contact_id, contact_urn_id, org_id, metadata
		) VALUES (
			'a984069d-0008-4d8c-a772-b14a8a6acc04', 'cc snapshot', true, now(), now(), now(), now(),
			'I', 'H', 'V', 1, 0, now(),
			NULL, $1, 504, 5004, 1, $2
		)`, channel.ID(), expectedMetadata)

	urn, err := urns.NewURNFromParts(urns.EmailScheme, "cc-latest-empty-ext@example.com", "", "")
	ts.Require().NoError(err)

	msg, err := ts.b.LookupLastMsgByContactURN(ctx, channel, urn)
	ts.NoError(err)
	if !ts.NotNil(msg) {
		return
	}
	ts.JSONEq(expectedMetadata, string(msg.Metadata()))
	ts.Equal("", msg.ExternalID())

	_, err = ts.b.LookupLastMsgWithExternalID(ctx, channel, urn)
	ts.ErrorIs(err, sql.ErrNoRows)

	missingURN, err := urns.NewURNFromParts(urns.EmailScheme, "cc-latest-missing@example.com", "", "")
	ts.Require().NoError(err)
	_, err = ts.b.LookupLastMsgByContactURN(ctx, channel, missingURN)
	ts.ErrorIs(err, courier.ErrMsgNotFound)
}

// TestLookupLastMsgByContactURNSkipsQueuedOutbound reproduces step 2 of the
// email copy flow in the real schema. Mailroom writes the agent reply to
// msgs_msg (status Q, no email metadata) before courier sends it, so that row
// is the newest on the URN. A reply the agent could not deliver (status F)
// has no metadata either. Neither may hide the copy list stored on the
// inbound message.
func (ts *BackendTestSuite) TestLookupLastMsgByContactURNSkipsQueuedOutbound() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	ts.b.db.MustExec(`
		INSERT INTO contacts_contact(id, is_active, status, created_on, modified_on, uuid, ticket_count, created_by_id, modified_by_id, org_id)
		VALUES(505, TRUE, 'A', NOW(), NOW(), 'a984069d-0008-4d8c-a772-b14a8a6ac505', 0, 1, 1, 1)
	`)
	ts.b.db.MustExec(`
		INSERT INTO contacts_contacturn(id, identity, path, scheme, priority, channel_id, contact_id, org_id)
		VALUES(5005, 'mailto:ana+wt-0123abcd@cliente.com', 'ana+wt-0123abcd@cliente.com', 'mailto', 50, $1, 505, 1)
	`, channel.ID())

	insert := func(uuid, direction, status string, metadata interface{}) {
		ts.b.db.MustExec(`
			INSERT INTO msgs_msg (
				uuid, text, high_priority, created_on, modified_on, queued_on,
				direction, status, visibility, msg_count, error_count, next_attempt,
				channel_id, contact_id, contact_urn_id, org_id, metadata
			) VALUES (
				$1, 'texto', true, now(), now(), now(),
				$2, $3, 'V', 1, 0, now(),
				$4, 505, 5005, 1, $5
			)`, uuid, direction, status, channel.ID(), metadata)
	}

	cc := `{"email":{"subject":"Pedido","cc":["fulano@x.com","outro@y.com"]}}`
	// 1. Ana opens the thread with a copy list
	insert("b984069d-0008-4d8c-a772-b14a8a6ac001", "I", "H", cc)
	// 2. the agent reply, queued by mailroom and not sent yet
	insert("b984069d-0008-4d8c-a772-b14a8a6ac002", "O", "Q", nil)
	// 3. an earlier reply that failed for good
	insert("b984069d-0008-4d8c-a772-b14a8a6ac003", "O", "F", nil)

	urn, err := urns.NewURNFromParts(urns.EmailScheme, "ana+wt-0123abcd@cliente.com", "", "")
	ts.Require().NoError(err)

	msg, err := ts.b.LookupLastMsgByContactURN(ctx, channel, urn)
	ts.Require().NoError(err)
	ts.JSONEq(cc, string(msg.Metadata()))
}

// TestLookupLastMsgWithExternalIDWithTextMetadata reproduces the production
// failure where msgs_msg.metadata is text and sqlx Get cannot scan a string
// into *json.RawMessage — the exact error seen when resolveParentExternalID
// falls back to LookupLastMsgWithExternalID for email replies.
func (ts *BackendTestSuite) TestLookupLastMsgWithExternalIDWithTextMetadata() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	// 10002 is the highest-id visible msg with a non-empty external_id for URN 1000.
	// Seed uuid (NULL in testdata.sql) and text metadata like production.
	expectedMetadata := `{"email":{"subject":"Meu Produto","references":["<produto@example.com>"]}}`
	_, err := ts.b.db.ExecContext(ctx, `
		UPDATE msgs_msg
		SET metadata = $1, uuid = 'a984069d-0008-4d8c-a772-b14a8a6acc99'
		WHERE id = 10002`, expectedMetadata)
	ts.Require().NoError(err)

	urn, err := urns.NewURNFromParts(urns.TelScheme, "+12067799192", "", "")
	ts.Require().NoError(err)

	msg, err := ts.b.LookupLastMsgWithExternalID(ctx, channel, urn)
	ts.NoError(err, "LookupLastMsgWithExternalID must scan text metadata without error")
	if !ts.NotNil(msg) {
		return
	}
	ts.Equal("ext2", msg.ExternalID())
	ts.JSONEq(expectedMetadata, string(msg.Metadata()))

	// same scan path via id lookup
	_, err = ts.b.db.ExecContext(ctx, `
		UPDATE msgs_msg
		SET metadata = $1, uuid = 'a984069d-0008-4d8c-a772-b14a8a6acc98'
		WHERE id = 10000`, expectedMetadata)
	ts.Require().NoError(err)
	byID, err := ts.b.LookupMsgByID(ctx, courier.NewMsgID(10000))
	ts.NoError(err, "LookupMsgByID must scan text metadata without error")
	if ts.NotNil(byID) {
		ts.JSONEq(expectedMetadata, string(byID.Metadata()))
	}
}

func (ts *BackendTestSuite) TestIsEmailMailboxBlocked() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	// no contacts for this mailbox yet
	blocked, err := ts.b.IsEmailMailboxBlocked(ctx, channel, "spam@evil.com")
	ts.NoError(err)
	ts.False(blocked)

	// active (non-blocked) virtual contact must not block the mailbox
	ts.b.db.MustExec(`
		INSERT INTO contacts_contact(id, is_active, status, created_on, modified_on, uuid, ticket_count, created_by_id, modified_by_id, org_id)
		VALUES(501, TRUE, 'A', NOW(), NOW(), 'a984069d-0008-4d8c-a772-b14a8a6ac501', 0, 1, 1, 1)
	`)
	ts.b.db.MustExec(`
		INSERT INTO contacts_contacturn(id, identity, path, scheme, priority, channel_id, contact_id, org_id)
		VALUES(5001, 'mailto:spam+wt-aaaaaaaa@evil.com', 'spam+wt-aaaaaaaa@evil.com', 'mailto', 50, 10, 501, 1)
	`)
	blocked, err = ts.b.IsEmailMailboxBlocked(ctx, channel, "spam@evil.com")
	ts.NoError(err)
	ts.False(blocked)

	// blocked virtual contact should block the whole mailbox
	ts.b.db.MustExec(`UPDATE contacts_contact SET status = 'B' WHERE id = 501`)
	blocked, err = ts.b.IsEmailMailboxBlocked(ctx, channel, "spam@evil.com")
	ts.NoError(err)
	ts.True(blocked)

	// case-insensitive address
	blocked, err = ts.b.IsEmailMailboxBlocked(ctx, channel, "Spam@Evil.COM")
	ts.NoError(err)
	ts.True(blocked)

	// real plus-alias sibling must not be treated as a thread variant
	blocked, err = ts.b.IsEmailMailboxBlocked(ctx, channel, "spam+work@evil.com")
	ts.NoError(err)
	ts.False(blocked)

	// blocked exact (legacy) mailbox contact
	ts.b.db.MustExec(`
		INSERT INTO contacts_contact(id, is_active, status, created_on, modified_on, uuid, ticket_count, created_by_id, modified_by_id, org_id)
		VALUES(502, TRUE, 'B', NOW(), NOW(), 'a984069d-0008-4d8c-a772-b14a8a6ac502', 0, 1, 1, 1)
	`)
	ts.b.db.MustExec(`
		INSERT INTO contacts_contacturn(id, identity, path, scheme, priority, channel_id, contact_id, org_id)
		VALUES(5002, 'mailto:legacy@evil.com', 'legacy@evil.com', 'mailto', 50, 10, 502, 1)
	`)
	blocked, err = ts.b.IsEmailMailboxBlocked(ctx, channel, "legacy@evil.com")
	ts.NoError(err)
	ts.True(blocked)
}

func (ts *BackendTestSuite) TestContactLastSeenWithoutName() {
	ctx := context.Background()
	channel := ts.getChannel("TG", "dbc126ed-66bc-4e28-b67b-81dc3327c98a")

	urn, _ := urns.NewTelegramURN(1234567891, "test")
	msg := ts.b.NewIncomingMsg(channel, urn, "test")

	ts.b.WriteContactLastSeen(ctx, msg, time.Now())
	time.Sleep(2 * time.Second)

	contact, err := contactForURN(ctx, ts.b, channel.OrgID_, channel, urn, "", "")
	ts.NoError(err)
	ts.NotNil(contact.LastSeenOn_)
	ts.Equal(null.String(""), contact.Name_)
}

func (ts *BackendTestSuite) TestContactLastSeen() {
	ctx := context.Background()
	channel := ts.getChannel("TG", "dbc126ed-66bc-4e28-b67b-81dc3327c98a")

	// create a message with a contact to test with
	urn, _ := urns.NewTelURNForCountry("12065551616", channel.Country())

	msg := ts.b.NewIncomingMsg(channel, urn, "test")
	err := ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)

	// verify that the contact linked to the message does not have the last_seen_on updated
	contact, err := contactForURN(ctx, ts.b, channel.OrgID_, channel, urn, "", "")
	ts.NoError(err)
	ts.Nil(contact.LastSeenOn_)

	// have to round to microseconds because postgres can't store nanos
	now := time.Now().Round(time.Microsecond)

	err = ts.b.WriteContactLastSeen(ctx, msg, now)
	ts.NoError(err)
	time.Sleep(2 * time.Second)

	// check that the contact last seen is written
	contact, err = contactForURN(ctx, ts.b, channel.OrgID_, channel, urn, "", "")
	ts.NoError(err)
	ts.NotNil(contact.LastSeenOn_)
	ts.Equal(now.UTC(), contact.LastSeenOn_.UTC())
}

func (ts *BackendTestSuite) TestHealth() {
	// all should be well in test land
	ts.Equal(ts.b.Health(), "")
}

func (ts *BackendTestSuite) TestDupes() {
	r := ts.b.redisPool.Get()
	defer r.Close()

	ctx := context.Background()
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, _ := urns.NewTelURNForCountry("12065551215", knChannel.Country())

	msg := ts.b.NewIncomingMsg(knChannel, urn, "ping").(*DBMsg)
	err := ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)

	// grab our UUID
	uuid1 := msg.UUID().String()

	// trying again should lead to same UUID
	msg = ts.b.NewIncomingMsg(knChannel, urn, "ping").(*DBMsg)
	err = ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)

	ts.Equal(uuid1, msg.UUID().String())

	// different message should change that
	msg = ts.b.NewIncomingMsg(knChannel, urn, "test").(*DBMsg)
	err = ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)

	ts.NotEqual(uuid1, msg.UUID().String())
	uuid2 := msg.UUID().String()

	// an outgoing message should clear things
	dbMsg := readMsgFromDB(ts.b, courier.NewMsgID(10000))
	dbMsg.URN_ = urn
	dbMsg.channel = knChannel
	dbMsg.ChannelUUID_ = knChannel.UUID()
	dbMsg.Text_ = "test"

	msgJSON, err := json.Marshal([]interface{}{dbMsg})
	ts.NoError(err)

	err = queue.PushOntoQueue(r, msgQueueName, "dbc126ed-66bc-4e28-b67b-81dc3327c95d", 10, string(msgJSON), queue.HighPriority)
	ts.NoError(err)

	_, err = ts.b.PopNextOutgoingMsg(ctx)
	ts.NoError(err)

	msg = ts.b.NewIncomingMsg(knChannel, urn, "test").(*DBMsg)
	err = ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)

	ts.NotEqual(uuid2, msg.UUID().String())
}

func (ts *BackendTestSuite) TestExternalIDDupes() {
	r := ts.b.redisPool.Get()
	defer r.Close()

	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, _ := urns.NewTelURNForCountry("12065551215", knChannel.Country())

	msg := newMsg(MsgIncoming, knChannel, urn, "ping")

	var checkedMsg = ts.b.CheckExternalIDSeen(msg)
	m := checkedMsg.(*DBMsg)
	ts.False(m.alreadyWritten)

	ts.b.WriteExternalIDSeen(msg)

	checkedMsg = ts.b.CheckExternalIDSeen(msg)
	m2 := checkedMsg.(*DBMsg)
	ts.True(m2.alreadyWritten)
}

func (ts *BackendTestSuite) TestLoop() {
	ctx := context.Background()
	dbMsg := readMsgFromDB(ts.b, courier.NewMsgID(10000))

	dbMsg.ResponseToID_ = courier.MsgID(5)

	loop, err := ts.b.IsMsgLoop(ctx, dbMsg)
	ts.NoError(err)
	ts.False(loop)

	// call it 18 times more, no loop still
	for i := 0; i < 18; i++ {
		loop, err = ts.b.IsMsgLoop(ctx, dbMsg)
		ts.NoError(err)
		ts.False(loop)
	}

	// last one should make us a loop
	loop, err = ts.b.IsMsgLoop(ctx, dbMsg)
	ts.NoError(err)
	ts.True(loop)

	// make sure this keeps working even in hundreds of loops
	for i := 0; i < 100; i++ {
		loop, err = ts.b.IsMsgLoop(ctx, dbMsg)
		ts.NoError(err)
		ts.True(loop)
	}
}

func (ts *BackendTestSuite) TestStatus() {
	// our health should just contain the header
	ts.True(strings.Contains(ts.b.Status(), "Channel"), ts.b.Status())

	// add a message to our queue
	r := ts.b.redisPool.Get()
	defer r.Close()

	dbMsg := readMsgFromDB(ts.b, courier.NewMsgID(10000))
	dbMsg.ChannelUUID_, _ = courier.NewChannelUUID("dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	ts.NotNil(dbMsg)

	// serialize our message
	msgJSON, err := json.Marshal([]interface{}{dbMsg})
	ts.NoError(err)

	err = queue.PushOntoQueue(r, msgQueueName, "dbc126ed-66bc-4e28-b67b-81dc3327c95d", 10, string(msgJSON), queue.HighPriority)
	ts.NoError(err)

	// status should now contain that channel
	ts.True(strings.Contains(ts.b.Status(), "1           0         0    10     KN   dbc126ed-66bc-4e28-b67b-81dc3327c95d"), ts.b.Status())
}

func (ts *BackendTestSuite) TestOutgoingQueue() {
	// add one of our outgoing messages to the queue
	ctx := context.Background()
	r := ts.b.redisPool.Get()
	defer r.Close()

	dbMsg := readMsgFromDB(ts.b, courier.NewMsgID(10000))
	dbMsg.ChannelUUID_, _ = courier.NewChannelUUID("dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	ts.NotNil(dbMsg)

	var err error

	msgStrJSON := `[{"org_id":1,"id":10000,"uuid":"00000000-0000-0000-0000-000000000000","direction":"O","status":"F","visibility":"V","high_priority":true,"urn":"","urn_auth":"","text":"test message","attachments":null,"external_id":"ext1","response_to_id":null,"response_to_external_id":"","metadata":"{\"ticketer_id\":1, \"chats_msg_uuid\":\"adc67dda-314b-427a-b6c7-0cc8c2d89867\"}","channel_id":10,"contact_id":100,"contact_urn_id":1000,"msg_count":1,"error_count":3,"channel_uuid":"dbc126ed-66bc-4e28-b67b-81dc3327c95d","contact_name":"","next_attempt":"2024-11-06T20:45:31.123208Z","created_on":"2024-11-06T20:30:14.898168Z","modified_on":"2024-11-06T20:30:31.122974Z","queued_on":"2024-11-06T20:30:14.898168Z","sent_on":null}]`

	err = queue.PushOntoQueue(r, msgQueueName, "dbc126ed-66bc-4e28-b67b-81dc3327c95d", 10, msgStrJSON, queue.HighPriority)
	ts.NoError(err)

	// pop a message off our queue
	msg, err := ts.b.PopNextOutgoingMsg(ctx)
	ts.NoError(err)
	ts.NotNil(msg)

	// make sure it is the message we just added
	ts.Equal(dbMsg.ID(), msg.ID())

	// and that it has the appropriate text
	ts.Equal(msg.Text(), "test message")

	// mark this message as dealt with
	ts.b.MarkOutgoingMsgComplete(ctx, msg, ts.b.NewMsgStatusForID(msg.Channel(), msg.ID(), courier.MsgWired))

	// this message should now be marked as sent
	sent, err := ts.b.WasMsgSent(ctx, msg.ID())
	ts.NoError(err)
	ts.True(sent)

	// pop another message off, shouldn't get anything
	msg2, err := ts.b.PopNextOutgoingMsg(ctx)
	ts.Nil(msg2)
	ts.Nil(err)

	// checking another message should show unsent
	msg3 := readMsgFromDB(ts.b, courier.NewMsgID(10001))
	sent, err = ts.b.WasMsgSent(ctx, msg3.ID())
	ts.NoError(err)
	ts.False(sent)

	// write an error for our original message
	err = ts.b.WriteMsgStatus(ctx, ts.b.NewMsgStatusForID(msg.Channel(), msg.ID(), courier.MsgErrored))
	ts.NoError(err)

	// message should no longer be considered sent
	sent, err = ts.b.WasMsgSent(ctx, msg.ID())
	ts.NoError(err)
	ts.False(sent)
}

func (ts *BackendTestSuite) TestChannel() {
	noAddress := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c99a")
	ts.Equal("US", noAddress.Country())
	ts.Equal(courier.NilChannelAddress, noAddress.ChannelAddress())

	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	ts.Equal("2500", knChannel.Address())
	ts.Equal(courier.ChannelAddress("2500"), knChannel.ChannelAddress())
	ts.Equal("RW", knChannel.Country())
	ts.Equal([]courier.ChannelRole{courier.ChannelRoleSend, courier.ChannelRoleReceive}, knChannel.Roles())
	ts.True(knChannel.HasRole(courier.ChannelRoleSend))
	ts.True(knChannel.HasRole(courier.ChannelRoleReceive))
	ts.False(knChannel.HasRole(courier.ChannelRoleCall))
	ts.False(knChannel.HasRole(courier.ChannelRoleAnswer))

	// assert our config values
	val := knChannel.ConfigForKey("use_national", false)
	boolVal, isBool := val.(bool)
	ts.True(isBool)
	ts.True(boolVal)

	val = knChannel.ConfigForKey("encoding", "default")
	ts.Equal("smart", val)

	val = knChannel.StringConfigForKey("encoding", "default")
	ts.Equal("smart", val)

	val = knChannel.StringConfigForKey("encoding_missing", "default")
	ts.Equal("default", val)

	val = knChannel.IntConfigForKey("max_length_int", -1)
	ts.Equal(320, val)

	val = knChannel.IntConfigForKey("max_length_str", -1)
	ts.Equal(320, val)

	val = knChannel.IntConfigForKey("max_length_missing", -1)
	ts.Equal(-1, val)

	// missing value
	val = knChannel.ConfigForKey("missing", "missingValue")
	ts.Equal("missingValue", val)

	// try an org config
	val = knChannel.OrgConfigForKey("CHATBASE_API_KEY", nil)
	ts.Equal("cak", val)

	// and a missing value
	val = knChannel.OrgConfigForKey("missing", "missingValue")
	ts.Equal("missingValue", val)

	exChannel := ts.getChannel("EX", "dbc126ed-66bc-4e28-b67b-81dc3327100a")
	ts.Equal([]courier.ChannelRole{courier.ChannelRoleReceive}, exChannel.Roles())
	ts.False(exChannel.HasRole(courier.ChannelRoleSend))
	ts.True(exChannel.HasRole(courier.ChannelRoleReceive))
	ts.False(exChannel.HasRole(courier.ChannelRoleCall))
	ts.False(exChannel.HasRole(courier.ChannelRoleAnswer))

	exChannel2 := ts.getChannel("EX", "dbc126ed-66bc-4e28-b67b-81dc3327222a")
	ts.False(exChannel2.HasRole(courier.ChannelRoleSend))
	ts.False(exChannel2.HasRole(courier.ChannelRoleReceive))
	ts.False(exChannel2.HasRole(courier.ChannelRoleCall))
	ts.False(exChannel2.HasRole(courier.ChannelRoleAnswer))

}

func (ts *BackendTestSuite) TestChanneLog() {
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	ctx := context.Background()

	log := courier.NewChannelLog("Message Send Error", knChannel, courier.NilMsgID, "POST", "/null/value", 400,
		"request with null \x00 content", "response with null \x00 content", time.Millisecond, nil)

	err := writeChannelLog(ctx, ts.b, log)
	ts.NoError(err)
}

func (ts *BackendTestSuite) TestWriteAttachment() {
	ctx := context.Background()

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()

		content := ""
		switch r.URL.Path {
		case "/test.jpg":
			content = "\xFF\xD8\xFF"

		case "/giffy":
			content = "GIF87aandstuff"

		case "/header":
			w.Header().Add("Content-Type", "image/png")
			content = "\x89\x50\x4E\x47\x0D\x0A\x1A\x0A"

		default:
			content = "unknown"
		}

		w.Write([]byte(content))
	}))

	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, _ := urns.NewTelURNForCountry("12065551215", knChannel.Country())
	msg := ts.b.NewIncomingMsg(knChannel, urn, "invalid attachment").(*DBMsg)
	msg.WithAttachment(testServer.URL)

	// should just end up being text/plain
	err := ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)
	ts.True(strings.HasPrefix(msg.Attachments()[0], "text/plain"))

	// use an extension for our attachment instead
	msg = ts.b.NewIncomingMsg(knChannel, urn, "jpg attachment").(*DBMsg)
	msg.WithAttachment(testServer.URL + "/test.jpg")

	err = ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)
	ts.True(strings.HasPrefix(msg.Attachments()[0], "image/jpeg:"))
	ts.True(strings.HasSuffix(msg.Attachments()[0], ".jpg"))

	// ok, now derive it from magic bytes
	msg = ts.b.NewIncomingMsg(knChannel, urn, "gif attachment").(*DBMsg)
	msg.WithAttachment(testServer.URL + "/giffy")

	err = ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)
	if ts.Equal(1, len(msg.Attachments())) {
		ts.True(strings.HasPrefix(msg.Attachments()[0], "image/gif:"))
		ts.True(strings.HasSuffix(msg.Attachments()[0], ".gif"))
	}

	// finally from our header
	msg = ts.b.NewIncomingMsg(knChannel, urn, "png attachment").(*DBMsg)
	msg.WithAttachment(testServer.URL + "/header")

	err = ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)
	if ts.Equal(1, len(msg.Attachments())) {
		ts.True(strings.HasPrefix(msg.Attachments()[0], "image/png:"))
		ts.True(strings.HasSuffix(msg.Attachments()[0], ".png"))
	}

	// load it back from the id
	m := readMsgFromDB(ts.b, msg.ID())

	if ts.Equal(1, len(m.Attachments())) {
		ts.True(strings.HasPrefix(m.Attachments()[0], "image/png:"))
		ts.True(strings.HasSuffix(m.Attachments()[0], ".png"))
	}
}

func (ts *BackendTestSuite) TestSignAttachmentURLWithFileStorage() {
	ts.Nil(ts.b.attachmentURLSigner)

	rawURL := "https://courier-media.s3.sa-east-1.amazonaws.com/media/1/photo.jpg"
	signedURL, err := ts.b.SignAttachmentURL(context.Background(), rawURL)
	ts.NoError(err)
	ts.Equal(rawURL, signedURL)
}

func (ts *BackendTestSuite) TestWriteMsg() {
	ctx := context.Background()
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	// have to round to microseconds because postgres can't store nanos
	now := time.Now().Round(time.Microsecond).In(time.UTC)

	// create a new courier msg
	urn, _ := urns.NewTelURNForCountry("12065551212", knChannel.Country())
	msg := ts.b.NewIncomingMsg(knChannel, urn, "test123").WithExternalID("ext123").WithReceivedOn(now).WithContactName("test contact").(*DBMsg)

	// try to write it to our db
	err := ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)

	// rewriting the same external id inside the short window reuses the UUID
	time.Sleep(1 * time.Second)
	msg2 := ts.b.NewIncomingMsg(knChannel, urn, "test123").WithExternalID("ext123").(*DBMsg)
	ts.False(msg2.alreadyWritten)
	err = ts.b.WriteMsg(ctx, msg2)
	ts.NoError(err)
	ts.Equal(msg2.UUID(), msg.UUID())
	ts.True(msg2.alreadyWritten)

	// check we had an id set
	ts.NotZero(msg.ID)

	// load it back from the id
	m := readMsgFromDB(ts.b, msg.ID())

	tx, err := ts.b.db.Beginx()
	ts.NoError(err)

	// load our URN
	contactURN, err := contactURNForURN(tx, m.channel, m.ContactID_, urn, "")
	if !ts.NoError(err) || !ts.NoError(tx.Commit()) {
		ts.FailNow("failed writing contact urn")
	}

	// make sure our values are set appropriately
	ts.Equal(msg.ID(), m.ID())
	ts.Equal(knChannel.ID_, m.ChannelID_)
	ts.Equal(knChannel.OrgID_, m.OrgID_)
	ts.Equal(contactURN.ContactID, m.ContactID_)
	ts.Equal(contactURN.ID, m.ContactURNID_)
	ts.Equal(MsgIncoming, m.Direction_)
	ts.Equal(courier.MsgPending, m.Status_)
	ts.False(m.HighPriority_)
	ts.Equal("ext123", m.ExternalID())
	ts.Equal("test123", m.Text_)
	ts.Equal(0, len(m.Attachments()))
	ts.Equal(1, m.MessageCount_)
	ts.Equal(0, m.ErrorCount_)
	ts.Equal(now, m.SentOn_.In(time.UTC))
	ts.NotNil(m.NextAttempt_)
	ts.NotNil(m.CreatedOn_)
	ts.NotNil(m.ModifiedOn_)
	ts.NotNil(m.QueuedOn_)

	contact, err := contactForURN(ctx, ts.b, m.OrgID_, knChannel, urn, "", "")
	ts.Equal(null.String("test contact"), contact.Name_)
	ts.Equal(m.OrgID_, contact.OrgID_)
	ts.Equal(m.ContactID_, contact.ID_)
	ts.NotNil(contact.UUID_)
	ts.NotNil(contact.ID_)

	// waiting 5 seconds should let us write it successfully
	time.Sleep(5 * time.Second)
	msg3 := ts.b.NewIncomingMsg(knChannel, urn, "test123").WithExternalID("ext123").(*DBMsg)
	err = ts.b.WriteMsg(ctx, msg3)
	ts.NoError(err)
	ts.NotEqual(msg3.UUID(), msg.UUID())
	ts.NotZero(msg3.ID())

	// msg with null bytes in it, that's fine for a request body
	msg = ts.b.NewIncomingMsg(knChannel, urn, "test456\x00456").WithExternalID("ext456").(*DBMsg)
	err = writeMsgToDB(ctx, ts.b, msg)
	ts.NoError(err)

	// more null bytes
	text, _ := url.PathUnescape("%1C%00%00%00%00%00%07%E0%00")
	msg = ts.b.NewIncomingMsg(knChannel, urn, text).(*DBMsg)
	err = writeMsgToDB(ctx, ts.b, msg)
	ts.NoError(err)

	// check that our mailroom queue has an item
	rc := ts.b.redisPool.Get()
	defer rc.Close()
	rc.Do("DEL", "handler:1", "handler:active", fmt.Sprintf("c:1:%d", msg.ContactID_))

	msg = ts.b.NewIncomingMsg(knChannel, urn, "hello 1 2 3").(*DBMsg)
	err = writeMsgToDB(ctx, ts.b, msg)
	ts.NoError(err)

	count, err := redis.Int(rc.Do("ZCARD", "handler:1"))
	ts.NoError(err)
	ts.Equal(1, count)

	count, err = redis.Int(rc.Do("ZCARD", "handler:active"))
	ts.NoError(err)
	ts.Equal(1, count)

	count, err = redis.Int(rc.Do("LLEN", fmt.Sprintf("c:1:%d", msg.ContactID_)))
	ts.NoError(err)
	ts.Equal(1, count)

	data, err := redis.Bytes(rc.Do("LPOP", fmt.Sprintf("c:1:%d", contact.ID_)))
	ts.NoError(err)

	var body map[string]interface{}
	err = json.Unmarshal(data, &body)
	ts.NoError(err)
	ts.Equal("msg_event", body["type"])
	task := map[string]interface{}{
		"contact_id":         float64(contact.ID_),
		"org_id":             float64(1),
		"channel_id":         float64(10),
		"msg_id":             float64(msg.ID_),
		"msg_uuid":           msg.UUID_.String(),
		"msg_external_id":    msg.ExternalID(),
		"urn":                msg.URN().String(),
		"urn_id":             float64(msg.ContactURNID_),
		"text":               msg.Text(),
		"attachments":        nil,
		"new_contact":        contact.IsNew_,
		"created_on":         msg.CreatedOn_.Format(time.RFC3339Nano),
		"metadata":           nil,
		"new_contact_fields": nil,
	}
	if msg.ProtocolID_ != nil {
		task["protocol_id"] = float64(*msg.ProtocolID_)
	}
	ts.Equal(task, body["task"])
}

func (ts *BackendTestSuite) TestWriteMsgWithNewContactFields() {
	ctx := context.Background()
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")

	// check that our mailroom queue has an item with new_contact_fields
	rc := ts.b.redisPool.Get()
	defer rc.Close()

	urn, _ := urns.NewTelURNForCountry("12065551717", knChannel.Country())

	// Clear any existing data
	contact, err := contactForURN(ctx, ts.b, knChannel.OrgID(), knChannel, urn, "", "")
	ts.NoError(err)
	rc.Do("DEL", "handler:1", "handler:active", fmt.Sprintf("c:1:%d", contact.ID_))

	// Create a message with new contact fields
	contactFields := map[string]string{
		"name":  "Test User",
		"email": "test@example.com",
	}
	msg := ts.b.NewIncomingMsg(knChannel, urn, "hello with contact fields").WithNewContactFields(contactFields).(*DBMsg)
	err = writeMsgToDB(ctx, ts.b, msg)
	ts.NoError(err)

	// Verify the message was queued with new_contact_fields
	count, err := redis.Int(rc.Do("LLEN", fmt.Sprintf("c:1:%d", msg.ContactID_)))
	ts.NoError(err)
	ts.Equal(1, count)

	data, err := redis.Bytes(rc.Do("LPOP", fmt.Sprintf("c:1:%d", msg.ContactID_)))
	ts.NoError(err)

	var body map[string]interface{}
	err = json.Unmarshal(data, &body)
	ts.NoError(err)
	ts.Equal("msg_event", body["type"])

	task := body["task"].(map[string]interface{})
	ts.NotNil(task["new_contact_fields"])

	newContactFields := task["new_contact_fields"].(map[string]interface{})
	ts.Equal("Test User", newContactFields["name"])
	ts.Equal("test@example.com", newContactFields["email"])
}

func (ts *BackendTestSuite) lookupChannelByAddressConcurrently(channelType courier.ChannelType, address courier.ChannelAddress) ([]courier.Channel, []error) {
	const lookups = 20
	channels := make([]courier.Channel, lookups)
	errs := make([]error, lookups)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(lookups)
	for i := 0; i < lookups; i++ {
		go func(i int) {
			defer wg.Done()
			channels[i], errs[i] = ts.b.GetChannelByAddress(ctx, channelType, address)
		}(i)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		ts.FailNow("concurrent channel lookups never returned")
	}

	return channels, errs
}

func (ts *BackendTestSuite) TestConcurrentGetChannelByAddress() {
	_, errs := ts.lookupChannelByAddressConcurrently(courier.ChannelType("IG"), courier.ChannelAddress("17841400000000000"))
	for _, err := range errs {
		ts.EqualError(err, "unable to find channel with type: IG and address: 17841400000000000")
	}

	clearLocalChannelByAddress(courier.ChannelAddress("2500"))
	channels, errs := ts.lookupChannelByAddressConcurrently(courier.ChannelType("KN"), courier.ChannelAddress("2500"))
	for i, err := range errs {
		ts.NoError(err)
		ts.Equal("dbc126ed-66bc-4e28-b67b-81dc3327c95d", channels[i].UUID().String())
	}
}

func (ts *BackendTestSuite) TestPreferredChannelCheckRole() {
	exChannel := ts.getChannel("EX", "dbc126ed-66bc-4e28-b67b-81dc3327100a")
	ctx := context.Background()

	// have to round to microseconds because postgres can't store nanos
	now := time.Now().Round(time.Microsecond).In(time.UTC)

	urn, _ := urns.NewTelURNForCountry("12065552020", exChannel.Country())
	msg := ts.b.NewIncomingMsg(exChannel, urn, "test123").WithExternalID("ext123").WithReceivedOn(now).WithContactName("test contact").(*DBMsg)

	// try to write it to our db
	err := ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)

	time.Sleep(1 * time.Second)

	// load it back from the id
	m := readMsgFromDB(ts.b, msg.ID())

	tx, err := ts.b.db.Beginx()
	ts.NoError(err)

	// load our URN
	exContactURN, err := contactURNForURN(tx, m.channel, m.ContactID_, urn, "")
	if !ts.NoError(err) || !ts.NoError(tx.Commit()) {
		ts.FailNow("failed writing contact urn")
	}

	ts.Equal(exContactURN.ChannelID, courier.NilChannelID)
}

func (ts *BackendTestSuite) TestChannelEvent() {
	ctx := context.Background()

	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, _ := urns.NewTelURNForCountry("12065551616", channel.Country())
	event := ts.b.NewChannelEvent(channel, courier.Referral, urn).WithExtra(map[string]interface{}{"ref_id": "12345"}).WithContactName("kermit frog")
	err := ts.b.WriteChannelEvent(ctx, event)
	ts.NoError(err)

	contact, err := contactForURN(ctx, ts.b, channel.OrgID_, channel, urn, "", "")
	ts.NoError(err)
	ts.Equal(null.String("kermit frog"), contact.Name_)

	dbE := event.(*DBChannelEvent)
	dbE, err = readChannelEventFromDB(ts.b, dbE.ID_)
	ts.NoError(err)
	ts.Equal(dbE.EventType_, courier.Referral)
	ts.Equal(map[string]interface{}{"ref_id": "12345"}, dbE.Extra_.Map)
	ts.Equal(contact.ID_, dbE.ContactID_)
	ts.Equal(contact.URNID_, dbE.ContactURNID_)
}

func (ts *BackendTestSuite) TestSessionTimeout() {
	ctx := context.Background()

	// parse from an iso date
	t, err := time.Parse("2006-01-02 15:04:05.000000-07", "2018-12-04 11:52:20.958955-08")
	ts.NoError(err)

	err = updateSessionTimeout(ctx, ts.b, SessionID(1), t, 300)
	ts.NoError(err)

	// make sure that took
	count := 0
	ts.b.db.Get(&count, "SELECT count(*) from flows_flowsession WHERE timeout_on > NOW()")
	ts.Equal(1, count)
}

func (ts *BackendTestSuite) TestMailroomEvents() {
	ctx := context.Background()

	rc := ts.b.redisPool.Get()
	defer rc.Close()
	rc.Do("FLUSHDB")

	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, _ := urns.NewTelURNForCountry("12065551616", channel.Country())
	event := ts.b.NewChannelEvent(channel, courier.Referral, urn).WithExtra(map[string]interface{}{"ref_id": "12345"}).
		WithContactName("kermit frog").
		WithOccurredOn(time.Date(2020, 8, 5, 13, 30, 0, 123456789, time.UTC))
	err := ts.b.WriteChannelEvent(ctx, event)
	ts.NoError(err)

	contact, err := contactForURN(ctx, ts.b, channel.OrgID_, channel, urn, "", "")
	ts.NoError(err)
	ts.Equal(null.String("kermit frog"), contact.Name_)

	dbE := event.(*DBChannelEvent)
	dbE, err = readChannelEventFromDB(ts.b, dbE.ID_)
	ts.NoError(err)
	ts.Equal(dbE.EventType_, courier.Referral)
	ts.Equal(map[string]interface{}{"ref_id": "12345"}, dbE.Extra_.Map)
	ts.Equal(contact.ID_, dbE.ContactID_)
	ts.Equal(contact.URNID_, dbE.ContactURNID_)

	count, err := redis.Int(rc.Do("ZCARD", "handler:1"))
	ts.NoError(err)
	ts.Equal(1, count)

	count, err = redis.Int(rc.Do("ZCARD", "handler:active"))
	ts.NoError(err)
	ts.Equal(1, count)

	count, err = redis.Int(rc.Do("LLEN", fmt.Sprintf("c:1:%d", contact.ID_)))
	ts.NoError(err)
	ts.Equal(1, count)

	data, err := redis.Bytes(rc.Do("LPOP", fmt.Sprintf("c:1:%d", contact.ID_)))
	ts.NoError(err)

	var body map[string]interface{}
	err = json.Unmarshal(data, &body)
	ts.NoError(err)
	ts.Equal("referral", body["type"])
	ts.Equal(map[string]interface{}{
		"channel_id":  float64(10),
		"contact_id":  float64(contact.ID_),
		"extra":       map[string]interface{}{"ref_id": "12345"},
		"new_contact": contact.IsNew_,
		"occurred_on": "2020-08-05T13:30:00.123456789Z",
		"org_id":      float64(1),
		"urn_id":      float64(contact.URNID_),
	}, body["task"])
}

func TestMsgSuite(t *testing.T) {
	suite.Run(t, new(BackendTestSuite))
}

var invalidConfigTestCases = []struct {
	config        courier.Config
	expectedError string
}{
	{config: courier.Config{DB: ":foo"}, expectedError: "unable to parse DB URL"},
	{config: courier.Config{DB: "mysql:test"}, expectedError: "only postgres is supported"},
	{config: courier.Config{DB: "postgres://courier:courier@localhost:5432/courier", Redis: ":foo"}, expectedError: "unable to parse Redis URL"},
}

func (ts *ServerTestSuite) TestInvalidConfigs() {
	for _, testCase := range invalidConfigTestCases {
		config := &testCase.config
		config.Backend = "rapidpro"
		backend := newBackend(config)
		err := backend.Start()
		if ts.Error(err) {
			ts.Contains(err.Error(), testCase.expectedError)
		}
	}
}

func TestBackendSuite(t *testing.T) {
	suite.Run(t, new(ServerTestSuite))
}

type ServerTestSuite struct {
	suite.Suite
}

// for testing only, returned DBMsg object is not fully populated
func readMsgFromDB(b *backend, id courier.MsgID) *DBMsg {
	m := &DBMsg{
		ID_: id,
	}
	err := b.db.Get(m, selectMsgSQL, id)
	if err != nil {
		panic(err)
	}

	ch := &DBChannel{
		ID_: m.ChannelID_,
	}
	err = b.db.Get(ch, selectChannelSQL, m.ChannelID_)
	if err != nil {
		panic(err)
	}

	m.channel = ch
	return m
}

func (ts *BackendTestSuite) TestWriteSellerEcho() {
	ctx := context.Background()
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, err := urns.NewWhatsAppURN("15550001501")
	ts.NoError(err)
	sentOn := time.Unix(1454119029, 0).UTC()

	rc := ts.b.redisPool.Get()
	defer rc.Close()
	beforeActive, err := redis.Int(rc.Do("ZCARD", "msgs:active"))
	ts.NoError(err)

	msg, isNew, err := ts.b.WriteSellerEcho(ctx, knChannel, urn, "Order is ready", nil, "wamid.seller.echo.db", sentOn)
	ts.Require().NoError(err)
	ts.True(isNew)

	dbMsg := msg.(*DBMsg)
	reloaded, err := GetMsgByIDWithMetadata(ctx, ts.b, dbMsg.ID())
	ts.Require().NoError(err)
	ts.Equal(MsgOutgoing, reloaded.Direction_)
	ts.Equal(courier.MsgSent, reloaded.Status_)
	ts.Equal(MsgVisible, reloaded.Visibility_)
	ts.Equal("Order is ready", reloaded.Text_)
	ts.Equal("wamid.seller.echo.db", reloaded.ExternalID())
	ts.Require().NotNil(reloaded.SentOn_)
	ts.True(sentOn.Equal(reloaded.SentOn_.UTC()))
	ts.Require().NotNil(reloaded.Metadata_)
	ts.JSONEq(`{"origin":"whatsapp_business_app"}`, string(*reloaded.Metadata_))
	ts.False(reloaded.HighPriority_)
	ts.Equal(1, reloaded.MessageCount_)

	var contactName null.String
	ts.NoError(ts.b.db.Get(&contactName, `SELECT name FROM contacts_contact WHERE id = $1`, dbMsg.ContactID_))
	ts.Equal("", string(contactName))

	contactKey := fmt.Sprintf("c:%d:%d", dbMsg.OrgID_, dbMsg.ContactID_)
	data, err := redis.Bytes(rc.Do("LPOP", contactKey))
	ts.Require().NoError(err)

	var body map[string]interface{}
	ts.NoError(json.Unmarshal(data, &body))
	ts.Equal("seller_msg_event", body["type"])
	task := body["task"].(map[string]interface{})
	ts.Equal(map[string]interface{}{
		"org_id":          float64(dbMsg.OrgID_),
		"channel_id":      float64(dbMsg.ChannelID_),
		"contact_id":      float64(dbMsg.ContactID_),
		"urn":             "whatsapp:15550001501",
		"urn_id":          float64(dbMsg.ContactURNID_),
		"msg_id":          float64(dbMsg.ID_),
		"msg_uuid":        dbMsg.UUID_.String(),
		"msg_external_id": "wamid.seller.echo.db",
		"text":            "Order is ready",
		"attachments":     nil,
		"metadata":        map[string]interface{}{"origin": "whatsapp_business_app"},
		"new_contact":     true,
		"occurred_on":     sentOn.Format(time.RFC3339Nano),
	}, task)
	_, hasCreatedOn := task["created_on"]
	ts.False(hasCreatedOn)
	_, hasNewContactFields := task["new_contact_fields"]
	ts.False(hasNewContactFields)

	_, err = redis.Bytes(rc.Do("LPOP", contactKey))
	ts.Equal(redis.ErrNil, err)

	afterActive, err := redis.Int(rc.Do("ZCARD", "msgs:active"))
	ts.NoError(err)
	ts.Equal(beforeActive, afterActive)

	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closed.Close()
	_, _, err = ts.b.WriteSellerEcho(ctx, knChannel, urn, "photo", []string{closed.URL}, "wamid.seller.echo.s3", sentOn)
	ts.Error(err)
	var count int
	ts.NoError(ts.b.db.Get(&count, `SELECT count(*) FROM msgs_msg WHERE external_id = $1`, "wamid.seller.echo.s3"))
	ts.Equal(0, count)
}

func (ts *BackendTestSuite) TestWriteIGDMHandoff() {
	ctx := context.Background()
	knChannel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, err := urns.NewInstagramURN("5678")
	ts.NoError(err)
	receivedOn := time.Unix(1454119029, 0).UTC()

	rc := ts.b.redisPool.Get()
	defer rc.Close()
	beforeActive, err := redis.Int(rc.Do("ZCARD", "msgs:active"))
	ts.NoError(err)

	incoming := ts.b.NewIncomingMsg(knChannel, urn, "Nice story!").WithExternalID("ig.mid.handoff").WithReceivedOn(receivedOn)
	msg, isNew, err := ts.b.WriteIGDMHandoff(ctx, incoming, "story_reply", map[string]interface{}{
		"reply_to": map[string]interface{}{"story": map[string]interface{}{"id": "story-id-123", "url": "https://example.test/story"}},
	})
	ts.Require().NoError(err)
	ts.True(isNew)

	dbMsg := msg.(*DBMsg)
	reloaded, err := GetMsgByIDWithMetadata(ctx, ts.b, dbMsg.ID())
	ts.Require().NoError(err)
	ts.Equal(MsgIncoming, reloaded.Direction_)
	ts.Equal(courier.MsgPending, reloaded.Status_)
	ts.Equal(MsgVisible, reloaded.Visibility_)
	ts.Equal("Nice story!", reloaded.Text_)
	ts.Equal("ig.mid.handoff", reloaded.ExternalID())
	ts.Require().NotNil(reloaded.Metadata_)
	ts.JSONEq(`{"ig_dm_handoff":true,"ig_dm_trigger":"story_reply","reply_to":{"story":{"id":"story-id-123","url":"https://example.test/story"}}}`, string(*reloaded.Metadata_))

	contactKey := fmt.Sprintf("c:%d:%d", dbMsg.OrgID_, dbMsg.ContactID_)
	data, err := redis.Bytes(rc.Do("LPOP", contactKey))
	ts.Require().NoError(err)

	var body map[string]interface{}
	ts.NoError(json.Unmarshal(data, &body))
	ts.Equal("ig_dm_handoff", body["type"])
	task := body["task"].(map[string]interface{})
	ts.Equal("story_reply", task["ig_dm_trigger"])
	ts.Equal("ig.mid.handoff", task["msg_external_id"])
	ts.Equal("instagram:5678", task["urn"])
	ts.Equal(true, task["new_contact"])
	meta := task["metadata"].(map[string]interface{})
	ts.Equal(true, meta["ig_dm_handoff"])
	ts.Equal("story_reply", meta["ig_dm_trigger"])
	_, hasMsgEventFields := task["new_contact_fields"]
	ts.False(hasMsgEventFields)

	_, err = redis.Bytes(rc.Do("LPOP", contactKey))
	ts.Equal(redis.ErrNil, err)

	afterActive, err := redis.Int(rc.Do("ZCARD", "msgs:active"))
	ts.NoError(err)
	ts.Equal(beforeActive, afterActive)

	ts.b.WriteExternalIDSeen(incoming)
	dup := ts.b.NewIncomingMsg(knChannel, urn, "Nice story!").WithExternalID("ig.mid.handoff").WithReceivedOn(receivedOn)
	dup = ts.b.CheckExternalIDSeen(dup)
	_, _, err = ts.b.WriteIGDMHandoff(ctx, dup, "story_reply", nil)
	ts.NoError(err)
	var dupCount int
	ts.NoError(ts.b.db.Get(&dupCount, `SELECT count(*) FROM msgs_msg WHERE external_id = $1`, "ig.mid.handoff"))
	ts.Equal(1, dupCount)

	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closed.Close()
	media := ts.b.NewIncomingMsg(knChannel, urn, "").WithExternalID("ig.mid.handoff.s3").WithAttachment(closed.URL)
	_, _, err = ts.b.WriteIGDMHandoff(ctx, media, "story_mention", nil)
	ts.Error(err)
	var mediaCount int
	ts.NoError(ts.b.db.Get(&mediaCount, `SELECT count(*) FROM msgs_msg WHERE external_id = $1`, "ig.mid.handoff.s3"))
	ts.Equal(0, mediaCount)
}

func (ts *BackendTestSuite) TestGetProjectUUIDFromChannelUUID() {
	ctx := context.Background()
	channelUUID, _ := courier.NewChannelUUID("dbc126ed-66bc-4e28-b67b-81dc3327222a")
	projectUUID, err := ts.b.GetProjectUUIDFromChannelUUID(ctx, channelUUID)
	ts.NoError(err)
	ts.Equal("9bab7353-561c-42f7-860e-e24c86cfb8e6", projectUUID)
}

func (ts *BackendTestSuite) TestInboundProtocolFailSafe() {
	ctx := context.Background()
	ts.b.config.MailroomURL = ""
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	urn, err := urns.NewTelURNForCountry("12065551999", channel.Country())
	ts.NoError(err)
	msg := ts.b.NewIncomingMsg(channel, urn, "protocol please").WithExternalID("proto-ext-1").(*DBMsg)

	err = ts.b.WriteMsg(ctx, msg)
	ts.NoError(err)
	ts.NotNil(msg.ProtocolID_)
	ts.NotZero(*msg.ProtocolID_)

	var stored int64
	ts.NoError(ts.b.db.Get(&stored, `SELECT protocol_id FROM msgs_msg WHERE id = $1`, msg.ID()))
	ts.Equal(*msg.ProtocolID_, stored)

	var kind string
	var deadline time.Time
	ts.NoError(ts.b.db.QueryRow(`SELECT timer_kind, timer_deadline FROM msgs_protocol WHERE id = $1`, *msg.ProtocolID_).Scan(&kind, &deadline))
	ts.Equal(failSafeTimerKind, kind)
	remaining := time.Until(deadline)
	ts.True(remaining > 55*time.Minute && remaining < 65*time.Minute)

	again, err := insertFailSafeProtocol(ctx, ts.b, msg)
	ts.NoError(err)
	ts.Equal(*msg.ProtocolID_, again)
}

func (ts *BackendTestSuite) TestInboundProtocolResolve() {
	ctx := context.Background()
	channel := ts.getChannel("KN", "dbc126ed-66bc-4e28-b67b-81dc3327c95d")
	var sawAttach bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mr/protocol/resolve" {
			sawAttach = true
			http.NotFound(w, r)
			return
		}
		var body map[string]interface{}
		ts.NoError(json.NewDecoder(r.Body).Decode(&body))
		contactID := int64(body["contact_id"].(float64))
		urnID := int64(body["urn_id"].(float64))
		var orgID int64
		ts.NoError(ts.b.db.Get(&orgID, `SELECT org_id FROM contacts_contact WHERE id = $1`, contactID))
		var id int64
		ts.NoError(ts.b.db.Get(&id, `
INSERT INTO msgs_protocol (
	uuid, org_id, contact_id, urn_id, state, opened_on, idle_accumulated, timer_paused
) VALUES ($1, $2, $3, $4, 'open', NOW(), 0, false) RETURNING id`,
			fmt.Sprintf("33333333-3333-3333-3333-%012d", urnID), orgID, contactID, urnID))
		w.Header().Set("Content-Type", "application/json")
		ts.NoError(json.NewEncoder(w).Encode(map[string]interface{}{
			"protocol_id": id, "created": true, "predecessor_id": nil,
		}))
	}))
	defer server.Close()
	ts.b.config.MailroomURL = server.URL
	defer func() { ts.b.config.MailroomURL = "" }()

	urn, err := urns.NewTelURNForCountry("12065551888", channel.Country())
	ts.NoError(err)
	msg := ts.b.NewIncomingMsg(channel, urn, "resolved").WithExternalID("proto-ext-2").(*DBMsg)
	ts.NoError(ts.b.WriteMsg(ctx, msg))
	ts.False(sawAttach)
	ts.NotNil(msg.ProtocolID_)

	var stored int64
	ts.NoError(ts.b.db.Get(&stored, `SELECT protocol_id FROM msgs_msg WHERE id = $1`, msg.ID()))
	ts.Equal(*msg.ProtocolID_, stored)
}

func (ts *BackendTestSuite) insertWACRoutingChannel(id int, uuid, address string, active bool, config interface{}) courier.ChannelUUID {
	_, err := ts.b.db.Exec(`DELETE FROM channels_channel WHERE uuid = $1`, uuid)
	ts.NoError(err)
	_, err = ts.b.db.Exec(`
		INSERT INTO channels_channel("id", "schemes", "is_active", "created_on", "modified_on", "uuid", "channel_type", "address", "org_id", "country", "role", "config")
		VALUES($1, '{"whatsapp"}', $2, NOW(), NOW(), $3, 'WAC', $4, 1, 'BR', 'SR', $5)`, id, active, uuid, address, config)
	ts.NoError(err)

	channelUUID, err := courier.NewChannelUUID(uuid)
	ts.NoError(err)
	return channelUUID
}

func wacRoutingCached(uuid courier.ChannelUUID, address courier.ChannelAddress, routerToken string) (byUUID, byAddress, byRouterToken bool) {
	cacheMutex.RLock()
	_, byUUID = channelCache[uuid]
	cacheMutex.RUnlock()

	cacheByAddressMutex.RLock()
	_, byAddress = channelByAddressCache[address]
	cacheByAddressMutex.RUnlock()

	cacheByAddressWithRouterTokenMutex.RLock()
	_, byRouterToken = channelByAddressWithRouterTokenCache[routerToken]
	cacheByAddressWithRouterTokenMutex.RUnlock()
	return
}

func (ts *BackendTestSuite) TestRefreshWACRoutingEnabled() {
	ctx := context.Background()

	refresh := func(uuid courier.ChannelUUID, address string) (bool, error) {
		return ts.b.RefreshWACRoutingEnabled(ctx, courier.NewMockChannel(uuid.String(), "WAC", address, "BR", nil))
	}

	tcs := []struct {
		label   string
		id      int
		uuid    string
		address string
		active  bool
		config  interface{}
		want    bool
	}{
		{"json true", 9141, "a0140000-0000-4000-8000-000000000001", "5501401", true, `{"wa_conversation_routing_enabled": true}`, true},
		{"key absent", 9142, "a0140000-0000-4000-8000-000000000002", "5501402", true, `{"auth_token": "a123"}`, false},
		{"json false", 9143, "a0140000-0000-4000-8000-000000000003", "5501403", true, `{"wa_conversation_routing_enabled": false}`, false},
		{"json null", 9144, "a0140000-0000-4000-8000-000000000004", "5501404", true, `{"wa_conversation_routing_enabled": null}`, false},
		{"string true", 9145, "a0140000-0000-4000-8000-000000000005", "5501405", true, `{"wa_conversation_routing_enabled": "true"}`, false},
		{"null config", 9146, "a0140000-0000-4000-8000-000000000006", "5501406", true, nil, false},
		{"inactive channel", 9147, "a0140000-0000-4000-8000-000000000007", "5501407", false, `{"wa_conversation_routing_enabled": true}`, false},
	}
	for _, tc := range tcs {
		uuid := ts.insertWACRoutingChannel(tc.id, tc.uuid, tc.address, tc.active, tc.config)
		enabled, err := refresh(uuid, tc.address)
		ts.NoError(err, tc.label)
		ts.Equal(tc.want, enabled, tc.label)
	}

	unknown, err := courier.NewChannelUUID("a0140000-0000-4000-8000-0000000000ff")
	ts.NoError(err)
	enabled, err := refresh(unknown, "5501499")
	ts.NoError(err)
	ts.False(enabled)

	invalid := ts.insertWACRoutingChannel(9148, "a0140000-0000-4000-8000-000000000008", "5501408", true, `not json`)
	enabled, err = refresh(invalid, "5501408")
	ts.Error(err)
	ts.False(enabled)

	// a false result evicts the channel from the three local caches, a true result keeps it
	for _, tc := range []struct {
		label   string
		id      int
		uuid    string
		address string
		config  string
		want    bool
	}{
		{"disabled", 9149, "a0140000-0000-4000-8000-000000000009", "5501409", `{"router_token": "tok-014-disabled"}`, false},
		{"enabled", 9150, "a0140000-0000-4000-8000-000000000010", "5501410", `{"router_token": "tok-014-enabled", "wa_conversation_routing_enabled": true}`, true},
	} {
		uuid := ts.insertWACRoutingChannel(tc.id, tc.uuid, tc.address, true, tc.config)
		address := courier.ChannelAddress(tc.address)
		token := "tok-014-" + tc.label

		channel, err := ts.b.GetChannel(ctx, courier.AnyChannelType, uuid)
		ts.NoError(err, tc.label)
		_, err = ts.b.GetChannelByAddress(ctx, courier.AnyChannelType, address)
		ts.NoError(err, tc.label)
		_, err = ts.b.GetChannelByAddressWithRouterToken(ctx, courier.AnyChannelType, address, token)
		ts.NoError(err, tc.label)

		byUUID, byAddress, byRouterToken := wacRoutingCached(uuid, address, token)
		ts.True(byUUID && byAddress && byRouterToken, tc.label)

		enabled, err := ts.b.RefreshWACRoutingEnabled(ctx, channel)
		ts.NoError(err, tc.label)
		ts.Equal(tc.want, enabled, tc.label)

		byUUID, byAddress, byRouterToken = wacRoutingCached(uuid, address, token)
		ts.Equal(tc.want, byUUID, tc.label)
		ts.Equal(tc.want, byAddress, tc.label)
		ts.Equal(tc.want, byRouterToken, tc.label)
	}
}
