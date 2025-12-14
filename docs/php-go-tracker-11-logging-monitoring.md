# php-go-tracker-11 — 日志与监控对比

总结 PHP Matomo 与 Go 实现的日志、指标、追踪能力差异。

## 日志
- **PHP**：使用 Monolog，支持文件/DB/STDERR，多级别；Tracker 可开启 debug 模式输出请求/SQL；插件可写日志。  
- **Go**：`hlog` + `zap`，统一格式化输出；错误直接返回 Response 并记录；未暴露 SQL/Redis 调试开关。  
- **差异**：Go 缺少 per-request debug trace（如 Tracker debug 参数），无插件级日志通道。

## 指标/Tracing
- **PHP**：有 `core/Plugin/Monitoring`、可与外部 APM 集成；Tracker 侧指标有限，主要依赖服务器监控。  
- **Go**：`internal/obs` 初始化 Prometheus 指标（batch size/latency/error）、可选 OTEL tracer；批量写 StarRocks 统计。  
- **差异**：PHP 依赖外部监控；Go 已内建 Prom/OTEL，但指标维度较少。

## 慢查询/性能
- **PHP**：可通过 DB profiler/archiver logs 观察；无 tracker 内建统计。  
- **Go**：未内建 StarRocks SQL tracing/slowlog；仅批量写错误。  
- **建议**：在 StarRocks client 增加查询耗时/错误计数指标，或 OTEL span。

## 请求调试
- **PHP**：`&debug=1` 可输出调试信息（参数、认定结果等）。  
- **Go**：无 debug 参数支持；只能依赖日志级别。  
- **建议**：添加 debug 模式（仅在安全上下文），输出解析/排除/visit 状态，用于对齐 PHP 行为。

## 健康检查
- **PHP**：无专门 health endpoint；依赖 Web 服务器。  
- **Go**：`/healthz` 返回 ok。  
- **差异**：Go 更完备；可扩展检查 Redis/StarRocks 连接。

## 监控覆盖
- **PHP**：归档/cron 任务日志独立；Tracker 监控有限。  
- **Go**：obs 仅覆盖 ingest/batch；缺少 tracker parse/auth/visit 更新的指标。  
- **建议**：增加 request 级指标：成功/失败、解析耗时、visit/cache 命中率、Redis/StarRocks 调用时延。

## 部署可观测性
- **PHP**：结合 web server 日志 + Matomo 自身日志。  
- **Go**：依赖 zap + Prom/OTEL；需配置导出（Prom endpoint, OTEL exporter）。

## 改进建议
1. **Debug 模式**：支持 query 参数或 header 开启调试输出（安全地限流/鉴权），便于对齐 PHP。
2. **指标扩展**：增加 tracker 层指标（parse/auth/exclusion/visit/action/cache），StarRocks/Redis 耗时与错误。
3. **Slowlog**：记录 StarRocks 慢查询/写入耗时，必要时采样日志。
4. **Health 扩展**：在 `/healthz` 增加依赖检查，或新增 `/readyz`。
5. **结构化日志字段**：加入 request_id/site_id/visitor_id/event_type，方便检索与关联 tracing。

## 字段/参数映射详表

| 日志/监控功能 | PHP实现 | Go实现 | 是否对齐 |
|------------|--------|--------|---------|
| Debug模式 | `&debug=1` | 无 | ❌ |
| Prometheus指标 | 第三方 | `obs/metrics.go` | ✅ |
| OTEL tracing | 第三方 | `obs/trace.go` | ✅ |
| 健康检查 | 无 | `/healthz` | ✅ |

## 测试覆盖情况对比
- PHP：日志格式测试
- Go：`metrics_test.go` 指标测试
- **优先级**：中
