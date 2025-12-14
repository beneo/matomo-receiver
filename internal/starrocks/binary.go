package starrocks

import (
	"database/sql/driver"
	"encoding/hex"
	"fmt"
	"net"
)

// HexBytes is a custom type for binary data that formats as hex literal for StarRocks.
// When used with interpolateParams=true, it produces X'...' format.
type HexBytes []byte

// Value implements driver.Valuer interface to format binary as hex literal.
// This is needed because StarRocks doesn't support prepared statements for PRIMARY KEY tables,
// and raw []byte doesn't interpolate correctly.
func (h HexBytes) Value() (driver.Value, error) {
	if h == nil || len(h) == 0 {
		return nil, nil
	}
	// Return as hex string - the go-sql-driver will quote it, producing 'abcd1234'
	// But StarRocks needs X'abcd1234' format, so we use raw SQL instead
	return hex.EncodeToString(h), nil
}

// FormatHexLiteral returns SQL hex literal format: X'...' or NULL
// Use this for building SQL queries directly (not as parameter)
func FormatHexLiteral(data []byte) string {
	if data == nil || len(data) == 0 {
		return "NULL"
	}
	return fmt.Sprintf("X'%s'", hex.EncodeToString(data))
}

// HexToBinary converts a 16-char hex string to 8-byte binary.
// Used for idvisitor and config_id fields that are stored as BINARY(8) in PHP Matomo.
// Example: "006497fb3925fb54" → []byte{0x00, 0x64, 0x97, 0xfb, 0x39, 0x25, 0xfb, 0x54}
func HexToBinary(hexStr string) ([]byte, error) {
	if hexStr == "" {
		return nil, nil
	}
	if len(hexStr) != 16 {
		return nil, fmt.Errorf("hex string must be 16 characters, got %d", len(hexStr))
	}
	return hex.DecodeString(hexStr)
}

// HexToBinaryOrNil converts hex string to binary, returning nil on error.
// Useful for INSERT statements where we want to silently handle invalid data.
func HexToBinaryOrNil(hexStr string) []byte {
	if hexStr == "" {
		return nil
	}
	data, err := HexToBinary(hexStr)
	if err != nil {
		return nil
	}
	return data
}

// BinaryToHex converts 8-byte binary to 16-char hex string.
// Used when reading BINARY(8) data back from the database.
func BinaryToHex(data []byte) string {
	if data == nil {
		return ""
	}
	return hex.EncodeToString(data)
}

// IPToBinary converts IP string to binary representation.
// IPv4: 4 bytes, IPv6: 16 bytes
// This matches PHP Matomo's varbinary(16) storage for location_ip.
func IPToBinary(ipStr string) ([]byte, error) {
	if ipStr == "" {
		return nil, nil
	}
	ip := net.ParseIP(ipStr)
	if ip == nil {
		return nil, fmt.Errorf("invalid IP address: %s", ipStr)
	}
	// Try IPv4 first (4 bytes)
	if ip4 := ip.To4(); ip4 != nil {
		return ip4, nil
	}
	// Fall back to IPv6 (16 bytes)
	return ip.To16(), nil
}

// IPToBinaryOrNil converts IP string to binary, returning nil on error.
func IPToBinaryOrNil(ipStr string) []byte {
	if ipStr == "" {
		return nil
	}
	data, err := IPToBinary(ipStr)
	if err != nil {
		return nil
	}
	return data
}

// IPToHexOrNil converts IP string to hex string for StarRocks UNHEX() function.
// Returns nil for empty input or errors.
func IPToHexOrNil(ipStr string) interface{} {
	if ipStr == "" {
		return nil
	}
	data, err := IPToBinary(ipStr)
	if err != nil {
		return nil
	}
	return hex.EncodeToString(data)
}

// BinaryToIP converts binary IP data back to string representation.
func BinaryToIP(data []byte) string {
	if data == nil || len(data) == 0 {
		return ""
	}
	ip := net.IP(data)
	return ip.String()
}
