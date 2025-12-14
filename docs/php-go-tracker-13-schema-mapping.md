# php-go-tracker-13 — Schema 映射与字段差异总览

汇总 PHP Matomo 关键表与 Go StarRocks 表的字段映射差异，重点列出缺失/不同填充的列。

## log_visit
- **字段完全对齐**：idvisit/idsite/idvisitor/user_id/visit_first_action_time/visit_last_action_time/visit_total_actions/visit_total_time/visit_total_events/visitor_returning/visitor_count_visits/config_resolution/location_ip/referer_* 等。
- **Go 当前缺口**：
  - `visit_entry_idaction_*`, `visit_exit_idaction_*`: multitable 未写（sink_adapter 已写）。
  - `visit_goal_buyer`: 仅电商订单时设置；若未启用 ConversionWriter，则始终 0。
  - `visitor_seconds_since_first/order/last`: 依赖 VisitorProfile；缺历史则 NULL。
  - `visit_total_interactions`, `visit_total_searches`: interactions 未实现累加；search 仅 search 事件时增加。
  - `config_browser_name/version`, `config_os/version`, `config_device_type/brand/model`, `config_client_type`, `config_browser_engine`: 需启用 UA 解析，否则 NULL。
  - `visitor_localtime`: 需 h/m/s 参数；新访时未写入 multitable。
  - `custom_dimension_1-5`: multitable 新访未写，sink_adapter 已写。
  - `last_idlink_va`: multitable 写当前批次内的 last_idlink_va；可能滞后一条。
  - `ai_agent_name`: 未填充。

## log_action
- **字段对齐**：idaction/name/hash/type/url_prefix。
- **Go 差异**：ID 由 ActionCache 生成（非自增）；需避免 hash 碰撞。

## log_link_visit_action
- **字段完全对齐**：idlink_va/idsite/idvisitor/idvisit/idaction_url/name/ref/search_cat/search_count/custom_float/perf timings/product/content/custom_dimension_1-5/pageview_position/idpageview。
- **Go 当前缺口**：
  - `time_spent`: 恒 NULL（缺少回写上一条逻辑）。
  - `time_spent_ref_action`: 已写，但需有前一动作才非空。
  - `idaction_product_*`/event/content：仅在参数存在时写；符合 PHP 行为。

## log_conversion / log_conversion_unique（双写策略）

### PHP Matomo 约束
PHP Matomo 的 `log_conversion` 表有两个唯一约束：
- **PRIMARY KEY**: `(idvisit, idgoal, buster)` — 允许同一访问多次触发同一目标
- **UNIQUE KEY**: `(idsite, idorder)` — 确保订单 ID 全局唯一

### StarRocks 限制
StarRocks PRIMARY KEY 表只能有一个主键，无法同时支持两个唯一约束。

### Go 双写方案
为解决此限制，Go 实现采用双写策略：

| 表 | PRIMARY KEY | 用途 |
|---|------------|------|
| `log_conversion` | `(idvisit, idgoal, buster)` | 转化去重（同 PHP） |
| `log_conversion_unique` | `(idsite, idorder)` | 订单去重（替代 PHP UNIQUE KEY） |

**写入逻辑**（`internal/starrocks/conversion.go`）：
1. 所有转化写入 `log_conversion`（目标转化 + 电商订单）
2. 电商订单额外写入 `log_conversion_unique`（仅 `idorder` 非空的记录）

**优势**：
- 两个约束都能通过 StarRocks PRIMARY KEY 的 UPSERT 机制正确执行
- 重复订单会自动更新而非报错
- 与 PHP Matomo 行为一致

### 字段对齐
- **字段对齐**：idvisit/idsite/idvisitor/server_time/idaction_url/idlink_va/idgoal/buster/idorder/items/url/revenue/revenue_* pageviews_before visitor_* referer_* config_* location_* custom_dimension_1-5。
- **Go 当前缺口**：
  - `idaction_url`/`idlink_va`: ConversionWriter 设为 NULL。
  - `visitor_*`/`referer_*`: 设 NULL（缺乏访客画像/来源串联）。
  - 自动目标匹配缺失：未启用 GoalManager 时只有显式 idgoal/ec_id 会写。

## log_conversion_item
- **字段对齐**：idsite/idvisitor/server_time/idvisit/idorder/idaction_sku/name/category1-5/price/quantity/deleted。
- **Go 差异**：行为与 PHP 一致，缺口主要在上游 action ID 填充（参数缺失时为 0）。

## 其他表
- **archive_numeric/blob**：PHP 归档表；Go 无对应，依赖 StarRocks 明细/物化视图。
- **option/config**：PHP 运行时配置表；Go 无。
- **matomo_site_goal/custom_dimensions**：PHP 配置驱动目标/维度；Go 未读取，维度固定 1-5。

## 对齐建议
1. 完成 multitable 的 entry/exit/custom_dimension/visitor_localtime 写入，与 sink_adapter 对齐。
2. 实现 time_spent 回写上一条 link 行。
3. 填充 conversion 的 idaction_url/idlink_va、referer/visitor history 字段（需访客画像或关联 LastIDLinkVA）。
4. 引入站点配置读取（目标、自定义维度），支持动态维度/规则。
5. 归档替代方案：在 StarRocks 上创建 rollup/物化视图，或单独归档任务。

