package tracker

import (
	"strconv"
	"strings"
	"sync"

	"github.com/avct/uasurfer"
	"github.com/slipros/devicedetector"
)

// Device type constants (matching PHP Matomo DeviceDetector)
const (
	DeviceTypeDesktop             = 0
	DeviceTypeSmartphone          = 1
	DeviceTypeTablet              = 2
	DeviceTypeFeaturePhone        = 3
	DeviceTypeConsole             = 4
	DeviceTypeTV                  = 5
	DeviceTypeCarBrowser          = 6
	DeviceTypeSmartDisplay        = 7
	DeviceTypeCamera              = 8
	DeviceTypePortableMediaPlayer = 9
	DeviceTypePhablet             = 10
	DeviceTypeSmartSpeaker        = 11
	DeviceTypeWearable            = 12
	DeviceTypeUnknown             = -1
)

// DeviceDetectorResult holds parsed UA information (aligned with PHP Matomo)
type DeviceDetectorResult struct {
	// Client/Browser (from ClientMatchResult)
	ClientType       string // "browser", "mobile app", "library", etc.
	BrowserName      string // "Chrome", "Firefox", "Safari"
	BrowserShortName string // "CH", "FF", "SF" (for config_browser_name)
	BrowserVersion   string // "120.0.6099"
	BrowserEngine    string // "Blink", "Gecko", "WebKit" (for config_browser_engine)

	// OS (from OsMatchResult)
	OSName      string // "Windows", "Mac", "Android"
	OSShortName string // "WIN", "MAC", "AND" (for config_os)
	OSVersion   string // "10", "14.2", "13"
	Platform    string // "x64", "ARM"

	// Device
	DeviceType int    // DeviceType* constants
	DeviceName string // "desktop", "smartphone", etc.
	Brand      string // "Apple", "Samsung"
	Model      string // "iPhone 15 Pro"

	// Flags
	IsMobile  bool
	IsBot     bool
	IsDesktop bool

	// Client type as int for DB (matching PHP Matomo DevicesDetection/functions.php getClientTypeMapping)
	// 1=browser, 2=library, 3=feed reader, 4=mediaplayer, 5=mobile app, 6=pim
	// 0 or unset means unknown/bot
	ClientTypeInt int
}

// DeviceDetectorInterface defines the UA parsing interface
type DeviceDetectorInterface interface {
	Parse(userAgent string) *DeviceDetectorResult
}

// Browser short name mapping (matching PHP Matomo DeviceDetector)
var browserShortNames = map[string]string{
	"Chrome":            "CH",
	"Firefox":           "FF",
	"Safari":            "SF",
	"Opera":             "OP",
	"Internet Explorer": "IE",
	"Edge":              "ED",
	"Chromium":          "CR",
	"Brave":             "BR",
	"Vivaldi":           "VI",
	"Yandex Browser":    "YA",
	"UC Browser":        "UC",
	"Samsung Browser":   "SB",
	"QQ Browser":        "QQ",
	"Baidu":             "BD",
	"Sogou Explorer":    "SG",
	"WeChat":            "WC",
	"Mobile Safari":     "MF",
	"Android Browser":   "AN",
	"Chrome Mobile":     "CM",
	"Firefox Mobile":    "FM",
}

// OS short name mapping (matching PHP Matomo DeviceDetector)
var osShortNames = map[string]string{
	"Windows":       "WIN",
	"Mac OS X":      "MAC",
	"macOS":         "MAC",
	"Mac":           "MAC",
	"Linux":         "LIN",
	"GNU/Linux":     "LIN",
	"Ubuntu":        "UBT",
	"Debian":        "DEB",
	"Fedora":        "FED",
	"CentOS":        "CES",
	"Android":       "AND",
	"iOS":           "IOS",
	"iPhone OS":     "IOS",
	"CPU iPhone OS": "IOS",
	"Chrome OS":     "COS",
	"Windows 10":    "WIN",
	"Windows 11":    "WIN",
	"Windows 8":     "WIN",
	"Windows 7":     "WIN",
	"Windows XP":    "WIN",
	"FreeBSD":       "BSD",
	"OpenBSD":       "OBS",
	"NetBSD":        "NBS",
	"Solaris":       "SOS",
	"BlackBerry":    "BLB",
	"webOS":         "WOS",
	"Symbian":       "SYM",
	"PlayStation":   "PS3",
	"Xbox":          "XBX",
	"Nintendo":      "WII",
}

