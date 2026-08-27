package tracker

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"
)

func TestRequestParser_Parse_RequiredFields(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	tests := []struct {
		name    string
		params  url.Values
		wantErr string
	}{
		{
			name:    "missing idsite",
			params:  url.Values{"rec": {"1"}},
			wantErr: "idsite is required",
		},
		{
			name:    "invalid idsite",
			params:  url.Values{"idsite": {"abc"}, "rec": {"1"}},
			wantErr: "invalid idsite",
		},
		{
			name:    "zero idsite",
			params:  url.Values{"idsite": {"0"}, "rec": {"1"}},
			wantErr: "idsite must be a positive integer",
		},
		{
			name:    "negative idsite",
			params:  url.Values{"idsite": {"-1"}, "rec": {"1"}},
			wantErr: "idsite must be a positive integer",
		},
		{
			name:    "missing rec",
			params:  url.Values{"idsite": {"1"}},
			wantErr: "rec=1 is required",
		},
		{
			name:    "rec not 1",
			params:  url.Values{"idsite": {"1"}, "rec": {"0"}},
			wantErr: "rec must be 1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &RequestMeta{
				Method:      "GET",
				QueryParams: tt.params,
				ReceivedAt:  now,
			}
			_, err := parser.Parse(ctx, req)
			if err == nil {
				t.Error("expected error but got nil")
				return
			}
			if err.Error() != tt.wantErr && !contains(err.Error(), tt.wantErr) {
				t.Errorf("expected error containing %q but got %q", tt.wantErr, err.Error())
			}
		})
	}
}

func TestRequestParser_Parse_VisitorID(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	tests := []struct {
		name      string
		visitorID string
		wantErr   bool
	}{
		{
			name:      "valid 16 hex chars lowercase",
			visitorID: "0123456789abcdef",
			wantErr:   false,
		},
		{
			name:      "valid 16 hex chars uppercase",
			visitorID: "0123456789ABCDEF",
			wantErr:   false,
		},
		{
			name:      "valid 16 hex chars mixed",
			visitorID: "0123456789AbCdEf",
			wantErr:   false,
		},
		{
			name:      "too short",
			visitorID: "0123456789abcde",
			wantErr:   true,
		},
		{
			name:      "too long",
			visitorID: "0123456789abcdef0",
			wantErr:   true,
		},
		{
			name:      "invalid chars",
			visitorID: "0123456789abcdeg",
			wantErr:   true,
		},
		{
			name:      "empty is allowed",
			visitorID: "",
			wantErr:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
			}
			if tt.visitorID != "" {
				params.Set("_id", tt.visitorID)
			}
			req := &RequestMeta{
				Method:      "GET",
				QueryParams: params,
				ReceivedAt:  now,
			}
			_, err := parser.Parse(ctx, req)
			if tt.wantErr && err == nil {
				t.Error("expected error but got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("expected no error but got: %v", err)
			}
		})
	}
}

func TestRequestParser_Parse_EventType(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	tests := []struct {
		name     string
		params   url.Values
		wantType string
		wantURL  string
	}{
		{
			name: "pageview default",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
			},
			wantType: "pageview",
		},
		{
			name: "outlink",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"link":   {"https://example.com"},
			},
			wantType: "outlink",
			wantURL:  "https://example.com",
		},
		{
			name: "download",
			params: url.Values{
				"idsite":   {"1"},
				"rec":      {"1"},
				"download": {"https://example.com/file.zip"},
			},
			wantType: "download",
		},
		{
			name: "search",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"search": {"test query"},
			},
			wantType: "search",
		},
		{
			name: "event",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"e_c":    {"Category"},
				"e_a":    {"Action"},
			},
			wantType: "event",
		},
		{
			name: "outlink takes priority over event",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"link":   {"https://example.com"},
				"e_c":    {"Category"},
			},
			wantType: "outlink",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &RequestMeta{
				Method:      "GET",
				QueryParams: tt.params,
				ReceivedAt:  now,
			}
			parsed, err := parser.Parse(ctx, req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if parsed.EventType != tt.wantType {
				t.Errorf("expected EventType %q but got %q", tt.wantType, parsed.EventType)
			}
			if tt.wantURL != "" && parsed.LinkURL != tt.wantURL {
				t.Errorf("expected LinkURL %q but got %q", tt.wantURL, parsed.LinkURL)
			}
		})
	}
}

