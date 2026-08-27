package tracker

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestParseBulkRequestString(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantSite string
		wantErr  bool
	}{
		{
			name:     "raw query string",
			input:    "idsite=1&rec=1&url=https://example.com",
			wantSite: "1",
			wantErr:  false,
		},
		{
			name:     "with question mark prefix",
			input:    "?idsite=2&rec=1&url=https://example.com",
			wantSite: "2",
			wantErr:  false,
		},
		{
			name:     "piwik.php prefix",
			input:    "piwik.php?idsite=3&rec=1&url=https://example.com",
			wantSite: "3",
			wantErr:  false,
		},
		{
			name:     "matomo.php prefix",
			input:    "matomo.php?idsite=4&rec=1&url=https://example.com",
			wantSite: "4",
			wantErr:  false,
		},
		{
			name:     "/piwik.php prefix",
			input:    "/piwik.php?idsite=5&rec=1&url=https://example.com",
			wantSite: "5",
			wantErr:  false,
		},
		{
			name:     "/matomo.php prefix",
			input:    "/matomo.php?idsite=6&rec=1&url=https://example.com",
			wantSite: "6",
			wantErr:  false,
		},
		{
			name:    "empty string",
			input:   "",
			wantErr: true,
		},
		{
			name:    "whitespace only",
			input:   "   ",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values, err := ParseBulkRequestString(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Error("expected error but got nil")
				}
				return
			}
			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}
			if values.Get("idsite") != tt.wantSite {
				t.Errorf("expected idsite=%s but got %s", tt.wantSite, values.Get("idsite"))
			}
		})
	}
}

