package ingest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
)

// flakySink fails the first N Insert calls, then succeeds — simulating the
// production "invalid connection" transient (proxy killed an idle conn).
type flakySink struct {
	mu        sync.Mutex
	failFirst int
	calls     int
	succeeded [][]model.Event
}

type preparedRetrySink struct {
	mu           sync.Mutex
	prepareCalls int
	rawCalls     int
	writeCalls   int
	failFirst    int
	succeeded    chan struct{}
}

type preparedRetryBatch struct {
	sink *preparedRetrySink
}

func (s *preparedRetrySink) Insert(context.Context, []model.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rawCalls++
	return errors.New("raw Insert must not be retried for a preparing sink")
}

func (s *preparedRetrySink) Prepare(context.Context, []model.Event) (PreparedBatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prepareCalls++
	return &preparedRetryBatch{sink: s}, nil
}

func (b *preparedRetryBatch) Write(context.Context) error {
	b.sink.mu.Lock()
	defer b.sink.mu.Unlock()
	b.sink.writeCalls++
	if b.sink.writeCalls <= b.sink.failFirst {
		return errors.New("uncertain stream load result")
	}
	select {
	case <-b.sink.succeeded:
	default:
		close(b.sink.succeeded)
	}
	return nil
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

func TestFlushPreparesTranslationOnceBeforeWriteRetries(t *testing.T) {
	obs.InitMetrics()
	translationBefore := gatheredCounterWithLabels(t,
		"matomo_receiver_batch_translation_attempts_total",
		map[string]string{"result": "success"},
	)
	sink := &preparedRetrySink{failFirst: 2, succeeded: make(chan struct{})}
	b := NewBatcher(sink, 10, 20*time.Millisecond, 100, 500*time.Millisecond)
	b.Start()
	defer b.Close()

	if err := b.Submit(context.Background(), model.Event{
		EventID:   "prepare-once",
		SiteID:    1,
		VisitorID: "aabbccddeeff0011",
		EventTime: time.Now(),
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}

	select {
	case <-sink.succeeded:
	case <-time.After(2 * time.Second):
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.prepareCalls != 1 || sink.writeCalls != 3 || sink.rawCalls != 0 {
		t.Fatalf(
			"prepare/write/raw calls = %d/%d/%d, want 1/3/0",
			sink.prepareCalls,
			sink.writeCalls,
			sink.rawCalls,
		)
	}
	if got := gatheredCounterWithLabels(t,
		"matomo_receiver_batch_translation_attempts_total",
		map[string]string{"result": "success"},
	) - translationBefore; got != 1 {
		t.Fatalf("successful translation attempt delta = %v, want 1", got)
	}
}

func TestFlushDoesNotDropPreparedBatchAfterFiniteAttempts(t *testing.T) {
	sink := &preparedRetrySink{failFirst: 4, succeeded: make(chan struct{})}
	b := NewBatcher(sink, 10, 10*time.Millisecond, 100, 100*time.Millisecond)
	b.retryBackoff = time.Millisecond
	b.Start()
	defer b.Close()

	if err := b.Submit(context.Background(), model.Event{
		EventID:   "retry-past-three",
		SiteID:    1,
		VisitorID: "aabbccddeeff0011",
		EventTime: time.Now(),
	}); err != nil {
		t.Fatalf("submit: %v", err)
	}

	select {
	case <-sink.succeeded:
	case <-time.After(250 * time.Millisecond):
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if sink.prepareCalls != 1 || sink.writeCalls != 5 || sink.rawCalls != 0 {
		t.Fatalf(
			"prepare/write/raw calls = %d/%d/%d, want 1/5/0",
			sink.prepareCalls,
			sink.writeCalls,
			sink.rawCalls,
		)
	}
}