func TestRequestParser_Parse_NewParams(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	params := url.Values{
		"idsite": {"1"},
		"rec":    {"1"},
		"pv_id":  {"abc123"},
		"ping":   {"1"},
		"c_n":    {"Content Name"},
		"c_p":    {"Content Piece"},
		"c_t":    {"Content Target"},
		"c_i":    {"Content Interaction"},
		"pf_net": {"100"},
		"pf_srv": {"200"},
		"pf_tfr": {"50"},
		"pf_dm1": {"150"},
		"pf_dm2": {"300"},
		"pf_onl": {"500"},
		"_ref":   {"https://referrer.com"},
		"_rcn":   {"campaign_name"},
		"_rck":   {"keyword"},
	}

	req := &RequestMeta{
		Method:      "GET",
		QueryParams: params,
		ReceivedAt:  now,
	}

	parsed, err := parser.Parse(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Check pageview ID
	if parsed.PageviewID != "abc123" {
		t.Errorf("expected PageviewID 'abc123' but got %q", parsed.PageviewID)
	}

	// Check ping
	if !parsed.IsPing {
		t.Error("expected IsPing to be true")
	}

	// Check content tracking
	if parsed.ContentName != "Content Name" {
		t.Errorf("expected ContentName 'Content Name' but got %q", parsed.ContentName)
	}
	if parsed.ContentPiece != "Content Piece" {
		t.Errorf("expected ContentPiece 'Content Piece' but got %q", parsed.ContentPiece)
	}
	if parsed.ContentTarget != "Content Target" {
		t.Errorf("expected ContentTarget 'Content Target' but got %q", parsed.ContentTarget)
	}
	if parsed.ContentInteraction != "Content Interaction" {
		t.Errorf("expected ContentInteraction 'Content Interaction' but got %q", parsed.ContentInteraction)
	}

	// Check performance timing
	if parsed.NetworkTime == nil || *parsed.NetworkTime != 100 {
		t.Errorf("expected NetworkTime 100 but got %v", parsed.NetworkTime)
	}
	if parsed.ServerTime == nil || *parsed.ServerTime != 200 {
		t.Errorf("expected ServerTime 200 but got %v", parsed.ServerTime)
	}
	if parsed.TransferTime == nil || *parsed.TransferTime != 50 {
		t.Errorf("expected TransferTime 50 but got %v", parsed.TransferTime)
	}
	if parsed.DOMProcessing == nil || *parsed.DOMProcessing != 150 {
		t.Errorf("expected DOMProcessing 150 but got %v", parsed.DOMProcessing)
	}
	if parsed.DOMComplete == nil || *parsed.DOMComplete != 300 {
		t.Errorf("expected DOMComplete 300 but got %v", parsed.DOMComplete)
	}
	if parsed.OnLoadTime == nil || *parsed.OnLoadTime != 500 {
		t.Errorf("expected OnLoadTime 500 but got %v", parsed.OnLoadTime)
	}

	// Check referer source
	if parsed.RefererURL != "https://referrer.com" {
		t.Errorf("expected RefererURL 'https://referrer.com' but got %q", parsed.RefererURL)
	}
	if parsed.RefererName != "campaign_name" {
		t.Errorf("expected RefererName 'campaign_name' but got %q", parsed.RefererName)
	}
	if parsed.RefererKeyword != "keyword" {
		t.Errorf("expected RefererKeyword 'keyword' but got %q", parsed.RefererKeyword)
	}
}

func TestRequestParser_Parse_GoalValidation(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	tests := []struct {
		name    string
		idgoal  string
		wantErr bool
	}{
		{
			name:    "valid positive integer",
			idgoal:  "1",
			wantErr: false,
		},
		{
			name:    "valid zero (cart)",
			idgoal:  "0",
			wantErr: false,
		},
		{
			name:    "valid negative (cart)",
			idgoal:  "-1",
			wantErr: false,
		},
		{
			name:    "invalid string",
			idgoal:  "abc",
			wantErr: true,
		},
		{
			name:    "invalid float",
			idgoal:  "1.5",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"idgoal": {tt.idgoal},
			}
			req := &RequestMeta{
				Method:      "GET",
				QueryParams: params,
				ReceivedAt:  now,
			}
			_, err := parser.Parse(ctx, req)
			if tt.wantErr && err == nil {
				t.Error("expected error but got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("expected no error but got: %v", err)
			}
		})
	}
}

