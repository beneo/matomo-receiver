package tracker

import (
	"net"
	"strings"
)

// IPConfig holds IP processing configuration.
type IPConfig struct {
	TrustedProxies       []string // List of trusted proxy IPs/CIDRs
	EnableAnonymization  bool     // Enable IP anonymization
	AnonymizeMaskIPv4    int      // Number of octets to mask for IPv4 (default 2 = x.x.0.0)
	AnonymizeMaskIPv6    int      // Number of groups to mask for IPv6 (default 3)
}

// DefaultIPConfig returns default IP configuration.
func DefaultIPConfig() *IPConfig {
	return &IPConfig{
		TrustedProxies:       nil,
		EnableAnonymization:  false,
		AnonymizeMaskIPv4:    2, // Mask last 2 octets: x.x.0.0
		AnonymizeMaskIPv6:    3, // Mask last 3 groups
	}
}

// IPProcessor handles IP address processing.
type IPProcessor struct {
	trustedProxies []*net.IPNet
	config         *IPConfig
}

// NewIPProcessor creates a new IP processor.
func NewIPProcessor(cfg *IPConfig) *IPProcessor {
	if cfg == nil {
		cfg = DefaultIPConfig()
	}

	processor := &IPProcessor{
		config:         cfg,
		trustedProxies: make([]*net.IPNet, 0, len(cfg.TrustedProxies)),
	}

	// Parse trusted proxies
	for _, proxy := range cfg.TrustedProxies {
		proxy = strings.TrimSpace(proxy)
		if proxy == "" {
			continue
		}

		// Try parsing as CIDR
		if strings.Contains(proxy, "/") {
			_, ipNet, err := net.ParseCIDR(proxy)
			if err == nil {
				processor.trustedProxies = append(processor.trustedProxies, ipNet)
				continue
			}
		}

		// Try parsing as single IP
		ip := net.ParseIP(proxy)
		if ip != nil {
			// Convert to /32 (IPv4) or /128 (IPv6)
			var mask net.IPMask
			if ip.To4() != nil {
				mask = net.CIDRMask(32, 32)
			} else {
				mask = net.CIDRMask(128, 128)
			}
			processor.trustedProxies = append(processor.trustedProxies, &net.IPNet{
				IP:   ip,
				Mask: mask,
			})
		}
	}

	return processor
}

// ProcessIP extracts the real client IP from request headers.
// If the direct connection IP is from a trusted proxy, it reads X-Forwarded-For.
// Returns the client IP and whether it was from a proxy header.
func (p *IPProcessor) ProcessIP(remoteIP string, headers map[string]string) (string, bool) {
	// If no trusted proxies configured, just return the remote IP
	if len(p.trustedProxies) == 0 {
		return p.maybeAnonymize(remoteIP), false
	}

	// Check if remote IP is a trusted proxy
	if !p.IsTrustedProxy(remoteIP) {
		return p.maybeAnonymize(remoteIP), false
	}

	// Remote is a trusted proxy, check X-Forwarded-For
	xff := getHeader(headers, "X-Forwarded-For")
	if xff == "" {
		xff = getHeader(headers, "X-Real-IP")
	}

	if xff != "" {
		// X-Forwarded-For format: client, proxy1, proxy2, ...
		// Take the first non-trusted-proxy IP from the left
		ips := strings.Split(xff, ",")
		for _, ip := range ips {
			ip = strings.TrimSpace(ip)
			if ip == "" {
				continue
			}
			// If this IP is not a trusted proxy, it's the client
			if !p.IsTrustedProxy(ip) {
				return p.maybeAnonymize(ip), true
			}
		}
	}

	// Fallback to remote IP
	return p.maybeAnonymize(remoteIP), false
}

// IsTrustedProxy checks if an IP is in the trusted proxy list.
func (p *IPProcessor) IsTrustedProxy(ipStr string) bool {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return false
	}

	for _, trusted := range p.trustedProxies {
		if trusted.Contains(ip) {
			return true
		}
	}

	return false
}

// maybeAnonymize anonymizes the IP if enabled.
func (p *IPProcessor) maybeAnonymize(ipStr string) string {
	if !p.config.EnableAnonymization {
		return ipStr
	}
	return AnonymizeIP(ipStr, p.config.AnonymizeMaskIPv4, p.config.AnonymizeMaskIPv6)
}

// AnonymizeIP masks parts of an IP address for privacy.
// For IPv4: maskIPv4 specifies how many octets to zero (1=x.x.x.0, 2=x.x.0.0, 3=x.0.0.0)
// For IPv6: maskIPv6 specifies how many 16-bit groups to zero from the right
func AnonymizeIP(ipStr string, maskIPv4, maskIPv6 int) string {
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return ipStr
	}

	// Handle IPv4
	if ip4 := ip.To4(); ip4 != nil {
		// Validate mask range
		if maskIPv4 < 1 {
			maskIPv4 = 1
		} else if maskIPv4 > 3 {
			maskIPv4 = 3
		}

		// Zero the last N octets
		for i := 0; i < maskIPv4; i++ {
			ip4[3-i] = 0
		}
		return ip4.String()
	}

	// Handle IPv6
	ip6 := ip.To16()
	if ip6 == nil {
		return ipStr
	}

	// Validate mask range (IPv6 has 8 groups of 2 bytes)
	if maskIPv6 < 1 {
		maskIPv6 = 1
	} else if maskIPv6 > 7 {
		maskIPv6 = 7
	}

	// Zero the last N groups (each group is 2 bytes)
	for i := 0; i < maskIPv6; i++ {
		idx := 15 - (i * 2)
		if idx >= 0 {
			ip6[idx] = 0
		}
		if idx-1 >= 0 {
			ip6[idx-1] = 0
		}
	}

	return ip6.String()
}

// ParseTrustedProxies parses a comma-separated list of trusted proxies.
func ParseTrustedProxies(s string) []string {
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
