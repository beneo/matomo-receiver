# 性能合同与验收

性能优化必须服从两个业务目标：支持范围内的 PHP→Go 等价翻译，以及真实的 StarRocks 批量写入。不能用 mock、单函数 benchmark、HTTP 入队速度或理论行数替代完整链路吞吐。

## 当前执行模型

- HTTP 只做入队前判定和请求级原子入队，不等待 flush。
- 一个 Worker 顺序翻译 Batch，避免 Visit、Action、Goal 和订单共享状态竞争。
- 同一 Batch 的六种非空固定 payload 可以并行发起普通同步 Stream Load。
- 一种写入类型在一个 Batch 中只发一个固定 payload，使用稳定 label 重试。
- 六种写入全部终态后，才原子发布绝对值 Redis 状态并处理下一 Batch。

未启用、也不应作为调参项的路径：多 Worker 翻译、Merge Commit、2PC、按小批切换 SQL INSERT、有限次数重试和多实例水平写入。

## 正式门槛

发布前必须在真实 Redis 和真实 StarRocks 上持续达到每秒 1,354 个支持范围 hit，并覆盖：

```text
HTTP 解析/验证 → 原子入队 → 翻译 → 六类 Stream Load → Redis 状态发布
```

验收期间必须同时满足：

- 队列深度在稳态下不持续增长；
- 没有 HTTP 503、坏 hit、意外过滤或未终态 Batch；
- 六类写入行数与输入夹具的精确预期一致；
- Redis 发布状态与 StarRocks 已终态数据一致；
- 记录持续时间、总 hit、实际 hit/s、Batch 分布、HTTP 延迟、flush 延迟、CPU、内存、Redis 操作和各类 Stream Load 请求/延迟；
- 运行结束后精确核对测试库、Redis DB 和容器残留。

`cmd/perf-load` 是该门槛的固定载荷生成器。它每秒发送一个包含 1,354 个真实子 hit 的 Bulk：1,100 pageview、200 个自动 Event Goal、40 个站内搜索、7 个购物车和 7 个对应订单；每个请求都校验 HTTP 200、`tracked=1354` 和 `invalid=0`。

## 2026-08-27 真链路结果

环境：macOS 14.8.2 arm64、Go 1.25.4、原生 linux/arm64 `starrocks/allin1-ubuntu:3.4.5` 单 FE/BE Docker 容器、独立测试库、独立 Redis DB。Receiver 启用了鉴权、Goal、排除规则、Visit、启发式归因、设备识别、GeoIP、referrer、当前 Batch 恢复记录和六类正式 Stream Load；没有 mock、SQL INSERT 或省略链路。

修复前的两轮完整结果：

| 配置 | offered | tracked | HTTP 503 请求 | 实际接受率 | 翻译累计 | 写入墙钟累计 |
|---|---:|---:|---:|---:|---:|---:|
| `BATCH_SIZE=200` | 81,240 | 55,514 | 19 | 919.7 hit/s | 30.05 s | 36.10 s |
| `BATCH_SIZE=1000`、旧 Action SQL | 81,240 | 48,744 | 24 | 812.4 hit/s | 52.09 s | 14.55 s |

第二轮分段计时证明，1000-hit Batch 的 Redis Action pipeline 只有 0.6–14 ms，但 Action 事实源的 1000 段 `(hash=? AND type=?) OR ...` 查询需要 0.54–1.45 s。对同一组 1000 个真实键做 StarRocks A/B，旧 OR SQL 为 1.07–1.54 s，改为 `hash IN (...) AND type IN (...)` 后为 0.03–0.06 s，返回行数相同；最终仍在内存按完整 `name+type` 复核，因此 CRC32 碰撞不会合并身份。

修复 Action SQL 并使用 `BATCH_SIZE=1000` 后，60 秒正式结果：

- 60/60 请求成功，81,240/81,240 hit 被接受，0 invalid、0 HTTP 503、0 schedule miss，实际接受率 1,354 hit/s；
- HTTP p50 153.75 ms、p95 244.03 ms、max 321.20 ms；
- 92 个 Batch，平均 883.04 hit/Batch；翻译累计 9.64 s，写入墙钟累计 19.89 s；
- 队列采样峰值 1,305/5,000，反复回到 0，结束后队列和恢复记录持续为 0；
- 所有 Stream Load 都在第一次成功，0 重试、0 过滤、0 坏 hit；
- 最终行数精确为 action 82,808、visit 80,820、link 80,400、conversion 12,420、conversion_unique 420、conversion_item 840；悬空关联、重复订单、错误 Goal/订单收入均为 0；
- Receiver 采样峰值约 56% 单核、RSS 约 191 MiB；StarRocks 采样峰值约 62% 单核、约 2.04 GiB；测试结束时 Redis 为 244,451 key、107.40 MiB。

这证明当前单 Worker 在该隔离环境和固定载荷下达到发布门槛；它不是生产集群容量、峰值余量或更高吞吐的承诺。改变载荷形状、Schema、StarRocks 拓扑或下列批量参数后必须重跑。