## 字段/参数映射详表

完整的log_visit表字段映射（108个字段）见`deploy/starrocks_schema.sql`，此处列出关键差异字段：

| 表名.字段名 | PHP类型 | Go类型 | 是否对齐 | 填充状态 | 备注 |
|-----------|--------|--------|---------|---------|------|
| **log_visit关键字段** ||||||
| `idvisit` | INT AUTO_INCREMENT | BIGINT | ⚠️ | ✅ | Go用Redis计数器 |
| `idvisitor` | BINARY(8) | VARBINARY(8) | ✅ | ✅ | 16hex→8字节 |
| `config_id` | BINARY(8) | VARBINARY(8) | ✅ | ✅ | 浏览器指纹 |
| `visit_entry_idaction_url` | INT | INT | ✅ | ⚠️ | sink_adapter写，multitable待同步 |
| `visit_entry_idaction_name` | INT | INT | ✅ | ⚠️ | sink_adapter写，multitable待同步 |
| `visit_exit_idaction_url` | INT | INT | ✅ | ⚠️ | sink_adapter写，multitable待同步 |
| `visit_exit_idaction_name` | INT | INT | ✅ | ⚠️ | sink_adapter写，multitable待同步 |
| `visit_total_interactions` | INT | INT | ✅ | ❌ | Go未累加 |
| `visitor_localtime` | VARCHAR(8) | VARCHAR(8) | ✅ | ⚠️ | 新访时未写multitable |
| `custom_dimension_1-5` | VARCHAR(255) | VARCHAR(255) | ✅ | ⚠️ | 新访时未写multitable |
| `last_idlink_va` | BIGINT | BIGINT | ✅ | ⚠️ | multitable可能滞后一条 |
| `ai_agent_name` | VARCHAR(40) | VARCHAR(40) | ✅ | ❌ | Go未填充 |
| **log_action关键字段** ||||||
| `idaction` | INT AUTO_INCREMENT | BIGINT | ⚠️ | ✅ | Go用FNV hash |
| `hash` | INT UNSIGNED | BIGINT | ✅ | ✅ | FNV-1a 64bit |
| **log_link_visit_action关键字段** ||||||
| `idlink_va` | BIGINT AUTO_INCREMENT | BIGINT | ⚠️ | ✅ | Go用FNV(event_id) |
| `time_spent` | INT | INT | ✅ | ❌ | 恒NULL（需UPDATE） |
| `time_spent_ref_action` | INT | INT | ✅ | ✅ | 已计算 |
| `idaction_event_name` | INT | INT | ✅ | ✅ | 事件名称可选 |
| **log_conversion关键字段** ||||||
| `idaction_url` | INT | INT | ✅ | ❌ | Go写NULL |
| `idlink_va` | BIGINT | BIGINT | ✅ | ❌ | Go写NULL |
| `referer_type/name/keyword` | TINYINT/VARCHAR | TINYINT/VARCHAR | ✅ | ❌ | Go写NULL |
| `visitor_returning` | TINYINT | TINYINT | ✅ | ⚠️ | Go部分填充 |
| `visitor_seconds_since_*` | INT | INT | ✅ | ⚠️ | Go部分填充 |
| **log_conversion_item关键字段** ||||||
| 所有字段 | - | - | ✅ | ✅ | Go完全对齐 |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Integration/Tracker/Db/TableTest.php` - 表结构验证
  - `tests/PHPUnit/Integration/expected/` - 预期输出对比（Fixtures）
  - 系统测试通过SQL查询验证字段正确性
- **覆盖范围**：集成测试、系统测试、Fixtures对比
- **关键测试场景**：
  - 所有表字段存在性
  - 字段类型正确性
  - 默认值正确性
  - 外键约束
  - 索引存在性
  - 预期数据对比（end-to-end）

### Go 测试
- **测试文件**：
  - `internal/starrocks/integration_100_test.go` - 100条数据写入验证
  - `internal/starrocks/multitable_test.go` - 多表写入测试
  - `internal/starrocks/sink_adapter_test.go` - 字段映射测试
  - 无专门的Schema验证测试
- **覆盖范围**：集成测试（写入验证）
- **关键测试场景**：
  - 多表并行写入
  - Binary字段序列化（idvisitor、config_id、location_ip）
  - 基础字段填充
  - 批量INSERT成功
- **测试工具**：标准库testing、实际StarRocks连接

### 测试差距
- ❌ **缺失**：Schema结构自动验证（表/列/类型/约束）
- ❌ **缺失**：预期输出Fixtures对比（PHP vs Go产出）
- ❌ **缺失**：所有字段填充完整性验证
- ❌ **缺失**：NULL vs 默认值一致性测试
- ⚠️ **部分覆盖**：集成测试验证基础写入但不验证所有字段
- **优先级**：高 - 增加Schema验证测试；高 - Fixtures对比测试；中 - 字段完整性测试
