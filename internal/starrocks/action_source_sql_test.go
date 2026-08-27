package starrocks

import (
	"strings"
	"testing"

	"github.com/beneo/matomo-receiver/internal/cache"
)

func TestBuildActionFactQueryUsesBoundedSetPredicates(t *testing.T) {
	query, args := buildActionFactQuery("`matomo_log_action`", []cache.ActionFactKey{
		{Name: "b", Type: cache.ActionTypeURL},
		{Name: "c", Type: cache.ActionTypePageTitle},
		{Name: "b", Type: cache.ActionTypeURL},
	})

	if strings.Contains(query, " OR ") {
		t.Fatalf("query expands one OR clause per action: %s", query)
	}
	if !strings.Contains(query, "hash IN (?, ?)") || !strings.Contains(query, "type IN (?, ?)") {
		t.Fatalf("query = %s, want bounded hash/type set predicates", query)
	}
	if len(args) != 4 {
		t.Fatalf("argument count = %d, want two hashes and two types", len(args))
	}
	if got, want := args[0], cache.ActionHash("b"); got != want {
		t.Fatalf("first hash argument = %v, want %d", got, want)
	}
	if got, want := args[1], cache.ActionHash("c"); got != want {
		t.Fatalf("second hash argument = %v, want %d", got, want)
	}
	if got, want := args[2], cache.ActionTypeURL; got != want {
		t.Fatalf("first type argument = %v, want %d", got, want)
	}
	if got, want := args[3], cache.ActionTypePageTitle; got != want {
		t.Fatalf("second type argument = %v, want %d", got, want)
	}
}

func TestBuildActionFactQueryIncludesLegacySignedCRC32Candidate(t *testing.T) {
	const (
		name              = "test"
		unsignedCRC32     = int64(3632233996)
		legacySignedCRC32 = int64(-662733300)
	)
	if got := cache.ActionHash(name); got != unsignedCRC32 {
		t.Fatalf("fixture CRC32 = %d, want %d", got, unsignedCRC32)
	}

	query, args := buildActionFactQuery("`matomo_log_action`", []cache.ActionFactKey{
		{Name: name, Type: cache.ActionTypeURL},
	})
	if !strings.Contains(query, "hash IN (?, ?)") {
		t.Fatalf("query = %s, want unsigned and legacy signed hash candidates", query)
	}
	if len(args) != 3 {
		t.Fatalf("argument count = %d, want two hashes and one type", len(args))
	}
	if got := args[0]; got != unsignedCRC32 {
		t.Fatalf("unsigned hash argument = %v, want %d", got, unsignedCRC32)
	}
	if got := args[1]; got != legacySignedCRC32 {
		t.Fatalf("legacy signed hash argument = %v, want %d", got, legacySignedCRC32)
	}
	if got := args[2]; got != cache.ActionTypeURL {
		t.Fatalf("type argument = %v, want %d", got, cache.ActionTypeURL)
	}
}
