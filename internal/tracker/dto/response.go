package dto

import "encoding/json"

// TrackerResponse represents the HTTP response to return.
type TrackerResponse struct {
	StatusCode  int
	ContentType string
	Body        []byte
	Headers     map[string]string
}

// NewTrackerResponse creates a new response with default headers.
func NewTrackerResponse(statusCode int) *TrackerResponse {
	return &TrackerResponse{
		StatusCode: statusCode,
		Headers:    make(map[string]string),
	}
}

// SetHeader sets a response header.
func (r *TrackerResponse) SetHeader(key, value string) {
	if r.Headers == nil {
		r.Headers = make(map[string]string)
	}
	r.Headers[key] = value
}

// SetCacheControl sets Cache-Control header.
func (r *TrackerResponse) SetCacheControl(value string) {
	r.SetHeader("Cache-Control", value)
}

// SetCORSHeaders sets CORS headers for cross-origin requests.
func (r *TrackerResponse) SetCORSHeaders(origin string) {
	if origin == "" {
		origin = "*"
	}
	r.SetHeader("Access-Control-Allow-Origin", origin)
	r.SetHeader("Access-Control-Allow-Credentials", "true")
	r.SetHeader("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	r.SetHeader("Access-Control-Allow-Headers", "Content-Type, Authorization")
}

// NoContent creates a 204 No Content response.
func NoContent() *TrackerResponse {
	resp := NewTrackerResponse(204)
	resp.SetCacheControl("no-store")
	return resp
}

// Pixel1x1GIF is the 1x1 transparent GIF pixel.
var Pixel1x1GIF = []byte{
	0x47, 0x49, 0x46, 0x38, 0x39, 0x61, 0x01, 0x00,
	0x01, 0x00, 0x80, 0x00, 0x00, 0x00, 0x00, 0x00,
	0xff, 0xff, 0xff, 0x21, 0xf9, 0x04, 0x01, 0x00,
	0x00, 0x00, 0x00, 0x2c, 0x00, 0x00, 0x00, 0x00,
	0x01, 0x00, 0x01, 0x00, 0x00, 0x02, 0x02, 0x44,
	0x01, 0x00, 0x3b,
}

// PixelGIF creates a 200 OK response with 1x1 GIF pixel.
func PixelGIF() *TrackerResponse {
	resp := NewTrackerResponse(200)
	resp.ContentType = "image/gif"
	resp.Body = Pixel1x1GIF
	resp.SetCacheControl("no-store")
	return resp
}

// CORSPreflight creates a 204 response for CORS preflight.
func CORSPreflight(origin string) *TrackerResponse {
	resp := NoContent()
	resp.SetCORSHeaders(origin)
	resp.SetHeader("Access-Control-Max-Age", "86400")
	return resp
}

// ErrorJSON creates an error response with JSON body.
func ErrorJSON(statusCode int, message string, requestID string) *TrackerResponse {
	resp := NewTrackerResponse(statusCode)
	resp.ContentType = "application/json"
	resp.Body, _ = json.Marshal(struct {
		Error     string `json:"error"`
		RequestID string `json:"request_id"`
	}{
		Error:     message,
		RequestID: requestID,
	})
	return resp
}
