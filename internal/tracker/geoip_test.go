package tracker

import (
	"testing"
)

func TestNormalizeIP(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"192.168.1.1", "192.168.1.1"},
		{"192.168.1.1:8080", "192.168.1.1"},
		{"::1", "::1"},
		{"[::1]:8080", "::1"},
		{"2001:db8::1", "2001:db8::1"},
		{"[2001:db8::1]:8080", "2001:db8::1"},
		{" 192.168.1.1 ", "192.168.1.1"},
		{"", ""},
	}

	for _, tc := range tests {
		result := normalizeIP(tc.input)
		if result != tc.expected {
			t.Errorf("normalizeIP(%q): expected %q, got %q", tc.input, tc.expected, result)
		}
	}
}

func TestNoopGeoIPLookup(t *testing.T) {
	noop := &NoopGeoIPLookup{}

	result, err := noop.Lookup("8.8.8.8")
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if result != nil {
		t.Error("NoopGeoIPLookup should return nil result")
	}

	if err := noop.Close(); err != nil {
		t.Errorf("Close error: %v", err)
	}
}

func TestGeoIPLookup_InvalidDB(t *testing.T) {
	_, err := NewGeoIPLookup("/nonexistent/path.mmdb")
	if err == nil {
		t.Error("expected error for invalid database path")
	}
}

// Note: Real GeoIP tests require a .mmdb database file.
// These tests validate the interface and noop implementation.

// TestGeoIPLookup_RealDatabase tests IP lookup with the real GeoLite2-City database.
// Requires: data/GeoLite2-City.mmdb (download from https://github.com/P3TERX/GeoLite.mmdb/releases)
func TestGeoIPLookup_RealDatabase(t *testing.T) {
	dbPath := "../../data/GeoLite2-City.mmdb"

	geoIP, err := NewGeoIPLookup(dbPath)
	if err != nil {
		t.Skipf("Skipping test: GeoIP database not available at %s: %v", dbPath, err)
	}
	defer geoIP.Close()

	tests := []struct {
		name            string
		ip              string
		expectCountry   string // expected country code (lowercase)
		expectHasResult bool
	}{
		// Google Public DNS - United States
		{
			name:            "Google DNS (8.8.8.8)",
			ip:              "8.8.8.8",
			expectCountry:   "us",
			expectHasResult: true,
		},
		// Cloudflare DNS - may have limited data, just check it doesn't error
		{
			name:            "Cloudflare DNS (1.1.1.1)",
			ip:              "1.1.1.1",
			expectCountry:   "",    // country may vary or be empty
			expectHasResult: false, // may return nil if no country/coords
		},
		// Baidu China
		{
			name:            "Baidu (220.181.38.148)",
			ip:              "220.181.38.148",
			expectCountry:   "cn",
			expectHasResult: true,
		},
		// Yandex Russia
		{
			name:            "Yandex (77.88.55.55)",
			ip:              "77.88.55.55",
			expectCountry:   "ru",
			expectHasResult: true,
		},
		// BBC UK
		{
			name:            "BBC UK (212.58.244.22)",
			ip:              "212.58.244.22",
			expectCountry:   "gb",
			expectHasResult: true,
		},
		// Private IP - should return nil (not in database)
		{
			name:            "Private IP (192.168.1.1)",
			ip:              "192.168.1.1",
			expectHasResult: false,
		},
		// Localhost - should return nil
		{
			name:            "Localhost (127.0.0.1)",
			ip:              "127.0.0.1",
			expectHasResult: false,
		},
		// Empty IP
		{
			name:            "Empty IP",
			ip:              "",
			expectHasResult: false,
		},
		// Invalid IP
		{
			name:            "Invalid IP",
			ip:              "not-an-ip",
			expectHasResult: false,
		},
		// IPv6 Google
		{
			name:            "Google IPv6 (2001:4860:4860::8888)",
			ip:              "2001:4860:4860::8888",
			expectCountry:   "us",
			expectHasResult: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := geoIP.Lookup(tc.ip)
			if err != nil {
				t.Fatalf("Lookup(%q) error: %v", tc.ip, err)
			}

			if tc.expectHasResult {
				if result == nil {
					t.Errorf("Lookup(%q): expected result, got nil", tc.ip)
					return
				}
				if tc.expectCountry != "" && result.CountryCode != tc.expectCountry {
					t.Errorf("Lookup(%q): expected country %q, got %q", tc.ip, tc.expectCountry, result.CountryCode)
				}
				t.Logf("Lookup(%q): country=%s, region=%s, city=%s, lat=%.4f, lon=%.4f",
					tc.ip, result.CountryCode, result.RegionCode, result.CityName, result.Latitude, result.Longitude)
			} else {
				if result != nil {
					t.Errorf("Lookup(%q): expected nil, got %+v", tc.ip, result)
				}
			}
		})
	}
}

