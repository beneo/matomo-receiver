package lifecycle

import (
	"sync/atomic"

	"github.com/beneo/matomo-receiver/internal/obs"
)

type ReadinessSnapshot struct {
	Ready  bool
	Reason string
}

// Readiness publishes one immutable readiness snapshot so HTTP admission and
// the readiness probe observe the same state transition.
type Readiness struct {
	current atomic.Pointer[ReadinessSnapshot]
}

func NewReadiness(initialReason string) *Readiness {
	state := &Readiness{}
	state.SetNotReady(initialReason)
	return state
}

func (r *Readiness) SetReady() {
	if r == nil {
		return
	}
	r.set(ReadinessSnapshot{Ready: true, Reason: "ready"})
}

func (r *Readiness) SetNotReady(reason string) {
	if r == nil {
		return
	}
	if reason == "" {
		reason = "not_ready"
	}
	r.set(ReadinessSnapshot{Reason: reason})
}

func (r *Readiness) set(next ReadinessSnapshot) {
	for {
		current := r.current.Load()
		if current != nil && current.Ready == next.Ready && current.Reason == next.Reason {
			return
		}
		candidate := next
		if r.current.CompareAndSwap(current, &candidate) {
			obs.SetReadiness(next.Ready, next.Reason)
			return
		}
	}
}

func (r *Readiness) Snapshot() ReadinessSnapshot {
	if r == nil {
		return ReadinessSnapshot{Reason: "readiness_unavailable"}
	}
	snapshot := r.current.Load()
	if snapshot == nil {
		return ReadinessSnapshot{Reason: "readiness_uninitialized"}
	}
	return *snapshot
}
