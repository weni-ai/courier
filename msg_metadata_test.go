package courier

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMetadataString(t *testing.T) {
	tests := []struct {
		name string
		raw  json.RawMessage
		key  string
		want string
	}{
		{
			name: "newlines and paragraphs",
			raw:  json.RawMessage(`{"body":"line 1\n\nline 2"}`),
			key:  "body",
			want: "line 1\n\nline 2",
		},
		{
			name: "escaped quotes and backslashes",
			raw:  json.RawMessage(`{"body":"he said \"hi\" from C:\\folder"}`),
			key:  "body",
			want: "he said \"hi\" from C:\\folder",
		},
		{
			name: "carriage return tab and forward slash",
			raw:  json.RawMessage(`{"body":"a\r\nb\tc\/d"}`),
			key:  "body",
			want: "a\r\nb\tc/d",
		},
		{
			name: "escaped backslash before slash preserved",
			raw:  json.RawMessage(`{"body":"a\\/b"}`),
			key:  "body",
			want: `a\/b`,
		},
		{
			name: "unicode escapes and literal utf8",
			raw:  json.RawMessage(`{"body":"ç \u2022 ã • \u00e9"}`),
			key:  "body",
			want: "ç • ã • é",
		},
		{
			name: "empty string value",
			raw:  json.RawMessage(`{"body":""}`),
			key:  "body",
			want: "",
		},
		{
			name: "nil metadata",
			raw:  nil,
			key:  "body",
			want: "",
		},
		{
			name: "empty metadata bytes",
			raw:  json.RawMessage(``),
			key:  "body",
			want: "",
		},
		{
			name: "missing key",
			raw:  json.RawMessage(`{"other":"value"}`),
			key:  "body",
			want: "",
		},
		{
			name: "null value",
			raw:  json.RawMessage(`{"body":null}`),
			key:  "body",
			want: "",
		},
		{
			name: "number value",
			raw:  json.RawMessage(`{"body":123}`),
			key:  "body",
			want: "",
		},
		{
			name: "boolean value",
			raw:  json.RawMessage(`{"body":true}`),
			key:  "body",
			want: "",
		},
		{
			name: "array value",
			raw:  json.RawMessage(`{"body":["a","b"]}`),
			key:  "body",
			want: "",
		},
		{
			name: "object value",
			raw:  json.RawMessage(`{"body":{"nested":"value"}}`),
			key:  "body",
			want: "",
		},
		{
			name: "malformed json",
			raw:  json.RawMessage(`{"body":"unterminated`),
			key:  "body",
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, MetadataString(tt.raw, tt.key))
		})
	}
}

func TestMockMsgMetadataStringAccessors(t *testing.T) {
	raw := json.RawMessage(`{
		"header": "Header\n\"Line\"",
		"header_text": "HeaderText\nC:\\dir",
		"body": "linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã",
		"footer": "Footer\t\u2022 note",
		"action": "Ver \"opções\""
	}`)

	msg := &mockMsg{metadata: raw}
	assert.Equal(t, "Header\n\"Line\"", msg.Header())
	assert.Equal(t, "HeaderText\nC:\\dir", msg.HeaderText())
	assert.Equal(t, "linha 1\n\nlinha 2\n\"oi\" C:\\pasta ç • ã", msg.Body())
	assert.Equal(t, "Footer\t• note", msg.Footer())
	assert.Equal(t, "Ver \"opções\"", msg.Action())

	emptyMsg := &mockMsg{}
	assert.Equal(t, "", emptyMsg.Header())
	assert.Equal(t, "", emptyMsg.HeaderText())
	assert.Equal(t, "", emptyMsg.Body())
	assert.Equal(t, "", emptyMsg.Footer())
	assert.Equal(t, "", emptyMsg.Action())
}