// deviceDetectorImpl combines uasurfer (fast) and devicedetector (comprehensive brand detection)
type deviceDetectorImpl struct {
	mu       sync.RWMutex
	cache    map[string]*DeviceDetectorResult
	detector *devicedetector.DeviceDetector
}

// NewDeviceDetector creates a new DeviceDetector instance.
func NewDeviceDetector(_ string) (DeviceDetectorInterface, error) {
	detector, err := devicedetector.NewDeviceDetector()
	if err != nil {
		return nil, err
	}
	return &deviceDetectorImpl{
		cache:    make(map[string]*DeviceDetectorResult),
		detector: detector,
	}, nil
}

// Parse parses a User-Agent string and returns device information.
func (d *deviceDetectorImpl) Parse(userAgent string) *DeviceDetectorResult {
	if userAgent == "" {
		return &DeviceDetectorResult{
			DeviceType: DeviceTypeUnknown,
		}
	}

	// Check cache first
	d.mu.RLock()
	if cached, ok := d.cache[userAgent]; ok {
		d.mu.RUnlock()
		return cached
	}
	d.mu.RUnlock()

	// Parse UA using uasurfer
	ua := uasurfer.Parse(userAgent)

	result := &DeviceDetectorResult{
		DeviceType: DeviceTypeUnknown,
	}

	// Map browser name and version
	result.BrowserName = mapBrowserName(ua.Browser.Name)
	result.BrowserVersion = mapBrowserVersion(ua.Browser.Version)
	result.BrowserShortName = getBrowserShortName(result.BrowserName)
	result.BrowserEngine = mapBrowserEngine(ua.Browser.Name)
	result.ClientType = "browser"
	result.ClientTypeInt = 1 // browser (PHP Matomo: 1=browser)

	// Map OS info
	result.OSName = mapOSName(ua.OS.Name)
	result.OSVersion = mapOSVersion(ua.OS.Version)
	result.OSShortName = getOSShortName(result.OSName)
	result.Platform = mapPlatform(ua.OS.Platform)

	// Determine device type and flags
	result.IsBot = ua.IsBot()

	// Use devicedetector for comprehensive brand/model detection
	ddInfo := d.detector.Parse(userAgent)
	if brandName := ddInfo.GetBrandName(); brandName != "" {
		result.Brand = brandName
		result.Model = ddInfo.GetModel()
	} else {
		// Fallback to pattern matching for common brands
		result.Brand = extractBrand(userAgent, result.OSName)
	}

	if result.IsBot {
		result.DeviceType = DeviceTypeUnknown
		result.ClientType = "bot"
		result.ClientTypeInt = 0 // bot: not in PHP mapping, returns NULL (0 = unknown/unset)
	} else {
		switch ua.DeviceType {
		case uasurfer.DeviceComputer:
			result.DeviceType = DeviceTypeDesktop
			result.DeviceName = "desktop"
			result.IsDesktop = true
			result.IsMobile = false
		case uasurfer.DevicePhone:
			result.DeviceType = DeviceTypeSmartphone
			result.DeviceName = "smartphone"
			result.IsMobile = true
		case uasurfer.DeviceTablet:
			result.DeviceType = DeviceTypeTablet
			result.DeviceName = "tablet"
			result.IsMobile = true
		case uasurfer.DeviceTV:
			result.DeviceType = DeviceTypeTV
			result.DeviceName = "tv"
			result.IsMobile = false
		case uasurfer.DeviceConsole:
			result.DeviceType = DeviceTypeConsole
			result.DeviceName = "console"
			result.IsMobile = false
		case uasurfer.DeviceWearable:
			result.DeviceType = DeviceTypeWearable
			result.DeviceName = "wearable"
			result.IsMobile = true
		default:
			result.DeviceType = DeviceTypeUnknown
			result.DeviceName = "unknown"
		}
	}

	// Cache result
	d.mu.Lock()
	if len(d.cache) > 10000 {
		d.cache = make(map[string]*DeviceDetectorResult)
	}
	d.cache[userAgent] = result
	d.mu.Unlock()

	return result
}

