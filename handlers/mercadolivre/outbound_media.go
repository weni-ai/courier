package mercadolivre

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httputil"
	"net/textproto"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/nyaruka/courier"
	"github.com/nyaruka/courier/handlers"
	"github.com/nyaruka/courier/utils"
)

const (
	maxOutboundAttachments    = 25
	attachmentTransferTimeout = 25 * time.Second
	maxUploadResponseBytes    = 64 * 1024

	attachmentsUploadPath   = "/messages/attachments"
	uploadFieldName         = "file"
	generatedFilenameFormat = "attachment-%d.%s"
	schemeHTTPS             = "https"
	schemeHTTP              = "http"

	fetchAttachmentLogDescription       = "Fetch Attachment"
	fetchAttachmentLogErrorDescription  = "Fetch Attachment Error"
	uploadAttachmentLogDescription      = "Upload ML Attachment"
	uploadAttachmentLogErrorDescription = "Upload ML Attachment Error"

	reasonAttachmentTypeUnsupported = "attachment_type_unsupported"
	reasonAttachmentURLInvalid      = "attachment_url_invalid"
	reasonTooManyAttachments        = "too_many_attachments"
	reasonAttachmentTooLarge        = "attachment_too_large"
	reasonAttachmentUnavailable     = "attachment_unavailable"
	reasonAttachmentDownloadFailed  = "attachment_download_failed"
	reasonAttachmentEmpty           = "attachment_empty"
)

// tests lower this to exercise the cap without 25 MiB fixtures
var maxOutboundAttachmentBytes int64 = 25 * 1024 * 1024

// outboundAttachmentExtensions are the formats ML takes, by declared type; the first extension names generated files
var outboundAttachmentExtensions = map[string][]string{
	"image/jpeg":      {"jpg", "jpeg"},
	"image/jpg":       {"jpg", "jpeg"},
	"image/png":       {"png"},
	"image/gif":       {"gif"},
	"image/heif":      {"heif"},
	"image/heic":      {"heic"},
	"application/pdf": {"pdf"},
}

// ML refuses filenames with / or \ or over 200 characters
var uploadFilenameRegex = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

var (
	errAttachmentTooLarge = errors.New("attachment larger than the Mercado Livre limit")
	errAttachmentEmpty    = errors.New("attachment is empty")
)

type outboundAttachment struct {
	index       int
	contentType string
	url         string
}

// parseOutboundAttachments validates every attachment before any call, so a message ML cannot take moves no file
func parseOutboundAttachments(attachments []string) ([]outboundAttachment, sendResult, bool) {
	if len(attachments) > maxOutboundAttachments {
		return nil, sendResult{outcome: sendOutcomeAttachmentRejected, reason: reasonTooManyAttachments}, true
	}

	parsed := make([]outboundAttachment, 0, len(attachments))
	for index, attachment := range attachments {
		contentType, rawURL := handlers.SplitAttachment(attachment)
		contentType = strings.ToLower(contentType)
		if _, supported := outboundAttachmentExtensions[contentType]; !supported {
			return nil, sendResult{outcome: sendOutcomeAttachmentRejected, reason: reasonAttachmentTypeUnsupported}.withAttachment(index), true
		}
		target, err := url.Parse(rawURL)
		if err != nil || (target.Scheme != schemeHTTPS && target.Scheme != schemeHTTP) || target.Host == "" || target.User != nil {
			return nil, sendResult{outcome: sendOutcomeAttachmentRejected, reason: reasonAttachmentURLInvalid}.withAttachment(index), true
		}
		parsed = append(parsed, outboundAttachment{index: index, contentType: contentType, url: rawURL})
	}
	return parsed, sendResult{}, false
}

// transferAttachment downloads one attachment from Courier's storage and uploads it to ML, returning its ML ID
func (h *handler) transferAttachment(ctx context.Context, run *sendRun, attachment outboundAttachment, site string) (string, sendResult, bool) {
	data, result, ok := h.downloadAttachment(ctx, run, attachment)
	if !ok {
		return "", result.withAttachment(attachment.index), false
	}
	id, result, ok := h.uploadAttachment(ctx, run, attachment, site, data)
	if !ok {
		return "", result.withAttachment(attachment.index), false
	}
	return id, sendResult{}, true
}

