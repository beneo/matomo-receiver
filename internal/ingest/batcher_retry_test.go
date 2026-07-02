package ingest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/beneo/matomo-receiver/internal/model"
)

// flakySink fails the first N Insert calls, then succeeds — simulating the
// production "invalid connection" transient (proxy killed an idle conn).
type flakySink struct {
	mu        sync.Mutex
	failFirst int
	calls     int
	succeeded [][]model.Event
}

func (s *flakySink) Insert(_ context.Context, events []model.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.calls <= s.failFirst {
		return errors.New("invalid connection")
	}
	cp := make([]model.Event, len(events))
	copy(cp, events)
	s.succeeded = append(s.succeeded, cp)
	return nil
}

func (s *flakySink) stats() (calls int, succeeded [][]model.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.succeeded
}

// TestFlushRetriesTransientFailure pins the fix for silent batch loss:
// a transient sink failure (e.g. "invalid connection") must be retried within
// the flush instead of dropping the whole batch. Production evidence: one
// dropped batch of 5 events at 04:22 produced 5 idvisit=0 phantom rows via
// the subsequent time_spent backfills targeting never-written links.
func TestFlushRetriesTransientFailure(t *testing.T) {
	sink := &flakySink{failFirst: 2} // 前两次失败，第三次成功
	b := NewBatcher(sink, 10, 30*time.Millisecond, 100, 500*time.Millisecond)
	b.Start()
	defer b.Close()

	evt := model.Event{EventID: "retry-evt", SiteID: 1, VisitorID: "aabbccddeeff0011", EventTime: time.Now()}
	if err := b.Submit(context.Background(), evt); err != nil {
		t.Fatalf("submit: %v", err)
	}

	// 轮询等待重试后成功落库
	deadline := time.Now().Add(3 * time.Second)
	for {
		calls, succeeded := sink.stats()
		if len(succeeded) == 1 {
			if calls != 3 {
				t.Fatalf("expected 3 attempts (2 fail + 1 success), got %d", calls)
			}
			if len(succeeded[0]) != 1 || succeeded[0][0].EventID != "retry-evt" {
				t.Fatalf("delivered batch mismatch: %+v", succeeded[0])
			}
			return // 成功：批次未被丢弃
		}
		if time.Now().After(deadline) {
			t.Fatalf("batch was dropped instead of retried: calls=%d succeeded=%d", calls, len(succeeded))
		}
		time.Sleep(20 * time.Millisecond)
	}
}
