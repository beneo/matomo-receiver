package domain

import (
	"testing"
	"time"
)

// RecordAction caps the time attributed to the previous action at 30 minutes
// and never subtracts time when the clock moves backwards.
func TestVisitRecordActionClampsTimeSpent(t *testing.T) {
	base := time.Date(2026, 8, 29, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name          string
		gap           time.Duration
		wantTotalTime int
	}{
		{name: "below cap is attributed in full", gap: 90 * time.Second, wantTotalTime: 90},
		{name: "exactly at cap", gap: 1800 * time.Second, wantTotalTime: 1800},
		{name: "above cap is capped at 30 minutes", gap: 3 * time.Hour, wantTotalTime: 1800},
		{name: "backwards clock adds nothing", gap: -30 * time.Second, wantTotalTime: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			visit := &Visit{
				FirstActionTime: base,
				LastActionTime:  base,
			}
			visit.RecordAction(base.Add(tt.gap), nil, nil, false, false)
			if visit.TotalTime != tt.wantTotalTime {
				t.Errorf("TotalTime = %d, want %d", visit.TotalTime, tt.wantTotalTime)
			}
		})
	}
}

// A ping must not attribute time to the previous action.
func TestVisitRecordActionIgnoresTimeSpentForPing(t *testing.T) {
	base := time.Date(2026, 8, 29, 10, 0, 0, 0, time.UTC)
	visit := &Visit{FirstActionTime: base, LastActionTime: base}

	visit.RecordAction(base.Add(120*time.Second), nil, nil, true, false)

	if visit.TotalTime != 0 {
		t.Errorf("TotalTime = %d, want 0 for a ping", visit.TotalTime)
	}
	if visit.TotalActions != 0 {
		t.Errorf("TotalActions = %d, want 0 for a ping", visit.TotalActions)
	}
}
