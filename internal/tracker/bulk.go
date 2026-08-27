package tracker

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"

	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/tracker/dto"
)

// EnrichFunc is a function that enriches a parsed request with device detection, GeoIP, etc.
type EnrichFunc func(req *ParsedRequest)

// HitProcessor runs the shared Single/Bulk intake path for one hit.
type HitProcessor func(ctx context.Context, req *RequestMeta) (model.Event, error)

// BulkHandler handles bulk tracking requests.
// Implements PHP plugins/BulkTracking behavior.
type BulkHandler struct {
	parser           RequestParser
	defaultSendImage bool
	enrichFunc       EnrichFunc
	hitProcessor     HitProcessor
}

// NewBulkHandler creates a new bulk handler.
func NewBulkHandler(parser RequestParser, defaultSendImage bool) *BulkHandler {
	return &BulkHandler{
		parser:           parser,
		defaultSendImage: defaultSendImage,
	}
}

// SetEnrichFunc sets the enrichment function for parsed requests.
func (h *BulkHandler) SetEnrichFunc(fn EnrichFunc) {
	h.enrichFunc = fn
}

// SetHitProcessor sets the shared intake path used by production Bulk hits.
func (h *BulkHandler) SetHitProcessor(fn HitProcessor) {
	h.hitProcessor = fn
}

// BulkResult contains the result of processing a bulk request.
type BulkResult struct {
	Events         []model.Event
	SendImage      bool
	TokenAuth      string
	Tracked        int      // Number of successfully parsed requests
	Invalid        int      // Number of skipped/invalid requests
	InvalidIndices []int    // Original positions of skipped/invalid requests
	Errors         []string // Error messages for invalid requests (for debugging)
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
		Events:         make([]model.Event, 0, len(body.Requests)),
		SendImage:      body.ShouldSendResponse(),
		TokenAuth:      body.TokenAuth,
		InvalidIndices: make([]int, 0),
		Errors:         make([]string, 0),
	}

	for i, r := range body.Requests {
		evt, _, err := h.processRequest(ctx, req, r, &body)
		if err != nil {
			if errors.Is(err, errIntakeUnavailable) {
				return result, err
			}
			if errors.Is(err, errHitExcluded) {
				result.Tracked++
				continue
			}
			// PHP behavior: skip invalid requests, don't fail entire batch
			result.Invalid++
			result.InvalidIndices = append(result.InvalidIndices, i)
			result.Errors = append(result.Errors,
				formatBulkError(i, r, err))
			continue
		}

		result.Events = append(result.Events, evt)
		result.Tracked++
	}

	return result, nil
}

// processRequest processes a single request from the bulk payload.
// Returns the event, a pointer to send_image (nil if not specified), and error.
func (h *BulkHandler) processRequest(
	ctx context.Context,
	parentReq *RequestMeta,
	rawRequest string,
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

	// PHP constructs every child Request with the outer token, so it wins over
	// any token_auth embedded in the child query string.
	if bulkBody.HasTokenAuth() {
		values.Set("token_auth", bulkBody.TokenAuth)
	}

	// Build RequestMeta for this individual request
	subReq := &RequestMeta{
		Method:      parentReq.Method,
		Headers:     parentReq.Headers,
		QueryParams: values,
		RemoteIP:    parentReq.RemoteIP,
		ReceivedAt:  parentReq.ReceivedAt,
	}
	if h.hitProcessor != nil {
		evt, err := h.hitProcessor(ctx, subReq)
		return evt, sendImage, err
	}

	// Parse using the strict parser
	parsed, err := h.parser.Parse(ctx, subReq)
	if err != nil {
		return model.Event{}, sendImage, err
	}

	// Enrich request with device detection, GeoIP, referrer (if enrichFunc is set)
	if h.enrichFunc != nil {
		h.enrichFunc(parsed)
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
// PHP detects BulkTracking from the raw body, independent of Content-Type.
func IsBulkRequest(req *RequestMeta) bool {
	if len(req.Body) == 0 {
		return false
	}
	var envelope struct {
		Requests json.RawMessage `json:"requests"`
	}
	if err := json.Unmarshal(req.Body, &envelope); err != nil || len(envelope.Requests) == 0 {
		return false
	}
	var requests []json.RawMessage
	return json.Unmarshal(envelope.Requests, &requests) == nil && len(requests) > 0
}