func TestRequestParser_NormalizesPHPEmptyZeroOrderID(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	parsed, err := parser.Parse(t.Context(), &RequestMeta{
		Method: "GET",
		QueryParams: url.Values{
			"idsite": {"1"},
			"rec":    {"1"},
			"idgoal": {"0"},
			"ec_id":  {"0"},
		},
		ReceivedAt: time.Date(2026, 8, 27, 8, 2, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if parsed.EcommerceID != "" {
		t.Fatalf("parsed ec_id = %q, want PHP-empty cart identity", parsed.EcommerceID)
	}
}

func TestRequestParser_Parse_CustomDimensions(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	params := url.Values{
		"idsite":     {"1"},
		"rec":        {"1"},
		"dimension1": {"value1"},
		"dimension2": {"value2"},
		"dimension5": {"value5"},
	}

	req := &RequestMeta{
		Method:      "GET",
		QueryParams: params,
		ReceivedAt:  now,
	}

	parsed, err := parser.Parse(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(parsed.CustomDimensions) != 3 {
		t.Errorf("expected 3 custom dimensions but got %d", len(parsed.CustomDimensions))
	}
	if parsed.CustomDimensions[1] != "value1" {
		t.Errorf("expected dimension1 'value1' but got %q", parsed.CustomDimensions[1])
	}
	if parsed.CustomDimensions[2] != "value2" {
		t.Errorf("expected dimension2 'value2' but got %q", parsed.CustomDimensions[2])
	}
	if parsed.CustomDimensions[5] != "value5" {
		t.Errorf("expected dimension5 'value5' but got %q", parsed.CustomDimensions[5])
	}
}

func TestRequestParser_Parse_ForceNewVisit(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	params := url.Values{
		"idsite":    {"1"},
		"rec":       {"1"},
		"new_visit": {"1"},
	}

	req := &RequestMeta{
		Method:      "GET",
		QueryParams: params,
		ReceivedAt:  now,
	}

	parsed, err := parser.Parse(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !parsed.ForceNewVisit {
		t.Error("expected ForceNewVisit to be true")
	}
}

func TestRequestParser_Parse_Timestamp(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	tests := []struct {
		name          string
		params        url.Values
		wantCustom    bool
		wantDeltaNil  bool
		timeDeltaSecs int64
	}{
		{
			name: "no timestamp params",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
			},
			wantCustom:   false,
			wantDeltaNil: true,
		},
		{
			name: "cdt datetime format (ignored)",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"cdt":    {now.Add(-1 * time.Hour).Format("2006-01-02 15:04:05")},
			},
			wantCustom:   false, // cdt is now ignored to avoid timezone issues
			wantDeltaNil: true,
		},
		{
			name: "cdt unix timestamp (ignored)",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"cdt":    {fmt.Sprintf("%d", now.Add(-2*time.Hour).Unix())},
			},
			wantCustom:   false, // cdt is now ignored to avoid timezone issues
			wantDeltaNil: true,
		},
		{
			name: "cdo clock delta offset",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"cdo":    {"-300"}, // -5 minutes
			},
			wantCustom:    false,
			wantDeltaNil:  false,
			timeDeltaSecs: -300,
		},
		{
			name: "h/m/s time components",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"h":      {"10"},
				"m":      {"30"},
				"s":      {"45"},
			},
			wantCustom:   false,
			wantDeltaNil: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &RequestMeta{
				Method:      "GET",
				QueryParams: tt.params,
				ReceivedAt:  now,
			}
			parsed, err := parser.Parse(ctx, req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if parsed.HasCustomTime != tt.wantCustom {
				t.Errorf("expected HasCustomTime=%v but got %v", tt.wantCustom, parsed.HasCustomTime)
			}

			if tt.wantDeltaNil && parsed.ClockDeltaOffset != nil {
				t.Errorf("expected ClockDeltaOffset to be nil but got %d", *parsed.ClockDeltaOffset)
			}
			if !tt.wantDeltaNil {
				if parsed.ClockDeltaOffset == nil {
					t.Error("expected ClockDeltaOffset to be set but got nil")
				} else if *parsed.ClockDeltaOffset != tt.timeDeltaSecs {
					t.Errorf("expected ClockDeltaOffset=%d but got %d", tt.timeDeltaSecs, *parsed.ClockDeltaOffset)
				}
			}
		})
	}
}

