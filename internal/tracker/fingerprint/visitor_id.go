package fingerprint

import (
	"crypto/rand"
	"encoding/hex"
)

// GenerateVisitorID generates a random visitor ID in Matomo format.
//
// PHP implementation reference:
//   - core/Tracker/Visit.php::generateUniqueVisitorId()
//   - core/Common.php::generateUniqId()
//
// The visitor ID is a 16-character hexadecimal string (8 random bytes).
// This is used when the client doesn't provide an _id parameter.
//
// Returns:
//   - 16-character hex string (e.g., "d494dfc5e68d42c7")
func GenerateVisitorID() (string, error) {
	// Generate 8 random bytes (16 hex characters)
	bytes := make([]byte, 8)
	_, err := rand.Read(bytes)
	if err != nil {
		return "", err
	}

	// Convert to hex string (16 characters)
	return hex.EncodeToString(bytes), nil
}
