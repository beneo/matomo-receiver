package model

import (
	"testing"
	"time"
)

func TestEnsureTimestamps(t *testing.T) {
	now := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	e := Event{}
	e.EnsureTimestamps(now)
	if e.EventTime.IsZero() || e.EventDate.IsZero() || e.ReceivedAt.IsZero() {
		t.Fatalf("timestamps not set")
	}
	if e.EventDate.Hour() != 0 {
		t.Fatalf("event date should be truncated: %v", e.EventDate)
	}
}

func TestValuesCustomVars(t *testing.T) {
	e := Event{
		EventID:    "id",
		SiteID:     1,
		EventType:  "pageview",
		EventTime:  time.Now(),
		EventDate:  time.Now(),
		ReceivedAt: time.Now(),
		CustomVars: map[int][2]string{1: {"k", "v"}},
	}
	vals := e.Values()
	if len(vals) != len(e.Columns()) {
		t.Fatalf("values/columns length mismatch")
	}
	found := false
	for _, v := range vals {
		if s, ok := v.(string); ok && s == `{"1":["k","v"]}` {
			found = true
		}
	}
	if !found {
		t.Fatalf("custom vars not marshaled correctly")
	}
}

