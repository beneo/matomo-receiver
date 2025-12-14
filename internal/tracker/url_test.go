package tracker

import (
	"testing"
)

func TestURLNormalizer_Normalize(t *testing.T) {
	normalizer := NewURLNormalizer(nil) // Use defaults

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "basic URL unchanged",
			input: "https://example.com/page",
			want:  "https://example.com/page",
		},
		{
			name:  "scheme to lowercase",
			input: "HTTPS://Example.Com/Page",
			want:  "https://example.com/Page",
		},
		{
			name:  "remove utm parameters",
			input: "https://example.com/page?utm_source=google&utm_medium=cpc&foo=bar",
			want:  "https://example.com/page?foo=bar",
		},
		{
			name:  "remove all tracking params",
			input: "https://example.com/page?utm_source=google&fbclid=abc123",
			want:  "https://example.com/page",
		},
		{
			name:  "remove fragment",
			input: "https://example.com/page#section1",
			want:  "https://example.com/page",
		},
		{
			name:  "remove trailing slash",
			input: "https://example.com/page/",
			want:  "https://example.com/page",
		},
		{
			name:  "keep root path slash",
			input: "https://example.com/",
			want:  "https://example.com/",
		},
		{
			name:  "empty URL returns empty",
			input: "",
			want:  "",
		},
		{
			name:  "preserve non-excluded params",
			input: "https://example.com/search?q=hello&page=2",
			want:  "https://example.com/search?page=2&q=hello",
		},
		{
			name:  "case insensitive param matching",
			input: "https://example.com/page?UTM_SOURCE=google",
			want:  "https://example.com/page",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizer.Normalize(tt.input)
			if got != tt.want {
				t.Errorf("Normalize(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestURLNormalizer_WithCustomConfig(t *testing.T) {
	// Keep fragment, don't remove trailing slash
	cfg := &URLConfig{
		ExcludeParams:  []string{"session_id", "token"},
		KeepFragment:   true,
		RemoveTrailing: false,
	}
	normalizer := NewURLNormalizer(cfg)

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "keep fragment",
			input: "https://example.com/page#section",
			want:  "https://example.com/page#section",
		},
		{
			name:  "keep trailing slash",
			input: "https://example.com/page/",
			want:  "https://example.com/page/",
		},
		{
			name:  "remove custom params",
			input: "https://example.com/page?session_id=abc&foo=bar",
			want:  "https://example.com/page?foo=bar",
		},
		{
			name:  "preserve utm (not in exclude list)",
			input: "https://example.com/page?utm_source=google",
			want:  "https://example.com/page?utm_source=google",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizer.Normalize(tt.input)
			if got != tt.want {
				t.Errorf("Normalize(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestNormalizeURL_Convenience(t *testing.T) {
	// Test the convenience function
	input := "https://example.com/page?foo=bar&session_id=123"
	want := "https://example.com/page?foo=bar"

	got := NormalizeURL(input, []string{"session_id"})
	if got != want {
		t.Errorf("NormalizeURL(%q) = %q, want %q", input, got, want)
	}
}

func TestParseExcludeParams(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{"", 0},
		{"utm_source", 1},
		{"utm_source,utm_medium", 2},
		{"utm_source, utm_medium, utm_campaign", 3},
		{"  utm_source  ,  utm_medium  ", 2},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := ParseExcludeParams(tt.input)
			if len(got) != tt.want {
				t.Errorf("ParseExcludeParams(%q) returned %d items, want %d", tt.input, len(got), tt.want)
			}
		})
	}
}
