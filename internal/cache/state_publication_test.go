package cache

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestVisitBatchPublishDeletesAbsentLastOrderTime(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	profileStore := NewVisitorProfileStoreWithClient(rdb)
	visitStore := NewVisitStateStoreWithClient(rdb, 30*time.Minute, profileStore)
	batch := visitStore.BeginBatch()
	identity := visitorProfileIdentity{siteID: 1, visitorID: "1111111111111111"}
	batch.profiles[identity] = &VisitorProfile{
		SiteID:         identity.siteID,
		VisitorID:      identity.visitorID,
		FirstVisitTime: time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC),
		LastVisitTime:  time.Date(2026, 8, 27, 11, 0, 0, 0, time.UTC),
		TotalVisits:    2,
		LastOrderTime:  nil,
	}
	key := profileStore.visitorProfileKey(identity.siteID, identity.visitorID)
	if err := rdb.HSet(t.Context(), key, fieldLastOrderTime, "123").Err(); err != nil {
		t.Fatalf("seed stale last order time: %v", err)
	}

	if err := batch.Publish(t.Context()); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if exists, err := rdb.HExists(t.Context(), key, fieldLastOrderTime).Result(); err != nil || exists {
		t.Fatalf("last order field exists=%v err=%v, want deleted absolute state", exists, err)
	}
}
