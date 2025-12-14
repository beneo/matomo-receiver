package tracker

import (
	"embed"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

//go:embed data/SearchEngines.yml data/Socials.yml data/AIAssistants.yml
var referrerDataFS embed.FS

// Referrer type constants (matching PHP Matomo Common.php)
const (
	ReferrerTypeDirect       = 1 // Direct entry (no referrer)
	ReferrerTypeSearchEngine = 2 // Search engine
	ReferrerTypeWebsite      = 3 // Other website
	ReferrerTypeCampaign     = 6 // Campaign (utm_* parameters)
	ReferrerTypeSocial       = 7 // Social network
)

// ReferrerResult holds the parsed referrer information
type ReferrerResult struct {
	Type    int    // ReferrerType* constant
	Name    string // Source name (e.g., "Google", "Facebook")
	Keyword string // Search keyword (if search engine)
}

// ReferrerParser defines the interface for referrer classification
type ReferrerParser interface {
	Parse(referrerURL, pageURL, utmSource string) *ReferrerResult
}

// SearchEngineEntry represents a search engine definition
type SearchEngineEntry struct {
	URLs     []string `yaml:"urls"`
	Params   []string `yaml:"params"`
	Backlink string   `yaml:"backlink"`
	Charsets []string `yaml:"charsets"`
}

// referrerParserImpl implements ReferrerParser
type referrerParserImpl struct {
	searchEngines map[string][]SearchEngineEntry // name -> entries
	socials       map[string][]string            // name -> domains
	aiAssistants  map[string][]string            // name -> domains

	// Domain lookup cache
	searchDomains map[string]searchEngineInfo // domain -> engine info
	socialDomains map[string]string           // domain -> name
	aiDomains     map[string]string           // domain -> name

	mu    sync.RWMutex
	cache map[string]*ReferrerResult
}

type searchEngineInfo struct {
	Name   string
	Params []string
}

// NewReferrerParser creates a new ReferrerParser from embedded YAML files.
func NewReferrerParser() (ReferrerParser, error) {
	return NewReferrerParserFromFS(referrerDataFS)
}

// NewReferrerParserFromFS creates a new ReferrerParser from a filesystem.
func NewReferrerParserFromFS(fs embed.FS) (ReferrerParser, error) {
	parser := &referrerParserImpl{
		searchEngines: make(map[string][]SearchEngineEntry),
		socials:       make(map[string][]string),
		aiAssistants:  make(map[string][]string),
		searchDomains: make(map[string]searchEngineInfo),
		socialDomains: make(map[string]string),
		aiDomains:     make(map[string]string),
		cache:         make(map[string]*ReferrerResult),
	}

	// Load search engines
	seData, err := fs.ReadFile("data/SearchEngines.yml")
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(seData, &parser.searchEngines); err != nil {
		return nil, err
	}

	// Load socials
	socData, err := fs.ReadFile("data/Socials.yml")
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(socData, &parser.socials); err != nil {
		return nil, err
	}

	// Load AI assistants
	aiData, err := fs.ReadFile("data/AIAssistants.yml")
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(aiData, &parser.aiAssistants); err != nil {
		return nil, err
	}

	// Build domain lookup maps
	parser.buildDomainMaps()

	return parser, nil
}

// buildDomainMaps creates fast lookup maps from domain to engine/social/ai info
func (p *referrerParserImpl) buildDomainMaps() {
	// Build search engine domain map
	for name, entries := range p.searchEngines {
		for _, entry := range entries {
			for _, urlPattern := range entry.URLs {
				// Handle wildcard patterns like "google.{}"
				if strings.Contains(urlPattern, "{}") {
					// Store base domain for later matching
					baseDomain := strings.ReplaceAll(urlPattern, "{}", "")
					p.searchDomains[baseDomain] = searchEngineInfo{Name: name, Params: entry.Params}
				} else {
					p.searchDomains[urlPattern] = searchEngineInfo{Name: name, Params: entry.Params}
				}
			}
		}
	}

	// Build social domain map
	for name, domains := range p.socials {
		for _, domain := range domains {
			p.socialDomains[domain] = name
		}
	}

	// Build AI assistant domain map
	for name, domains := range p.aiAssistants {
		for _, domain := range domains {
			p.aiDomains[domain] = name
		}
	}
}

// Parse classifies a referrer URL according to PHP Matomo logic.
// Priority: Campaign > Search Engine > Social > AI > Website > Direct
func (p *referrerParserImpl) Parse(referrerURL, pageURL, utmSource string) *ReferrerResult {
	// Direct access if no referrer
	if referrerURL == "" {
		return &ReferrerResult{Type: ReferrerTypeDirect}
	}

	// Check cache
	cacheKey := referrerURL + "|" + utmSource
	p.mu.RLock()
	if cached, ok := p.cache[cacheKey]; ok {
		p.mu.RUnlock()
		return cached
	}
	p.mu.RUnlock()

	result := p.parseInternal(referrerURL, pageURL, utmSource)

	// Cache result
	p.mu.Lock()
	if len(p.cache) > 10000 {
		p.cache = make(map[string]*ReferrerResult)
	}
	p.cache[cacheKey] = result
	p.mu.Unlock()

	return result
}

func (p *referrerParserImpl) parseInternal(referrerURL, pageURL, utmSource string) *ReferrerResult {
	// 1. Check for campaign (utm_source present)
	if utmSource != "" {
		return &ReferrerResult{
			Type: ReferrerTypeCampaign,
			Name: utmSource,
		}
	}

	// Parse referrer URL
	parsedRef, err := url.Parse(referrerURL)
	if err != nil {
		return &ReferrerResult{Type: ReferrerTypeWebsite}
	}

	host := strings.ToLower(parsedRef.Host)
	// Remove www. prefix for matching
	host = strings.TrimPrefix(host, "www.")

	// 2. Check for AI assistant FIRST (per PHP Matomo priority)
	if name := p.matchAI(host); name != "" {
		return &ReferrerResult{
			Type: ReferrerTypeSocial, // AI assistants classified as social in PHP Matomo
			Name: name,
		}
	}

	// 3. Check for search engine
	if result := p.matchSearchEngine(host, parsedRef); result != nil {
		return result
	}

	// 4. Check for social network
	if name := p.matchSocial(host); name != "" {
		return &ReferrerResult{
			Type: ReferrerTypeSocial,
			Name: name,
		}
	}

	// 5. Check if referrer is same site (direct)
	if pageURL != "" {
		parsedPage, err := url.Parse(pageURL)
		if err == nil {
			pageHost := strings.ToLower(parsedPage.Host)
			pageHost = strings.TrimPrefix(pageHost, "www.")
			if host == pageHost {
				return &ReferrerResult{Type: ReferrerTypeDirect}
			}
		}
	}

	// 6. Default to website
	return &ReferrerResult{
		Type: ReferrerTypeWebsite,
		Name: host,
	}
}

// matchSearchEngine checks if host matches a search engine and extracts keyword
func (p *referrerParserImpl) matchSearchEngine(host string, parsedURL *url.URL) *ReferrerResult {
	// Try exact match first
	if info, ok := p.searchDomains[host]; ok {
		keyword := extractKeyword(parsedURL, info.Params)
		return &ReferrerResult{
			Type:    ReferrerTypeSearchEngine,
			Name:    info.Name,
			Keyword: keyword,
		}
	}

	// Try wildcard match (e.g., google.com.hk matches google.)
	for pattern, info := range p.searchDomains {
		if strings.HasSuffix(pattern, ".") && strings.HasPrefix(host, strings.TrimSuffix(pattern, ".")) {
			keyword := extractKeyword(parsedURL, info.Params)
			return &ReferrerResult{
				Type:    ReferrerTypeSearchEngine,
				Name:    info.Name,
				Keyword: keyword,
			}
		}
	}

	// Common search engines hardcoded fallback
	commonSearchEngines := map[string]string{
		"google":     "Google",
		"bing":       "Bing",
		"yahoo":      "Yahoo!",
		"baidu":      "Baidu",
		"duckduckgo": "DuckDuckGo",
		"yandex":     "Yandex",
		"sogou":      "Sogou",
		"so":         "360search",
	}

	for prefix, name := range commonSearchEngines {
		if strings.HasPrefix(host, prefix+".") || host == prefix {
			keyword := extractKeyword(parsedURL, []string{"q", "query", "search", "wd", "word", "p"})
			return &ReferrerResult{
				Type:    ReferrerTypeSearchEngine,
				Name:    name,
				Keyword: keyword,
			}
		}
	}

	return nil
}

// matchSocial checks if host matches a social network
func (p *referrerParserImpl) matchSocial(host string) string {
	// Try exact match
	if name, ok := p.socialDomains[host]; ok {
		return name
	}

	// Try with subdomain variations
	for domain, name := range p.socialDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return name
		}
	}

	return ""
}

