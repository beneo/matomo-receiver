package tracker

import (
	"testing"
)

func TestDeviceDetector_Parse_Chrome_Windows(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	result := dd.Parse(ua)

	// Browser checks
	if result.BrowserName != "Chrome" {
		t.Errorf("BrowserName: expected Chrome, got %s", result.BrowserName)
	}
	if result.BrowserShortName != "CH" {
		t.Errorf("BrowserShortName: expected CH, got %s", result.BrowserShortName)
	}
	if result.BrowserVersion == "" {
		t.Error("BrowserVersion should not be empty")
	}

	// OS checks
	if result.OSName != "Windows" {
		t.Errorf("OSName: expected Windows, got %s", result.OSName)
	}
	if result.OSShortName != "WIN" {
		t.Errorf("OSShortName: expected WIN, got %s", result.OSShortName)
	}

	// Device type check
	if result.DeviceType != DeviceTypeDesktop {
		t.Errorf("DeviceType: expected %d (desktop), got %d", DeviceTypeDesktop, result.DeviceType)
	}
	if !result.IsDesktop {
		t.Error("IsDesktop should be true")
	}
	if result.IsMobile {
		t.Error("IsMobile should be false")
	}
}

func TestDeviceDetector_Parse_Safari_Mac(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15"
	result := dd.Parse(ua)

	if result.BrowserName != "Safari" {
		t.Errorf("BrowserName: expected Safari, got %s", result.BrowserName)
	}
	// mssola/useragent returns "Mac OS X" for macOS
	if result.OSName != "Mac OS X" && result.OSName != "Mac" {
		t.Errorf("OSName: expected Mac OS X or Mac, got %s", result.OSName)
	}
	if result.OSShortName != "MAC" {
		t.Errorf("OSShortName: expected MAC, got %s", result.OSShortName)
	}
	if result.DeviceType != DeviceTypeDesktop {
		t.Errorf("DeviceType: expected desktop, got %d", result.DeviceType)
	}
}

func TestDeviceDetector_Parse_iPhone(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	ua := "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
	result := dd.Parse(ua)

	// mssola/useragent may return "iPhone OS" instead of "iOS"
	if result.OSName != "iOS" && result.OSName != "iPhone OS" {
		t.Errorf("OSName: expected iOS or iPhone OS, got %s", result.OSName)
	}
	if result.OSShortName != "IOS" {
		t.Errorf("OSShortName: expected IOS, got %s", result.OSShortName)
	}
	if result.DeviceType != DeviceTypeSmartphone {
		t.Errorf("DeviceType: expected %d (smartphone), got %d", DeviceTypeSmartphone, result.DeviceType)
	}
	if !result.IsMobile {
		t.Error("IsMobile should be true for iPhone")
	}
}

func TestDeviceDetector_Parse_Android_Tablet(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	ua := "Mozilla/5.0 (Linux; Android 13; SM-X710) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	result := dd.Parse(ua)

	if result.OSName != "Android" {
		t.Errorf("OSName: expected Android, got %s", result.OSName)
	}
	if result.OSShortName != "AND" {
		t.Errorf("OSShortName: expected AND, got %s", result.OSShortName)
	}
	// SM-X710 is Samsung Galaxy Tab S8
	if result.DeviceType != DeviceTypeTablet && result.DeviceType != DeviceTypeSmartphone {
		t.Errorf("DeviceType: expected tablet or smartphone, got %d", result.DeviceType)
	}
}

func TestDeviceDetector_Parse_Bot(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	ua := "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
	result := dd.Parse(ua)

	if !result.IsBot {
		t.Error("IsBot should be true for Googlebot")
	}
}

func TestDeviceDetector_Parse_Empty(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	result := dd.Parse("")

	if result.DeviceType != DeviceTypeUnknown {
		t.Errorf("DeviceType: expected %d (unknown), got %d", DeviceTypeUnknown, result.DeviceType)
	}
}

func TestDeviceDetector_Cache(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	ua := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0"

	// Parse twice - second should hit cache
	result1 := dd.Parse(ua)
	result2 := dd.Parse(ua)

	if result1.BrowserName != result2.BrowserName {
		t.Error("cached result should match original")
	}
}

func TestNoopDeviceDetector(t *testing.T) {
	noop := &NoopDeviceDetector{}
	result := noop.Parse("Mozilla/5.0 Chrome/120.0")

	if result.DeviceType != DeviceTypeUnknown {
		t.Errorf("Noop should return unknown device type, got %d", result.DeviceType)
	}
	if result.BrowserName != "" {
		t.Errorf("Noop should return empty browser name, got %s", result.BrowserName)
	}
}

func TestDeviceDetector_Firefox_Linux(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	ua := "Mozilla/5.0 (X11; Linux x86_64; rv:109.0) Gecko/20100101 Firefox/121.0"
	result := dd.Parse(ua)

	if result.BrowserName != "Firefox" {
		t.Errorf("BrowserName: expected Firefox, got %s", result.BrowserName)
	}
	if result.BrowserShortName != "FF" {
		t.Errorf("BrowserShortName: expected FF, got %s", result.BrowserShortName)
	}
	// Linux is mapped to "GNU/Linux" with short name "LIN"
	if result.OSShortName != "LIN" {
		t.Errorf("OSShortName: expected LIN, got %s", result.OSShortName)
	}
}
