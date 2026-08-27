package ingest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"go.opentelemetry.io/otel/attribute"

	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
)

var (
	// ErrQueueFull indicates the channel is full and the event cannot be enqueued.
	ErrQueueFull = errors.New("ingest queue is full")
	// ErrRequestTooLarge indicates one atomic HTTP request can never fit in the queue.
	ErrRequestTooLarge = errors.New("ingest request exceeds total queue capacity")
	// ErrBatcherClosed indicates the process has stopped accepting new hits.
	ErrBatcherClosed = errors.New("ingest batcher is closing")
)

const (
	// enqueueWait limits how long one HTTP request waits for enough queue space.
	enqueueWait = 100 * time.Millisecond
	// flushMaxAttempts 每批写入最多尝试次数（1 次原始 + 2 次重试）。
	flushMaxAttempts = 3
	// flushRetryBackoff 重试基础退避（线性：attempt × backoff）。
	flushRetryBackoff = 250 * time.Millisecond
	// flushRetryMaxBackoff bounds retry spacing without bounding attempts.
	flushRetryMaxBackoff = 30 * time.Second
)

// Sink is implemented by storage backends.
type Sink interface {
	Insert(ctx context.Context, events []model.Event) error
}

// PreparedBatch is an immutable translation result. Write may be called more
// than once after uncertain storage outcomes and must replay the same data.
type PreparedBatch interface {
	Write(ctx context.Context) error
}

// StorageWriteReporter distinguishes a successful persisted flush from a
// no-op prepared result (for example, a Batch containing only isolated hits).
type StorageWriteReporter interface {
	HasStorageWrites() bool
}

// RetainedHitReporter reports how many source hits remain in a prepared Batch
// after deterministic whole-hit isolation.
type RetainedHitReporter interface {
	RetainedHitCount() int
}

// PreparingSink translates source events once before storage retries begin.
type PreparingSink interface {
	Prepare(ctx context.Context, events []model.Event) (PreparedBatch, error)
}

// Enricher runs in the Batcher worker after dequeue and before persistence.
type Enricher interface {
	Enrich(ctx context.Context, events []model.Event)
}

// Batcher buffers events and flushes them in batches.
type Batcher struct {
	sink          Sink
	batchSize     int
	flushInterval time.Duration
	flushTimeout  time.Duration
	retryBackoff  time.Duration
	queue         chan model.Event
	enqueueMu     sync.Mutex
	queueTimes    []time.Time
	queueTimeHead int
	enricherMu    sync.RWMutex
	enricher      Enricher
	stop          chan struct{}
	abort         chan struct{}
	stopOnce      sync.Once
	abortOnce     sync.Once
	closing       atomic.Bool
	currentHits   atomic.Int64
	wg            sync.WaitGroup
}

// ShutdownStats separates hits that never left the in-process queue from the
// one current Batch that may already have a durable recovery record.
type ShutdownStats struct {
	Drained          bool
	QueuedHits       int
	CurrentBatchHits int
}

// SetEnricher installs the asynchronous enrichment stage. It is safe to call
// before or after Start; each flush captures one stable enricher reference.
func (b *Batcher) SetEnricher(enricher Enricher) {
	b.enricherMu.Lock()
	defer b.enricherMu.Unlock()
	b.enricher = enricher
}

func (b *Batcher) getEnricher() Enricher {
	b.enricherMu.RLock()
	defer b.enricherMu.RUnlock()
	return b.enricher
}

// NewBatcher creates a batcher with the given settings.
func NewBatcher(sink Sink, batchSize int, flushInterval time.Duration, queueSize int, flushTimeout time.Duration) *Batcher {
	if batchSize <= 0 {
		batchSize = 1000
	}
	if queueSize <= 0 {
		queueSize = 1000
	}
	if flushInterval <= 0 {
		flushInterval = 3 * time.Second
	}
	if flushTimeout <= 0 {
		flushTimeout = 3 * time.Second
	}
	batcher := &Batcher{
		sink:          sink,
		batchSize:     batchSize,
		flushInterval: flushInterval,
		flushTimeout:  flushTimeout,
		retryBackoff:  flushRetryBackoff,
		queue:         make(chan model.Event, queueSize),
		stop:          make(chan struct{}),
		abort:         make(chan struct{}),
	}
	obs.SetQueueState(0, queueSize, 0)
	return batcher
}

