package courier

import (
	"net/http/httptest"
	"testing"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestLogsWithNilChannel(t *testing.T) {
	hook := logtest.NewGlobal()
	defer hook.Reset()

	prevLevel := logrus.GetLevel()
	logrus.SetLevel(logrus.InfoLevel)
	defer logrus.SetLevel(prevLevel)

	r := httptest.NewRequest("POST", "/c/ml/receive", nil)
	channel := NewMockChannel("dbc126ed-66bc-4e28-b67b-81dc3327c95d", "ML", "123456789", "", nil)

	tcs := []struct {
		name    string
		log     func(Channel)
		message string
	}{
		{"ignored", func(c Channel) { LogRequestIgnored(r, c, "x") }, "request ignored"},
		{"handled", func(c Channel) { LogRequestHandled(r, c, "x") }, "request handled"},
	}

	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			hook.Reset()
			require.NotPanics(t, func() { tc.log(nil) })
			require.Len(t, hook.AllEntries(), 1)
			entry := hook.LastEntry()
			assert.Equal(t, tc.message, entry.Message)
			assert.Equal(t, "x", entry.Data["details"])
			assert.NotContains(t, entry.Data, "channel_uuid")

			hook.Reset()
			tc.log(channel)
			require.Len(t, hook.AllEntries(), 1)
			assert.Equal(t, channel.UUID(), hook.LastEntry().Data["channel_uuid"])
		})
	}
}