func TestRequestParser_Parse_ProductView(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	params := url.Values{
		"idsite": {"1"},
		"rec":    {"1"},
		"_pkc":   {"Electronics"},
		"_pks":   {"SKU12345"},
		"_pkn":   {"Wireless Mouse"},
		"_pkp":   {"29.99"},
	}

	req := &RequestMeta{
		Method:      "GET",
		QueryParams: params,
		ReceivedAt:  now,
	}

	parsed, err := parser.Parse(ctx, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if parsed.ProductCategory != "Electronics" {
		t.Errorf("expected ProductCategory 'Electronics' but got %q", parsed.ProductCategory)
	}
	if parsed.ProductSKU != "SKU12345" {
		t.Errorf("expected ProductSKU 'SKU12345' but got %q", parsed.ProductSKU)
	}
	if parsed.ProductName != "Wireless Mouse" {
		t.Errorf("expected ProductName 'Wireless Mouse' but got %q", parsed.ProductName)
	}
	if parsed.ProductPrice == nil || *parsed.ProductPrice != 29.99 {
		t.Errorf("expected ProductPrice 29.99 but got %v", parsed.ProductPrice)
	}
}

func TestRequestParser_Parse_CustomVars(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	tests := []struct {
		name      string
		cvarValue string
		wantCount int
		wantFirst [2]string
	}{
		{
			name:      "PHP format - indexed arrays",
			cvarValue: `{"1":["color","blue"],"2":["size","large"]}`,
			wantCount: 2,
			wantFirst: [2]string{"color", "blue"},
		},
		{
			name:      "single custom var",
			cvarValue: `{"1":["key","value"]}`,
			wantCount: 1,
			wantFirst: [2]string{"key", "value"},
		},
		{
			name:      "empty object",
			cvarValue: `{}`,
			wantCount: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"_cvar":  {tt.cvarValue},
			}
			req := &RequestMeta{
				Method:      "GET",
				QueryParams: params,
				ReceivedAt:  now,
			}
			parsed, err := parser.Parse(ctx, req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if len(parsed.CustomVars) != tt.wantCount {
				t.Errorf("expected %d custom vars but got %d", tt.wantCount, len(parsed.CustomVars))
			}
			if tt.wantCount > 0 && parsed.CustomVars[1] != tt.wantFirst {
				t.Errorf("expected first custom var %v but got %v", tt.wantFirst, parsed.CustomVars[1])
			}
		})
	}
}

