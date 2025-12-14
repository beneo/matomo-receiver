package tracker

import (
	"context"
	"testing"
)

func TestExclusionChecker_IPExclusion(t *testing.T) {
	checker := NewExclusionChecker()
	ctx := context.Background()

	tests := []struct {
		name        string
		clientIP    string
		excludedIPs []string
		wantExclude bool
	}{
		{
			name:        "exact match",
			clientIP:    "192.168.1.100",
			excludedIPs: []string{"192.168.1.100"},
			wantExclude: true,
		},
		{
			name:        "no match",
			clientIP:    "192.168.1.100",
			excludedIPs: []string{"192.168.1.101"},
			wantExclude: false,
		},
		{
			name:        "CIDR match",
			clientIP:    "192.168.1.100",
			excludedIPs: []string{"192.168.1.0/24"},
			wantExclude: true,
		},
		{
			name:        "CIDR no match",
			clientIP:    "192.168.2.100",
			excludedIPs: []string{"192.168.1.0/24"},
			wantExclude: false,
		},
		{
			name:        "wildcard match",
			clientIP:    "192.168.1.100",
			excludedIPs: []string{"192.168.*.*"},
			wantExclude: true,
		},
		{
			name:        "wildcard partial match",
			clientIP:    "192.168.1.100",
			excludedIPs: []string{"192.168.1.*"},
			wantExclude: true,
		},
		{
			name:        "wildcard no match",
			clientIP:    "10.0.0.1",
			excludedIPs: []string{"192.168.*.*"},
			wantExclude: false,
		},
		{
			name:        "empty IP",
			clientIP:    "",
			excludedIPs: []string{"192.168.1.100"},
			wantExclude: false,
		},
		{
			name:        "empty exclusion list",
			clientIP:    "192.168.1.100",
			excludedIPs: []string{},
			wantExclude: false,
		},
		{
			name:        "multiple exclusions - one match",
			clientIP:    "192.168.1.100",
			excludedIPs: []string{"10.0.0.1", "192.168.1.100", "172.16.0.1"},
			wantExclude: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &ParsedRequest{
				ClientIP: tt.clientIP,
			}
			site := &Site{
				ExcludedIPs: tt.excludedIPs,
			}

			excluded, _ := checker.ShouldExclude(ctx, req, site)
			if excluded != tt.wantExclude {
				t.Errorf("ShouldExclude() = %v, want %v", excluded, tt.wantExclude)
			}
		})
	}
}

func TestExclusionChecker_UAExclusion(t *testing.T) {
	checker := NewExclusionChecker()
	ctx := context.Background()

	tests := []struct {
		name        string
		userAgent   string
		excludedUAs []string
		wantExclude bool
	}{
		{
			name:        "exact match",
			userAgent:   "BadBot/1.0",
			excludedUAs: []string{"BadBot/1.0"},
			wantExclude: true,
		},
		{
			name:        "substring match",
			userAgent:   "Mozilla/5.0 BadBot/1.0 Compatible",
			excludedUAs: []string{"BadBot"},
			wantExclude: true,
		},
		{
			name:        "case insensitive match",
			userAgent:   "Mozilla/5.0 BADBOT/1.0",
			excludedUAs: []string{"badbot"},
			wantExclude: true,
		},
		{
			name:        "no match",
			userAgent:   "Mozilla/5.0 Chrome/100.0",
			excludedUAs: []string{"BadBot"},
			wantExclude: false,
		},
		{
			name:        "empty UA",
			userAgent:   "",
			excludedUAs: []string{"BadBot"},
			wantExclude: false,
		},
		{
			name:        "empty exclusion list",
			userAgent:   "Mozilla/5.0 Chrome/100.0", // Normal browser, not a bot
			excludedUAs: []string{},
			wantExclude: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &ParsedRequest{
				UserAgent: tt.userAgent,
			}
			site := &Site{
				ExcludedUAs: tt.excludedUAs,
			}

			excluded, _ := checker.ShouldExclude(ctx, req, site)
			if excluded != tt.wantExclude {
				t.Errorf("ShouldExclude() = %v, want %v", excluded, tt.wantExclude)
			}
		})
	}
}

