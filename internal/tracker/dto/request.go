// Package dto contains data transfer objects for the tracker.
package dto

import (
	"net/url"
	"time"
)

// RawRequest represents the raw HTTP request data before parsing.
type RawRequest struct {
	Method      string
	Headers     map[string]string
	QueryParams url.Values
	Body        []byte
	RemoteIP    string
	ReceivedAt  time.Time
}

// GetHeader returns a header value case-insensitively.
func (r *RawRequest) GetHeader(key string) string {
	if r.Headers == nil {
		return ""
	}
	return r.Headers[key]
}

// GetParam returns a query parameter value.
func (r *RawRequest) GetParam(key string) string {
	if r.QueryParams == nil {
		return ""
	}
	return r.QueryParams.Get(key)
}

// HasParam checks if a parameter exists.
func (r *RawRequest) HasParam(key string) bool {
	if r.QueryParams == nil {
		return false
	}
	_, ok := r.QueryParams[key]
	return ok
}

// IsGET returns true if the request method is GET.
func (r *RawRequest) IsGET() bool {
	return r.Method == "GET"
}

// IsPOST returns true if the request method is POST.
func (r *RawRequest) IsPOST() bool {
	return r.Method == "POST"
}

// IsOPTIONS returns true if the request method is OPTIONS.
func (r *RawRequest) IsOPTIONS() bool {
	return r.Method == "OPTIONS"
}

// ContentType returns the Content-Type header.
func (r *RawRequest) ContentType() string {
	return r.GetHeader("Content-Type")
}

// UserAgent returns the User-Agent header.
func (r *RawRequest) UserAgent() string {
	return r.GetHeader("User-Agent")
}

// AcceptLanguage returns the Accept-Language header.
func (r *RawRequest) AcceptLanguage() string {
	return r.GetHeader("Accept-Language")
}

// Origin returns the Origin header for CORS.
func (r *RawRequest) Origin() string {
	return r.GetHeader("Origin")
}
