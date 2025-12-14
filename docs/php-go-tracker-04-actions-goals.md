# php-go-tracker-04 — Actions/Goals 处理链对比

聚焦 `piwik.php` 引入后由插件驱动的动作与目标逻辑，对应 Go 实现与差异。

## Actions（页面/事件/内容/站内搜索）
- **PHP 路径**：`plugins/Actions` 模块，核心类 `ActionsRequestProcessor`（解析/记录动作）、`Action`（工厂、写 log_action/log_link_visit_action）、维度类（如 TimeSpentRefAction）。
- **Go 路径**：
  - 解析：`internal/tracker/request.go`（event type 判定、参数解析）。
  - Action ID 生成：`internal/cache/actioncache.go` + `ActionManager`（可选启用 `ENABLE_ACTION_MANAGER`）。
  - 写入：`internal/starrocks/multitable.go` / `sink_adapter.go`（批量写 log_action/log_link_visit_action）。
  - 缺失：插件维度钩子（内容分区之外的自定义维度）、`time_spent` 回写上一动作的 UPDATE 逻辑。
- **差异重点**：
  - **时间停留**：PHP 在下一次动作更新上一条 `time_spent`（CustomDimensionsRequestProcessor）；Go 目前仅填 `time_spent_ref_action`，`time_spent` 恒 NULL。
  - **Entry/Exit**：PHP `visit_entry/exit_idaction_*` 由 ActionsRequestProcessor 设置；Go VisitState 有字段，但 multitable insert 仍写 nil（sink_adapter 已写，multitable 需同步）。
  - **内容/下载/外链细节**：PHP 插件可扩展维度；Go 仅实现核心字段（内容四元组、产品追踪）。

## Goals（目标与电商）
- **PHP 路径**：`plugins/Goals` 读取站点目标（matomo_site_goal），匹配 URL/Title/事件，生成 idgoal，写 log_conversion；同时处理 ecommerce (GoalID -1/0)。
- **Go 路径**：
  - GoalManager（`internal/tracker/goals.go` 等）仅在开启 `ENABLE_GOALS` 时启用；站点目标读取依赖 SiteCache，但默认关闭。
  - 显式 idgoal/ec_id：`internal/starrocks/conversion.go` / `sink_adapter` 负责写 log_conversion/log_conversion_item。
  - 电商访客画像：`VisitorProfileStore.UpdateOnEcommerceOrder` 用于 seconds_since_order，但 log_conversion 部分字段仍空（idaction_url/idlink_va、referer_* 等）。
- **差异重点**：
  - **自动目标匹配**：PHP 会基于规则触发 idgoal；Go 缺站点目标加载与匹配逻辑，导致未传 idgoal 时不产转换。
  - **字段填充**：PHP 写入 referer/visitor history；Go ConversionWriter 目前将这些列设 NULL（需访客画像/来源串联后补齐）。
  - **电商 items**：两侧都写 log_conversion_item，但 PHP 确保 idaction_* 非空（默认 0）；Go 已将 nil 转 0，行为一致。

## 自定义维度（CustomDimensions）
- **PHP**：动作/访次维度通过插件与钩子写入，对动作维度还会驱动 `time_spent` 回写。
- **Go**：通过 request 参数 dimension1-5 落库；无动态配置维度表，且未驱动 `time_spent` UPDATE。
- **建议**：若需动态维度数/名称，可引入站点配置表读取；若要兼容 PHP 行为，需实现“上一动作 UPDATE time_spent”。

## 站内搜索
- **PHP**：搜索关键词/类别/结果数写入 log_link_visit_action；可计入目标（站内搜索无结果时）。  
- **Go**：解析 search/search_cat/search_count 并写入 log_link_visit_action；未实现“无结果触发目标”逻辑。

## 建议优先级
1. **补齐 entry/exit/time_spent 更新**：对齐 Actions 插件行为，完善日志字段。
2. **启用并实现 GoalManager 匹配**：加载 matomo_site_goal，匹配 URL/Title/事件，自动产 idgoal。
3. **丰富 conversion 字段**：填充 referer/history/idaction_url/link_va，保持与 visit 信息一致。
4. **自定义维度扩展**：若需可配置维度数/名称，引入站点级配置读取；实现动作维度触发的 time_spent 回写。
5. **站内搜索目标**：可选实现"无结果"目标（PHP 默认行为），提升报告一致性。

## 字段/参数映射详表

