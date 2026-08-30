# 发布记录：Go 1.25 现代化重构

- **发布时间**：2026-08-30 01:07:15 +08（容器 `Started` 2026-08-29T17:07:15Z）
- **发布内容**：语言/标准库现代化重构，无行为变更
- **代码版本**：`7bff56e28f0346e18d3886ee207fa99617598259`（`main`，已推 `origin/main`）
- **镜像**：`registry.cn-hangzhou.aliyuncs.com/bugu-k12/matomo-receiver@sha256:9334c120c68cd098f773b9b08c7f5dddf1b9a37a8112222ed863eed8a48e161b`
- **回滚镜像**：`...@sha256:09489104e564a3bc9ac59b229b2867248fceb08c93bef3bedec82739653821d1`
- **容器 ID**：`6079acc71951…` → `5897f0fe73aa…`

本次镜像的 `VERSION` 是完整 git SHA（非构建时间戳），线上二进制可反查到确切提交。

## 变更范围

51 个文件现代化 + 4 个新测试文件，净 −43 行。`sort` 包已从模块中完全移除。

| 改动 | 处数 |
| --- | --- |
| `sort.*` → `slices.Sort` / `SortFunc` + `cmp.Or` | 17 |
| 测试上下文 → `t.Context()` | 79 |
| `min` / `max` 内建（各处钳制） | 12 |
| range-over-int | 20 |
| `strings` / `bytes.SplitSeq` | 4 |
| `b.Loop()` | 3 |
| `slices.Contains` / `maps.Copy` / `wg.Go` / `errors.Is` / `CutPrefix` / `fmt.Appendf` | 11 |

### 刻意未改的位置

- `normalizeStarRocksArrayLiteral`（`streamload.go`）循环体内改写 `index`（`index++` / `index += 3`），range-over-int 会静默破坏解析器。
- `cloneEcommerceCartState` 保留 `make` + `maps.Copy` 而非 `maps.Clone`：后者对 nil map 返回 nil，原实现总是返回非 nil map，改了会在后续写入时 panic。
- `t.Cleanup` 内的 `context.Background()`（7 处）：`t.Context()` 在 cleanup 运行前已取消，改了会破坏集成测试的 `DROP TABLE` 收尾。

## 验证证据

### 1. 代码等价性审计

150 处改动点，每处 3 个对抗视角（语义 / 控制流 / 生命周期与别名）独立尝试**证伪**等价性，共 457 个 agent。结果：149 处确认等价，**1 处真实回归**，0 处误报。

发现的回归：`BenchmarkDeviceDetector_Parse` 在 `b.Loop()` 改写后从 0 allocs/op 变成 1788 allocs/op（`-benchtime=100x` 下 32ns → 310µs）。原因是 `b.N` 形式下框架会调用子基准闭包两次（N=1 预热 + 正式运行），那次被丢弃的预热顺带填充了父级共享的 `dd` 缓存；`b.Loop()` 只调用一次，把 devicedetector 库的一次性正则初始化搬进了计量窗口。已在 `7bff56e` 修复——显式预热，与 `_Cached` 兄弟基准一致。

该回归**默认 `-benchtime=1s` 下两种写法读数一致**（~16ns），且 `go test ./...` 不跑基准，所以常规测试无法发现。

### 2. 真集群验证（StarRocks 3.4.5）

本地 `starrocks/allin1-ubuntu:3.4.5`（与生产同版本 `3.4.5-1207fa7`）+ 独立测试库，精确建库、精确删库、复查无残留。

- `internal/starrocks`：79 PASS / 0 FAIL / 2 SKIP
- `internal/tracker`：118 PASS / 0 FAIL
- 关键真集群用例确认**实际执行**而非跳过：`TestVerifyReceiverSchemaAgainstStarRocks`、`TestIntegration100Requests`、`TestSQLAction/Site/Auth/Goal/OrderFactSourceAgainstStarRocks`

六表真实 Stream Load 作业（`information_schema.loads`）：

| 表 | jobs | rows | filtered | state |
| --- | --- | --- | --- | --- |
| `matomo_log_action` | 10 | 106 | 0 | FINISHED |
| `matomo_log_visit` | 22 | 64 | 0 | FINISHED |
| `matomo_log_link_visit_action` | 22 | 180 | 0 | FINISHED |
| `matomo_log_conversion` | 4 | 20 | 0 | FINISHED |
| `matomo_log_conversion_unique` | 4 | 10 | 0 | FINISHED |
| `matomo_log_conversion_item` | 4 | 20 | 0 | FINISHED |

label 符合固定命名契约：同一 batch UUID 下 `matomo_receiver_<uuid>_{action,visit,link,conversion,conversion_unique,conversion_item}` 六类齐全。非 FINISHED 作业数 0。

### 3. StarRocks 无事务

