# Matomo + CloudWeGo + StarRocks 交接说明

> [!WARNING]
> 本文是早期历史交接材料，不代表当前实现或发布合同。当前事实源见
> [`CONTEXT.md`](../CONTEXT.md)、[`docs/adr`](./adr)、
> [`IMPLEMENTATION_PLAN.md`](../IMPLEMENTATION_PLAN.md) 和 [`README.md`](../README.md)。
> 尤其不要采用本文中的批大小、逐表 SQL `INSERT`、`time_spent` 回填或模块接线描述。

## 背景/目标
- 采集层用 Go/Hertz 全量兼容 Matomo Tracking API（/matomo.php），写入 StarRocks。
- 后台继续使用 Matomo PHP（稳定 release 分支，禁止 dev），只读 StarRocks，同库同表。
- 避免额外域名：`/matomo.js` 本地直出，不走 CDN。

## 当前实现

### 核心功能
- 追踪服务：`cmd/server/main.go`（Hertz），解析 Matomo 参数，批量入库 StarRocks。
- 写入模式：多表模式（PHP Matomo 兼容）。

### 多表模式特性（已实现）

| 功能 | 状态 | 说明 |
|-----|------|------|
| Visit 累加逻辑 | ✅ | Redis 存储访问状态，累加 `visit_total_actions/visit_total_events/visit_total_time` |
| Action 缓存去重 | ✅ | Redis 缓存 action ID，避免重复插入 |
| link_visit_action 完整字段 | ✅ | 支持 `time_spent_ref_action`、`pageview_position`、`idaction_url_ref`、`idaction_name_ref` |
| Action 类型区分 | ✅ | 支持 pageview/event/outlink/download/search |
| 转化表写入 | ✅ | 支持 `log_conversion` 和 `log_conversion_item` |
| 电商参数解析 | ✅ | 支持 `ec_id`、`ec_items`、`ec_st`、`ec_tx`、`ec_sh`、`ec_dt` |
| 目标参数解析 | ✅ | 支持 `idgoal`、`revenue` |
| 强制新访问 | ✅ | 支持 `new_visit=1` 参数 |

### 文件结构

```
internal/
├── cache/
│   ├── redis.go          # Redis 客户端封装
│   ├── visitstate.go     # Visit 状态管理（30分钟超时）
│   └── actioncache.go    # Action ID 缓存（24小时TTL）
├── starrocks/
│   ├── client.go         # StarRocks 连接封装
│   ├── multitable.go     # 多表写入（集成 Redis）
│   └── conversion.go     # 转化表写入
├── handler/
│   ├── tracking.go       # HTTP 处理
│   └── parser.go         # 参数解析（支持全部 Matomo 参数）
├── model/
│   └── event.go          # 事件模型（含电商/目标字段）
└── ...
```

## 配置速查

### 必需配置
```bash
# StarRocks
STARROCKS_DSN=user:pass@tcp(starrocks:9030)/analytics

# Redis
REDIS_ADDR=localhost:6379
REDIS_PASSWORD=
REDIS_DB=0
```

### 表配置
```bash
LOG_VISIT_TABLE=log_visit
LOG_ACTION_TABLE=log_action
LOG_LINK_VISIT_ACTION_TABLE=log_link_visit_action
LOG_CONVERSION_TABLE=log_conversion
LOG_CONVERSION_ITEM_TABLE=log_conversion_item
```

### 可选配置
```bash
VISIT_TIMEOUT=1800          # 访问超时（秒），默认 30 分钟
BATCH_SIZE=200              # 批量大小
BATCH_INTERVAL_MS=3000      # 批量间隔（毫秒）
BATCH_QUEUE=5000            # 批量队列大小
```

## 数据流

