# 运维与观测指南（Hertz + StarRocks）

## 观测
- Prometheus：`/metrics`（请求耗时/批量写入计数与耗时/批量大小分布）。
- 日志：结构化 zap，包含 request-id；建议集中收集（ELK/Vector）。
- Trace：可选 OTLP（`OTEL_EXPORTER_ENDPOINT`），默认关闭。

## 刷新与物化视图
- `deploy/starrocks_schema.sql` 提供 MV 示例（访问统计聚合）。刷新策略：`REFRESH ASYNC EVERY 1 HOUR` 可按需要调整。
- 分区：按日分区（`visit_date`），定期清理历史分区实现 TTL。

## 运行参数
- 批量：`BATCH_SIZE`、`BATCH_INTERVAL_MS`、`BATCH_QUEUE` 视写入压力调节。
- 详见 `docs/performance.md` 了解高吞吐量和低延迟配置。

## 健康检查
- `/healthz`：基础存活检测。
- StarRocks 连接：启动时 `Ping` 校验；运行中依赖批量插入失败日志与 metrics。

## 安全
- DSN/表名通过环境变量配置，避免硬编码内网地址/凭据。
- Redis 密码通过 `REDIS_PASSWORD` 环境变量配置。




