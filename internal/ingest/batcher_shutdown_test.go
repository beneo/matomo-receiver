package ingest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
)

func TestBatcherPublishesQueueStateAndCompletedFlushTime(t *testing.T) {
	obs.InitMetrics()
	sink := &shutdownRecordingSink{}
	batcher := NewBatcher(sink, 100, time.Hour, 7, time.Second)
	beforeFlush := gatheredGaugeValue(t, "matomo_receiver_last_successful_flush_timestamp")
	receivedAt := time.Now().Add(-2 * time.Second)
	if err := batcher.Enqueue(t.Context(), []model.Event{
		{EventID: "queue-a", SiteID: 1, ReceivedAt: receivedAt},
		{EventID: "queue-b", SiteID: 1, ReceivedAt: receivedAt.Add(time.Second)},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if got := gatheredGaugeValue(t, "matomo_receiver_queue_depth"); got != 2 {
		t.Fatalf("queue depth = %v, want 2 accepted hits", got)
	}
	if got := gatheredGaugeValue(t, "matomo_receiver_queue_capacity"); got != 7 {
		t.Fatalf("queue capacity = %v, want 7", got)
	}
	if got := gatheredGaugeValue(t, "matomo_receiver_queue_oldest_hit_age_seconds"); got < 1.9 {
		t.Fatalf("oldest queue age = %v, want at least 1.9 seconds", got)
	}

	batcher.Start()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	stats := batcher.CloseContext(ctx)
	if !stats.Drained {
		t.Fatalf("CloseContext = %+v, want drained", stats)
	}
	if got := gatheredGaugeValue(t, "matomo_receiver_queue_depth"); got != 0 {
		t.Fatalf("queue depth after drain = %v, want 0", got)
	}
	if got := gatheredGaugeValue(t, "matomo_receiver_queue_oldest_hit_age_seconds"); got != 0 {
		t.Fatalf("oldest queue age after drain = %v, want 0", got)
	}
	if got := gatheredGaugeValue(t, "matomo_receiver_last_successful_flush_timestamp"); got <= beforeFlush {
		t.Fatalf("last successful flush = %v, want newer than %v", got, beforeFlush)
	}
}

func TestBatcherDoesNotReportAStorageFlushForAnEmptyPreparedBatch(t *testing.T) {
	obs.InitMetrics()
	batcher := NewBatcher(emptyPreparedSink{}, 1, time.Hour, 2, time.Second)
	before := gatheredGaugeValue(t, "matomo_receiver_last_successful_flush_timestamp")
	time.Sleep(time.Millisecond)
	batcher.Start()
	if err := batcher.Submit(t.Context(), model.Event{EventID: "isolated", SiteID: 1}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if stats := batcher.CloseContext(ctx); !stats.Drained {
		t.Fatalf("CloseContext = %+v, want drained", stats)
	}
	if got := gatheredGaugeValue(t, "matomo_receiver_last_successful_flush_timestamp"); got != before {
		t.Fatalf("empty prepared batch advanced last successful flush: before=%v after=%v", before, got)
	}
}

func gatheredGaugeValue(t *testing.T, name string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != name || len(family.Metric) == 0 || family.Metric[0].Gauge == nil {
			continue
		}
		return family.Metric[0].Gauge.GetValue()
	}
	return 0
}

func gatheredCounterWithLabels(t *testing.T, name string, labels map[string]string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.Metric {
			matched := len(metric.Label) == len(labels)
			for _, pair := range metric.Label {
				if labels[pair.GetName()] != pair.GetValue() {
					matched = false
					break
				}
			}
			if matched && metric.Counter != nil {
				return metric.Counter.GetValue()
			}
		}
	}
	return 0
}

func TestCloseContextDrainsAllAcceptedQueueHits(t *testing.T) {
	sink := &shutdownRecordingSink{}
	batcher := NewBatcher(sink, 100, time.Hour, 10, time.Second)
	batcher.Start()
	for i := range 3 {
		if err := batcher.Submit(t.Context(), model.Event{EventID: string(rune('a' + i)), SiteID: 1}); err != nil {
			t.Fatalf("Submit %d: %v", i, err)
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	stats := batcher.CloseContext(ctx)
	if !stats.Drained || stats.QueuedHits != 0 || stats.CurrentBatchHits != 0 {
		t.Fatalf("shutdown stats = %+v, want fully drained", stats)
	}
	if got := sink.EventIDs(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("written event IDs = %v, want [a b c]", got)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "late", SiteID: 1}); !errors.Is(err, ErrBatcherClosed) {
		t.Fatalf("Submit after CloseContext = %v, want ErrBatcherClosed", err)
	}
}

func TestCloseContextReturnsAtDeadlineAndClassifiesRemainingHits(t *testing.T) {
	prepared := &shutdownBlockingPrepared{entered: make(chan struct{}, 1)}
	sink := &shutdownPreparingSink{prepared: prepared}
	batcher := NewBatcher(sink, 1, time.Hour, 10, 5*time.Millisecond)
	batcher.retryBackoff = time.Millisecond
	batcher.Start()
	if err := batcher.Submit(t.Context(), model.Event{EventID: "current", SiteID: 1}); err != nil {
		t.Fatalf("Submit current: %v", err)
	}
	select {
	case <-prepared.entered:
	case <-time.After(time.Second):
		t.Fatal("current batch did not enter storage write")
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "queued", SiteID: 1}); err != nil {
		t.Fatalf("Submit queued: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	started := time.Now()
	stats := batcher.CloseContext(ctx)
	if stats.Drained || stats.CurrentBatchHits != 1 || stats.QueuedHits != 1 {
		t.Fatalf("shutdown stats = %+v, want current=1 queued=1 not drained", stats)
	}
	if elapsed := time.Since(started); elapsed > 200*time.Millisecond {
		t.Fatalf("CloseContext ignored deadline: %s", elapsed)
	}
}

func TestShutdownCurrentBatchExcludesHitsAlreadyIsolatedDuringTranslation(t *testing.T) {
	prepared := &reportedBlockingPrepared{entered: make(chan struct{}, 1), retainedHits: 1}
	sink := &shutdownPreparingSink{prepared: prepared}
	batcher := NewBatcher(sink, 2, time.Hour, 10, 5*time.Millisecond)
	batcher.retryBackoff = time.Millisecond
	batcher.Start()
	if err := batcher.Enqueue(t.Context(), []model.Event{
		{EventID: "retained", SiteID: 1},
		{EventID: "isolated", SiteID: 1},
	}); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	select {
	case <-prepared.entered:
	case <-time.After(time.Second):
		t.Fatal("prepared batch did not enter storage write")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	stats := batcher.CloseContext(ctx)
	if stats.Drained || stats.CurrentBatchHits != 1 || stats.QueuedHits != 0 {
		t.Fatalf("shutdown stats = %+v, want one retained current hit", stats)
	}
}

type shutdownRecordingSink struct {
	mu     sync.Mutex
	events []model.Event
}

func (s *shutdownRecordingSink) Insert(_ context.Context, events []model.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, slices.Clone(events)...)
	return nil
}

func (s *shutdownRecordingSink) EventIDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]string, 0, len(s.events))
	for _, event := range s.events {
		result = append(result, event.EventID)
	}
	return result
}

