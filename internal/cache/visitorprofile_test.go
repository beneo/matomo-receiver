package cache

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestVisitorProfileStoreSeparatesSameVisitorAcrossSites(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := NewVisitorProfileStoreWithClient(rdb)
	visitorID := "1111111111111111"
	firstTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)

	if _, err := store.UpdateOnVisitStart(t.Context(), 1, visitorID, firstTime); err != nil {
		t.Fatalf("site 1 first visit: %v", err)
	}
	if _, err := store.UpdateOnVisitStart(t.Context(), 2, visitorID, firstTime.Add(time.Minute)); err != nil {
		t.Fatalf("site 2 first visit: %v", err)
	}
	if _, err := store.UpdateOnVisitStart(t.Context(), 1, visitorID, firstTime.Add(2*time.Minute)); err != nil {
		t.Fatalf("site 1 second visit: %v", err)
	}

	site1, err := store.Get(t.Context(), 1, visitorID)
	if err != nil {
		t.Fatalf("site 1 profile: %v", err)
	}
	site2, err := store.Get(t.Context(), 2, visitorID)
	if err != nil {
		t.Fatalf("site 2 profile: %v", err)
	}
	if site1 == nil || site1.TotalVisits != 2 {
		t.Fatalf("site 1 profile = %+v, want 2 visits", site1)
	}
	if site2 == nil || site2.TotalVisits != 1 {
		t.Fatalf("site 2 profile = %+v, want 1 visit", site2)
	}
}