// TestGeoIPLookup_Cache tests that cache works correctly
func TestGeoIPLookup_Cache(t *testing.T) {
	dbPath := "../../data/GeoLite2-City.mmdb"

	geoIP, err := NewGeoIPLookup(dbPath)
	if err != nil {
		t.Skipf("Skipping test: GeoIP database not available at %s: %v", dbPath, err)
	}
	defer geoIP.Close()

	ip := "8.8.8.8"

	// First lookup - cache miss
	result1, err := geoIP.Lookup(ip)
	if err != nil {
		t.Fatalf("First lookup error: %v", err)
	}
	if result1 == nil {
		t.Fatal("First lookup returned nil")
	}

	// Second lookup - cache hit (should return same pointer)
	result2, err := geoIP.Lookup(ip)
	if err != nil {
		t.Fatalf("Second lookup error: %v", err)
	}

	// Results should be identical
	if result1.CountryCode != result2.CountryCode {
		t.Errorf("Cache inconsistency: first=%s, second=%s", result1.CountryCode, result2.CountryCode)
	}
}

// TestGeoIPLookup_Reload tests the hot reload functionality
func TestGeoIPLookup_Reload(t *testing.T) {
	dbPath := "../../data/GeoLite2-City.mmdb"

	geoIP, err := NewGeoIPLookup(dbPath)
	if err != nil {
		t.Skipf("Skipping test: GeoIP database not available at %s: %v", dbPath, err)
	}
	defer geoIP.Close()

	// Lookup before reload
	result1, err := geoIP.Lookup("8.8.8.8")
	if err != nil {
		t.Fatalf("Lookup before reload error: %v", err)
	}
	if result1 == nil {
		t.Fatal("Lookup before reload returned nil")
	}

	// Cast to ReloadableGeoIPLookup
	reloadable, ok := geoIP.(ReloadableGeoIPLookup)
	if !ok {
		t.Fatal("GeoIPLookup should implement ReloadableGeoIPLookup")
	}

	// Reload the database
	if err := reloadable.Reload(dbPath); err != nil {
		t.Fatalf("Reload error: %v", err)
	}

	// Lookup after reload - cache should be cleared
	result2, err := geoIP.Lookup("8.8.8.8")
	if err != nil {
		t.Fatalf("Lookup after reload error: %v", err)
	}
	if result2 == nil {
		t.Fatal("Lookup after reload returned nil")
	}

	// Results should still be consistent
	if result1.CountryCode != result2.CountryCode {
		t.Errorf("Reload inconsistency: before=%s, after=%s", result1.CountryCode, result2.CountryCode)
	}

	t.Logf("Reload test passed: country=%s", result2.CountryCode)
}

func TestGeoIPResult_Fields(t *testing.T) {
	result := &GeoIPResult{
		CountryCode: "us",
		RegionCode:  "CA",
		CityName:    "Mountain View",
		Latitude:    37.386,
		Longitude:   -122.084,
		PostalCode:  "94043",
	}

	if result.CountryCode != "us" {
		t.Errorf("CountryCode: expected us, got %s", result.CountryCode)
	}
	if result.RegionCode != "CA" {
		t.Errorf("RegionCode: expected CA, got %s", result.RegionCode)
	}
	if result.CityName != "Mountain View" {
		t.Errorf("CityName: expected Mountain View, got %s", result.CityName)
	}
}
