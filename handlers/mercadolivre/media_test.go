package mercadolivre

import (
	"context"
	"net/http"
	"testing"

	"github.com/nyaruka/courier/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testAttachmentFilename = "471826944_ba20cdf4-26b4-4c21-a689-5eabe271ddb3.png"

type testContextKey struct{}

func TestAttachmentURL(t *testing.T) {
	assert.Equal(t,
		apiBaseURL+"/messages/attachments/"+testAttachmentFilename+"?site_id=MLB&tag=post_sale",
		attachmentURL(testAttachmentFilename, "MLB"),
	)
}

func TestBuildDownloadMediaRequest(t *testing.T) {
	h := newTestHandler()
	channel := newMLChannel(nil)
	ctx := context.WithValue(context.Background(), testContextKey{}, "caller")

	req, err := h.BuildDownloadMediaRequest(ctx, nil, channel, attachmentURL(testAttachmentFilename, "MLB"))
	require.NoError(t, err)
	assert.Equal(t, http.MethodGet, req.Method)
	assert.True(t, req.Context() == ctx, "the request must carry the caller's context")
	assert.Equal(t, "Bearer "+testAccessToken, req.Header.Get("Authorization"))
	assert.Equal(t, utils.HTTPUserAgent, req.Header.Get("User-Agent"))
	assert.Equal(t, attachmentURL(testAttachmentFilename, "MLB"), req.URL.String())

	rejected := []struct {
		label string
		url   string
	}{
		{"another host", "https://evil.example/messages/attachments/x.png?site_id=MLB&tag=post_sale"},
		{"another path", apiBaseURL + "/orders/1"},
		{"host prefix trick", "https://api.mercadolibre.com.evil.example/messages/attachments/x.png?site_id=MLB&tag=post_sale"},
		{"plain http", "http://api.mercadolibre.com/messages/attachments/x.png?site_id=MLB&tag=post_sale"},
		{"user info", "https://evil@api.mercadolibre.com/messages/attachments/x.png?site_id=MLB&tag=post_sale"},
		{"path traversal", apiBaseURL + "/messages/attachments/../orders/1?site_id=MLB&tag=post_sale"},
		{"encoded slash", apiBaseURL + "/messages/attachments/..%2Forders%2F1?site_id=MLB&tag=post_sale"},
		{"dot filename", apiBaseURL + "/messages/attachments/..?site_id=MLB&tag=post_sale"},
		{"empty filename", apiBaseURL + "/messages/attachments/?site_id=MLB&tag=post_sale"},
		{"invalid site", apiBaseURL + "/messages/attachments/x.png?site_id=mlb&tag=post_sale"},
		{"missing tag", apiBaseURL + "/messages/attachments/x.png?site_id=MLB"},
		{"unparseable", "://not a url"},
	}
	for _, tc := range rejected {
		req, err := h.BuildDownloadMediaRequest(ctx, nil, channel, tc.url)
		assert.Error(t, err, tc.label)
		assert.Nil(t, req, tc.label)
	}

	t.Run("empty token", func(t *testing.T) {
		noToken := newMLChannel(map[string]interface{}{configAccessToken: nil})
		req, err := h.BuildDownloadMediaRequest(ctx, nil, noToken, attachmentURL(testAttachmentFilename, "MLB"))
		assert.Error(t, err)
		assert.Nil(t, req)
	})
}