```
               1. HTTP Request (GET/POST /matomo.php)
                              │
                              ▼
┌─────────────────────────────────────────────────────────────┐
│ Hertz Handler                                               │
│ - 解析 Matomo 参数（idsite, rec, url, action_name...）      │
│ - 解析电商参数（ec_id, ec_items, revenue...）               │
└─────────────────────────────────────────────────────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────┐
│ Visit Manager (Redis)                                       │
│ - visitor_id + idsite 查询/创建访问状态                     │
│ - 累加 visit_total_actions, visit_total_events              │
│ - 计算 time_spent_ref_action                                │
└─────────────────────────────────────────────────────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────┐
│ Action Manager (Redis)                                      │
│ - URL/PageTitle hash 查询/创建 action ID                    │
│ - 24 小时 TTL 缓存                                          │
└─────────────────────────────────────────────────────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────┐
│ Batcher (内存队列)                                          │
│ - 批量累积（200 条或 3 秒）                                  │
│ - 异步入队，不阻塞 HTTP 响应                                │
└─────────────────────────────────────────────────────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────┐
│ MultiTableSink (批量 INSERT/Stream Load)                    │
│ - log_action (新 action 字典)                               │
│ - log_visit (访问记录)                                      │
│ - log_link_visit_action (动作记录)                          │
│ - log_conversion (目标/电商转化)                             │
│ - log_conversion_item (电商商品详情)                         │
└─────────────────────────────────────────────────────────────┘
                              │
                              ▼
                        [StarRocks]
```

## 部署步骤

### 1. 准备 Redis
```bash
# 本地开发
redis-server
```

### 2. 准备 StarRocks
```bash
# 执行 deploy/starrocks_schema.sql 创建表
```

### 3. 配置环境变量
```bash
cp env.example .env
# 编辑 .env 配置 StarRocks 和 Redis
```

### 4. 启动服务
```bash
go run ./cmd/server
```

### 5. 验证
```bash
# 发送 pageview
curl "http://localhost:8080/matomo.php?idsite=1&rec=1&url=https://example.com&action_name=Home"

# 发送事件
curl "http://localhost:8080/matomo.php?idsite=1&rec=1&e_c=Video&e_a=Play&e_n=Intro"

# 发送电商订单
curl "http://localhost:8080/matomo.php?idsite=1&rec=1&ec_id=ORDER123&ec_items=[[\"SKU1\",\"Product\",\"Category\",99.99,1]]&revenue=99.99"
```

## 已通过的测试
- `go test ./... -cover`
- Matomo 兼容测试：覆盖 Tracking API 解析、bulk、send_image、UTM、自定义变量等

## 架构说明

### Visit 状态管理
- Redis Key: `visit:{idsite}:{visitor_id}:{date}`
- TTL: 30 分钟（可配置 `VISIT_TIMEOUT`）
- 状态字段：`idvisit`、`visit_first_action_time`、`visit_total_actions`、`visit_total_events`、`visit_total_time`、`last_action_time`、`pageview_position`

### Action ID 生成
- 使用 FNV-1a 64 位哈希 + ActionType 作为唯一键
- Redis Key: `action:{hash}:{type}`
- TTL: 24 小时
- 新 action 会写入 `log_action` 表

### ID 生成策略
- `idvisit`: Redis INCR `visit:id_counter`
- `idaction`: Redis INCR `action:id_counter`
- `idlink_va`: FNV-1a hash (idvisit + server_time + idaction_url)
- `idvisitor`: 客户端生成的 16 字节 hex 字符串

## 性能优化

详见 `docs/performance.md`，包含：
- P0: Redis Pipeline (99.9% Redis 调用减少)
- P1: Stream Load (10-100x 写入提升)
- P1: 多表并行写入 (errgroup)
- P2: 多 Worker Batcher (访客亲和性)
- P2: VisitState 乐观锁 (水平扩展)

## 监控

详见 `docs/ops_and_observability.md`，包含：
- Prometheus metrics (`/metrics`)
- 健康检查 (`/healthz`)
- 日志级别配置
