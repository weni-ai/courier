package mercadolivre

import (
	"bufio"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/utils"
)

// apiBaseURL is a variable so tests can point it at a stub
var apiBaseURL = "https://api.mercadolibre.com"

const (
	fetchLogDescription      = "Fetch ML Resource"
	fetchLogErrorDescription = "Fetch ML Resource Error"

	headerContentMissing = "X-Content-Missing"
	headerAuthorization  = "Authorization"
	headerAccept         = "Accept"
	headerUserAgent      = "User-Agent"
	bearerPrefix         = "Bearer "
	contentTypeJSON      = "application/json"

	queryTag        = "tag"
	queryMarkAsRead = "mark_as_read"
	querySiteID     = "site_id"
	queryAPIVersion = "api_version"

	tagPostSale         = "post_sale"
	markAsReadFalse     = "false"
	questionsAPIVersion = "4"
)

// fetchStatus is what a worker does with the result of an ML read
type fetchStatus int

const (
	fetchOK fetchStatus = iota
	fetchRetry
	fetchNotFound
	fetchRejected
)

var authorizationHeaderRegex = regexp.MustCompile(`(?mi)^(authorization:)[^\r\n]*`)

// fetch makes one authenticated GET against the ML API. The returned channel log never carries the token.
func (h *handler) fetch(ctx context.Context, channel courier.Channel, token, path string, query url.Values) (*utils.RequestResponse, *courier.ChannelLog, fetchStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, mlRequestTimeout)
	defer cancel()

	target := apiBaseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		log := courier.NewChannelLog(fetchLogErrorDescription, channel, courier.NilMsgID, http.MethodGet, apiBaseURL+path, 0, "", "", 0, err)
		return nil, log, fetchRejected, err
	}
	req.Header.Set(headerAuthorization, bearerPrefix+token)
	req.Header.Set(headerAccept, contentTypeJSON)

	rr, err := utils.MakeHTTPRequest(req)
	log := courier.NewChannelLogFromRR(fetchLogDescription, channel, courier.NilMsgID, redactAuthorization(rr)).WithError(fetchLogErrorDescription, err)

	return rr, log, classifyStatus(rr, err), err
}

// classifyStatus maps an ML response to what the worker does next: transient failures and expired tokens are retried
func classifyStatus(rr *utils.RequestResponse, err error) fetchStatus {
	if rr == nil {
		return fetchRetry
	}

	switch code := rr.StatusCode; {
	case code/100 == 2 && err == nil:
		return fetchOK
	case code == 0, code == http.StatusUnauthorized, code == http.StatusTooManyRequests, code >= 500:
		return fetchRetry
	case code == http.StatusNotFound:
		return fetchNotFound
	case code/100 == 4:
		return fetchRejected
	default:
		return fetchRetry
	}
}

// redactAuthorization returns a copy of rr whose request dump has the Authorization header value replaced
func redactAuthorization(rr *utils.RequestResponse) *utils.RequestResponse {
	if rr == nil {
		return &utils.RequestResponse{}
	}
	redacted := *rr
	redacted.Request = authorizationHeaderRegex.ReplaceAllString(rr.Request, "${1} "+redactedHeaderValue)
	return &redacted
}

// responseHeader reads a header back from the response dump, since RequestResponse keeps no headers
func responseHeader(rr *utils.RequestResponse, name string) string {
	if rr == nil || rr.Response == "" {
		return ""
	}
	resp, err := http.ReadResponse(bufio.NewReader(strings.NewReader(rr.Response)), nil)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	return resp.Header.Get(name)
}
