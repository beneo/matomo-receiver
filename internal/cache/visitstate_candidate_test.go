package cache

import (
	"testing"
	"time"
)

// UpdateCandidate clamps the time attributed to the previous action into
// [0, 1800]: a backwards clock contributes nothing and a long gap is capped at
// 30 minutes.
func TestUpdateCandidateClampsTimeSpent(t *testing.T) {
	base := time.Date(2026, 8, 29, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name          string
		gap           time.Duration
		wantTimeSpent int
	}{
		{name: "below cap is attributed in full", gap: 42 * time.Second, wantTimeSpent: 42},
		{name: "exactly at cap", gap: 1800 * time.Second, wantTimeSpent: 1800},
		{name: "above cap is capped at 30 minutes", gap: 3 * time.Hour, wantTimeSpent: 1800},
		{name: "backwards clock floors at zero", gap: -30 * time.Second, wantTimeSpent: 0},
	}

	store := &VisitStateStore{visitTimeout: DefaultVisitTimeout}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := &VisitState{LastActionTime: base}

			timeSpent := store.UpdateCandidate(state, base.Add(tt.gap), true, false, true, false, nil, nil)

			if timeSpent != tt.wantTimeSpent {
				t.Errorf("timeSpent = %d, want %d", timeSpent, tt.wantTimeSpent)
			}
			if state.TotalTime != tt.wantTimeSpent {
				t.Errorf("state.TotalTime = %d, want %d", state.TotalTime, tt.wantTimeSpent)
			}
		})
	}
}

// The first action of a visit has no previous action to attribute time to.
func TestUpdateCandidateAttributesNoTimeToFirstAction(t *testing.T) {
	store := &VisitStateStore{visitTimeout: DefaultVisitTimeout}
	state := &VisitState{}

	timeSpent := store.UpdateCandidate(state, time.Date(2026, 8, 29, 10, 0, 0, 0, time.UTC), true, false, true, false, nil, nil)

	if timeSpent != 0 {
		t.Errorf("timeSpent = %d, want 0 on the first action", timeSpent)
	}
}
