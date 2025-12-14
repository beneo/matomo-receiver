package tracker

import (
	"net/url"
	"strings"
)

// URLConfig holds URL normalization configuration.
type URLConfig struct {
	ExcludeParams  []string // Query parameters to remove
	KeepFragment   bool     // Whether to keep URL fragments (#...)
	RemoveTrailing bool     // Remove trailing slash (default true)
}

// DefaultURLConfig returns default URL normalization configuration.
func DefaultURLConfig() *URLConfig {
	return &URLConfig{
		ExcludeParams: []string{
			// Common tracking parameters to remove
			"utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content",
			"utm_id", "utm_source_platform", "utm_creative_format", "utm_marketing_tactic",
			// Common session/tracking IDs
			"fbclid", "gclid", "gclsrc", "dclid", "msclkid",
			"_ga", "_gl", "_hsenc", "_hsmi",
			"mc_cid", "mc_eid", // Mailchimp
			"ref", "source", "pk_campaign", "pk_medium", "pk_source", "pk_content", "pk_keyword",
		},
		KeepFragment:   false,
		RemoveTrailing: true,
	}
}

// URLNormalizer normalizes URLs for consistent tracking.
type URLNormalizer struct {
	config        *URLConfig
	excludeParams map[string]bool
}

// NewURLNormalizer creates a new URL normalizer.
func NewURLNormalizer(cfg *URLConfig) *URLNormalizer {
	if cfg == nil {
		cfg = DefaultURLConfig()
	}

	excludeParams := make(map[string]bool, len(cfg.ExcludeParams))
	for _, p := range cfg.ExcludeParams {
		excludeParams[strings.ToLower(p)] = true
	}

	return &URLNormalizer{
		config:        cfg,
		excludeParams: excludeParams,
	}
}

// Normalize normalizes a URL according to the configuration.
func (n *URLNormalizer) Normalize(rawURL string) string {
	if rawURL == "" {
		return ""
	}

	// Parse the URL
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL // Return as-is if parsing fails
	}

	// Standardize scheme to lowercase
	u.Scheme = strings.ToLower(u.Scheme)

	// Standardize host to lowercase
	u.Host = strings.ToLower(u.Host)

	// Remove excluded query parameters
	if len(u.RawQuery) > 0 && len(n.excludeParams) > 0 {
		query := u.Query()
		filtered := make(url.Values)
		for k, v := range query {
			if !n.excludeParams[strings.ToLower(k)] {
				filtered[k] = v
			}
		}
		u.RawQuery = filtered.Encode()
	}

	// Remove fragment if configured
	if !n.config.KeepFragment {
		u.Fragment = ""
	}

	// Build the result
	result := u.String()

	// Remove trailing slash from path (but keep root path)
	if n.config.RemoveTrailing && len(u.Path) > 1 && strings.HasSuffix(u.Path, "/") {
		// Find where the path ends (before query/fragment)
		pathEnd := strings.Index(result, "?")
		if pathEnd == -1 {
			pathEnd = strings.Index(result, "#")
		}
		if pathEnd == -1 {
			pathEnd = len(result)
		}

		// Check if the character before pathEnd is a slash (and not the root)
		if pathEnd > 0 && result[pathEnd-1] == '/' && pathEnd > len(u.Scheme)+3+len(u.Host)+1 {
			result = result[:pathEnd-1] + result[pathEnd:]
		}
	}

	return result
}

// NormalizeURL is a convenience function for one-off normalization.
func NormalizeURL(rawURL string, excludeParams []string) string {
	cfg := DefaultURLConfig()
	if len(excludeParams) > 0 {
		cfg.ExcludeParams = excludeParams
	}
	normalizer := NewURLNormalizer(cfg)
	return normalizer.Normalize(rawURL)
}

// ParseExcludeParams parses a comma-separated list of parameters to exclude.
func ParseExcludeParams(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	result := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			result = append(result, p)
		}
	}
	return result
}