// downloadAttachment reads the file through a capped reader. The host is Courier's storage, so the request never
// carries the ML token, and its log never carries the URL's query, which holds the storage signature.
func (h *handler) downloadAttachment(ctx context.Context, run *sendRun, attachment outboundAttachment) ([]byte, sendResult, bool) {
	ctx, cancel := context.WithTimeout(ctx, attachmentTransferTimeout)
	defer cancel()

	logURL := urlWithoutQuery(attachment.url)
	run.lastStatus = 0
	start := time.Now()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, attachment.url, nil)
	if err != nil {
		err = withoutURL(err)
		run.addLog(courier.NewChannelLog(fetchAttachmentLogErrorDescription, run.channel, run.msg.ID(), http.MethodGet, logURL, 0, "", "", 0, err))
		return nil, run.result(sendOutcomeAttachmentRejected, reasonAttachmentURLInvalid).withError(err), false
	}
	req.Header.Set(headerUserAgent, utils.HTTPUserAgent)
	requestLog := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\n%s: %s\r\n\r\n", req.URL.EscapedPath(), req.URL.Host, headerUserAgent, utils.HTTPUserAgent)

	resp, err := utils.GetHTTPClient().Do(req)
	if err != nil {
		err = withoutURL(err)
		run.addLog(courier.NewChannelLog(fetchAttachmentLogErrorDescription, run.channel, run.msg.ID(), http.MethodGet, logURL, 0, requestLog, "", time.Since(start), err))
		return nil, run.result(sendOutcomeTemporary, reasonAttachmentDownloadFailed).withError(err), false
	}
	defer resp.Body.Close()
	run.lastStatus = resp.StatusCode

	var data []byte
	result, ok := sendResult{}, true
	switch {
	case resp.StatusCode/100 == 4:
		result, ok = run.result(sendOutcomeAttachmentRejected, reasonAttachmentUnavailable).withError(statusError(resp.StatusCode)), false
	case resp.StatusCode/100 != 2:
		result, ok = run.result(sendOutcomeTemporary, reasonAttachmentDownloadFailed).withError(statusError(resp.StatusCode)), false
	case resp.ContentLength > maxOutboundAttachmentBytes:
		result, ok = run.result(sendOutcomeAttachmentRejected, reasonAttachmentTooLarge).withError(errAttachmentTooLarge), false
	default:
		data, err = io.ReadAll(io.LimitReader(resp.Body, maxOutboundAttachmentBytes+1))
		switch {
		case err != nil:
			result, ok = run.result(sendOutcomeTemporary, reasonAttachmentDownloadFailed).withError(withoutURL(err)), false
		case int64(len(data)) > maxOutboundAttachmentBytes:
			result, ok = run.result(sendOutcomeAttachmentRejected, reasonAttachmentTooLarge).withError(errAttachmentTooLarge), false
		case len(data) == 0:
			result, ok = run.result(sendOutcomeAttachmentRejected, reasonAttachmentEmpty).withError(errAttachmentEmpty), false
		}
	}

	description := fetchAttachmentLogDescription
	if !ok {
		description = fetchAttachmentLogErrorDescription
	}
	run.addLog(courier.NewChannelLog(description, run.channel, run.msg.ID(), http.MethodGet, logURL, resp.StatusCode,
		requestLog, responseHeaders(resp), time.Since(start), result.err))
	if !ok {
		return nil, result, false
	}
	return data, result, true
}

// uploadAttachment posts the file to ML, repeated while ML answers 429. A failed upload only leaves an orphan file,
// which ML deletes after 48 hours.
func (h *handler) uploadAttachment(ctx context.Context, run *sendRun, attachment outboundAttachment, site string, data []byte) (string, sendResult, bool) {
	filename := uploadFilename(attachment)
	query := url.Values{querySiteID: []string{site}, queryTag: []string{tagPostSale}}

	var body []byte
	var err error
	retryOnRateLimit(ctx, run, func() int {
		run.lastStatus, body, err = h.postAttachment(ctx, run, query, filename, attachment.contentType, data)
		return run.lastStatus
	})

	code := run.lastStatus
	switch {
	case code/100 == 2 && err == nil:
		id := uploadedAttachmentID(body)
		if !validAttachmentFilename(id) {
			return "", run.result(sendOutcomeTemporary, reasonProviderInvalidBody), false
		}
		return id, sendResult{}, true
	case code/100 == 4 && code != http.StatusUnauthorized && code != http.StatusTooManyRequests:
		return "", run.result(sendOutcomeAttachmentRejected, fmt.Sprintf(reasonProviderRejectedFmt, code)).withError(err), false
	}
	return "", run.temporaryFailure(err), false
}

