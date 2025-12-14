package ingest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/beneo/matomo-receiver/internal/model"
)

type mockSink struct {
	mu     sync.Mutex
	batches [][]model.Event
	err     error
}

func (m *mockSink) Insert(_ context.Context, events []model.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.batches = append(m.batches, append([]model.Event(nil), events...))
	return m.err
}

func TestBatcherFlushBySize(t *testing.T) {
	sink := &mockSink{}
	b := NewBatcher(sink, 2, time.Second, 10, time.Second)
	b.Start()
	defer b.Close()

	ctx := context.Background()
	ev1 := model.Event{SiteID: 1, EventType: "pageview"}
	ev2 := model.Event{SiteID: 1, EventType: "pageview"}

	if err := b.Submit(ctx, ev1); err != nil {
		t.Fatalf("submit failed: %v", err)
	}
	if err := b.Submit(ctx, ev2); err != nil {
		t.Fatalf("submit failed: %v", err)
	}

	time.Sleep(100 * time.Millisecond)

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.batches) != 1 || len(sink.batches[0]) != 2 {
		t.Fatalf("unexpected batches: %#v", sink.batches)
	}
}

func TestBatcherQueueFull(t *testing.T) {
	sink := &mockSink{}
	b := NewBatcher(sink, 10, time.Second, 1, time.Second)
	b.Start()
	defer b.Close()

	ctx := context.Background()
	_ = b.Submit(ctx, model.Event{SiteID: 1})
	if err := b.Submit(ctx, model.Event{SiteID: 1}); err != ErrQueueFull {
		t.Fatalf("expected queue full, got %v", err)
	}
}

