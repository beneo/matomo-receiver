package handler

import (
	"context"
	"net/url"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"github.com/beneo/matomo-receiver/internal/tracker"
)

// TrackerAdapter adapts Hertz requests to the Tracker interface.
type TrackerAdapter struct {
	tracker tracker.Tracker
}

// NewTrackerAdapter creates a new adapter for the tracker.
func NewTrackerAdapter(t tracker.Tracker) *TrackerAdapter {
	return &TrackerAdapter{tracker: t}
}

// Handle handles tracking requests via the new Tracker interface.
func (a *TrackerAdapter) Handle(ctx context.Context, c *app.RequestContext) {
	// Build RequestMeta from Hertz request
	req := a.buildRequestMeta(c)

	// Call tracker
	resp, err := a.tracker.Handle(ctx, req)
	if err != nil {
		// This shouldn't happen as tracker returns errors in Response
		c.JSON(500, map[string]string{"error": err.Error()})
		return
	}

	// Write response
	a.writeResponse(c, resp)
}

// buildRequestMeta extracts request metadata from Hertz context.
func (a *TrackerAdapter) buildRequestMeta(c *app.RequestContext) *tracker.RequestMeta {
	// Collect headers
	headers := make(map[string]string)
	c.Request.Header.VisitAll(func(key, value []byte) {
		headers[string(key)] = string(value)
	})

	// Collect query params
	queryParams := url.Values{}
	c.URI().QueryArgs().VisitAll(func(key, value []byte) {
		queryParams.Add(string(key), string(value))
	})

	// Also collect POST form params
	if c.IsPost() {
		c.PostArgs().VisitAll(func(key, value []byte) {
			queryParams.Add(string(key), string(value))
		})
	}

	return &tracker.RequestMeta{
		Method:      string(c.Method()),
		Headers:     headers,
		QueryParams: queryParams,
		Body:        c.Request.Body(),
		RemoteIP:    extractClientIP(c),
		ReceivedAt:  time.Now(),
	}
}

// writeResponse writes the tracker response to Hertz context.
func (a *TrackerAdapter) writeResponse(c *app.RequestContext, resp *tracker.Response) {
	// Set headers
	for key, value := range resp.Headers {
		c.Response.Header.Set(key, value)
	}

	// Set content type if specified
	if resp.ContentType != "" {
		c.SetContentType(resp.ContentType)
	}

	// Set status and body
	c.SetStatusCode(resp.StatusCode)
	if len(resp.Body) > 0 {
		c.Response.SetBodyRaw(resp.Body)
	}
}

// extractClientIP extracts the client IP from the request.
// Uses Hertz's built-in ClientIP() which handles X-Forwarded-For and X-Real-IP.
// Returns "0.0.0.0" as default (matching PHP Matomo behavior) to ensure location_ip is never NULL.
func extractClientIP(c *app.RequestContext) string {
	// Hertz ClientIP() already handles:
	// 1. X-Forwarded-For header (first IP)
	// 2. X-Real-IP header
	// 3. RemoteAddr fallback
	if ip := c.ClientIP(); ip != "" {
		return ip
	}

	// PHP Matomo default: "0.0.0.0" when IP cannot be determined
	// See: core/IP.php:getIpFromHeader() - $default = '0.0.0.0'
	return "0.0.0.0"
}