// postAttachment makes one multipart upload. The body is built from the downloaded bytes for each attempt, and its
// channel log describes the file instead of carrying it.
func (h *handler) postAttachment(ctx context.Context, run *sendRun, query url.Values, filename, contentType string, data []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, attachmentTransferTimeout)
	defer cancel()

	target := apiBaseURL + attachmentsUploadPath + "?" + query.Encode()
	start := time.Now()

	head, tail, formContentType, err := multipartEnvelope(filename, contentType)
	if err != nil {
		run.addLog(courier.NewChannelLog(uploadAttachmentLogErrorDescription, run.channel, run.msg.ID(), http.MethodPost, target, 0, "", "", 0, err))
		return 0, nil, err
	}
	reader := io.MultiReader(bytes.NewReader(head), bytes.NewReader(data), bytes.NewReader(tail))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, reader)
	if err != nil {
		run.addLog(courier.NewChannelLog(uploadAttachmentLogErrorDescription, run.channel, run.msg.ID(), http.MethodPost, target, 0, "", "", 0, err))
		return 0, nil, err
	}
	req.ContentLength = int64(len(head) + len(data) + len(tail))
	req.Header.Set(headerAuthorization, bearerPrefix+run.token)
	req.Header.Set(headerAccept, contentTypeJSON)
	req.Header.Set(headerContentType, formContentType)
	req.Header.Set(headerUserAgent, utils.HTTPUserAgent)

	requestLog := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: %s\r\n%s: %s\r\n%s: %s\r\n\r\n%s: filename=%s type=%s size=%d bytes",
		req.URL.RequestURI(), req.URL.Host, headerAuthorization, redactedHeaderValue, headerContentType, formContentType,
		uploadFieldName, filename, contentType, len(data))

	resp, err := utils.GetHTTPClient().Do(req)
	if err != nil {
		run.addLog(courier.NewChannelLog(uploadAttachmentLogErrorDescription, run.channel, run.msg.ID(), http.MethodPost, target, 0, requestLog, "", time.Since(start), err))
		return 0, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUploadResponseBytes))
	if err == nil && resp.StatusCode/100 != 2 {
		err = statusError(resp.StatusCode)
	}
	description := uploadAttachmentLogDescription
	if err != nil {
		description = uploadAttachmentLogErrorDescription
	}
	run.addLog(courier.NewChannelLog(description, run.channel, run.msg.ID(), http.MethodPost, target, resp.StatusCode,
		requestLog, responseHeaders(resp)+string(body), time.Since(start), err))
	return resp.StatusCode, body, err
}

// multipartEnvelope is the multipart body around the file: the part header before it and the closing boundary after
func multipartEnvelope(filename, contentType string) ([]byte, []byte, string, error) {
	buffer := &bytes.Buffer{}
	writer := multipart.NewWriter(buffer)

	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="%s"`, uploadFieldName, filename))
	header.Set(headerContentType, contentType)
	if _, err := writer.CreatePart(header); err != nil {
		return nil, nil, "", err
	}
	head := append([]byte(nil), buffer.Bytes()...)

	buffer.Reset()
	if err := writer.Close(); err != nil {
		return nil, nil, "", err
	}
	return head, buffer.Bytes(), writer.FormDataContentType(), nil
}

// uploadFilename keeps the URL's base name when ML takes it and it carries an extension of the declared type, so the
// buyer sees the agent's file name; otherwise the name is generated
func uploadFilename(attachment outboundAttachment) string {
	extensions := outboundAttachmentExtensions[attachment.contentType]
	if target, err := url.Parse(attachment.url); err == nil {
		name := path.Base(target.Path)
		if name != "." && name != ".." && uploadFilenameRegex.MatchString(name) {
			extension := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
			for _, allowed := range extensions {
				if extension == allowed {
					return name
				}
			}
		}
	}
	return fmt.Sprintf(generatedFilenameFormat, attachment.index, extensions[0])
}

func uploadedAttachmentID(body []byte) string {
	raw := struct {
		ID interface{} `json:"id"`
	}{}
	if decodeJSON(body, &raw) != nil {
		return ""
	}
	id, _ := decimalString(raw.ID)
	return id
}

func urlWithoutQuery(raw string) string {
	target, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	target.RawQuery, target.Fragment, target.User = "", "", nil
	return target.String()
}

// withoutURL drops the URL that the HTTP client puts in its errors, since a presigned URL carries its signature
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err
	}
	return err
}

func statusError(code int) error {
	return fmt.Errorf("received non 200 status: %d", code)
}

// responseHeaders is the status line and headers of a response, without its body
func responseHeaders(resp *http.Response) string {
	dump, err := httputil.DumpResponse(resp, false)
	if err != nil {
		return ""
	}
	return string(dump)
}
