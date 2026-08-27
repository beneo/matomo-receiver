package dto

// BulkRequest represents the JSON payload for bulk tracking.
type BulkRequest struct {
	// Requests is an array of query strings, each representing a tracking request.
	// Format: "?idsite=1&rec=1&..." or "piwik.php?idsite=1&..." or "matomo.php?idsite=1&..."
	Requests []string `json:"requests"`

	// TokenAuth is the authentication token for the entire bulk request.
	// When provided, applies to all requests in the batch.
	TokenAuth string `json:"token_auth,omitempty"`

	// SentAt is the client-side timestamp when the bulk request was sent.
	// Format: "YYYY-MM-DD HH:MM:SS"
	SentAt string `json:"sent_at,omitempty"`

	// SendImage controls whether to return a tracking pixel.
	// 0 = 204 No Content, 1 = 1x1 GIF (only applies to bulk response)
	SendImage *int `json:"send_image,omitempty"`
}

// ShouldSendImage returns whether the bulk response should include a pixel.
func (b *BulkRequest) ShouldSendImage(defaultValue bool) bool {
	if b.SendImage == nil {
		return defaultValue
	}
	return *b.SendImage == 1
}

// ShouldSendResponse matches BulkTracking's outer send_image switch: responses
// are enabled by default and disabled only by send_image=0.
func (b *BulkRequest) ShouldSendResponse() bool {
	return b.SendImage == nil || *b.SendImage != 0
}

// HasTokenAuth returns whether a token_auth was provided.
func (b *BulkRequest) HasTokenAuth() bool {
	return b.TokenAuth != ""
}

// BulkResponse represents the response for a bulk tracking request.
type BulkResponse struct {
	// Status is "success" or "error"
	Status string `json:"status"`

	// Tracked is the number of successfully tracked requests.
	Tracked int `json:"tracked"`

	// Invalid is the number of invalid/skipped requests.
	Invalid int `json:"invalid"`

	// InvalidIndices is disclosed only for an authenticated super user.
	InvalidIndices []int `json:"invalid_indices,omitempty"`

	// Error message if status is "error"
	Error string `json:"error,omitempty"`
}

// NewBulkSuccess creates a successful bulk response.
func NewBulkSuccess(tracked, invalid int, invalidIndices []int) *BulkResponse {
	return &BulkResponse{
		Status:         "success",
		Tracked:        tracked,
		Invalid:        invalid,
		InvalidIndices: invalidIndices,
	}
}

// NewBulkError creates an error bulk response.
func NewBulkError(err string) *BulkResponse {
	return &BulkResponse{
		Status: "error",
		Error:  err,
	}
}
