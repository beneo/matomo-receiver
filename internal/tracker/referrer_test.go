package tracker

import (
	"net/url"
	"testing"
)

func TestReferrerParser_Direct(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	result := parser.Parse("", "https://example.com", "")

	if result.Type != ReferrerTypeDirect {
		t.Errorf("expected ReferrerTypeDirect (%d), got %d", ReferrerTypeDirect, result.Type)
	}
}

func TestReferrerParser_Campaign(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	result := parser.Parse("https://google.com", "https://example.com", "newsletter")

	if result.Type != ReferrerTypeCampaign {
		t.Errorf("expected ReferrerTypeCampaign (%d), got %d", ReferrerTypeCampaign, result.Type)
	}
	if result.Name != "newsletter" {
		t.Errorf("expected Name=newsletter, got %s", result.Name)
	}
}

func TestReferrerParser_Google(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	tests := []struct {
		referrer string
		keyword  string
	}{
		{"https://www.google.com/search?q=golang+tutorial", "golang tutorial"},
		{"https://google.com/search?q=test", "test"},
		{"https://www.google.co.uk/search?q=hello", "hello"},
	}

	for _, tc := range tests {
		result := parser.Parse(tc.referrer, "https://example.com", "")

		if result.Type != ReferrerTypeSearchEngine {
			t.Errorf("referrer=%s: expected ReferrerTypeSearchEngine, got %d", tc.referrer, result.Type)
		}
		if result.Name != "Google" {
			t.Errorf("referrer=%s: expected Name=Google, got %s", tc.referrer, result.Name)
		}
		if result.Keyword != tc.keyword {
			t.Errorf("referrer=%s: expected Keyword=%s, got %s", tc.referrer, tc.keyword, result.Keyword)
		}
	}
}

func TestReferrerParser_Bing(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	result := parser.Parse("https://www.bing.com/search?q=test+query", "https://example.com", "")

	if result.Type != ReferrerTypeSearchEngine {
		t.Errorf("expected ReferrerTypeSearchEngine, got %d", result.Type)
	}
	if result.Name != "Bing" {
		t.Errorf("expected Name=Bing, got %s", result.Name)
	}
	if result.Keyword != "test query" {
		t.Errorf("expected Keyword='test query', got %s", result.Keyword)
	}
}

func TestReferrerParser_Baidu(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	result := parser.Parse("https://www.baidu.com/s?wd=golang", "https://example.com", "")

	if result.Type != ReferrerTypeSearchEngine {
		t.Errorf("expected ReferrerTypeSearchEngine, got %d", result.Type)
	}
	if result.Name != "Baidu" {
		t.Errorf("expected Name=Baidu, got %s", result.Name)
	}
	if result.Keyword != "golang" {
		t.Errorf("expected Keyword=golang, got %s", result.Keyword)
	}
}

func TestReferrerParser_Social_Facebook(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	tests := []string{
		"https://www.facebook.com/link",
		"https://facebook.com/post/123",
		"https://m.facebook.com/",
	}

	for _, ref := range tests {
		result := parser.Parse(ref, "https://example.com", "")

		if result.Type != ReferrerTypeSocial {
			t.Errorf("referrer=%s: expected ReferrerTypeSocial, got %d", ref, result.Type)
		}
		if result.Name != "Facebook" {
			t.Errorf("referrer=%s: expected Name=Facebook, got %s", ref, result.Name)
		}
	}
}

func TestReferrerParser_Social_Twitter(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	tests := []string{
		"https://twitter.com/status/123",
		"https://t.co/abc123",
	}

	for _, ref := range tests {
		result := parser.Parse(ref, "https://example.com", "")

		if result.Type != ReferrerTypeSocial {
			t.Errorf("referrer=%s: expected ReferrerTypeSocial, got %d", ref, result.Type)
		}
		// Twitter may be listed as "Twitter" or "X"
		if result.Name != "Twitter" && result.Name != "X" && result.Name != "t.co" {
			t.Errorf("referrer=%s: expected Name=Twitter/X, got %s", ref, result.Name)
		}
	}
}

func TestReferrerParser_AI_ChatGPT(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	tests := []string{
		"https://chatgpt.com/share/123",
		"https://chat.openai.com/",
	}

	for _, ref := range tests {
		result := parser.Parse(ref, "https://example.com", "")

		if result.Type != ReferrerTypeSocial {
			t.Errorf("referrer=%s: expected ReferrerTypeSocial (AI), got %d", ref, result.Type)
		}
		if result.Name != "ChatGPT" {
			t.Errorf("referrer=%s: expected Name=ChatGPT, got %s", ref, result.Name)
		}
	}
}

func TestReferrerParser_Website(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	result := parser.Parse("https://www.somewebsite.com/page", "https://example.com", "")

	if result.Type != ReferrerTypeWebsite {
		t.Errorf("expected ReferrerTypeWebsite, got %d", result.Type)
	}
	if result.Name != "somewebsite.com" {
		t.Errorf("expected Name=somewebsite.com, got %s", result.Name)
	}
}

func TestReferrerParser_SameSite(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	result := parser.Parse("https://example.com/page1", "https://example.com/page2", "")

	if result.Type != ReferrerTypeDirect {
		t.Errorf("same site should be Direct, got %d", result.Type)
	}
}

func TestReferrerParser_Cache(t *testing.T) {
	parser, err := NewReferrerParser()
	if err != nil {
		t.Fatalf("failed to create parser: %v", err)
	}

	ref := "https://www.google.com/search?q=test"

	result1 := parser.Parse(ref, "https://example.com", "")
	result2 := parser.Parse(ref, "https://example.com", "")

	if result1.Type != result2.Type || result1.Name != result2.Name || result1.Keyword != result2.Keyword {
		t.Error("cached result should match original")
	}
}

func TestNoopReferrerParser(t *testing.T) {
	noop := &NoopReferrerParser{}

	// Direct
	result := noop.Parse("", "", "")
	if result.Type != ReferrerTypeDirect {
		t.Errorf("empty referrer should be Direct")
	}

	// Campaign
	result = noop.Parse("https://google.com", "", "newsletter")
	if result.Type != ReferrerTypeCampaign {
		t.Errorf("with utm_source should be Campaign")
	}

	// Website
	result = noop.Parse("https://google.com", "", "")
	if result.Type != ReferrerTypeWebsite {
		t.Errorf("with referrer should be Website")
	}
}

func TestExtractKeyword(t *testing.T) {
	tests := []struct {
		urlStr   string
		params   []string
		expected string
	}{
		{"https://google.com/search?q=hello", []string{"q"}, "hello"},
		{"https://baidu.com/s?wd=test", []string{"wd"}, "test"},
		{"https://example.com/?query=foo&q=bar", []string{"q", "query"}, "bar"},
		{"https://example.com/", []string{"q"}, ""},
	}

	for _, tc := range tests {
		parsed, _ := parseURL(tc.urlStr)
		result := extractKeyword(parsed, tc.params)
		if result != tc.expected {
			t.Errorf("extractKeyword(%s, %v): expected %q, got %q", tc.urlStr, tc.params, tc.expected, result)
		}
	}
}

func parseURL(s string) (*url.URL, error) {
	return url.Parse(s)
}
