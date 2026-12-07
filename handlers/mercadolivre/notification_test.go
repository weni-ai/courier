package mercadolivre

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseNotification(t *testing.T) {
	tcs := []struct {
		label    string
		body     string
		expected *notification
		err      string
	}{
		{
			label: "user_id as number",
			body:  `{"resource":"0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b","user_id":123456789,"topic":"messages","actions":["created"],"application_id":2069392825111111,"attempts":1}`,
			expected: &notification{
				Resource: "0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b", UserID: "123456789", Topic: "messages",
				ApplicationID: "2069392825111111", Attempts: 1, Actions: []string{"created"},
			},
		},
		{
			label: "user_id as string",
			body:  `{"resource":"/questions/13000000000","user_id":"123456789","topic":"questions","application_id":"2069392825111111","attempts":2}`,
			expected: &notification{
				Resource: "/questions/13000000000", UserID: "123456789", Topic: "questions",
				ApplicationID: "2069392825111111", Attempts: 2,
			},
		},
		{
			label: "large application_id keeps its precision",
			body:  `{"resource":"abc","user_id":1,"topic":"messages","application_id":9007199254740993,"attempts":1}`,
			expected: &notification{
				Resource: "abc", UserID: "1", Topic: "messages", ApplicationID: "9007199254740993", Attempts: 1,
			},
		},
		{
			label: "missing application_id is left empty",
			body:  `{"resource":"abc","user_id":1,"topic":"messages","attempts":1}`,
			expected: &notification{
				Resource: "abc", UserID: "1", Topic: "messages", Attempts: 1,
			},
		},
		{label: "missing resource", body: `{"user_id":1,"topic":"messages","attempts":1}`, err: "resource"},
		{label: "empty resource", body: `{"resource":"","user_id":1,"topic":"messages","attempts":1}`, err: "resource"},
		{label: "missing user_id", body: `{"resource":"abc","topic":"messages","attempts":1}`, err: "user_id"},
		{label: "missing topic", body: `{"resource":"abc","user_id":1,"attempts":1}`, err: "topic"},
		{label: "missing attempts", body: `{"resource":"abc","user_id":1,"topic":"messages"}`, err: "attempts"},
		{label: "resource with wrong type", body: `{"resource":12,"user_id":1,"topic":"messages","attempts":1}`, err: "resource"},
		{label: "topic with wrong type", body: `{"resource":"abc","user_id":1,"topic":["messages"],"attempts":1}`, err: "topic"},
		{label: "user_id with wrong type", body: `{"resource":"abc","user_id":true,"topic":"messages","attempts":1}`, err: "user_id"},
		{label: "attempts as string", body: `{"resource":"abc","user_id":1,"topic":"messages","attempts":"1"}`, err: "attempts"},
		{label: "attempts fractional", body: `{"resource":"abc","user_id":1,"topic":"messages","attempts":1.5}`, err: "attempts"},
		{label: "attempts zero", body: `{"resource":"abc","user_id":1,"topic":"messages","attempts":0}`, err: "attempts"},
		{label: "user_id with a letter", body: `{"resource":"abc","user_id":"12a","topic":"messages","attempts":1}`, err: "user_id"},
		{label: "user_id negative", body: `{"resource":"abc","user_id":-12,"topic":"messages","attempts":1}`, err: "user_id"},
		{label: "user_id with 21 digits", body: `{"resource":"abc","user_id":"123456789012345678901","topic":"messages","attempts":1}`, err: "user_id"},
		{label: "non-object JSON", body: `["resource"]`, err: "JSON object"},
		{label: "null", body: `null`, err: "JSON object"},
		{label: "invalid JSON", body: `{"resource":`, err: "JSON object"},
		{label: "empty body", body: ``, err: "JSON object"},
	}

	for _, tc := range tcs {
		t.Run(tc.label, func(t *testing.T) {
			n, err := parseNotification([]byte(tc.body))
			if tc.err != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.err)
				assert.Nil(t, n)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, n)
		})
	}
}

func TestParseNotificationErrorsNameFieldsOnly(t *testing.T) {
	_, err := parseNotification([]byte(`{"resource":"abc","user_id":"secret-555666777","topic":"messages","attempts":1}`))
	require.Error(t, err)
	assert.False(t, strings.Contains(err.Error(), "555666777"))
}

func TestResourceID(t *testing.T) {
	tcs := []struct {
		topic    string
		resource string
		id       string
		ok       bool
	}{
		{"messages", "0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b", "0d5ed2a6c8d14d9f9eb7c35a1f3f1a2b", true},
		{"messages", "abc_DEF-123", "abc_DEF-123", true},
		{"messages", "../x", "", false},
		{"messages", strings.Repeat("a", 65), "", false},
		{"messages", "/questions/13000000000", "", false},
		{"questions", "/questions/13000000000", "13000000000", true},
		{"questions", "/questions/abc", "", false},
		{"questions", "/questions/1/answers", "", false},
		{"questions", "13000000000", "", false},
		{"orders_v2", "/orders/1", "", false},
	}

	for _, tc := range tcs {
		n := &notification{Topic: tc.topic, Resource: tc.resource}
		id, ok := n.resourceID()
		assert.Equal(t, tc.ok, ok, "%s %s", tc.topic, tc.resource)
		assert.Equal(t, tc.id, id, "%s %s", tc.topic, tc.resource)
	}
}
