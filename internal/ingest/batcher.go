package ingest

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"go.opentelemetry.io/otel/attribute"

	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
)

var (
	// ErrQueueFull indicates the channel is full and the event cannot be enqueued.
	ErrQueueFull = errors.New("ingest queue is full")
)

const (
	// flushMaxAttempts 每批写入最多尝试次数（1 次原始 + 2 次重试）。
	flushMaxAttempts = 3
	// flushRetryBackoff 重试基础退避（线性：attempt × backoff）。
	flushRetryBackoff = 250 * time.Millisecond
)

// Sink is implemented by storage backends.
type Sink interface {
	Insert(ctx context.Context, events []model.Event) error
}

// Batcher buffers events and flushes them in batches.
type Batcher struct {
	sink          Sink
	batchSize     int
	flushInterval time.Duration
	flushTimeout  time.Duration
	queue         chan model.Event
	stop          chan struct{}
	wg            sync.WaitGroup
}

// NewBatcher creates a batcher with the given settings.
func NewBatcher(sink Sink, batchSize int, flushInterval time.Duration, queueSize int, flushTimeout time.Duration) *Batcher {
	if batchSize <= 0 {
		batchSize = 200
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
	return &Batcher{
		sink:          sink,
		batchSize:     batchSize,
		flushInterval: flushInterval,
		flushTimeout:  flushTimeout,
		queue:         make(chan model.Event, queueSize),
		stop:          make(chan struct{}),
	}
}

// Start launches the background flushing goroutine.
func (b *Batcher) Start() {
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		ticker := time.NewTicker(b.flushInterval)
		defer ticker.Stop()

		var batch []model.Event
		flush := func() {
			if len(batch) == 0 {
				return
			}
			// 创建 flush span
			spanCtx, span := obs.StartSpan(context.Background(), "batcher.flush",
				attribute.Int("batch_size", len(batch)),
			)
			defer span.End()

			// 有界重试：瞬时故障（如代理杀空闲连接导致的 "invalid connection"）
			// 不能整批丢弃——丢批不仅丢事件，还会让后续 time_spent 回填打到
			// 不存在的 link 行上，产生 idvisit=0 幻影行。每次尝试用独立超时。
			start := time.Now()
			var err error
			for attempt := 1; attempt <= flushMaxAttempts; attempt++ {
				ctx, cancel := context.WithTimeout(spanCtx, b.flushTimeout)
				err = b.sink.Insert(ctx, batch)
				cancel()
				if err == nil {
					break
				}
				hlog.CtxWarnf(spanCtx, "batch insert attempt %d/%d failed: size=%d err=%v",
					attempt, flushMaxAttempts, len(batch), err)
				if attempt < flushMaxAttempts {
					time.Sleep(time.Duration(attempt) * flushRetryBackoff)
				}
			}
			obs.ObserveBatch(len(batch), err, time.Since(start))
			if err != nil {
				obs.RecordError(spanCtx, err)
				hlog.CtxErrorf(spanCtx, "batch insert failed after %d attempts, dropping: size=%d err=%v",
					flushMaxAttempts, len(batch), err)
			}
			batch = batch[:0]
		}

		for {
			select {
			case evt := <-b.queue:
				batch = append(batch, evt)
				if len(batch) >= b.batchSize {
					flush()
				}
			case <-ticker.C:
				flush()
			case <-b.stop:
				flush()
				return
			}
		}
	}()
}

// Submit adds an event to the queue or returns ErrQueueFull.
func (b *Batcher) Submit(ctx context.Context, evt model.Event) error {
	now := time.Now()
	evt.EnsureTimestamps(now)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case b.queue <- evt:
		return nil
	default:
		return ErrQueueFull
	}
}

// Close stops the batcher and waits for pending flushes.
func (b *Batcher) Close() {
	close(b.stop)
	b.wg.Wait()
}

