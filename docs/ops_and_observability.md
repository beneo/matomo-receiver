# 运维与观测指南（Hertz + StarRocks）

## 健康与就绪

- `/health` 只证明进程存活，不证明可接收 hit。
- `/ready` 只有在 Redis、StarRocks、六表 Schema、单写者租约和待恢复 Batch 都满足契约时返回 200；负载均衡和容器健康检查必须使用它。
- `/metrics` 暴露 Prometheus 文本指标。

## 断档定位

先比较 `matomo_receiver_intake_hits_total{result="accepted"}` 与 `matomo_receiver_last_successful_flush_timestamp`。有新接收但十分钟没有成功 flush，直接视为写入断档。随后依次看：

1. `matomo_receiver_queue_depth`、`queue_capacity` 和 `queue_oldest_hit_age_seconds`：确认 hit 是否仍未翻译。
2. `matomo_receiver_recovery_record_present`、`recovery_record_age_seconds` 和 `recovery_record_hits`：确认是否卡在当前已翻译 Batch。
3. `matomo_receiver_recovery_safety_limit_exceeded_total{limit="raw|stored"}`：恢复记录超过 64 MiB 原始值或 16 MiB 压缩值时立即增加；Worker 会阻塞并重试，不会截断后继续。
4. `matomo_receiver_stream_load_attempts_total`、`stream_load_rows_total` 和每类 `stream_load_last_success_timestamp`：定位六类写入中哪一类失败或连续重试。
5. `matomo_receiver_stream_load_unexpected_filtered_rows_total`：任意增加都是本地验证、序列化或生产 Schema 漂移故障，不是可忽略坏行。
6. `matomo_receiver_ready`、租约和 shutdown 分类指标：区分依赖不就绪、租约丢失、可恢复 Batch 与最终进程级丢失。

可直接导入的 Prometheus 规则见 `deploy/prometheus-alerts.yml`。阈值是发布基线，接入现有报警系统后可按实际批量间隔收紧。

## 失败日志契约

固定 Stream Load 的失败日志由 Batcher 输出，错误上下文包含 `batch_id`、`write_type`、`table`、`attempt`、`row_count`、`label`、StarRocks `Status`、`Message`、总/成功/过滤行数和 `ErrorURL`。发生意外过滤时，Receiver 会有界读取 ErrorURL，把拒绝 JSON 行与恢复记录内的固定行匹配，并额外输出：

- `rejection_mapping`：`exact`、`partial`、`ambiguous_identical_rows`、`unmatched`、`unavailable` 或 `error`；
- `rejected_row_indexes_zero_based`；
- `rejected_row_sha256`；
- `rejected_event_ids`。

普通日志不输出固定 payload、拒绝原始行、token、Redis/StarRocks 密码或 visitor 标识。原始固定行仍保存在当前 Redis 恢复记录中，并由行级 event ID 映射定位；成功路径不逐 hit 打日志。

## 运行参数

- 批量：`BATCH_SIZE`、`BATCH_INTERVAL_MS`、`BATCH_QUEUE`。
- 写入：生产固定为 `STARROCKS_WRITE_MODE=stream_load`、`strict_mode=true`、`max_filter_ratio=0`；不要开启 Merge Commit 或 2PC。
- Trace：可选 OTLP（`OTEL_EXPORTER_ENDPOINT`），默认关闭。

## 安全与保留

- DSN、Redis 与 StarRocks 密码只通过环境变量提供，不进入镜像、日志或恢复错误上下文。
- Docker `json-file` 日志必须同时限制 `max-size` 和 `max-file`；日志收集系统按 `batch_id` 与 `event_id` 建索引。
- ErrorURL 最多读取 1 MiB，不跟随跨主机跳转，拒绝行只用于内存映射。