func TestExclusionChecker_BotDetection(t *testing.T) {
	checker := NewExclusionChecker()
	ctx := context.Background()

	tests := []struct {
		name        string
		userAgent   string
		wantExclude bool
	}{
		{
			name:        "Googlebot",
			userAgent:   "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)",
			wantExclude: true,
		},
		{
			name:        "Bingbot",
			userAgent:   "Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)",
			wantExclude: true,
		},
		{
			name:        "curl",
			userAgent:   "curl/7.68.0",
			wantExclude: true,
		},
		{
			name:        "Python requests",
			userAgent:   "python-requests/2.25.1",
			wantExclude: true,
		},
		{
			name:        "Go HTTP client",
			userAgent:   "Go-http-client/1.1",
			wantExclude: true,
		},
		{
			name:        "Headless Chrome",
			userAgent:   "Mozilla/5.0 HeadlessChrome/90.0.4430.212",
			wantExclude: true,
		},
		{
			name:        "PhantomJS",
			userAgent:   "Mozilla/5.0 PhantomJS/2.1.1",
			wantExclude: true,
		},
		{
			name:        "Normal Chrome",
			userAgent:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/100.0.4896.75 Safari/537.36",
			wantExclude: false,
		},
		{
			name:        "Normal Firefox",
			userAgent:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:99.0) Gecko/20100101 Firefox/99.0",
			wantExclude: false,
		},
		{
			name:        "Normal Safari",
			userAgent:   "Mozilla/5.0 (Macintosh; Intel Mac OS X 12_3_1) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/15.4 Safari/605.1.15",
			wantExclude: false,
		},
		{
			name:        "Mobile Chrome",
			userAgent:   "Mozilla/5.0 (Linux; Android 12) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/100.0.4896.79 Mobile Safari/537.36",
			wantExclude: false,
		},
		{
			name:        "Empty UA - not excluded",
			userAgent:   "",
			wantExclude: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &ParsedRequest{
				UserAgent: tt.userAgent,
			}
			// No site-level exclusions, just bot detection
			site := &Site{}

			excluded, _ := checker.ShouldExclude(ctx, req, site)
			if excluded != tt.wantExclude {
				t.Errorf("ShouldExclude() = %v, want %v for UA: %s", excluded, tt.wantExclude, tt.userAgent)
			}
		})
	}
}

func TestNoopExclusionChecker(t *testing.T) {
	checker := NewNoopExclusionChecker()
	ctx := context.Background()

	req := &ParsedRequest{
		ClientIP:  "192.168.1.100",
		UserAgent: "Googlebot/2.1",
	}
	site := &Site{
		ExcludedIPs: []string{"192.168.1.100"},
		ExcludedUAs: []string{"Googlebot"},
	}

	excluded, reason := checker.ShouldExclude(ctx, req, site)
	if excluded {
		t.Errorf("NoopExclusionChecker should never exclude, but got excluded with reason: %s", reason)
	}
}

func TestMatchIPWildcard(t *testing.T) {
	tests := []struct {
		ip      string
		pattern string
		want    bool
	}{
		{"192.168.1.100", "192.168.1.100", true},
		{"192.168.1.100", "192.168.1.*", true},
		{"192.168.1.100", "192.168.*.*", true},
		{"192.168.1.100", "192.*.*.*", true},
		{"192.168.1.100", "*.*.*.*", true},
		{"192.168.1.100", "192.168.2.*", false},
		{"192.168.1.100", "10.*.*.*", false},
		{"192.168.1.100", "192.168.1.101", false},
	}

	for _, tt := range tests {
		t.Run(tt.ip+"_"+tt.pattern, func(t *testing.T) {
			if got := matchIPWildcard(tt.ip, tt.pattern); got != tt.want {
				t.Errorf("matchIPWildcard(%s, %s) = %v, want %v", tt.ip, tt.pattern, got, tt.want)
			}
		})
	}
}
