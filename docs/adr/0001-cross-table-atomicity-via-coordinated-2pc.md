# 1. 用协调式 2PC 实现跨表原子性

日期：2026-08-27

## 状态

已被 [ADR 0003](./0003-batch-writes-use-retry-not-cross-table-2pc.md) 取代。

本文曾把生产中的 23,002 行异常 link 归因于跨表部分提交；后续实测证明其直接成因是 `time_spent` 回填使用了错误的复合主键，因此该生产损坏证据不成立。

## 背景

一次打点批次要同时写三张表：`matomo_log_action`（去重的动作实体）、`matomo_log_visit`（访问）、
`matomo_log_link_visit_action`（访问对动作的触达）。三者之间有引用关系：link 行的 `idvisit`
指向 visit 行，`idaction_*` 指向 action 行。

PHP Matomo 在 Bulk 边界上用数据库事务保证这三张表要么全写要么全不写
（`plugins/BulkTracking/Tracker/Handler.php`：`onStartTrackRequests` → `beginTransaction`，
`onException` → `rollbackTransaction`）。

Go 侧当前两条写入路径都没有这个保证：

- 生产在跑的 `multitable.go` 逐表 `INSERT INTO`，无事务；
- 未接线的 `multitable_streamload.go` 用 `errgroup` **并行**发起三个独立 `_stream_load`，
  部分失败会留下暂时不完整的状态。

截至本决定被取代时，没有一例生产损坏被证实由跨表部分提交直接造成。曾被引用的
23,002 行 `idvisit=0`、`idvisitor=''`、`idaction_url IS NULL` 的异常 link，后来在隔离表中
逐字段复现，直接成因是 `time_spent` partial upsert 使用了错误的复合主键并在主键不命中时
插入默认行；2PC 不会阻止这些行产生。跨表部分提交仍是可复现的理论失败模式，但不是已经
证实的生产事故根因。

## 历史决策（未实施，已被取代）

**用协调式两阶段提交（2PC）在应用层实现跨表原子性**，而不是依赖 StarRocks 的单事务多表能力。

具体：三张表各开一个 Stream Load 事务，全部 `prepare` 成功后才逐个 `commit`；
任一 `prepare` 失败则全部 `rollback`。

提交顺序固定为 **action → visit → link**（被引用者先于引用者）。

已提交但未完成的事务 label 落 StarRocks 的 `matomo_txn_pending` 表，进程启动时读出补提交。

## 为什么不用 StarRocks 的事务接口一次写多表

**因为它不支持。** 在生产集群（StarRocks 3.4.5）上实测：

```
$ curl ... -H "label:$L" -H "db:txn_probe" -H "table:t_link" -XPUT .../api/transaction/load
{ "Status": "INVALID_ARGUMENT",
  "Message": "Request table t_link not equal transaction table t_visit" }
```

官方文档同样写明："Only single-database single-table transactions are supported.
Support for multi-database multi-table transactions is in development."

## 支撑该决策的实测结论

全部在生产集群（StarRocks 3.4.5，FE `10.2.0.101/102/103:8030`）上验证，
测试库用后即删：

| 性质 | 实测结果 |
|---|---|
| `prepare` 阶段可用 | 是 |
| PREPARED 数据对读不可见 | 是。事务处于 `PREPARED` 时两表 `COUNT(*)` 均为 0 |
| 失败可整体回滚 | 是。一个 prepare 失败后 rollback 另一个，两表最终 0 行，无部分写入 |
| `commit` 幂等 | 是。连续 commit 三次，后两次返回 `has already committed`，行数不变 |
| 跨 FE 提交 | 是。在 LEADER 上 prepare，从两台 FOLLOWER 分别 commit 均成功 |
| 跨进程凭 label 接管 | 是。全新进程隔 70 秒后仅凭 label 提交成功 |
| `prepared_timeout` header | 3.4.5 接受但**静默忽略**（该参数文档标注 v3.5.4+），PREPARED 存活远超崩溃重启所需时间 |

后三条是"启动时补提交"方案可行的前提。

## 当时预期的后果

**得到**

- 三张表在应用层获得共同提交或补提交机制。该机制不能修复由错误主键 partial upsert
  产生的异常 link。
- 顺带拿到写入性能。同机同表（61 列）实测中位数：

  | 批大小 | 逐表 INSERT | Stream Load 2PC |
  |---:|---:|---:|
  | 10 | 105 ms | 105 ms |
  | 100 | 250 ms | 99 ms |
  | 500 | 623 ms | 93 ms |
  | 2000 | 2.29 s | 142 ms |

**付出**

- 每批从 1 次往返变成 12 次 HTTP 往返（3 表 × begin/load/prepare/commit）。
  固定开销约 90 ms，因此**小批次没有收益**——批大小 10 时与 INSERT 持平。
  当前生产 386/401 批次 ≤10 条（`BATCH_INTERVAL_MS=2000`，日均约 12 万 action），
  也就是说性能收益要等批大小涨上来才兑现，短期内换取的是正确性而非速度。
- 引入一张 `matomo_txn_pending` 表和一段启动恢复逻辑。
- 残余窗口：全部 PREPARED 之后、逐个 commit 的过程中进程崩溃，会留下部分已提交。
  由固定提交顺序（先被引用者）把后果限定为"数据少"而非"悬挂引用"，
  再由启动补提交消除，最后由巡检告警兜底。

## 备选方案

**接受最终一致，不做原子性。** 分析场景下允许 link、visit、action 在重试补齐期间暂时
不完整，成本最低。本文当时基于错误的 23,002 行归因否决了它；归因被实测推翻后，
[ADR 0003](./0003-batch-writes-use-retry-not-cross-table-2pc.md) 采纳了该方案，并用固定待写数据重试、
延后发布 Redis 状态和完整可观测性约束其失败边界。

**label 存 Redis 而非 StarRocks。** Redis 是现成依赖（visit 状态已在用）。
否决理由是失败模式不自洽：Redis 不可用时恢复记录写不进去，而那恰是最需要它的时刻；
且 Redis 是历史故障源。存 StarRocks 则自洽——SR 不可用时既写不进 pending 表，
也没有可提交的事务，两者同生共死。

**label 存容器内本地文件。** 不依赖外部组件，但容器重建即失效，
而容器重建正是部署时最常见的操作。已否决。