// getBrowserShortName returns the short name for a browser
func getBrowserShortName(name string) string {
	if short, ok := browserShortNames[name]; ok {
		return short
	}
	// Generate short name from first 2-3 chars
	name = strings.ToUpper(name)
	if len(name) >= 2 {
		return name[:2]
	}
	return "UNK"
}

// getOSShortName returns the short name for an OS
func getOSShortName(name string) string {
	// Try exact match first
	if short, ok := osShortNames[name]; ok {
		return short
	}
	nameLower := strings.ToLower(name)

	// Priority matching for mobile OS (check iPhone/iOS before Mac)
	if strings.Contains(nameLower, "iphone") || strings.Contains(nameLower, "ios") {
		return "IOS"
	}
	if strings.Contains(nameLower, "android") {
		return "AND"
	}

	// Try partial match for other OS
	for osName, short := range osShortNames {
		if strings.Contains(nameLower, strings.ToLower(osName)) {
			return short
		}
	}
	// Generate short name
	name = strings.ToUpper(strings.ReplaceAll(name, " ", ""))
	if len(name) >= 3 {
		return name[:3]
	}
	return "UNK"
}

// mapBrowserName converts uasurfer browser name to Matomo format
func mapBrowserName(name uasurfer.BrowserName) string {
	switch name {
	case uasurfer.BrowserChrome:
		return "Chrome"
	case uasurfer.BrowserIE:
		return "Internet Explorer"
	case uasurfer.BrowserSafari:
		return "Safari"
	case uasurfer.BrowserFirefox:
		return "Firefox"
	case uasurfer.BrowserAndroid:
		return "Android Browser"
	case uasurfer.BrowserOpera:
		return "Opera"
	case uasurfer.BrowserBlackberry:
		return "BlackBerry"
	case uasurfer.BrowserUCBrowser:
		return "UC Browser"
	case uasurfer.BrowserSilk:
		return "Silk"
	case uasurfer.BrowserNokia:
		return "Nokia"
	case uasurfer.BrowserNetFront:
		return "NetFront"
	case uasurfer.BrowserQQ:
		return "QQ Browser"
	case uasurfer.BrowserMaxthon:
		return "Maxthon"
	case uasurfer.BrowserSogouExplorer:
		return "Sogou Explorer"
	case uasurfer.BrowserSpotify:
		return "Spotify"
	case uasurfer.BrowserNintendo:
		return "Nintendo"
	case uasurfer.BrowserSamsung:
		return "Samsung Browser"
	case uasurfer.BrowserYandex:
		return "Yandex Browser"
	case uasurfer.BrowserCocCoc:
		return "Coc Coc"
	case uasurfer.BrowserBot:
		return "Bot"
	default:
		return "Unknown"
	}
}

// mapBrowserVersion converts uasurfer version to string
func mapBrowserVersion(v uasurfer.Version) string {
	if v.Major == 0 && v.Minor == 0 && v.Patch == 0 {
		return ""
	}
	if v.Patch == 0 {
		if v.Minor == 0 {
			return strings.TrimSpace(strings.Join([]string{
				intToStr(v.Major),
			}, "."))
		}
		return strings.TrimSpace(strings.Join([]string{
			intToStr(v.Major),
			intToStr(v.Minor),
		}, "."))
	}
	return strings.TrimSpace(strings.Join([]string{
		intToStr(v.Major),
		intToStr(v.Minor),
		intToStr(v.Patch),
	}, "."))
}

// mapBrowserEngine converts uasurfer browser to engine name
func mapBrowserEngine(name uasurfer.BrowserName) string {
	switch name {
	case uasurfer.BrowserChrome, uasurfer.BrowserOpera, uasurfer.BrowserYandex:
		return "Blink"
	case uasurfer.BrowserSafari:
		return "WebKit"
	case uasurfer.BrowserFirefox:
		return "Gecko"
	case uasurfer.BrowserIE:
		return "Trident"
	default:
		return ""
	}
}