type shutdownPreparingSink struct {
	prepared PreparedBatch
}

type emptyPreparedSink struct{}

type emptyPreparedBatch struct{}

func (emptyPreparedSink) Insert(context.Context, []model.Event) error {
	return errors.New("legacy Insert must not be used")
}

func (emptyPreparedSink) Prepare(context.Context, []model.Event) (PreparedBatch, error) {
	return emptyPreparedBatch{}, nil
}

func (emptyPreparedBatch) Write(context.Context) error { return nil }

func (emptyPreparedBatch) HasStorageWrites() bool { return false }

func (s *shutdownPreparingSink) Insert(context.Context, []model.Event) error {
	return errors.New("legacy Insert must not be used")
}

func (s *shutdownPreparingSink) Prepare(context.Context, []model.Event) (PreparedBatch, error) {
	return s.prepared, nil
}

type shutdownBlockingPrepared struct {
	entered chan struct{}
}

type reportedBlockingPrepared struct {
	entered      chan struct{}
	retainedHits int
}

func (p *reportedBlockingPrepared) Write(ctx context.Context) error {
	select {
	case p.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return ctx.Err()
}

func (p *reportedBlockingPrepared) RetainedHitCount() int { return p.retainedHits }

func (p *shutdownBlockingPrepared) Write(ctx context.Context) error {
	select {
	case p.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return ctx.Err()
}
