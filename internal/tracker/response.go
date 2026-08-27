package tracker

import (
	"encoding/json"

	"github.com/beneo/matomo-receiver/internal/tracker/dto"
)

// responseBuilder implements ResponseBuilder interface.
//
// Design Decision: Stateless Receiver (No Server-Side Cookies)
//
// Why we don't implement server-side cookie setting (like PHP Matomo's _pk_id/_pk_ses):
// 1. Architecture Simplification: Pure data collection, no session state maintenance
// 2. Cross-Domain Issues: 3rd Party Cookie restrictions in modern browsers (Safari ITP, Firefox ETP)
// 3. Client-Side Dependency: Matomo JS SDK already handles cookie read/write
// 4. Separation of Concerns: Cookie management belongs to client SDK, not collector
//
// Comparison with PHP Matomo:
// - PHP: Tracker domain sets _pk_id cookie (3rd party from tracked site perspective)
// - Go: Completely stateless, relies on client JS to maintain visitor state
// - This design is more suitable for modern browser privacy restrictions
type responseBuilder struct {
	defaultSendImage bool
}

// NewResponseBuilder creates a new ResponseBuilder.
func NewResponseBuilder(defaultSendImage bool) ResponseBuilder {
	return &responseBuilder{
		defaultSendImage: defaultSendImage,
	}
}

// BuildSuccess builds successful tracking response.
// Matches PHP core/Tracker/Response.php behavior.
func (r *responseBuilder) BuildSuccess(sendImage bool, isCORS bool) *Response {
	var resp *dto.TrackerResponse

	if sendImage {
		resp = dto.PixelGIF()
	} else {
		resp = dto.NoContent()
	}

	// Apply CORS headers for non-GET requests (PHP Response.php:104-118)
	if isCORS {
		resp.SetCORSHeaders("*")
	}

	return &Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body:        resp.Body,
		Headers:     resp.Headers,
	}
}

// BuildError builds error response.
func (r *responseBuilder) BuildError(err error, statusCode int, requestID string) *Response {
	resp := dto.ErrorJSON(statusCode, err.Error(), requestID)

	return &Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body:        resp.Body,
		Headers:     resp.Headers,
	}
}

// BuildCORSPreflight builds CORS preflight response.
// Matches PHP core/Tracker.php:110-121 behavior.
func (r *responseBuilder) BuildCORSPreflight() *Response {
	resp := dto.CORSPreflight("*")

	return &Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body:        resp.Body,
		Headers:     resp.Headers,
	}
}

// BuildBulkResponse builds response for bulk tracking.
func (r *responseBuilder) BuildBulkResponse(
	tracked, invalid int,
	invalidIndices []int,
	sendImage bool,
	isCORS bool,
) *Response {
	if !sendImage {
		return r.BuildSuccess(false, isCORS)
	}

	// BulkTracking returns a JSON count response by default. The send_image=0
	// no-response branch is handled separately from Single's pixel behavior.
	bulkResp := dto.NewBulkSuccess(tracked, invalid, invalidIndices)
	body, _ := json.Marshal(bulkResp)

	resp := dto.NewTrackerResponse(200)
	resp.ContentType = "application/json"
	resp.Body = body
	resp.SetCacheControl("no-store")

	if isCORS {
		resp.SetCORSHeaders("*")
	}

	return &Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body:        resp.Body,
		Headers:     resp.Headers,
	}
}

// BuildQueueFullError builds 503 response when queue is full.
func (r *responseBuilder) BuildQueueFullError(requestID string) *Response {
	resp := dto.ErrorJSON(503, "ingest queue full", requestID)
	resp.Headers["Retry-After"] = "1"

	return &Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body:        resp.Body,
		Headers:     resp.Headers,
	}
}

// BuildRequestTooLargeError reports a deterministic atomic-admission failure.
func (r *responseBuilder) BuildRequestTooLargeError(requestID string) *Response {
	resp := dto.ErrorJSON(413, "tracking request exceeds ingest queue capacity", requestID)
	return &Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body:        resp.Body,
		Headers:     resp.Headers,
	}
}

// BuildServiceUnavailableError reports a temporary intake fact-source failure.
func (r *responseBuilder) BuildServiceUnavailableError(requestID string) *Response {
	resp := dto.ErrorJSON(503, "intake validation unavailable", requestID)
	resp.Headers["Retry-After"] = "1"

	return &Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body:        resp.Body,
		Headers:     resp.Headers,
	}
}

// BuildEmptyGETResponse builds response for empty GET requests.
// PHP returns 200 with HTML message; Go returns 204 to be less verbose.
func (r *responseBuilder) BuildEmptyGETResponse() *Response {
	resp := dto.NoContent()
	return &Response{
		StatusCode:  resp.StatusCode,
		ContentType: resp.ContentType,
		Body:        resp.Body,
		Headers:     resp.Headers,
	}
}

// Pixel1x1GIF is exported for backward compatibility.
var Pixel1x1GIF = dto.Pixel1x1GIF