生产迁移需要兼容旧 Go 写入的有符号 CRC32。Action 事实源加入“无符号值 + 对应旧有符号值”的同一 `IN` 查询后，重新清空独立测试库和 Redis DB、重建最终二进制并跑满 60 秒：60/60 请求、81,240/81,240 hit、0 invalid、0 HTTP 失败、0 schedule miss，仍为 1,354 hit/s；HTTP p50 138.86 ms、p95 151.54 ms、max 157.57 ms。结束后队列、租约和恢复记录均为 0，六表行数仍精确为 82,808 / 80,820 / 80,400 / 12,420 / 420 / 840，错误收入、重复订单和悬空 Action 引用均为 0。说明兼容候选没有破坏当前固定载荷门槛。

## 2026-08-30 重构后成对 A/B 复验

Go 1.25 现代化重构（`742fa7a..7bff56e`）发布后按本合同复验。环境与 2026-08-27 相同（macOS arm64、原生 arm64 `starrocks/allin1-ubuntu:3.4.5`、独立测试库、独立 Redis DB、生产开关 `ENABLE_AUTH=false` 其余同 `.env`），但**宿主机处于高负载**（load ≈ 12.5–13 / 12 核：replayd、Time Machine、其他开发进程），不是 08-27 的空闲条件。因此在同一负载下做重构前后成对 60 秒对照，回归判定看差值：

| 指标 | HEAD `7bff56e` | 基线 `ec091e9` |
|---|---:|---:|
| 客户端接受速率 | **861.5 hit/s** | 832.6 hit/s |
| HTTP p50 / p95 | 1459 / 1818 ms | 1406 / 2001 ms |
| 客户端 2s 超时请求 | 3 | 6 |
| invalid / 503 / 过滤 / 重试 | 0 / 0 / 0 / 0 | 0 / 0 / 0 / 0 |

**结论：重构无性能回归**（HEAD 各项持平或更好）。两个构建在该负载下都到不了 1,354 hit/s——瓶颈是宿主机争抢，不是代码；服务端翻译累计 11.25 s / 94 Batch、六类 Stream Load 均一次成功，与 08-27 相当。

正确性部分完全达标（HEAD 轮）：60/60 请求全部被服务端完整处理（3 个客户端超时请求服务端照常入队），**六表最终行数精确等于夹具预期** action 82,808 / visit 80,820 / link 80,400 / conversion 12,420 / conversion_unique 420 / conversion_item 840；0 invalid；队列与恢复记录排空归零；Redis 244,450 键（08-27 为 244,451）。

**1,354 hit/s 绝对值门槛在空闲宿主机上的复验仍然欠账**；需要时在机器空闲时重跑：

```bash
# 见本文档方法：本地 SR 3.4.5 + 独立库 + cmd/perf-load -seconds 60
```

## 参数边界

当前默认值：

| 参数 | 默认值 | 作用 |
|---|---:|---|
| `BATCH_SIZE` | 1000 hit | 达到该数量立即冻结 Batch；该值已通过上述完整验收 |
| `BATCH_INTERVAL_MS` | 3000 ms | 未满批的最大等待窗口 |
| `BATCH_QUEUE` | 5000 hit | 进程内未翻译队列容量 |
| `FLUSH_TIMEOUT_MS` | 3000 ms | 单次 Worker flush 调用边界 |
| `STREAM_LOAD_TIMEOUT_MS` | 30000 ms | 单次 Stream Load HTTP 尝试超时 |
| `STREAM_LOAD_RETRY_BACKOFF_MS` | 1000 ms | 固定 payload 重试退避 |
| `SHUTDOWN_TIMEOUT_MS` | 30000 ms（生产模板） | 停止接收后的统一排空期限 |

改变 `BATCH_SIZE` 或 `BATCH_INTERVAL_MS` 会同时影响吞吐、可见延迟、恢复记录大小和进程退出时可能丢失的队列 hit；必须重新跑完整验收。增大 `BATCH_QUEUE` 只扩大过载缓冲和潜在进程级损失窗口，不会提高 Worker 稳态能力。

## 判断瓶颈

按顺序查看：

1. `matomo_receiver_queue_depth` 与 `matomo_receiver_queue_oldest_hit_age_seconds`：持续增长说明完整处理能力小于输入速率。
2. `matomo_receiver_batch_translation_duration_seconds`：定位翻译阶段。
3. `matomo_receiver_stream_load_duration_seconds{write_type=...}` 与 attempts：定位具体写入类型。
4. `matomo_receiver_recovery_operation_duration_seconds`：定位恢复记录编码或 Redis。
5. `matomo_receiver_last_successful_flush_timestamp`：确认端到端是否仍在推进。

只有证据证明单 Worker 翻译本身是瓶颈，才允许重新设计并发翻译；该设计必须同时解决所有共享状态键，不能仅按 visitor hash 分片。

## SQL INSERT 对照的边界

多行 SQL INSERT 只允许出现在隔离的测试工具中，用于对同一行构造做真集群结果对照。正式二进制和环境变量不提供 INSERT 分支，PHP 的逐 hit INSERT 也不是性能基线或可部署方案。
