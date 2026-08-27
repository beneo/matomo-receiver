package tracker

import (
	"context"
	"errors"
	"testing"
)

type sequentialOrderFactSource struct {
	results []bool
	calls   int
}

func (s *sequentialOrderFactSource) FindExistingOrders(_ context.Context, keys []OrderKey) (map[OrderKey]bool, error) {
	if len(keys) != 1 {
		return nil, errors.New("expected one order key")
	}
	if s.calls >= len(s.results) {
		return nil, errors.New("unexpected order fact lookup")
	}
	exists := s.results[s.calls]
	s.calls++
	return map[OrderKey]bool{keys[0]: exists}, nil
}

func TestOrderGuardReleaseInvalidatesNegativeFact(t *testing.T) {
	key := OrderKey{SiteID: 1, OrderID: "ORDER-RELEASE"}
	source := &sequentialOrderFactSource{results: []bool{false, true}}
	guard := NewOrderGuard(source)
	if err := guard.Reserve(t.Context(), key); err != nil {
		t.Fatalf("first Reserve: %v", err)
	}
	guard.Release(key)
	if err := guard.Reserve(t.Context(), key); !errors.Is(err, ErrDuplicateOrder) {
		t.Fatalf("Reserve after release = %v, want refreshed duplicate fact", err)
	}
	if source.calls != 2 {
		t.Fatalf("source calls = %d, want 2", source.calls)
	}
}

func TestOrderGuardCommitClearsReservationAndRefreshesSource(t *testing.T) {
	key := OrderKey{SiteID: 1, OrderID: "ORDER-COMMIT"}
	source := &sequentialOrderFactSource{results: []bool{false, true}}
	guard := NewOrderGuard(source)
	if err := guard.Reserve(t.Context(), key); err != nil {
		t.Fatalf("first Reserve: %v", err)
	}
	guard.Commit(key)
	if err := guard.Reserve(t.Context(), key); !errors.Is(err, ErrDuplicateOrder) {
		t.Fatalf("Reserve after commit = %v, want durable duplicate fact", err)
	}
	if source.calls != 2 {
		t.Fatalf("source calls = %d, want 2", source.calls)
	}
}

func TestOrderGuardDiscardPrefetchedInvalidHitFacts(t *testing.T) {
	key := OrderKey{SiteID: 1, OrderID: "ORDER-INVALID-HIT"}
	source := &sequentialOrderFactSource{results: []bool{false, true}}
	guard := NewOrderGuard(source)
	if err := guard.Prefetch(t.Context(), []OrderKey{key}); err != nil {
		t.Fatalf("Prefetch: %v", err)
	}
	guard.DiscardPrefetched([]OrderKey{key})
	if err := guard.Reserve(t.Context(), key); !errors.Is(err, ErrDuplicateOrder) {
		t.Fatalf("Reserve after discarded prefetch = %v, want refreshed duplicate", err)
	}
	if source.calls != 2 {
		t.Fatalf("source calls = %d, want 2", source.calls)
	}
}
