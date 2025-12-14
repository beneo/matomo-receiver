package fingerprint

import (
	"crypto/md5"
	"encoding/hex"
	"strconv"
)

// GenerateConfigID generates the browser fingerprint config_id using PHP Matomo's algorithm.
//
// PHP implementation reference: .tmp/matomo/core/Tracker/Settings.php::getConfigId()
//
// The config_id is an 8-byte binary MD5 hash of a concatenated string containing:
//   - OS, browser name, browser version (from DeviceDetector)
//   - Plugin flags with two "0" placeholders: Flash, Java, "0", QuickTime, RealPlayer, PDF, WindowsMedia, "0", Silverlight, Cookie
//   - Client IP address
//   - Browser language (lang parameter)
//   - Matomo global salt
//   - Optional fingerprint hash (date salt)
//   - Site ID (when isSameFingerprintsAcrossWebsites is false, which is the default)
//
// Parameters:
//   - os, browserName, browserVersion: Device detection results
//   - plugins: Map of plugin names to boolean values (keys: fla, java, qt, realp, pdf, wma, ag, cookie)
//   - ip: Client IP address
//   - browserLang: Browser language from lang parameter
//   - matomoSalt: Global Matomo salt from configuration
//   - fingerprintHash: Optional date-based salt (empty string if not used)
//   - idSite: Site ID for per-site fingerprinting (set to 0 to disable per-site fingerprinting)
//
// Returns:
//   - Hex-encoded string (16 characters) representing the first 8 bytes of MD5 hash
//   - Use with UNHEX() in SQL: UNHEX(configID) to store as BINARY(8)
func GenerateConfigID(
	os, browserName, browserVersion string,
	plugins map[string]bool,
	ip string,
	browserLang string,
	matomoSalt string,
	fingerprintHash string,
	idSite int64,
) string {
	// Build fingerprint string (must match PHP order exactly)
	configString := os + browserName + browserVersion

	// Append plugin flags in PHP order with two "0" placeholders
	// PHP: Flash, Java, "0", QuickTime, RealPlayer, PDF, WindowsMedia, "0", Silverlight, Cookie
	configString += boolToInt(plugins["fla"])    // Flash
	configString += boolToInt(plugins["java"])   // Java
	configString += "0"                          // Fixed placeholder (was Director/Shockwave)
	configString += boolToInt(plugins["qt"])     // QuickTime
	configString += boolToInt(plugins["realp"])  // RealPlayer
	configString += boolToInt(plugins["pdf"])    // PDF
	configString += boolToInt(plugins["wma"])    // WindowsMedia
	configString += "0"                          // Fixed placeholder (was Gears)
	configString += boolToInt(plugins["ag"])     // Silverlight
	configString += boolToInt(plugins["cookie"]) // Cookie

	// Append remaining components
	configString += ip + browserLang + matomoSalt + fingerprintHash

	// Append site ID for per-site fingerprinting (PHP default: isSameFingerprintsAcrossWebsites = false)
	if idSite > 0 {
		configString += strconv.FormatInt(idSite, 10)
	}

	// Generate MD5 hash (binary)
	hash := md5.Sum([]byte(configString))

	// Return first 8 bytes as hex string (for UNHEX())
	return hex.EncodeToString(hash[:8])
}

// boolToInt converts a boolean to "1" or "0" string.
func boolToInt(b bool) string {
	if b {
		return "1"
	}
	return "0"
}
