package ingest

import (
	"context"
	"hash/fnv"
	"runtime"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"go.opentelemetry.io/otel/attribute"

	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
)

// ParallelBatcher 多 Worker 并行批处理器
//
// 性能优化：
// - 多 goroutine 并行处理，充分利用多核
// - 按 visitor_id hash 分片，同一访客的事件由同一 worker 处理
// - 避免分布式锁，保证访问状态一致性
type ParallelBatcher struct {
	sink          Sink
	batchSize     int
	flushInterval time.Duration
	flushTimeout  time.Duration
	workerCount   int
	queues        []chan model.Event // 分片队列
	stop          chan struct{}
	wg            sync.WaitGroup
}

// ParallelBatcherConfig 并行 Batcher 配置
type ParallelBatcherConfig struct {
	Sink          Sink
	BatchSize     int
	FlushInterval time.Duration
	QueueSize     int           // 总队列大小，会平均分配到各 worker
	FlushTimeout  time.Duration
	WorkerCount   int           // Worker 数量，默认为 CPU 核心数
}

// NewParallelBatcher 创建多 Worker 并行 Batcher
func NewParallelBatcher(cfg ParallelBatcherConfig) *ParallelBatcher {
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 200
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 5000
	}
	if cfg.FlushInterval <= 0 {
		cfg.FlushInterval = 3 * time.Second
	}
	if cfg.FlushTimeout <= 0 {
		cfg.FlushTimeout = 3 * time.Second
	}
	if cfg.WorkerCount <= 0 {
		cfg.WorkerCount = runtime.NumCPU()
	}

	// 每个 worker 分配的队列大小
	queuePerWorker := cfg.QueueSize / cfg.WorkerCount
	if queuePerWorker < 100 {
		queuePerWorker = 100
	}

	queues := make([]chan model.Event, cfg.WorkerCount)
	for i := 0; i < cfg.WorkerCount; i++ {
		queues[i] = make(chan model.Event, queuePerWorker)
	}

	return &ParallelBatcher{
		sink:          cfg.Sink,
		batchSize:     cfg.BatchSize,
		flushInterval: cfg.FlushInterval,
		flushTimeout:  cfg.FlushTimeout,
		workerCount:   cfg.WorkerCount,
		queues:        queues,
		stop:          make(chan struct{}),
	}
}

// Start 启动所有 worker
func (b *ParallelBatcher) Start() {
	for i := 0; i < b.workerCount; i++ {
		b.wg.Add(1)
		go b.worker(i)
	}
	hlog.Infof("ParallelBatcher started with %d workers", b.workerCount)
}

// worker 单个 worker 的处理循环
func (b *ParallelBatcher) worker(id int) {
	defer b.wg.Done()

	ticker := time.NewTicker(b.flushInterval)
	defer ticker.Stop()

	var batch []model.Event
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), b.flushTimeout)
		defer cancel()

		// 创建 flush span
		ctx, span := obs.StartSpan(ctx, "parallel_batcher.flush",
			attribute.Int("worker_id", id),
			attribute.Int("batch_size", len(batch)),
		)
		defer span.End()

		start := time.Now()
		err := b.sink.Insert(ctx, batch)
		obs.ObserveBatch(len(batch), err, time.Since(start))
		if err != nil {
			obs.RecordError(ctx, err)
			hlog.CtxErrorf(ctx, "worker %d batch insert failed: size=%d err=%v", id, len(batch), err)
		}
		batch = batch[:0]
	}

	for {
		select {
		case evt := <-b.queues[id]:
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
}

// Submit 提交事件到对应的 worker 队列
// 根据 visitor_id hash 分配，保证同一访客的事件由同一 worker 处理
func (b *ParallelBatcher) Submit(ctx context.Context, evt model.Event) error {
	now := time.Now()
	evt.EnsureTimestamps(now)

	// 根据 visitor_id hash 选择 worker
	workerIdx := b.hashVisitor(evt.VisitorID)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case b.queues[workerIdx] <- evt:
		return nil
	default:
		return ErrQueueFull
	}
}

// hashVisitor 计算 visitor_id 的 hash 值，用于选择 worker
func (b *ParallelBatcher) hashVisitor(visitorID string) int {
	h := fnv.New64a()
	h.Write([]byte(visitorID))
	return int(h.Sum64() % uint64(b.workerCount))
}

// Close 停止所有 worker 并等待完成
func (b *ParallelBatcher) Close() {
	close(b.stop)
	b.wg.Wait()
	hlog.Info("ParallelBatcher stopped")
}

// WorkerCount 返回 worker 数量
func (b *ParallelBatcher) WorkerCount() int {
	return b.workerCount
}

// QueueLen 返回指定 worker 的队列长度
func (b *ParallelBatcher) QueueLen(workerID int) int {
	if workerID < 0 || workerID >= b.workerCount {
		return 0
	}
	return len(b.queues[workerID])
}

// TotalQueueLen 返回所有队列的总长度
func (b *ParallelBatcher) TotalQueueLen() int {
	total := 0
	for i := 0; i < b.workerCount; i++ {
		total += len(b.queues[i])
	}
	return total
}
