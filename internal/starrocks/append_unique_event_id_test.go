package starrocks

import (
	"slices"
	"testing"
)

// appendUniqueEventID keeps insertion order and never stores the same event ID
// twice, so a hit that touches one visit repeatedly is attributed once.
func TestAppendUniqueEventID(t *testing.T) {
	tests := []struct {
		name     string
		existing []string
		add      string
		want     []string
	}{
		{name: "append to empty", existing: nil, add: "e1", want: []string{"e1"}},
		{name: "append new keeps order", existing: []string{"e1", "e2"}, add: "e3", want: []string{"e1", "e2", "e3"}},
		{name: "duplicate is dropped", existing: []string{"e1", "e2"}, add: "e2", want: []string{"e1", "e2"}},
		{name: "duplicate of first is dropped", existing: []string{"e1", "e2"}, add: "e1", want: []string{"e1", "e2"}},
		{name: "empty event ID is stored once", existing: []string{"e1"}, add: "", want: []string{"e1", ""}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := appendUniqueEventID(slices.Clone(tt.existing), tt.add)
			if !slices.Equal(got, tt.want) {
				t.Errorf("appendUniqueEventID(%v, %q) = %v, want %v", tt.existing, tt.add, got, tt.want)
			}
		})
	}
}

// Repeated appends of the same ID converge on a single entry.
func TestAppendUniqueEventIDIsIdempotent(t *testing.T) {
	var eventIDs []string
	for range 5 {
		eventIDs = appendUniqueEventID(eventIDs, "e1")
	}
	if !slices.Equal(eventIDs, []string{"e1"}) {
		t.Errorf("eventIDs = %v, want [e1]", eventIDs)
	}
}
