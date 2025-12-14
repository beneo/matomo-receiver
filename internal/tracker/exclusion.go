package tracker

import (
	"context"
	"net"
	"regexp"
	"strings"
)

// exclusionChecker implements the ExclusionChecker interface.
// Matches PHP core/Tracker/VisitExcluded.php behavior.
type exclusionChecker struct {
	// Known bot user agents patterns
	botPatterns []*regexp.Regexp
	// Parameter exclusion rules: key is parameter name, value is exclusion patterns
	paramExclusions map[string][]*regexp.Regexp
}

// ParamExclusionRule represents a rule for excluding requests based on parameter values.
type ParamExclusionRule struct {
	ParamName string   // Name of the parameter to check
	Patterns  []string // Patterns to match (supports @prefix, regex, etc.)
}

// NewExclusionCheckerWithParams creates a new exclusion checker with parameter exclusion rules.
func NewExclusionCheckerWithParams(paramRules []ParamExclusionRule) ExclusionChecker {
	excludedParams := make(map[string][]*regexp.Regexp)
	for _, rule := range paramRules {
		patterns := compileParamPatterns(rule.Patterns)
		excludedParams[rule.ParamName] = patterns
	}

	return &exclusionChecker{
		botPatterns:     compileBotPatterns(),
		paramExclusions: excludedParams,
	}
}

// compileParamPatterns compiles parameter exclusion patterns.
// Supports:
// - @prefix: matches if value starts with prefix (e.g., @google matches google.com)
// - /regex/: matches using regular expression
// - exact: exact match (default)
func compileParamPatterns(patterns []string) []*regexp.Regexp {
	var compiled []*regexp.Regexp
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}

		var regexPattern string

		// @prefix matching
		if strings.HasPrefix(pattern, "@") {
			prefix := strings.TrimPrefix(pattern, "@")
			// Escape regex special chars in prefix
			escaped := regexp.QuoteMeta(prefix)
			regexPattern = "^" + escaped + ".*"
		} else if strings.HasPrefix(pattern, "/") && strings.HasSuffix(pattern, "/") {
			// /regex/ matching
			regexBody := strings.Trim(pattern, "/")
			regexPattern = regexBody
		} else {
			// Exact match
			escaped := regexp.QuoteMeta(pattern)
			regexPattern = "^" + escaped + "$"
		}

		if re, err := regexp.Compile(regexPattern); err == nil {
			compiled = append(compiled, re)
		}
	}

	return compiled
}

// NewExclusionChecker creates a new exclusion checker.
func NewExclusionChecker() ExclusionChecker {
	return &exclusionChecker{
		botPatterns: compileBotPatterns(),
	}
}

// ShouldExclude returns true if the request should not be tracked.
// Returns the reason for exclusion if excluded.
func (e *exclusionChecker) ShouldExclude(ctx context.Context, req *ParsedRequest, site *Site) (bool, string) {
	// Check IP exclusion
	if site != nil && len(site.ExcludedIPs) > 0 {
		if excluded, reason := e.isIPExcluded(req.ClientIP, site.ExcludedIPs); excluded {
			return true, reason
		}
	}

	// Check User-Agent exclusion
	if site != nil && len(site.ExcludedUAs) > 0 {
		if excluded, reason := e.isUAExcluded(req.UserAgent, site.ExcludedUAs); excluded {
			return true, reason
		}
	}

	// Check parameter exclusion rules
	if excluded, reason := e.isParamExcluded(req); excluded {
		return true, reason
	}

	// Check bot detection
	if excluded, reason := e.isBotRequest(req.UserAgent); excluded {
		return true, reason
	}

	// Check Do Not Track header (if we were to implement it)
	// PHP: Tracker/VisitExcluded.php:isDoNotTrack()
	// For now, we don't exclude DNT requests

	return false, ""
}

// isParamExcluded checks if any request parameter matches exclusion patterns.
// Supports checking referer URL (urlref) and action URL (url).
// PHP equivalent: [Tracker_ExcludedRequests] configuration
func (e *exclusionChecker) isParamExcluded(req *ParsedRequest) (bool, string) {
	if len(e.paramExclusions) == 0 {
		return false, ""
	}

	// Check referer URL (urlref parameter)
	if patterns, exists := e.paramExclusions["urlref"]; exists {
		if req.Referer != "" {
			if excluded, reason := e.matchParamPatterns(req.Referer, patterns); excluded {
				return true, "referer URL excluded: " + reason
			}
		}
	}

	// Check action URL (url parameter)
	if patterns, exists := e.paramExclusions["url"]; exists {
		if req.URL != "" {
			if excluded, reason := e.matchParamPatterns(req.URL, patterns); excluded {
				return true, "action URL excluded: " + reason
			}
		}
	}

	// Note: Custom query parameter exclusions (e.g., session_id) would require
	// access to the raw query parameters, which are not stored in ParsedRequest.
	// For full Matomo compatibility, this would need to be added to the request parser.

	return false, ""
}

// matchParamPatterns checks if a value matches any of the compiled patterns.
func (e *exclusionChecker) matchParamPatterns(value string, patterns []*regexp.Regexp) (bool, string) {
	for _, pattern := range patterns {
		if pattern.MatchString(value) {
			return true, "matches exclusion pattern"
		}
	}
	return false, ""
}

