package courier

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFailureReasonFromParts(t *testing.T) {
	got := FailureReasonFromParts(131049, "This message was not delivered to maintain healthy ecosystem engagement.", "Message not delivered")
	assert.Equal(t, "131049: This message was not delivered to maintain healthy ecosystem engagement.: Message not delivered", got)

	assert.Equal(t, "title only", FailureReasonFromParts(0, " title only ", ""))
	assert.Equal(t, "details only", FailureReasonFromParts(0, "  ", "details only"))
	assert.Equal(t, "", FailureReasonFromParts(0, "", ""))
	assert.Equal(t, "131049", FailureReasonFromParts(131049, "", ""))
}

func TestFailureReasonFromPartsCapsOnRuneBoundary(t *testing.T) {
	details := strings.Repeat("á", failureReasonMaxLen+40)
	got := FailureReasonFromParts(0, "", details)
	assert.Equal(t, failureReasonMaxLen, len([]rune(got)))
	assert.True(t, strings.HasPrefix(details, got))
}

func TestFailureReasonFromChannelLogsUsesFirstError(t *testing.T) {
	logs := []*ChannelLog{
		nil,
		{Error: "   "},
		{Error: "  first reason  ", Request: "token-should-not-appear", Response: "secret-body"},
		{Error: "second reason"},
	}
	assert.Equal(t, "first reason", failureReasonFromChannelLogs(logs))
	assert.Equal(t, "", failureReasonFromChannelLogs(nil))
}
