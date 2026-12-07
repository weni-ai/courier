package mercadolivre

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/utils"
)

const attachmentPathPrefix = "/messages/attachments/"

var (
	attachmentFilenameRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{1,255}$`)
	siteIDRegex             = regexp.MustCompile(`^[A-Z]{3}$`)

	errNotAttachmentURL   = errors.New("not a Mercado Livre attachment URL")
	errMissingAccessToken = errors.New("missing access_token")
)

// attachmentURL is the download URL of an attachment; the filename and site must already be validated
func attachmentURL(filename, site string) string {
	query := url.Values{queryTag: []string{tagPostSale}, querySiteID: []string{site}}
	return apiBaseURL + attachmentPathPrefix + filename + "?" + query.Encode()
}

// BuildDownloadMediaRequest adds the seller's token only to ML attachment URLs, so it never reaches another host
func (h *handler) BuildDownloadMediaRequest(ctx context.Context, b courier.Backend, channel courier.Channel, attachmentURL string) (*http.Request, error) {
	if !isAttachmentURL(attachmentURL) {
		return nil, errNotAttachmentURL
	}

	token := channel.StringConfigForKey(configAccessToken, "")
	if token == "" {
		return nil, errMissingAccessToken
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, attachmentURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set(headerAuthorization, bearerPrefix+token)
	req.Header.Set(headerUserAgent, utils.HTTPUserAgent)
	return req, nil
}

func isAttachmentURL(raw string) bool {
	base, err := url.Parse(apiBaseURL)
	if err != nil {
		return false
	}
	target, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if target.Scheme != base.Scheme || target.Host != base.Host || target.User != nil || target.RawPath != "" {
		return false
	}
	if !strings.HasPrefix(target.Path, attachmentPathPrefix) {
		return false
	}

	if !validAttachmentFilename(strings.TrimPrefix(target.Path, attachmentPathPrefix)) {
		return false
	}

	query := target.Query()
	return query.Get(queryTag) == tagPostSale && siteIDRegex.MatchString(query.Get(querySiteID))
}

// validAttachmentFilename accepts ML's system-generated attachment IDs, which can be put in a URL path as they are
func validAttachmentFilename(filename string) bool {
	return filename != "." && filename != ".." && attachmentFilenameRegex.MatchString(filename)
}