// isIPExcluded checks if the IP matches any exclusion pattern.
func (e *exclusionChecker) isIPExcluded(clientIP string, excludedIPs []string) (bool, string) {
	if clientIP == "" {
		return false, ""
	}

	ip := net.ParseIP(clientIP)
	if ip == nil {
		return false, ""
	}

	for _, pattern := range excludedIPs {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}

		// Check exact match
		if pattern == clientIP {
			return true, "IP excluded: " + clientIP
		}

		// Check CIDR notation
		if strings.Contains(pattern, "/") {
			_, ipNet, err := net.ParseCIDR(pattern)
			if err == nil && ipNet.Contains(ip) {
				return true, "IP in excluded range: " + pattern
			}
		}

		// Check wildcard pattern (e.g., "192.168.*.*")
		if strings.Contains(pattern, "*") {
			if matchIPWildcard(clientIP, pattern) {
				return true, "IP matches excluded pattern: " + pattern
			}
		}
	}

	return false, ""
}

// matchIPWildcard checks if an IP matches a wildcard pattern.
func matchIPWildcard(ip, pattern string) bool {
	ipParts := strings.Split(ip, ".")
	patternParts := strings.Split(pattern, ".")

	if len(ipParts) != len(patternParts) {
		return false
	}

	for i, pp := range patternParts {
		if pp == "*" {
			continue
		}
		if pp != ipParts[i] {
			return false
		}
	}

	return true
}

// isUAExcluded checks if the User-Agent matches any exclusion pattern.
func (e *exclusionChecker) isUAExcluded(userAgent string, excludedUAs []string) (bool, string) {
	if userAgent == "" {
		return false, ""
	}

	lowerUA := strings.ToLower(userAgent)

	for _, pattern := range excludedUAs {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}

		// Check substring match (case-insensitive)
		if strings.Contains(lowerUA, strings.ToLower(pattern)) {
			return true, "User-Agent excluded: " + pattern
		}
	}

	return false, ""
}

// isBotRequest checks if the request appears to be from a bot.
func (e *exclusionChecker) isBotRequest(userAgent string) (bool, string) {
	if userAgent == "" {
		// Empty UA might be suspicious, but we don't exclude it
		// PHP doesn't exclude empty UAs by default
		return false, ""
	}

	lowerUA := strings.ToLower(userAgent)

	// Check against known bot patterns
	for _, pattern := range e.botPatterns {
		if pattern.MatchString(lowerUA) {
			return true, "Bot detected"
		}
	}

	return false, ""
}

// compileBotPatterns compiles regex patterns for known bots.
// Based on PHP Tracker/VisitExcluded.php and DevicesDetector library.
func compileBotPatterns() []*regexp.Regexp {
	// Common bot patterns
	patterns := []string{
		`googlebot`,
		`bingbot`,
		`yandexbot`,
		`baiduspider`,
		`facebookexternalhit`,
		`twitterbot`,
		`rogerbot`,
		`linkedinbot`,
		`embedly`,
		`quora link preview`,
		`showyoubot`,
		`outbrain`,
		`pinterest`,
		`slackbot`,
		`vkshare`,
		`w3c_validator`,
		`whatsapp`,
		`flipboard`,
		`tumblr`,
		`bitlybot`,
		`skypeuripreview`,
		`nuzzel`,
		`discordbot`,
		`google page speed`,
		`qwantify`,
		`pinterestbot`,
		`bitrix link preview`,
		`xing-contenttabreceiver`,
		`chrome-lighthouse`,
		`telegrambot`,
		`ahrefsbot`,
		`semrushbot`,
		`dotbot`,
		`mj12bot`,
		`seznambot`,
		`sogou`,
		`exabot`,
		`ia_archiver`,
		`grapeshotcrawler`,
		`uptimerobot`,
		`headlesschrome`,
		`phantomjs`,
		`prerender`,
		`scrapy`,
		`wget`,
		`curl/`,
		`python-requests`,
		`go-http-client`,
		`java/`,
		`libwww`,
		`lwp-`,
		`httpunit`,
		`nutch`,
		`biglotron`,
		`teoma`,
		`convera`,
		`gigablast`,
		`ia_archiver`,
		`webmon`,
		`httrack`,
		`grub.org`,
		`netresearchserver`,
		`speedy spider`,
		`fluffy`,
		`findlink`,
		`panscient`,
		`ips-agent`,
		`yanga`,
		`cyberpatrol`,
		`postrank`,
		`pompos`,
		`pockey`,
		`msnbot`,
		`crawl`,
		`spider`,
		`bot/`,
		`robot`,
		`checker`,
		`fetcher`,
		`headless`,
	}

	compiled := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		if re, err := regexp.Compile(p); err == nil {
			compiled = append(compiled, re)
		}
	}

	return compiled
}

// noopExclusionChecker never excludes any requests.
type noopExclusionChecker struct{}

// NewNoopExclusionChecker creates an exclusion checker that allows all requests.
func NewNoopExclusionChecker() ExclusionChecker {
	return &noopExclusionChecker{}
}

// ShouldExclude always returns false.
func (n *noopExclusionChecker) ShouldExclude(ctx context.Context, req *ParsedRequest, site *Site) (bool, string) {
	return false, ""
}