// Start launches the background flushing goroutine.
func (b *Batcher) Start() {
	b.wg.Go(func() {
		ticker := time.NewTicker(b.flushInterval)
		defer ticker.Stop()

		var batch []model.Event
		flush := func() bool {
			if len(batch) == 0 {
				return true
			}
			// 创建 flush span
			spanCtx, span := obs.StartSpan(context.Background(), "batcher.flush",
				attribute.Int("batch_size", len(batch)),
			)
			defer span.End()
			if enricher := b.getEnricher(); enricher != nil {
				enricher.Enrich(spanCtx, batch)
			}
			write := func(ctx context.Context) error {
				return b.sink.Insert(ctx, batch)
			}
			preparedMode := false
			hasStorageWrites := true
			if preparingSink, ok := b.sink.(PreparingSink); ok {
				preparedMode = true
				var prepared PreparedBatch
				for attempt := 1; ; attempt++ {
					if b.aborted() {
						return false
					}
					prepareCtx, cancel := context.WithTimeout(spanCtx, b.flushTimeout)
					prepareStarted := time.Now()
					var err error
					prepared, err = preparingSink.Prepare(prepareCtx, batch)
					cancel()
					if err == nil {
						if reporter, ok := prepared.(StorageWriteReporter); ok {
							hasStorageWrites = reporter.HasStorageWrites()
						}
						if reporter, ok := prepared.(RetainedHitReporter); ok {
							retained := reporter.RetainedHitCount()
							if retained >= 0 && retained <= len(batch) {
								b.currentHits.Store(int64(retained))
							}
						}
						obs.ObserveBatchTranslation("success", time.Since(prepareStarted))
						break
					}
					obs.ObserveBatchTranslation("error", time.Since(prepareStarted))
					obs.RecordError(spanCtx, err)
					hlog.CtxWarnf(spanCtx, "batch translation attempt %d failed: size=%d err=%v", attempt, len(batch), err)
					if !b.waitRetry(b.retryDelay(attempt)) {
						return false
					}
				}
				write = prepared.Write
			}

			// Prepared batches replay fixed data until terminal success. The legacy
			// non-prepared rollback path retains its bounded retry behavior.
			start := time.Now()
			var err error
			attempt := 0
			for {
				if b.aborted() {
					return false
				}
				attempt++
				ctx, cancel := context.WithTimeout(spanCtx, b.flushTimeout)
				err = write(ctx)
				cancel()
				if err == nil {
					break
				}
				if preparedMode {
					hlog.CtxWarnf(spanCtx, "fixed batch write attempt %d failed: size=%d err=%v", attempt, len(batch), err)
					if !b.waitRetry(b.retryDelay(attempt)) {
						return false
					}
					continue
				}
				hlog.CtxWarnf(spanCtx, "batch insert attempt %d/%d failed: size=%d err=%v",
					attempt, flushMaxAttempts, len(batch), err)
				if attempt >= flushMaxAttempts {
					break
				}
				if !b.waitRetry(b.retryDelay(attempt)) {
					return false
				}
			}
			obs.ObserveBatch(len(batch), err, time.Since(start))
			if err == nil && hasStorageWrites {
				obs.SetLastSuccessfulFlush(time.Now())
			}
			if err != nil {
				obs.RecordError(spanCtx, err)
				hlog.CtxErrorf(spanCtx, "batch insert failed after %d attempts, dropping: size=%d err=%v",
					flushMaxAttempts, len(batch), err)
			}
			batch = batch[:0]
			b.currentHits.Store(0)
			return true
		}

		for {
			select {
			case evt := <-b.queue:
				b.markDequeued()
				batch = append(batch, evt)
				b.currentHits.Store(int64(len(batch)))
				if len(batch) >= b.batchSize {
					if !flush() {
						return
					}
				}
			case <-ticker.C:
				if !flush() {
					return
				}
			case <-b.stop:
				for {
					select {
					case evt := <-b.queue:
						b.markDequeued()
						batch = append(batch, evt)
						b.currentHits.Store(int64(len(batch)))
						if len(batch) >= b.batchSize && !flush() {
							return
						}
					default:
						_ = flush()
						return
					}
				}
			}
		}
	})
}

func (b *Batcher) aborted() bool {
	select {
	case <-b.abort:
		return true
	default:
		return false
	}
}

