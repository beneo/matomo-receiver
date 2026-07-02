package cache

import (
	"encoding/json"
	"testing"
	"time"
)

// TestVisitStateLastLinkServerTimeRoundTrip ensures the new LastLinkServerTime field
// survives the Redis JSON (de)serialization, so a following request/batch can use it
// as the exact server_time for the time_spent backfill.
func TestVisitStateLastLinkServerTimeRoundTrip(t *testing.T) {
	ts := time.Date(2026, 7, 2, 2, 1, 8, 568468000, time.UTC)
	in := VisitState{IDVisit: 1, LastLinkServerTime: ts}

	b, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out VisitState
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.LastLinkServerTime.Equal(ts) {
		t.Fatalf("LastLinkServerTime not preserved through JSON: want %v got %v", ts, out.LastLinkServerTime)
	}
}
