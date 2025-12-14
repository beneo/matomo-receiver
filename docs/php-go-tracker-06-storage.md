# php-go-tracker-06 — 存储层与批量写入对比

比较 PHP Matomo 的持久化路径与 Go（StarRocks 多表写入）的实现差异。

## PHP 持久化路径
- **数据库**：MySQL/MariaDB，表 `log_visit`, `log_link_visit_action`, `log_action`, `log_conversion`, `log_conversion_item`, `log_goal`, `archive_*` 等。
- **写入方式**：逐请求插入/更新（visit 更新 + action 插入），无批量；使用自增 ID。
- **批量接口**：Bulk Tracking API 逐条处理，仍逐条写 DB。
- **归档**：Archive 进程将日志聚合到 `archive_numeric/blob`。

## Go 持久化路径
- **数据库**：StarRocks，多表兼容模式；表结构与 PHP 对齐（`deploy/starrocks_schema.sql`）。
- **写入方式**：`MultiTableSink` 批量插入 log_action/log_visit/log_link_visit_action（并行 goroutine）；`ConversionWriter` 批量写 conversion/item；ID 使用 FNV64 hash 或 Redis 自增（visit）。
- **批量接口**：`BulkHandler` 解析 JSON/Query bulk，最终还是批量推入 `Batcher`，由 `MultiTableSink` 一次写。
- **归档**：无离线归档层；查询直接基于 StarRocks 明细表。

## 关键差异
- **事务/自增**：PHP 依赖自增主键；Go 的 link_id 为 hash(event_id)，visit_id 为 Redis 计数，action_id 通过 ActionCache 递增。需确保 hash 碰撞概率可接受，计数器持久可靠。
- **更新 vs Insert**：PHP 更新 log_visit（最后动作时间、计数、entry/exit 等）；Go 的 multitable 以 INSERT（无 UPSERT）写当前快照，未做累加/更新（time_spent、entry/exit 缺失时需另行 UPDATE 或在写前完整填充）。
- **time_spent 回写**：PHP 在下一次动作 UPDATE 前一条 link；Go 未做 UPDATE，time_spent 恒 NULL。
- **归档缺失**：PHP 把明细归档为历史报表；Go 直接查询 StarRocks，需自建物化视图/rollup 以支撑历史报表性能。
- **Bulk 错误处理**：PHP bulk 逐条处理，单条失败不影响其余；Go 的 batcher 将一批事件一次写 DB，单条错误可能导致整批失败。可考虑分批重试或部分提交策略。
- **数据字典与迁移**：PHP 有 schema migration（core/Updates）；Go 目前固定 SQL（deploy/starrocks_schema.sql），缺在线迁移/版本管理。

## 对齐建议
1. **完善字段填充，降低 UPDATE 需求**：在批量 insert 前填充 entry/exit、last_idlink_va、config_id、browser fields，减少后续更新。
2. **time_spent 回写机制**：新增后台或批次内更新前一条 link 的 time_spent（可在内存缓存上一条 link_id 与 time_spent_ref_action 进行一次 UPDATE）。
3. **错误隔离**：batch 写 StarRocks 时支持分片/逐行容错（Stream Load filter ratio 或按小批切分重试）。
4. **归档/物化视图**：针对常用报表（Actions/Visits/Goals），在 StarRocks 建 rollup 或物化视图以模拟 PHP Archive 性能。
5. **Schema 版本化**：引入迁移工具（Atlas/Flyway 类），管理 StarRocks 表变更，避免手工 SQL。
6. **ID 策略审视**：确保 Redis 计数器持久与并发安全；FNV hash 冲突可忽略或增加随机盐以降低风险。

## 字段/参数映射详表

| PHP 机制/字段 | Go 对应 | 数据类型/策略 | 是否对齐 | 备注 |
|-------------|---------|--------------|---------|------|
| **写入策略** ||||
| 逐条INSERT | 批量INSERT | Batch写入 | ⚠️ | Go批量，PHP逐条 |
| 逐条UPDATE visit | INSERT快照 | Visit更新 | ⚠️ | Go不UPDATE，写快照 |
| 自增主键（MySQL） | Hash/Redis计数器 | ID生成 | ⚠️ | Go非自增 |
| 事务保证 | 批量写入 | 一致性 | ⚠️ | Go批量可能部分失败 |
| **ID生成** ||||
| `idvisit` AUTO_INCREMENT | Redis INCR | `int64` | ⚠️ | Go用Redis计数器 |
| `idaction` AUTO_INCREMENT | FNV64 hash | `int64` | ⚠️ | Go用hash去重 |
| `idlink_va` AUTO_INCREMENT | FNV64(event_id) | `int64` | ⚠️ | Go确定性hash |
| **批量接口** ||||
| Bulk逐条处理 | 批量解析+批量写 | Bulk策略 | ⚠️ | Go更高效但容错不同 |
| 单条失败不影响其他 | 整批可能失败 | 错误隔离 | ⚠️ | Go需改进容错 |
| **归档** ||||
| archive_numeric/blob表 | 无 | 聚合存储 | ❌ | Go依赖StarRocks查询 |
| Archive cron任务 | 无 | 离线归档 | ❌ | Go无归档任务 |
| 物化视图（PHP手动） | 物化视图（StarRocks） | 预聚合 | ⚠️ | Go依赖StarRocks特性 |
| **Schema管理** ||||
| core/Updates/*.php | deploy/*.sql | Migration | ⚠️ | Go无自动迁移 |
| 版本表tracking | 无 | 版本管理 | ❌ | Go需手动维护 |
| **性能优化** ||||
| MySQL索引 | StarRocks分区+分桶 | 查询优化 | ⚠️ | 机制不同 |
| 无批量写入优化 | Stream Load | 批量写入 | ✅ | Go性能更优 |
| log_visit频繁UPDATE | INSERT快照 | 写入模式 | ⚠️ | Go减少UPDATE |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Integration/Tracker/Db/DbTest.php` - 数据库操作测试
  - `tests/PHPUnit/Integration/ArchiveProcessorTest.php` - 归档测试
  - 系统测试覆盖完整存储链路
- **覆盖范围**：单元、集成、系统测试
- **关键测试场景**：
  - INSERT/UPDATE操作
  - 事务回滚
  - 自增ID生成
  - 归档数据聚合
  - 批量写入容错

### Go 测试
- **测试文件**：
  - `internal/starrocks/client_test.go` - StarRocks客户端测试
  - `internal/starrocks/multitable_test.go` - 多表写入测试
  - `internal/starrocks/sink_adapter_test.go` - Sink适配器测试
  - `internal/starrocks/integration_100_test.go` - 100条集成测试
  - `internal/starrocks/time_spent_integration_test.go` - time_spent测试
  - `internal/ingest/batcher_test.go` - Batcher测试
- **覆盖范围**：单元测试、集成测试
- **关键测试场景**：
  - 多表并行写入
  - 批量INSERT
  - Stream Load调用
  - Binary序列化（IP/visitor_id）
  - 集成测试（100条数据）
- **测试工具**：标准库testing、集成测试

### 测试差距
- ❌ **缺失**：批量写入容错测试（单条失败场景）
- ❌ **缺失**：Redis计数器并发安全测试
- ❌ **缺失**：Hash碰撞场景测试
- ❌ **缺失**：归档/物化视图测试（Go未实现归档）
- ✅ **优势**：Go有完整的多表并行写入测试
- ✅ **优势**：Go有Stream Load集成测试
- **优先级**：高 - 批量容错测试；中 - Redis计数器测试；低 - Hash碰撞测试