func TestIsBulkRequest(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		body        string
		want        bool
	}{
		{
			name:        "valid bulk request",
			contentType: "application/json",
			body:        `{"requests":["?idsite=1&rec=1"]}`,
			want:        true,
		},
		{
			name:        "application/json with charset",
			contentType: "application/json; charset=utf-8",
			body:        `{"requests":["?idsite=1&rec=1"]}`,
			want:        true,
		},
		{
			name:        "content type is ignored",
			contentType: "text/html",
			body:        `{"requests":["?idsite=1&rec=1"]}`,
			want:        true,
		},
		{
			name:        "empty body",
			contentType: "application/json",
			body:        "",
			want:        false,
		},
		{
			name:        "no requests key",
			contentType: "application/json",
			body:        `{"data":"something"}`,
			want:        false,
		},
		{
			name:        "nested requests key is not bulk",
			contentType: "application/json",
			body:        `{"payload":{"requests":["?idsite=1&rec=1"]}}`,
			want:        false,
		},
		{
			name:        "requests string is not bulk",
			contentType: "application/json",
			body:        `{"requests":"?idsite=1&rec=1"}`,
			want:        false,
		},
		{
			name:        "empty requests array is not bulk",
			contentType: "application/json",
			body:        `{"requests":[]}`,
			want:        false,
		},
		{
			name:        "malformed JSON containing requests is not bulk",
			contentType: "application/json",
			body:        `{"requests":[`,
			want:        false,
		},
		{
			name:        "requests text inside another value is not bulk",
			contentType: "application/json",
			body:        `{"data":"the key is \\"requests\\""}`,
			want:        false,
		},
		{
			name:        "form content type",
			contentType: "application/x-www-form-urlencoded",
			body:        `idsite=1&rec=1`,
			want:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &RequestMeta{
				Method: "POST",
				Headers: map[string]string{
					"Content-Type": tt.contentType,
				},
				Body: []byte(tt.body),
			}
			if got := IsBulkRequest(req); got != tt.want {
				t.Errorf("IsBulkRequest() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBulkHandler_Process_PartialFailure(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	handler := NewBulkHandler(parser, false)
	ctx := context.Background()
	now := time.Now()

	// Mix of valid and invalid requests
	body := map[string]any{
		"requests": []string{
			"?idsite=1&rec=1&url=https://example.com", // valid
			"",                  // empty - should skip
			"?idsite=abc&rec=1", // invalid idsite - should skip
			"?idsite=2&rec=1&url=https://example2.com", // valid
			"?idsite=0&rec=1",                          // invalid idsite (zero) - should skip
		},
	}
	bodyBytes, _ := json.Marshal(body)

	req := &RequestMeta{
		Method: "POST",
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		Body:       bodyBytes,
		ReceivedAt: now,
	}

	result, err := handler.Process(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.Tracked != 2 {
		t.Errorf("expected 2 tracked requests but got %d", result.Tracked)
	}
	if result.Invalid != 3 {
		t.Errorf("expected 3 invalid requests but got %d", result.Invalid)
	}
	if len(result.Events) != 2 {
		t.Errorf("expected 2 events but got %d", len(result.Events))
	}
}

func TestBulkHandler_Process_TokenAuthPropagation(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	handler := NewBulkHandler(parser, false)
	ctx := context.Background()
	now := time.Now()

	// Bulk request with top-level token_auth
	body := map[string]any{
		"requests": []string{
			"?idsite=1&rec=1&url=https://example.com",
			"?idsite=1&rec=1&url=https://example2.com&token_auth=request_token",
		},
		"token_auth": "bulk_token",
	}
	bodyBytes, _ := json.Marshal(body)

	req := &RequestMeta{
		Method: "POST",
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		Body:       bodyBytes,
		ReceivedAt: now,
	}

	result, err := handler.Process(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.Tracked != 2 {
		t.Errorf("expected 2 tracked requests but got %d", result.Tracked)
	}
}

func TestBulkHandler_Process_SendImage(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)

	tests := []struct {
		name             string
		defaultSendImage bool
		bulkSendImage    *int
		requestSendImage string
		wantSendImage    bool
	}{
		{
			name:             "Bulk responds by default regardless of Single default",
			defaultSendImage: false,
			bulkSendImage:    nil,
			requestSendImage: "",
			wantSendImage:    true,
		},
		{
			name:             "default true, no override",
			defaultSendImage: true,
			bulkSendImage:    nil,
			requestSendImage: "",
			wantSendImage:    true,
		},
		{
			name:             "default false, bulk override to 1",
			defaultSendImage: false,
			bulkSendImage:    intPtr(1),
			requestSendImage: "",
			wantSendImage:    true,
		},
		{
			name:             "default true, bulk override to 0",
			defaultSendImage: true,
			bulkSendImage:    intPtr(0),
			requestSendImage: "",
			wantSendImage:    false,
		},
		{
			name:             "default false, request override to 1",
			defaultSendImage: false,
			bulkSendImage:    nil,
			requestSendImage: "1",
			wantSendImage:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := NewBulkHandler(parser, tt.defaultSendImage)
			ctx := context.Background()
			now := time.Now()

			request := "?idsite=1&rec=1&url=https://example.com"
			if tt.requestSendImage != "" {
				request += "&send_image=" + tt.requestSendImage
			}

			body := map[string]any{
				"requests": []string{request},
			}
			if tt.bulkSendImage != nil {
				body["send_image"] = *tt.bulkSendImage
			}
			bodyBytes, _ := json.Marshal(body)

			req := &RequestMeta{
				Method: "POST",
				Headers: map[string]string{
					"Content-Type": "application/json",
				},
				Body:       bodyBytes,
				ReceivedAt: now,
			}

			result, err := handler.Process(ctx, req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if result.SendImage != tt.wantSendImage {
				t.Errorf("expected SendImage=%v but got %v", tt.wantSendImage, result.SendImage)
			}
		})
	}
}

func TestBulkHandler_Process_IgnoresSentAt(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	handler := NewBulkHandler(parser, false)
	ctx := context.Background()
	serverTime := time.Date(2024, 1, 15, 10, 0, 0, 0, time.Local)
	clientTime := "2024-01-15 09:55:00"

	body := map[string]any{
		"requests": []string{
			"?idsite=1&rec=1&url=https://example.com",
		},
		"sent_at": clientTime,
	}
	bodyBytes, _ := json.Marshal(body)

	req := &RequestMeta{
		Method: "POST",
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		Body:       bodyBytes,
		ReceivedAt: serverTime,
	}

	result, err := handler.Process(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(result.Events) != 1 {
		t.Fatalf("expected 1 event but got %d", len(result.Events))
	}

	if !result.Events[0].EventTime.Equal(serverTime) {
		t.Errorf("expected EventTime=%v but got %v", serverTime, result.Events[0].EventTime)
	}
}

func TestBulkHandler_Process_EmptyRequests(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	handler := NewBulkHandler(parser, false)
	ctx := context.Background()
	now := time.Now()

	body := map[string]any{
		"requests": []string{},
	}
	bodyBytes, _ := json.Marshal(body)

	req := &RequestMeta{
		Method: "POST",
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		Body:       bodyBytes,
		ReceivedAt: now,
	}

	_, err := handler.Process(ctx, req)
	if err == nil {
		t.Error("expected error for empty requests but got nil")
	}
}

func TestBulkHandler_Process_AllInvalid(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	handler := NewBulkHandler(parser, false)
	ctx := context.Background()
	now := time.Now()

	body := map[string]any{
		"requests": []string{
			"",
			"   ",
			"?idsite=abc&rec=1",
		},
	}
	bodyBytes, _ := json.Marshal(body)

	req := &RequestMeta{
		Method: "POST",
		Headers: map[string]string{
			"Content-Type": "application/json",
		},
		Body:       bodyBytes,
		ReceivedAt: now,
	}

	result, err := handler.Process(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Tracked != 0 || result.Invalid != 3 {
		t.Fatalf("tracked=%d invalid=%d, want tracked=0 invalid=3", result.Tracked, result.Invalid)
	}
}

func intPtr(i int) *int {
	return &i
}