- Stream Load 走 `/api/{db}/{table}/_stream_load` 普通端点，全仓无 `/api/transaction/*`
- 全仓无 `Begin` / `BeginTx` / `Commit` / `Rollback`，无 `merge_commit`
- `storage_runtime.go:55` 硬门禁：`STARROCKS_WRITE_MODE` 非 `stream_load` 即拒绝启动；`strict_mode` 关闭或 `max_filter_ratio ≠ 0` 同样拒绝启动
- 多行 SQL INSERT 分支被 `if p.useStreamLoad` 挡住，生产装配走不到（仅作 A/B 对照）
- 运行时确认：`receiver ready: instance=5897f0fe73aa write_mode=stream_load`

## 发布后观察

| 指标 | T+0.5min | T+4min |
| --- | --- | --- |
| `last_successful_flush` 距今 | 3 s | **0 s** |
| `queue_depth` | 0 | 0 |
| `recovery_record_present` | 0 | 0 |
| `single_writer_lease_held` | 1 | 1 |
| `batch_translation_attempts{success}` | 7 | 58 |
| `batch_translation_attempts{error}` | 0（指标不存在） | 0（指标不存在） |
| 容器 health / restarts | starting / 0 | **healthy / 0** |

Stream Load 累计全部 `result="success"`、`retry="false"`——**零重试**：action 4 次/5 行，link 58 次/111 行，visit 58 次/67 行。无过滤、无恢复安全限制、无持续重试。日志中除 404 探测外无 error/warn。

生产库直查（部署时刻之后）：

- `matomo_log_link_visit_action` 新增 **90 行**
- `matomo_log_visit` 新增 **3 行**
- 最新 `server_time` `01:10:48` vs 当时 `01:10:50`——**落库滞后 2 秒**
- 部署后导入作业**仅 `STREAM_LOAD` 类型，0 条 `INSERT`**，`filtered = 0`

`sync-data-app` 容器 ID `5459f15d1165…`、镜像 `sync-data:1e0619e`、状态 `running` 全程未变。

> 注：`information_schema.loads` 的 `SUM(SINK_ROWS)` 与实际新增行数对不上（16 vs 90），该字段在 3.4.5 上对 Stream Load 统计似不完整。落库判定以**直接行数**与**时间新鲜度**为准，未采信该字段。

## 门禁补验（发布后当日完成）

发布时两条门禁欠账，均已在 2026-08-30 补上：

**1. 3 副本拓扑验证 — 已完成（真生产集群）。** 在生产 StarRocks 集群（3 BE）建隔离库 `matomo_receiver_test_3rep`（`replication_num=3` 原样），linux/amd64 测试二进制在生产宿主机上以生产同款路径执行（SQL 经 tiproxy、Stream Load 打 FE `10.2.0.101:8030`）：`TestIntegration100Requests`、schema 契约、五个 SQL 事实源测试全部 PASS；32 个 STREAM_LOAD 作业全 FINISHED、0 过滤。随后精确删库（残留 0）、移除临时 Redis 与二进制，生产 receiver 与 sync-data 全程未受影响（/ready 200、restarts=0）。

**2. 性能验收 — 成对 A/B 完成，绝对值受宿主机限制。** 详见 [performance.md](performance.md) 2026-08-30 节：同一高负载宿主机上 HEAD vs 重构前基线 `ec091e9` 成对 60 秒，HEAD 各项持平或更好（861.5 vs 832.6 hit/s，p95 1818 vs 2001 ms）——**重构无性能回归**。正确性部分完全达标：全部 81,240 hit 被处理，六表行数精确等于夹具预期（82,808 / 80,820 / 80,400 / 12,420 / 420 / 840），0 invalid / 0 503 / 0 过滤 / 0 重试，队列与恢复记录归零。**残余欠账仅一项**：1,354 hit/s 绝对值需在空闲宿主机上复验（本次 load ≈ 12.5/12 核，08-27 基准是空闲机；A/B 已证明达不到与代码无关）。

## T+10h 线上核对（2026-08-30 11:23）

- 容器 digest 仍为 `9334c120…`，`restarts=0`、healthy；`/ready` `/health` 均 200；`main` 相对已部署代码仅多两个 docs 提交（二进制等同），未做无意义重启。
- `flush_age=3s`、队列 4（在途）、租约持有；自部署起 10,377 个 Batch 翻译成功、0 失败；26,666 次首发 Stream Load 成功。
- **写入量同比 +43%**：今天 01:07–11:23（新版本）link 表 226,459 行 vs 昨天同时段（旧版本）158,761 行；最新落库滞后 ≈1 秒。
- 部署后导入作业 289 个，**全部 STREAM_LOAD / FINISHED / 0 过滤**，无 INSERT、无 CANCELLED。
- **固定 label 重放合同首次生产实战**：03:32 / 03:54 / 05:13 共 9 次 BE 瞬时故障（`context deadline exceeded`、一次 HTML 400），每次首发实际已提交、同 label 重放以 `label already finished` 终结——零丢失、零重复、全部自愈，错误率 0.034%。
- `sync-data-app` 容器 ID 未变。

同时完成工作区清理：删除已合并分支（`refactor/modern-go-1.25`、`feat/starrocks-partition-3replica-backfill`）与 2025-12 遗留的未跟踪构建产物（`server` 39MB、`bin/matomo-receiver` 27MB、旧日志），工作区仅剩 `main` 且干净。