// matchAI checks if host matches an AI assistant
func (p *referrerParserImpl) matchAI(host string) string {
	// Try exact match
	if name, ok := p.aiDomains[host]; ok {
		return name
	}

	// Try with subdomain variations
	for domain, name := range p.aiDomains {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return name
		}
	}

	return ""
}

// extractKeyword extracts search keyword from URL using param names
func extractKeyword(parsedURL *url.URL, params []string) string {
	query := parsedURL.Query()

	for _, param := range params {
		// Check if param is a regex pattern (starts with /)
		if strings.HasPrefix(param, "/") && strings.HasSuffix(param, "/") {
			// Extract regex pattern
			pattern := strings.Trim(param, "/")
			re, err := regexp.Compile(pattern)
			if err != nil {
				continue
			}
			// Try to match against path
			matches := re.FindStringSubmatch(parsedURL.Path)
			if len(matches) > 1 {
				return matches[1]
			}
		} else {
			// Regular query parameter
			if val := query.Get(param); val != "" {
				return val
			}
		}
	}

	return ""
}

// NoopReferrerParser returns direct for all referrers
type NoopReferrerParser struct{}

func (n *NoopReferrerParser) Parse(referrerURL, pageURL, utmSource string) *ReferrerResult {
	if utmSource != "" {
		return &ReferrerResult{Type: ReferrerTypeCampaign, Name: utmSource}
	}
	if referrerURL == "" {
		return &ReferrerResult{Type: ReferrerTypeDirect}
	}
	return &ReferrerResult{Type: ReferrerTypeWebsite}
}
