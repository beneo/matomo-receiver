package tracker

import (
	"fmt"
	"net"
	"strings"
	"sync"

	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/oschwald/geoip2-golang"
)

// GeoIPResult holds geolocation information (aligned with PHP Matomo)
type GeoIPResult struct {
	CountryCode string  // ISO 3166-1 alpha-2 (e.g., "US", "CN")
	RegionCode  string  // Region/State code (e.g., "CA", "NY")
	CityName    string  // City name
	Latitude    float64 // Latitude
	Longitude   float64 // Longitude
	PostalCode  string  // Postal/ZIP code
}

// GeoIPLookup defines the interface for IP geolocation
type GeoIPLookup interface {
	Lookup(ip string) (*GeoIPResult, error)
	Close() error
}

// ReloadableGeoIPLookup extends GeoIPLookup with hot reload support
type ReloadableGeoIPLookup interface {
	GeoIPLookup
	Reload(dbPath string) error
}

// geoIPLookupImpl implements GeoIPLookup using MaxMind GeoIP2
type geoIPLookupImpl struct {
	reader *geoip2.Reader
	mu     sync.RWMutex
	cache  map[string]*GeoIPResult
	dbPath string // current database path for reload
}

// NewGeoIPLookup creates a new GeoIP lookup instance.
// dbPath should point to a MaxMind .mmdb file (GeoLite2-City, GeoIP2-City, DBIP-City, etc.)
func NewGeoIPLookup(dbPath string) (GeoIPLookup, error) {
	reader, err := geoip2.Open(dbPath)
	if err != nil {
		return nil, err
	}

	return &geoIPLookupImpl{
		reader: reader,
		cache:  make(map[string]*GeoIPResult),
		dbPath: dbPath,
	}, nil
}

// Reload atomically replaces the GeoIP database with a new one.
// This is safe to call while Lookup() is being used concurrently.
func (g *geoIPLookupImpl) Reload(dbPath string) error {
	newReader, err := geoip2.Open(dbPath)
	if err != nil {
		obs.ObserveGeoIPReload(false)
		return fmt.Errorf("failed to open new GeoIP database: %w", err)
	}

	g.mu.Lock()
	oldReader := g.reader
	g.reader = newReader
	g.dbPath = dbPath
	g.cache = make(map[string]*GeoIPResult) // clear cache
	g.mu.Unlock()

	if oldReader != nil {
		if err := oldReader.Close(); err != nil {
			hlog.Warnf("failed to close old GeoIP reader: %v", err)
		}
	}

	obs.ObserveGeoIPReload(true)
	obs.SetGeoIPCacheSize(0)
	hlog.Infof("GeoIP database reloaded: %s", dbPath)
	return nil
}

// DBPath returns the current database path.
func (g *geoIPLookupImpl) DBPath() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.dbPath
}

// Lookup performs IP geolocation lookup with metrics instrumentation.
func (g *geoIPLookupImpl) Lookup(ip string) (*GeoIPResult, error) {
	if ip == "" {
		return nil, nil
	}

	// Normalize IP (remove port if present)
	ip = normalizeIP(ip)
	if ip == "" {
		return nil, nil
	}

	// Check cache first
	g.mu.RLock()
	if cached, ok := g.cache[ip]; ok {
		g.mu.RUnlock()
		obs.ObserveGeoIPCacheHit()
		obs.ObserveGeoIPLookup("hit")
		return cached, nil
	}
	g.mu.RUnlock()

	obs.ObserveGeoIPCacheMiss()

	// Parse IP address
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		obs.ObserveGeoIPLookup("error")
		return nil, nil // Invalid IP, return nil (not an error)
	}

	// Lookup in database
	record, err := g.reader.City(parsedIP)
	if err != nil {
		// IP not found is not an error, just return nil
		obs.ObserveGeoIPLookup("miss")
		return nil, nil
	}

	result := &GeoIPResult{}

	// Extract country code (ISO 3166-1 alpha-2, lowercase as PHP Matomo does)
	if record.Country.IsoCode != "" {
		result.CountryCode = strings.ToLower(record.Country.IsoCode)
	}

	// Extract region/subdivision code
	if len(record.Subdivisions) > 0 {
		result.RegionCode = record.Subdivisions[0].IsoCode
	}

	// Extract city name (prefer English)
	if name, ok := record.City.Names["en"]; ok {
		result.CityName = name
	} else if name, ok := record.City.Names["zh-CN"]; ok {
		result.CityName = name
	}

	// Extract coordinates
	result.Latitude = record.Location.Latitude
	result.Longitude = record.Location.Longitude

	// Extract postal code
	result.PostalCode = record.Postal.Code

	// If no meaningful data was extracted, return nil (e.g., private IPs, localhost)
	if result.CountryCode == "" && result.Latitude == 0 && result.Longitude == 0 {
		obs.ObserveGeoIPLookup("miss")
		return nil, nil
	}

	// Cache result
	g.mu.Lock()
	if len(g.cache) > 10000 {
		g.cache = make(map[string]*GeoIPResult)
	}
	g.cache[ip] = result
	cacheSize := len(g.cache)
	g.mu.Unlock()

	obs.SetGeoIPCacheSize(cacheSize)
	obs.ObserveGeoIPLookup("hit")
	return result, nil
}

// Close closes the GeoIP database.
func (g *geoIPLookupImpl) Close() error {
	return g.reader.Close()
}

// normalizeIP removes port and brackets from IP address
func normalizeIP(ip string) string {
	// Handle IPv6 with brackets: [::1]:8080 -> ::1
	if strings.HasPrefix(ip, "[") {
		if idx := strings.Index(ip, "]"); idx > 0 {
			ip = ip[1:idx]
		}
	}

	// Handle IPv4 with port: 192.168.1.1:8080 -> 192.168.1.1
	if idx := strings.LastIndex(ip, ":"); idx > 0 {
		// Check if this is IPv6 (multiple colons) or IPv4:port (single colon)
		if strings.Count(ip, ":") == 1 {
			ip = ip[:idx]
		}
	}

	return strings.TrimSpace(ip)
}

// NoopGeoIPLookup returns nil for all lookups (for disabled state)
type NoopGeoIPLookup struct{}

func (n *NoopGeoIPLookup) Lookup(ip string) (*GeoIPResult, error) {
	obs.ObserveGeoIPLookup("disabled")
	return nil, nil
}

func (n *NoopGeoIPLookup) Close() error {
	return nil
}
