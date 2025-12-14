package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/tracker/dto"
)

// BulkHandler handles bulk tracking requests.
// Implements PHP plugins/BulkTracking behavior.
type BulkHandler struct {
	parser           RequestParser
	defaultSendImage bool
}

// NewBulkHandler creates a new bulk handler.
func NewBulkHandler(parser RequestParser, defaultSendImage bool) *BulkHandler {
	return &BulkHandler{
		parser:           parser,
		defaultSendImage: defaultSendImage,
	}
}

// BulkResult contains the result of processing a bulk request.
type BulkResult struct {
	Events    []model.Event
	SendImage bool
	Tracked   int      // Number of successfully parsed requests
	Invalid   int      // Number of skipped/invalid requests
	Errors    []string // Error messages for invalid requests (for debugging)
}

// Process handles a bulk tracking request.
// Matches PHP plugins/BulkTracking/Tracker/Requests.php behavior.
func (h *BulkHandler) Process(ctx context.Context, req *RequestMeta) (*BulkResult, error) {
	var body dto.BulkRequest
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil, errors.New("invalid JSON payload")
	}

	if len(body.Requests) == 0 {
		return nil, errors.New("bulk payload has no requests")
	}

	result := &BulkResult{
		Events:    make([]model.Event, 0, len(body.Requests)),
		SendImage: body.ShouldSendImage(h.defaultSendImage),
		Errors:    make([]string, 0),
	}

	// Parse sent_at for default time (PHP: uses this as fallback timestamp)
	var defaultTime time.Time
	if body.SentAt != "" {
		if sentAt, err := time.ParseInLocation("2006-01-02 15:04:05", body.SentAt, time.Local); err == nil {
			defaultTime = sentAt
		}
	}

	for i, r := range body.Requests {
		evt, requestSendImage, err := h.processRequest(ctx, req, r, defaultTime, &body)
		if err != nil {
			// PHP behavior: skip invalid requests, don't fail entire batch
			result.Invalid++
			result.Errors = append(result.Errors,
				formatBulkError(i, r, err))
			continue
		}

		result.Events = append(result.Events, evt)
		result.Tracked++

		// Per-request send_image=1 overrides bulk-level setting
		// Note: requestSendImage is nil if not specified, true if send_image=1
		if requestSendImage != nil && *requestSendImage {
			result.SendImage = true
		}
	}

	if result.Tracked == 0 {
		return nil, errors.New("no valid requests in bulk payload")
	}

	return result, nil
}

// processRequest processes a single request from the bulk payload.
// Returns the event, a pointer to send_image (nil if not specified), and error.
func (h *BulkHandler) processRequest(
	ctx context.Context,
	parentReq *RequestMeta,
	rawRequest string,
	defaultTime time.Time,
	bulkBody *dto.BulkRequest,
) (model.Event, *bool, error) {
	// Skip empty requests (PHP tolerance)
	rawRequest = strings.TrimSpace(rawRequest)
	if rawRequest == "" {
		return model.Event{}, nil, errors.New("empty request")
	}

	// Parse the query string
	values, err := ParseBulkRequestString(rawRequest)
	if err != nil {
		return model.Event{}, nil, err
	}

	// Determine send_image for this request (nil if not specified)
	var sendImage *bool
	if si := values.Get("send_image"); si != "" {
		v := si != "0" && strings.ToLower(si) != "false"
		sendImage = &v
	}

	// Build RequestMeta for this individual request
	receivedAt := parentReq.ReceivedAt
	if !defaultTime.IsZero() {
		receivedAt = defaultTime
	}

	subReq := &RequestMeta{
		Method:      parentReq.Method,
		Headers:     parentReq.Headers,
		QueryParams: values,
		RemoteIP:    parentReq.RemoteIP,
		ReceivedAt:  receivedAt,
	}

	// Parse using the strict parser
	parsed, err := h.parser.Parse(ctx, subReq)
	if err != nil {
		return model.Event{}, sendImage, err
	}

	// Apply bulk-level token_auth if provided and request doesn't have one
	// PHP: BulkTracking/Tracker/Requests.php:19-40
	if bulkBody.HasTokenAuth() && parsed.TokenAuth == "" {
		parsed.TokenAuth = bulkBody.TokenAuth
		parsed.IsAuthenticated = true
	}

	// Convert to model.Event
	evt := parsedRequestToModelEvent(parsed)
	return evt, sendImage, nil
}

// ParseBulkRequestString parses a single request from bulk payload.
// Handles various Matomo bulk formats:
// - "?idsite=1&rec=1&..."
// - "piwik.php?idsite=1&rec=1&..."
// - "matomo.php?idsite=1&rec=1&..."
// - "idsite=1&rec=1&..." (raw query string)
func ParseBulkRequestString(raw string) (url.Values, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, errors.New("empty request string")
	}

	// Strip common prefixes
	prefixes := []string{
		"piwik.php?",
		"matomo.php?",
		"/piwik.php?",
		"/matomo.php?",
		"?",
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(raw, prefix) {
			raw = raw[len(prefix):]
			break
		}
	}

	return url.ParseQuery(raw)
}

// formatBulkError formats an error message for a bulk request.
func formatBulkError(index int, request string, err error) string {
	// Truncate request for logging
	if len(request) > 100 {
		request = request[:100] + "..."
	}
	return "request[" + string(rune('0'+index%10)) + "]: " + err.Error()
}

// IsBulkRequest detects if a request is a bulk tracking request.
// PHP detects bulk by Content-Type and presence of "requests" in body.
func IsBulkRequest(req *RequestMeta) bool {
	ct := getHeader(req.Headers, "Content-Type")
	if !strings.Contains(ct, "application/json") {
		return false
	}
	if len(req.Body) == 0 {
		return false
	}
	// Quick check for "requests" key in JSON
	return strings.Contains(strings.ToLower(string(req.Body)), `"requests"`)
}

