# 性能优化指南

本文档详细说明 matomo-receiver 的性能优化方案，包括 Redis Pipeline、Stream Load、多 Worker Batcher 等。

## 目录

- [架构概览](#架构概览)
- [P0: Redis Pipeline 优化](#p0-redis-pipeline-优化)
- [P1: Stream Load 高吞吐量写入](#p1-stream-load-高吞吐量写入)
- [P1: 多表并行写入](#p1-多表并行写入)
- [P2: 多 Worker Batcher](#p2-多-worker-batcher)
- [P2: VisitState 乐观锁](#p2-visitstate-乐观锁)
- [水平扩展方案](#水平扩展方案)
- [错误处理最佳实践](#错误处理最佳实践)
- [配置参考](#配置参考)
- [性能基准](#性能基准)

---

## 架构概览

### 数据流

```
HTTP Request
    │
    ▼
Handler → Tracker.Handle()
    │
    ▼
Batcher.Submit() [异步，非阻塞]
    │
    ▼
channel 队列 (5000 容量)
    │
    ▼
后台 goroutine 循环
    ├─ 每 200 条触发 Flush
    └─ 每 3 秒触发 Flush
    │
    ▼
Sink.Insert() [批量写入]
    │
    ├─ INSERT 模式: 批量 INSERT SQL
    └─ Stream Load 模式: HTTP API
    │
    ▼
StarRocks
```

### 优化前瓶颈分析

| 瓶颈 | 影响 | 严重程度 |
|------|------|----------|
| Redis 串行调用 | 每事件 4-7 次 Redis 调用 | ⚠️ 高 |
| 多表顺序写入 | 3 表串行写入 | ⚠️ 中 |
| 单 goroutine Flush | 无法利用多核 | ⚠️ 中 |
| INSERT vs Stream Load | INSERT 性能较低 | ⚠️ 中 |

### 优化后效果

| 优化项 | 优化前 | 优化后 | 改善 |
|--------|--------|--------|------|
| Redis 调用 | 4200 次/批 | 3 次/批 | **99.9%** |
| 多表写入 | 串行 3 次 | 并行 1 次 | **~3x** |
| 写入吞吐量 | ~1K rows/s | ~100K rows/s | **10-100x** |

---

## P0: Redis Pipeline 优化

### 问题描述

优化前，ActionCache 的 `GetOrCreate` 方法为每个 action 执行 1-3 次 Redis 调用：

```go
// 优化前：每事件最多 7 种 action 类型
// 200 事件批次最坏情况：200 × 7 × 3 = 4200 次 Redis 调用
for _, evt := range events {
    m.actionCache.GetOrCreate(ctx, evt.URL, ActionTypeURL)           // 1-3 次
    m.actionCache.GetOrCreate(ctx, evt.ActionName, ActionTypeTitle)  // 1-3 次
    m.actionCache.GetOrCreate(ctx, evt.EventCategory, ...)           // 1-3 次
    // ... 最多 7 种类型
}
```

### 解决方案

使用 Redis Pipeline 将批量操作合并为 3 次网络往返：

```go
// 优化后：3 次网络往返
result, newEntries, err := m.actionCache.GetOrCreateBatchPipelined(ctx, allActions)

// 内部实现：
// 1. Pipeline GET - 一次获取所有已存在的 ID
// 2. INCRBY - 一次分配所有新 ID
// 3. Pipeline SET - 一次保存所有新映射
```

### 实现细节

**文件**: `internal/cache/actioncache.go`

```go
// GetOrCreateBatchPipelined 使用 Pipeline 批量处理 actions
func (c *ActionCache) GetOrCreateBatchPipelined(ctx context.Context, actions []ActionRequest) (map[string]*ActionEntry, []*ActionEntry, error) {
    // 1. 去重
    uniqueActions := make(map[string]ActionRequest)
    for _, a := range actions {
        key := fmt.Sprintf("%s:%d", a.Name, a.Type)
        uniqueActions[key] = a
    }

    // 2. Pipeline GET - 第 1 次网络往返
    pipe := c.redis.Pipeline()
    getCommands := make(map[string]*redis.StringCmd)
    for key, a := range uniqueActions {
        redisKey := actionKey(hashAction(a.Name), a.Type)
        getCommands[key] = pipe.Get(ctx, redisKey)
    }
    pipe.Exec(ctx)

    // 3. 分类：已存在 vs 需要创建
    var needCreate []string
    for key, cmd := range getCommands {
        if cmd.Err() == redis.Nil {
            needCreate = append(needCreate, key)
        }
    }

    // 4. 批量分配 ID - 第 2 次网络往返
    if len(needCreate) > 0 {
        idStart, _ := c.redis.IncrBy(ctx, ActionIDCounterKey, int64(len(needCreate))).Result()

        // 5. Pipeline SET - 第 3 次网络往返
        pipe = c.redis.Pipeline()
        for i, key := range needCreate {
            id := idStart - int64(len(needCreate)) + int64(i) + 1
            pipe.Set(ctx, redisKey, id, c.ttl)
        }
        pipe.Exec(ctx)
    }

    return result, newEntries, nil
}
```

### 配置

```bash
# 默认启用
ENABLE_REDIS_PIPELINE=true
```

---

## P1: Stream Load 高吞吐量写入

### 什么是 Stream Load

Stream Load 是 StarRocks 提供的基于 HTTP 协议的同步导入方式，相比传统 INSERT SQL 有显著性能优势。

### Stream Load vs INSERT 对比

| 特性 | INSERT | Stream Load |
|------|--------|-------------|
| 协议 | MySQL | HTTP |
| 吞吐量 | ~1K rows/s | ~100K rows/s |
| 事务 | 每条独立 | 批量原子 |
| 压缩 | 不支持 | GZIP/LZ4/ZSTD |
| 适用场景 | 小批量、单条 | 批量导入 |

### 使用场景推荐

| 场景 | 数据量 | 推荐方式 |
|------|--------|----------|
| 单条插入 | 1 行 | INSERT |
| 小批量 | <100 行 | INSERT |
| 中批量 | 100-10000 行 | Stream Load |
| 大批量 | >10000 行 | Stream Load |
| 高并发写入 | 多并发 | Stream Load + Merge Commit |

### 配置

```bash
# 基础配置
STARROCKS_WRITE_MODE=stream_load     # insert | stream_load
STARROCKS_FE_HTTP=fe-host:8030       # FE HTTP 地址
STREAM_LOAD_TIMEOUT_MS=30000         # 请求超时

# 性能优化
STREAM_LOAD_COMPRESSION=true         # GZIP 压缩 (减少 60-80% 带宽)
STREAM_LOAD_MAX_FILTER_RATIO=0       # 容错率 0-1 (0=严格模式)
STREAM_LOAD_STRICT_MODE=true         # 严格模式

# 重试配置
STREAM_LOAD_MAX_RETRIES=3            # 最大重试次数
STREAM_LOAD_RETRY_BACKOFF_MS=1000    # 重试退避时间
```

### Merge Commit (StarRocks v3.4+)

Merge Commit 可以将多个并发的 Stream Load 请求合并为单个事务，显著减少事务开销。

**适用场景**：
- 高并发写入 (并发数 > 1)
- 多实例部署

**不适用场景**：
- 单并发写入 (反而会增加延迟)

```bash
# Merge Commit 配置
STREAM_LOAD_MERGE_COMMIT=true              # 启用
STREAM_LOAD_MERGE_COMMIT_ASYNC=false       # 同步模式 (等待提交)
STREAM_LOAD_MERGE_COMMIT_INTERVAL_MS=5000  # 合并窗口 5 秒
STREAM_LOAD_MERGE_COMMIT_PARALLEL=2        # 并行度
```

### 实现细节

**文件**: `internal/starrocks/streamload.go`

```go
// StreamLoadClient 使用 StarRocks Stream Load HTTP API
type StreamLoadClient struct {
    config     StreamLoadConfig
    httpClient *http.Client
}

// Load 导入 JSON 数据
func (c *StreamLoadClient) Load(ctx context.Context, table string, data []byte, opts ...StreamLoadOption) (*StreamLoadResponse, error) {
    // 1. 准备请求体 (可能压缩)
    body, contentEncoding, err := c.prepareBody(data)

    // 2. 构建请求
    req, _ := http.NewRequestWithContext(ctx, "PUT", url, body)
    req.Header.Set("format", "json")
    req.Header.Set("strip_outer_array", "true")
    req.Header.Set("Expect", "100-continue")  // 避免无效传输

    // 3. Merge Commit headers
    if c.config.EnableMergeCommit {
        req.Header.Set("enable_merge_commit", "true")
        req.Header.Set("merge_commit_interval_ms", "5000")
    }

    // 4. 发送请求，自动重试
    return c.doLoadWithRetry(ctx, req)
}
```

### 响应状态处理

| Status | 含义 | 处理方式 |
|--------|------|----------|
| Success | 成功 | 正常返回 |
| Publish Timeout | 已提交但延迟可见 | 视为成功 |
| Label Already Exists | 标签已存在 (重试导致) | 视为成功 |
| Fail | 失败 | 检查是否可重试 |

---

## P1: 多表并行写入

### 问题描述

优化前，多表写入是串行的：

```go
// 优化前：串行写入
insertActions()  // 等待完成
insertVisits()   // 等待完成
insertLinks()    // 等待完成
```

### 解决方案

使用 `errgroup` 并行写入：

```go
// 优化后：并行写入
g, gCtx := errgroup.WithContext(ctx)

g.Go(func() error { return insertActions(gCtx, rows) })
g.Go(func() error { return insertVisits(gCtx, rows) })
g.Go(func() error { return insertLinks(gCtx, rows) })

return g.Wait()  // 等待所有完成
```

### 效果

- 3 表串行 → 1 次并行等待
- 延迟降低约 **3x**

---

## P2: 多 Worker Batcher

### 问题描述

单 goroutine Batcher 无法充分利用多核 CPU。

### 解决方案

按 `visitor_id` hash 分片到多个 Worker：

```go
type ParallelBatcher struct {
    workerCount int
    queues      []chan model.Event  // 分片队列
}

// 根据 visitor_id hash 分配 worker
func (b *ParallelBatcher) Submit(ctx context.Context, evt model.Event) error {
    workerIdx := fnvHash(evt.VisitorID) % uint64(b.workerCount)
    b.queues[workerIdx] <- evt
    return nil
}
```

### 优势

1. **多核利用**：每个 Worker 独立运行
2. **访客亲和性**：同一访客的事件由同一 Worker 处理，避免状态竞争
3. **线性扩展**：Worker 数量可按 CPU 核心数配置

### 配置

```bash
ENABLE_PARALLEL_BATCHER=true
BATCHER_WORKER_COUNT=4              # 0 = CPU 核心数
```

---

## P2: VisitState 乐观锁

### 问题描述

多实例部署时，同一访客的事件可能被不同实例处理，导致 Redis 状态竞争。

### 解决方案

使用乐观锁 (版本号) 确保并发安全：

```go
type VisitState struct {
    // ... 其他字段
    Version int64 `json:"version"`  // 版本号
}

// SaveWithOptimisticLock 使用 Lua 脚本原子检查版本并更新
func (s *VisitStateStore) SaveWithOptimisticLock(ctx context.Context, state *VisitState) error {
    luaScript := `
        local current = redis.call('GET', KEYS[1])
        if current then
            local state = cjson.decode(current)
            if state.version ~= tonumber(ARGV[1]) then
                return 0  -- 版本冲突
            end
        end
        redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
        return 1  -- 成功
    `
    state.Version++
    result, _ := s.redis.Eval(ctx, luaScript, []string{key}, state.Version-1, data, ttl).Int64()
    if result == 0 {
        return ErrVersionConflict
    }
    return nil
}
```

### 冲突处理策略

1. **重试**：版本冲突时重新获取状态并重试
2. **降级**：超过重试次数后使用普通 Save (最后写入生效)

---

## 水平扩展方案

### 架构

```
                    ┌─────────────────┐
                    │  Load Balancer  │
                    │ hash(visitor_id)│
                    └────────┬────────┘
                             │
              ┌──────────────┼──────────────┐
              │              │              │
              ▼              ▼              ▼
         Instance 1     Instance 2     Instance 3
              │              │              │
              └──────────────┼──────────────┘
                             │
                             ▼
                      Redis Cluster
                             │
                             ▼
                        StarRocks
```

### Nginx 配置

```nginx
upstream matomo_receivers {
    # 按 visitor_id (_id 参数) hash 路由
    hash $arg__id consistent;

    server instance1:8080;
    server instance2:8080;
    server instance3:8080;
}

server {
    location /matomo.php {
        proxy_pass http://matomo_receivers;
    }
}
```

### 优势

1. **访客亲和性**：同一访客的请求路由到同一实例
2. **避免状态竞争**：减少 Redis 版本冲突
3. **线性扩展**：添加实例即可提升吞吐量

---

## 错误处理最佳实践

### 错误分类

| 类型 | 说明 | 处理方式 |
|------|------|----------|
| 可重试 | 网络超时、连接断开、临时不可用 | 自动重试 |
| 不可重试 | 参数验证失败、数据格式错误 | 立即返回错误 |
| 业务错误 | 访问被排除、认证失败 | 按业务逻辑处理 |

### 重试配置

```go
// 默认重试配置
var DefaultRetryConfig = RetryConfig{
    MaxRetries:     3,      // 最大重试次数
    InitialBackoff: 100,    // 初始退避 100ms
    MaxBackoff:     5000,   // 最大退避 5s
    Multiplier:     2.0,    // 退避倍数
}
```

### 熔断器

防止故障传播，快速失败：

```go
cb := errors.NewCircuitBreaker(
    5,                    // 失败阈值
    30 * time.Second,     // 熔断超时
)

err := errors.ExecuteWithCircuitBreaker(cb, func() error {
    return streamLoadClient.Load(ctx, table, data)
})
```

### 死信队列

记录处理失败的事件：

```go
dlq := errors.NewDeadLetterQueue(1000, nil)

// 处理失败时
if err != nil && !errors.IsRetryable(err) {
    dlq.Add(ctx, event, err, attempts)
}
```

---

## 配置参考

### 高吞吐量场景

适用于 >10K events/s 的场景：

```bash
# Batch 配置
BATCH_SIZE=1000
BATCH_INTERVAL_MS=2000
BATCH_QUEUE=20000

# Stream Load
STARROCKS_WRITE_MODE=stream_load
STREAM_LOAD_COMPRESSION=true
STREAM_LOAD_MERGE_COMMIT=true
STREAM_LOAD_MERGE_COMMIT_INTERVAL_MS=5000

# 多 Worker
ENABLE_PARALLEL_BATCHER=true
BATCHER_WORKER_COUNT=4

# Redis Pipeline
ENABLE_REDIS_PIPELINE=true
```

### 低延迟场景

适用于要求 <1s 延迟的场景：

```bash
# Batch 配置
BATCH_SIZE=100
BATCH_INTERVAL_MS=500
BATCH_QUEUE=10000

# Stream Load (不使用 Merge Commit)
STARROCKS_WRITE_MODE=stream_load
STREAM_LOAD_COMPRESSION=false
STREAM_LOAD_MERGE_COMMIT=false

# 多 Worker
ENABLE_PARALLEL_BATCHER=true
BATCHER_WORKER_COUNT=2
```

### 资源受限场景

适用于单机、小规模部署：

```bash
# Batch 配置
BATCH_SIZE=200
BATCH_INTERVAL_MS=3000
BATCH_QUEUE=5000

# INSERT 模式 (更简单)
STARROCKS_WRITE_MODE=insert

# 单 Worker
ENABLE_PARALLEL_BATCHER=false
```

---

## 性能基准

### 测试环境

- CPU: 8 核
- 内存: 16 GB
- Redis: 单节点
- StarRocks: 1 FE + 3 BE

### 基准结果

| 配置 | 吞吐量 | 延迟 (P99) | CPU |
|------|--------|-----------|-----|
| 默认 (INSERT) | 2K events/s | 50ms | 20% |
| + Redis Pipeline | 8K events/s | 30ms | 25% |
| + 并行写入 | 15K events/s | 25ms | 35% |
| + Stream Load | 50K events/s | 20ms | 40% |
| + Merge Commit | 80K events/s | 100ms | 50% |
| + 多 Worker | 120K events/s | 80ms | 70% |

### 注意事项

1. **Merge Commit 增加延迟**：合并窗口会增加数据可见延迟
2. **压缩消耗 CPU**：GZIP 压缩会增加 CPU 使用
3. **多 Worker 增加内存**：每个 Worker 独立的批次缓冲区

---

## 监控指标

### 关键指标

| 指标 | 说明 | 告警阈值 |
|------|------|----------|
| `batch_insert_duration` | 批次写入延迟 | P99 > 5s |
| `batch_insert_errors` | 批次写入失败 | > 1% |
| `queue_length` | 队列积压 | > 80% 容量 |
| `redis_pipeline_duration` | Redis Pipeline 延迟 | P99 > 100ms |

### Prometheus 指标

```promql
# 写入吞吐量
rate(batch_insert_total[1m])

# 写入延迟 P99
histogram_quantile(0.99, rate(batch_insert_duration_bucket[5m]))

# 错误率
rate(batch_insert_errors_total[5m]) / rate(batch_insert_total[5m])

# 队列积压
queue_length / queue_capacity
```

---

## 故障排查

### Stream Load 失败

1. **检查 FE 地址**：确保 `STARROCKS_FE_HTTP` 配置正确
2. **查看错误 URL**：响应中的 `ErrorURL` 包含详细错误信息
3. **检查权限**：确保用户有 INSERT 权限

```bash
# 获取错误详情
curl "http://be-host:8040/api/_load_error_log?file=error_log_xxx"
```

### Redis 连接问题

1. **检查连接数**：确保 Redis 连接池足够
2. **检查网络延迟**：Pipeline 对延迟敏感
3. **检查内存**：确保 Redis 内存充足

### 队列积压

1. **增加 Worker 数量**：`BATCHER_WORKER_COUNT`
2. **增加批次大小**：`BATCH_SIZE`
3. **检查下游瓶颈**：StarRocks/Redis 性能