| PHP 字段/方法 | Go 对应 | 数据类型 | 是否对齐 | 备注 |
|-------------|---------|---------|---------|------|
| **log_action表** ||||
| `idaction` | `ActionEntry.ID` | `int64` | ✅ | Action ID |
| `name` | `ActionEntry.Name` | `string(4096)` | ✅ | 动作名称/URL |
| `hash` | `ActionEntry.Hash` | `int64` | ✅ | FNV hash |
| `type` | `ActionEntry.Type` | `int` | ✅ | 动作类型（1=URL,4=title等） |
| `url_prefix` | `ActionEntry.URLPrefix` | `*int` | ✅ | URL前缀类型 |
| **log_link_visit_action表** ||||
| `idlink_va` | FNV64(event_id) | `int64` | ✅ | Link ID（hash生成） |
| `idaction_url` | `ActionURLID` | `int64` | ✅ | 当前页面URL |
| `idaction_name` | `ActionNameID` | `int64` | ✅ | 当前页面标题 |
| `idaction_url_ref` | `ActionURLRefID` | `*int64` | ✅ | 来源页面URL |
| `idaction_name_ref` | `ActionNameRefID` | `*int64` | ✅ | 来源页面标题 |
| `time_spent` | 无（需UPDATE） | `*int` | ❌ | 停留时间（回写缺失） |
| `time_spent_ref_action` | `TimeSpentRefAction` | `int` | ✅ | 上一页停留时间 |
| `pageview_position` | `PageviewPosition` | `int` | ✅ | 页面浏览位置 |
| `idpageview` | `PageviewID` | `string(6)` | ✅ | 页面浏览ID |
| `search_cat` | `SearchCategory` | `string` | ✅ | 搜索分类 |
| `search_count` | `SearchCount` | `*int` | ✅ | 搜索结果数 |
| `custom_float` | `EventValue` | `*float64` | ✅ | 事件值 |
| `idaction_event_category` | Action ID | `int64` | ✅ | 事件类别ID |
| `idaction_event_action` | Action ID | `int64` | ✅ | 事件动作ID |
| `idaction_content_*` | Action ID | `int64` | ✅ | 内容追踪ID |
| `idaction_product_*` | Action ID | `int64` | ✅ | 产品追踪ID |
| `time_network/server/transfer/dom_*/on_load` | `TimeNetwork`等 | `*int` | ✅ | 性能计时 |
| **log_conversion表** ||||
| `idgoal` | `Conversion.IDGoal` | `int` | ✅ | 目标ID |
| `idorder` | `Conversion.OrderID` | `string(100)` | ✅ | 订单ID |
| `revenue` | `Conversion.Revenue` | `*float64` | ✅ | 收入 |
| `revenue_*` | `Conversion.Revenue*` | `*float64` | ✅ | 收入明细 |
| `items` | `Conversion.Items` | `int` | ✅ | 商品数量 |
| `idaction_url` | `Conversion.IDActionURL` | `*int64` | ⚠️ | Go当前写NULL |
| `idlink_va` | `Conversion.IDLinkVA` | `*int64` | ⚠️ | Go当前写NULL |
| `referer_*` | `Conversion.Referer*` | `int/string` | ⚠️ | Go当前写NULL |
| `visitor_*` | `Conversion.Visitor*` | `int` | ⚠️ | Go部分填充 |
| **log_conversion_item表** ||||
| `idaction_sku` | `ConversionItem.IDActionSKU` | `int64` | ✅ | SKU ID |
| `idaction_name` | `ConversionItem.IDActionName` | `int64` | ✅ | 商品名称ID |
| `idaction_category*` | `ConversionItem.IDActionCategory*` | `int64` | ✅ | 分类ID（1-5） |
| `price` | `ConversionItem.Price` | `float64` | ✅ | 价格 |
| `quantity` | `ConversionItem.Quantity` | `int` | ✅ | 数量 |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Integration/Tracker/ActionTest.php` - Action创建与存储
  - `tests/PHPUnit/Integration/GoalsTest.php` - 目标匹配与转换
  - `tests/PHPUnit/System/EcommerceOrderWithItemsTest.php` - 电商系统测试
  - `tests/PHPUnit/Unit/Plugins/Actions/ActionTest.php` - Action插件单元测试
- **覆盖范围**：单元、集成、系统测试
- **关键测试场景**：
  - Action去重与ID生成
  - entry/exit action设置
  - time_spent计算与回写
  - 目标URL/Title/事件匹配
  - 电商订单与商品项写入
  - 自定义维度写入
  - 站内搜索追踪

### Go 测试
- **测试文件**：
  - `internal/tracker/action_test.go` - Action管理测试
  - `internal/tracker/goal_test.go` - 目标追踪测试
  - `internal/cache/actioncache_test.go` - ActionCache测试
  - `internal/starrocks/multitable_test.go` - 多表写入测试
  - `internal/starrocks/time_spent_integration_test.go` - time_spent集成测试
- **覆盖范围**：单元测试为主，部分集成测试
- **关键测试场景**：
  - ActionCache去重与ID分配
  - 目标显式转换（idgoal参数）
  - 电商数据解析与写入
  - 多表批量插入
  - time_spent_ref_action计算
- **测试工具**：标准库testing、table-driven tests

### 测试差距
- ❌ **缺失**：time_spent回写UPDATE测试（Go未实现）
- ❌ **缺失**：目标自动匹配测试（URL/Title/事件规则）
- ❌ **缺失**：entry/exit action完整链路测试
- ❌ **缺失**：站内搜索"无结果"目标测试
- ⚠️ **部分覆盖**：自定义维度测试（Go有解析但缺少完整写入测试）
- **优先级**：高 - time_spent回写测试；高 - 目标匹配测试；中 - entry/exit测试