// mapOSName converts uasurfer OS name to Matomo format
func mapOSName(name uasurfer.OSName) string {
	switch name {
	case uasurfer.OSWindows:
		return "Windows"
	case uasurfer.OSMacOSX:
		return "Mac OS X"
	case uasurfer.OSiOS:
		return "iOS"
	case uasurfer.OSAndroid:
		return "Android"
	case uasurfer.OSLinux:
		return "Linux"
	case uasurfer.OSChromeOS:
		return "Chrome OS"
	case uasurfer.OSBlackberry:
		return "BlackBerry"
	case uasurfer.OSWindowsPhone:
		return "Windows Phone"
	case uasurfer.OSPlaystation:
		return "PlayStation"
	case uasurfer.OSXbox:
		return "Xbox"
	case uasurfer.OSNintendo:
		return "Nintendo"
	default:
		return "Unknown"
	}
}

// mapOSVersion converts uasurfer version to string
func mapOSVersion(v uasurfer.Version) string {
	return mapBrowserVersion(v) // Same format
}

// mapPlatform converts uasurfer platform to Matomo format
func mapPlatform(platform uasurfer.Platform) string {
	switch platform {
	case uasurfer.PlatformWindows:
		return "x64"
	case uasurfer.PlatformiPad, uasurfer.PlatformiPhone, uasurfer.PlatformiPod:
		return "ARM"
	case uasurfer.PlatformMac:
		return "x64"
	case uasurfer.PlatformLinux:
		return "x64"
	default:
		// Android and other mobile platforms default to ARM
		return ""
	}
}

// extractBrand extracts device brand from User-Agent string
// uasurfer doesn't provide brand info, so we use pattern matching
func extractBrand(ua string, osName string) string {
	uaLower := strings.ToLower(ua)

	// Apple devices
	if strings.Contains(uaLower, "iphone") || strings.Contains(uaLower, "ipad") ||
		strings.Contains(uaLower, "ipod") || strings.Contains(osName, "iOS") ||
		strings.Contains(osName, "Mac") {
		return "Apple"
	}

	// Samsung devices
	if strings.Contains(uaLower, "samsung") || strings.Contains(uaLower, "sm-") ||
		strings.Contains(uaLower, "gt-") {
		return "Samsung"
	}

	// Huawei devices
	if strings.Contains(uaLower, "huawei") || strings.Contains(uaLower, "honor") {
		return "Huawei"
	}

	// Xiaomi devices
	if strings.Contains(uaLower, "xiaomi") || strings.Contains(uaLower, "redmi") ||
		strings.Contains(uaLower, "poco") || strings.Contains(uaLower, "mi ") {
		return "Xiaomi"
	}

	// OPPO devices
	if strings.Contains(uaLower, "oppo") || strings.Contains(uaLower, "realme") {
		return "OPPO"
	}

	// Vivo devices
	if strings.Contains(uaLower, "vivo") {
		return "Vivo"
	}

	// OnePlus devices
	if strings.Contains(uaLower, "oneplus") {
		return "OnePlus"
	}

	// Google devices
	if strings.Contains(uaLower, "pixel") || strings.Contains(uaLower, "nexus") {
		return "Google"
	}

	// LG devices
	if strings.Contains(uaLower, "lg-") || strings.Contains(uaLower, "lge") {
		return "LG"
	}

	// Sony devices
	if strings.Contains(uaLower, "sony") || strings.Contains(uaLower, "xperia") {
		return "Sony"
	}

	// HTC devices
	if strings.Contains(uaLower, "htc") {
		return "HTC"
	}

	// Lenovo devices
	if strings.Contains(uaLower, "lenovo") {
		return "Lenovo"
	}

	// Motorola devices
	if strings.Contains(uaLower, "motorola") || strings.Contains(uaLower, "moto ") {
		return "Motorola"
	}

	// Nokia devices
	if strings.Contains(uaLower, "nokia") {
		return "Nokia"
	}

	// ASUS devices
	if strings.Contains(uaLower, "asus") {
		return "Asus"
	}

	return ""
}

// intToStr converts int to string
func intToStr(i int) string {
	return strconv.Itoa(i)
}

// NoopDeviceDetector returns empty results (for disabled state)
type NoopDeviceDetector struct{}

func (n *NoopDeviceDetector) Parse(userAgent string) *DeviceDetectorResult {
	return &DeviceDetectorResult{
		DeviceType: DeviceTypeUnknown,
	}
}