func (b *Batcher) waitRetry(delay time.Duration) bool {
	if delay <= 0 {
		return !b.aborted()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-b.abort:
		return false
	}
}

func (b *Batcher) retryDelay(attempt int) time.Duration {
	if attempt <= 0 || b.retryBackoff <= 0 {
		return 0
	}
	maxMultiplier := int(flushRetryMaxBackoff / b.retryBackoff)
	if maxMultiplier < 1 {
		maxMultiplier = 1
	}
	if attempt > maxMultiplier {
		attempt = maxMultiplier
	}
	return time.Duration(attempt) * b.retryBackoff
}

// Enqueue atomically adds every event from one HTTP request to the queue.
// It waits briefly for enough capacity, but never leaves a partially enqueued
// request behind.
func (b *Batcher) Enqueue(ctx context.Context, events []model.Event) error {
	if len(events) == 0 {
		return nil
	}
	if len(events) > cap(b.queue) {
		return ErrRequestTooLarge
	}
	if b.closing.Load() {
		return ErrBatcherClosed
	}

	pending := slices.Clone(events)
	now := time.Now()
	for i := range pending {
		pending[i].EnsureTimestamps(now)
	}

	timeout := time.NewTimer(enqueueWait)
	defer timeout.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()

	for {
		if b.tryEnqueue(pending) {
			return nil
		}
		if b.closing.Load() {
			return ErrBatcherClosed
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return ErrQueueFull
		case <-poll.C:
		}
	}
}

func (b *Batcher) tryEnqueue(events []model.Event) bool {
	b.enqueueMu.Lock()
	defer b.enqueueMu.Unlock()

	if b.closing.Load() {
		return false
	}
	if cap(b.queue)-len(b.queue) < len(events) {
		return false
	}
	for _, evt := range events {
		b.queue <- evt
		b.queueTimes = append(b.queueTimes, evt.ReceivedAt)
	}
	b.observeQueueLocked()
	return true
}

func (b *Batcher) markDequeued() {
	b.enqueueMu.Lock()
	defer b.enqueueMu.Unlock()
	if b.queueTimeHead < len(b.queueTimes) {
		b.queueTimeHead++
	}
	if b.queueTimeHead == len(b.queueTimes) {
		b.queueTimes = b.queueTimes[:0]
		b.queueTimeHead = 0
	} else if b.queueTimeHead >= 1024 && b.queueTimeHead*2 >= len(b.queueTimes) {
		remaining := append([]time.Time(nil), b.queueTimes[b.queueTimeHead:]...)
		b.queueTimes = remaining
		b.queueTimeHead = 0
	}
	b.observeQueueLocked()
}

func (b *Batcher) observeQueueLocked() {
	depth := len(b.queueTimes) - b.queueTimeHead
	oldestAge := time.Duration(0)
	if depth > 0 {
		oldestAge = time.Since(b.queueTimes[b.queueTimeHead])
	}
	obs.SetQueueState(depth, cap(b.queue), oldestAge)
}

// Submit adds an event to the queue or returns ErrQueueFull.
func (b *Batcher) Submit(ctx context.Context, evt model.Event) error {
	now := time.Now()
	evt.EnsureTimestamps(now)

	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	if b.closing.Load() {
		return ErrBatcherClosed
	}
	if !b.tryEnqueue([]model.Event{evt}) {
		if b.closing.Load() {
			return ErrBatcherClosed
		}
		return ErrQueueFull
	}
	return nil
}

// Close stops the batcher and waits for pending flushes.
func (b *Batcher) Close() {
	_ = b.CloseContext(context.Background())
}

// CloseContext stops admission, drains all accepted queue hits when storage is
// healthy, and returns a classified snapshot when the shared deadline expires.
func (b *Batcher) CloseContext(ctx context.Context) ShutdownStats {
	b.enqueueMu.Lock()
	b.closing.Store(true)
	b.stopOnce.Do(func() { close(b.stop) })
	b.enqueueMu.Unlock()

	done := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return ShutdownStats{Drained: true}
	case <-ctx.Done():
		stats := b.ShutdownStats()
		b.abortOnce.Do(func() { close(b.abort) })
		return stats
	}
}

func (b *Batcher) ShutdownStats() ShutdownStats {
	return ShutdownStats{
		QueuedHits:       len(b.queue),
		CurrentBatchHits: int(b.currentHits.Load()),
	}
}