func TestValidateTimestamp(t *testing.T) {
	backtrack := 4 * time.Hour
	now := time.Now()

	tests := []struct {
		name          string
		eventTime     time.Time
		hasCustomTime bool
		wantErr       bool
	}{
		{
			name:          "no custom time - pass",
			eventTime:     now,
			hasCustomTime: false,
			wantErr:       false,
		},
		{
			name:          "recent past - pass",
			eventTime:     now.Add(-1 * time.Hour),
			hasCustomTime: true,
			wantErr:       false,
		},
		{
			name:          "far future - fail",
			eventTime:     now.Add(2 * time.Hour),
			hasCustomTime: true,
			wantErr:       true,
		},
		{
			name:          "too old - fail",
			eventTime:     now.Add(-48 * time.Hour),
			hasCustomTime: true,
			wantErr:       true,
		},
		{
			name:          "within backtrack - pass",
			eventTime:     now.Add(-3 * time.Hour),
			hasCustomTime: true,
			wantErr:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ValidateTimestamp(tt.eventTime, tt.hasCustomTime, backtrack)
			if tt.wantErr && err == nil {
				t.Error("expected error but got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("expected no error but got: %v", err)
			}
		})
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > 0 && containsAt(s, substr, 0))
}

func containsAt(s, substr string, start int) bool {
	for i := start; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// TestGetUserIdHashed tests the SHA1-based user ID to visitor ID conversion.
// This must match PHP's MatomoTracker::getUserIdHashed() implementation.
func TestGetUserIdHashed(t *testing.T) {
	tests := []struct {
		userId   string
		expected string
	}{
		// Test case from PHP database: verified against real Matomo data
		{
			userId:   "vvQTT#vMWTT#vvFNbMQTT#6#(内测）新民小学#（内测）新民小学#祝",
			expected: "432E5839ACC47895",
		},
		// Simple test cases
		{
			userId:   "user123",
			expected: "95C946BF622EF93B", // sha1("user123")[:16].upper()
		},
		{
			userId:   "test@example.com",
			expected: "567159D622FFBB50", // sha1("test@example.com")[:16].upper()
		},
		// Empty string edge case
		{
			userId:   "",
			expected: "DA39A3EE5E6B4B0D", // sha1("")[:16].upper()
		},
	}

	for _, tt := range tests {
		t.Run(tt.userId, func(t *testing.T) {
			result := getUserIdHashed(tt.userId)
			if result != tt.expected {
				t.Errorf("getUserIdHashed(%q) = %q, want %q", tt.userId, result, tt.expected)
			}
		})
	}
}

// TestRequestParser_UserIdOverwritesVisitorId verifies that when uid is provided,
// it replaces the visitor ID with SHA1(uid)[:16], matching PHP behavior.
func TestRequestParser_UserIdOverwritesVisitorId(t *testing.T) {
	parser := NewRequestParser(4 * time.Hour)
	ctx := context.Background()
	now := time.Now()

	tests := []struct {
		name              string
		params            url.Values
		expectedVisitorID string
	}{
		{
			name: "uid provided - overwrites _id",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"_id":    {"d494dfc5e68d42c7"},
				"uid":    {"test@example.com"},
			},
			expectedVisitorID: "567159D622FFBB50", // SHA1("test@example.com")[:16]
		},
		{
			name: "no uid - keeps _id",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"_id":    {"d494dfc5e68d42c7"},
			},
			expectedVisitorID: "d494dfc5e68d42c7",
		},
		{
			name: "uid without _id",
			params: url.Values{
				"idsite": {"1"},
				"rec":    {"1"},
				"uid":    {"user123"},
			},
			expectedVisitorID: "95C946BF622EF93B", // SHA1("user123")[:16]
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := parser.Parse(ctx, &RequestMeta{
				QueryParams: tt.params,
				ReceivedAt:  now,
			})
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if req.VisitorID != tt.expectedVisitorID {
				t.Errorf("VisitorID = %q, want %q", req.VisitorID, tt.expectedVisitorID)
			}
		})
	}
}
