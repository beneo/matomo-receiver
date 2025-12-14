package fingerprint

import (
	"encoding/hex"
	"regexp"
	"testing"
)

func TestGenerateVisitorID(t *testing.T) {
	// Test basic generation
	id1, err := GenerateVisitorID()
	if err != nil {
		t.Fatalf("GenerateVisitorID() failed: %v", err)
	}

	// Verify format: 16 hex characters
	if len(id1) != 16 {
		t.Errorf("Expected 16 characters, got %d: %s", len(id1), id1)
	}

	// Verify all characters are hexadecimal
	matched, _ := regexp.MatchString("^[0-9a-f]{16}$", id1)
	if !matched {
		t.Errorf("Invalid format, expected 16 hex chars: %s", id1)
	}

	// Verify it can be decoded as hex
	decoded, err := hex.DecodeString(id1)
	if err != nil {
		t.Errorf("Failed to decode hex: %v", err)
	}
	if len(decoded) != 8 {
		t.Errorf("Expected 8 bytes when decoded, got %d", len(decoded))
	}

	// Test uniqueness: generate multiple IDs
	ids := make(map[string]bool)
	for i := 0; i < 1000; i++ {
		id, err := GenerateVisitorID()
		if err != nil {
			t.Fatalf("GenerateVisitorID() failed on iteration %d: %v", i, err)
		}
		if ids[id] {
			t.Errorf("Duplicate visitor ID generated: %s", id)
		}
		ids[id] = true
	}

	t.Logf("Successfully generated 1000 unique visitor IDs")
	t.Logf("Example IDs:")
	count := 0
	for id := range ids {
		if count < 5 {
			t.Logf("  - %s", id)
			count++
		} else {
			break
		}
	}
}

func BenchmarkGenerateVisitorID(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, err := GenerateVisitorID()
		if err != nil {
			b.Fatal(err)
		}
	}
}
