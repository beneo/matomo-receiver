package starrocks

import (
	"testing"
	"time"
)

// TestLinkTimeSpentUpdateFrom pins the fix for the phantom-row bug: the time_spent
// backfill MUST carry the exact server_time written to the previous link row
// (LastLinkServerTime), NOT LastActionTime — which gets advanced by heartbeat pings
// and interleaved same-visitor requests and thus drifts a few ms later, missing the
// (idlink_va, server_time) PK on the day-partitioned table and inserting an
// idvisit=0 phantom row.
func TestLinkTimeSpentUpdateFrom(t *testing.T) {
	id := int64(42)
	linkTime := time.Date(2026, 7, 2, 2, 1, 8, 568468000, time.UTC)          // stored link server_time
	driftedActionTime := time.Date(2026, 7, 2, 2, 1, 8, 572316000, time.UTC) // LastActionTime advanced +3.8ms by a ping

	// Must use the stored link server_time, not the drifted LastActionTime.
	u, ok := linkTimeSpentUpdateFrom(&id, linkTime, driftedActionTime, 30)
	if !ok {
		t.Fatal("expected an update to be emitted")
	}
	if !u.ServerTime.Equal(linkTime) {
		t.Fatalf("backfill must carry stored link server_time %v, not drifted LastActionTime %v; got %v",
			linkTime, driftedActionTime, u.ServerTime)
	}
	if u.IDLinkVA != id || u.TimeSpent != 30 {
		t.Fatalf("unexpected update fields: %+v", u)
	}

	// Backward-compat: pre-upgrade states have a zero LastLinkServerTime -> fall back to LastActionTime.
	u2, ok2 := linkTimeSpentUpdateFrom(&id, time.Time{}, driftedActionTime, 5)
	if !ok2 || !u2.ServerTime.Equal(driftedActionTime) {
		t.Fatalf("expected fallback to LastActionTime for zero link time; ok=%v st=%v", ok2, u2.ServerTime)
	}

	// timeSpent == 0 MUST still emit a backfill: fast clicks record 0-second dwell
	// (multitable.go: "即使 timeSpent = 0 也需要写入，表示用户没有停留").
	u0, ok0 := linkTimeSpentUpdateFrom(&id, linkTime, driftedActionTime, 0)
	if !ok0 || u0.TimeSpent != 0 {
		t.Fatalf("timeSpent=0 (fast click) must emit a backfill; ok=%v u=%+v", ok0, u0)
	}

	// No previous link -> no backfill.
	if _, ok3 := linkTimeSpentUpdateFrom(nil, linkTime, driftedActionTime, 30); ok3 {
		t.Fatal("expected no update when prevIDLinkVA is nil")
	}
	// No server_time known at all -> no backfill (cannot route to a partition).
	if _, ok4 := linkTimeSpentUpdateFrom(&id, time.Time{}, time.Time{}, 30); ok4 {
		t.Fatal("expected no update when no server_time is known")
	}
	// Negative timeSpent -> no backfill.
	if _, ok5 := linkTimeSpentUpdateFrom(&id, linkTime, driftedActionTime, -1); ok5 {
		t.Fatal("expected no update for negative timeSpent")
	}
}
