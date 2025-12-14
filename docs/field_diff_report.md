## Matomo 字段级对比报告（Go Receiver vs PHP Matomo）

---

## ✅ P0 修复状态（2025-12-12 更新）

所有高优先级字段差异已修复完成：

### 1. ✅ idpageview 字段修复
- **问题**: Go 总是写 NULL，PHP 提取 `pv_id` 参数前 6 个字符
- **修复**:
  - 添加 `PageviewID` 字段到 `model.Event`
  - 在 `tracker.go` 解析 `pv_id` 参数
  - 在 `multitable.go` 和 `multitable_streamload.go` 中截断到 6 字符后落表
- **文件**: `internal/model/event.go`, `internal/tracker/tracker.go`, `internal/starrocks/multitable.go`, `internal/starrocks/multitable_streamload.go`

### 2. ✅ config_id 字段修复
- **问题**: Go 错误地使用 `VisitorID`，应使用 PHP 的 MD5 浏览器指纹算法
- **修复**:
  - 创建 `internal/tracker/fingerprint/config_id.go` 实现 PHP 的 MD5 算法
  - 算法：MD5(OS + 浏览器 + 版本 + 8个插件标志 + IP + 语言 + salt)，取前 8 字节
  - 添加 `MATOMO_SALT` 配置项 (`internal/config/config.go`)
  - 在 visit 创建时生成 config_id 并存储到 `VisitState.ConfigID`
- **文件**: `internal/tracker/fingerprint/config_id.go` (新建), `internal/config/config.go`, `internal/starrocks/multitable.go`, `internal/starrocks/multitable_streamload.go`, `internal/starrocks/sink_adapter.go`

### 3. ✅ log_action.hash 算法统一
- **问题**: Go 使用 FNV-1a 64-bit，PHP 使用 CRC32
- **修复**:
  - 将 `internal/cache/actioncache.go::hashAction()` 从 FNV-1a 改为 CRC32
  - 使用 `hash/crc32.ChecksumIEEE()` 匹配 PHP 的 `crc32()` 行为
  - 转换为 signed int32 以匹配 PHP 负数处理
- **影响**: ⚠️ **Breaking Change** - 现有数据的 hash 值将不匹配
- **文件**: `internal/cache/actioncache.go`

### 4. ✅ log_conversion 去重策略 (已简化为 PRIMARY KEY UPSERT)
- **问题**: DUPLICATE KEY 表不支持 `INSERT IGNORE`，重复请求会产生重复行
- **修复 v1** (已废弃):
  - ~~创建 `ConversionCache` 使用 Redis + LRU 内存缓存~~
  - ~~在 `insertConversions()` 中实现应用层去重~~
- **修复 v2** (当前实现 - 2025-12-12):
  - **修改表结构**: `log_conversion` 改为 `PRIMARY KEY(idsite, conversion_date, idvisit, idgoal, buster)`
  - **利用 StarRocks 原生 UPSERT**: 重复 INSERT 自动变 UPDATE，无需应用层去重
  - **代码简化**: 删除 `conversioncache.go` (~150 行)，移除复杂的去重逻辑
- **文件**: `deploy/starrocks_schema.sql`, `internal/starrocks/conversion.go`, `internal/starrocks/multitable.go`, `cmd/server/main.go`

### 5. ✅ log_conversion_item 购物车 Diffing (已简化为 PRIMARY KEY UPSERT)
- **问题**: Go 直接插入所有 items，缺少购物车变更跟踪
- **修复 v1** (已废弃):
  - ~~实现复杂的 cart diff 逻辑（查询现有 items → 对比差异 → 标记 deleted）~~
- **修复 v2** (当前实现 - 2025-12-12):
  - **修改表结构**: `log_conversion_item` 改为 `PRIMARY KEY(idsite, item_date, idvisit, idorder, idaction_sku)`
  - **利用 StarRocks 原生 UPSERT**: 价格/数量变化自动更新
  - **代码简化**: 删除 `diffCartItems()` 函数 (~100 行)
  - **注意**: `deleted=1` 标记功能暂时移除（可按需添加）
- **文件**: `deploy/starrocks_schema.sql`, `internal/starrocks/conversion.go`

---

### 0. 基线、范围与命名
- **Go 端基线（本仓库）**：落表链路以 `cmd/server/main.go` → `internal/starrocks/multitable.go`（visit/action/link）+ `internal/starrocks/conversion.go`（conversion/item）为准。
- **PHP 端基线（参考实现）**：`.tmp/matomo/` 下的 **Matomo v5.5.2**。入口：`.tmp/matomo/matomo.php` → `.tmp/matomo/piwik.php`。

对比表（按你要求的 6 张表）：
- `matomo_log_visit`
- `matomo_log_link_visit_action`
- `matomo_log_action`
- `matomo_log_conversion`
- `matomo_log_conversion_item`
- `matomo_tracking_failure`

> 命名说明：Go 在 StarRocks 落地为 `log_*`。StarRocks 侧为适配主键/分区增加了日期列（`visit_date/action_date/conversion_date/item_date`），属于 **StarRocks 扩展字段**，PHP/MySQL 原表没有。

### 1. PHP 端落表入口（可复现定位）
- Tracker 主流程：`.tmp/matomo/core/Tracker.php` → `.tmp/matomo/core/Tracker/Visit.php::handle()`
- DB 写入：`.tmp/matomo/core/Tracker/Model.php`
  - `createVisit()` / `updateVisit()` → `log_visit`
  - `createAction()` / `updateAction()` → `log_link_visit_action`
  - `createNewIdAction()` / `getIdsAction()` → `log_action`（hash=CRC32）
  - `createConversion()` / `createEcommerceItems()` → `log_conversion` / `log_conversion_item`
- 失败落表：`.tmp/matomo/core/Tracker/Failures.php`（表结构见 `.tmp/matomo/core/Db/Schema/Mysql.php`）

---

## 2. 字段级差异矩阵（逐表/逐字段，不遗漏）

差异类型：
- **Missing**：Go 未实现/未落表/固定 NULL
- **Default diff**：默认值/空值策略不同（如 NULL vs 0/空串）
- **Calc diff**：计算/口径不同
- **Update 语义 diff**：INSERT/UPDATE/回填/ID 生成策略不同
- **校验/权限 diff**：PHP 有鉴权/限制，Go 不同
- **StarRocks 扩展**：Go 为 StarRocks 额外增加

---

### A) `matomo_log_action`（Go：`log_action`）

| 字段 | Go（来源/处理） | PHP（来源/处理） | 差异 |
|---|---|---|---|
| `idaction` | Redis 计数器分配（`internal/cache/actioncache.go`） | MySQL `AUTO_INCREMENT`（`.tmp/matomo/core/Tracker/Model.php::insertNewAction()`） | Update 语义 diff |
| `name` | 截断：URL 4096 / Name 1024（`internal/tracker/action.go`） | 归一化/截断在 TableLogAction 体系中（`.tmp/matomo/core/Tracker/TableLogAction.php`） | Default diff |
| `hash` | **FNV-1a 64**（`internal/cache/actioncache.go::hashAction`） | **CRC32(name)**（`.tmp/matomo/core/Tracker/Model.php::getSqlConditionToMatchSingleAction()`） | **Calc diff（关键）** |
| `type` | Matomo action type 常量（Go 内部枚举对齐） | Matomo action type 常量（PHP） | 一致 |
| `url_prefix` | 简化版（`internal/tracker/domain/action.go::ExtractURLPrefix`） | 更完整的 URL prefix 规则（Matomo URL 归一化链路） | Calc diff |

---

### B) `matomo_tracking_failure`（PHP：`tracking_failure`；Go：未实现）

| 字段 | Go | PHP（来源/处理） | 差异 |
|---|---|---|---|
| `idsite` | **不落表** | `Failures::logFailure($idSite, ...)`（`.tmp/matomo/core/Tracker/Failures.php`） | Missing |
| `idfailure` | **不落表** | 常量：invalid site / not authenticated / ...（同上） | Missing |
| `date_first_occurred` | **不落表** | `Date::now()` + `ON DUPLICATE KEY UPDATE` 保留首次发生时间（同上） | Missing |
| `request_url` | **不落表** | `http_build_query($params)`，且匿名化 token（同上） | Missing |

---

### C) `matomo_log_link_visit_action`（Go：`log_link_visit_action`）

Go 写入点：`internal/starrocks/multitable.go::insertLinks()`，并通过 `updateLinkTimeSpent()` 对上一条记录做 Partial Update 回填 `time_spent`。

| 字段 | Go（来源/处理） | PHP（来源/处理） | 差异 |
|---|---|---|---|
| `idlink_va` | **FNV-1a 64(event_id)**（确定性，`generateLinkID()`） | MySQL `AUTO_INCREMENT`（`.tmp/matomo/core/Tracker/Model.php::createAction()`） | **Calc diff（关键）** |
| `idsite` | `linkRow.SiteID` | `Action::record()` 写入（`.tmp/matomo/core/Tracker/Action.php`） | 一致 |
| `action_date` | `YYYY-MM-DD`（StarRocks 主键/分区） | 原表无此列 | StarRocks 扩展 |
| `idvisitor` | `UNHEX(visitorHex)`（hex 字符串 → VARBINARY） | BINARY(8)（visitProperties → visitor） | 一致 |
| `idvisit` | Redis visitID（`internal/cache/visitstate.go`） | MySQL visitID（`Model::createVisit()`） | Update 语义 diff |
| `idaction_url_ref` | nil→0；否则上一次 action 的 URL ID（`VisitState.LastActionURLRef`） | ref 来源为“上次 visit_exit_idaction_url”（`.tmp/matomo/plugins/Actions/Tracker/ActionsRequestProcessor.php`） | Calc diff |
| `idaction_name_ref` | 允许 NULL（直接传 `linkRow.ActionNameRef`） | ref 来源为“上次 visit_exit_idaction_name”（同上） | Calc diff |
| `custom_float` | `e_v`（`linkRow.CustomFloat`） | `Action::getCustomFloatValue()` 写入（`.tmp/matomo/core/Tracker/Action.php`） | 一致 |
| `pageview_position` | 仅 pageview 自增（`VisitState.PageviewPosition` → `linkRow.PageviewPos`） | Actions 插件：交互序号；对 event 等复用上一交互位置（`.tmp/matomo/plugins/Actions/Columns/PageViewPosition.php`） | **Calc diff（重要）** |
| `server_time` | `linkRow.ServerTime` | ActionDimensions 写入 `server_time`（由 request 时间） | 一致 |
| `idpageview` | **固定 NULL**（`insertLinks()` 直接传 `nil`） | `substr(pv_id,0,6)`（`.tmp/matomo/plugins/Actions/Columns/IdPageview.php`） | **Missing（关键）** |
| `idaction_name` | `linkRow.ActionName`（ActionCache 分配的 page title id） | `Action::record()` + `TableLogAction` lookup（`.tmp/matomo/core/Tracker/Action.php`） | 近似一致 |
| `idaction_url` | `linkRow.ActionURL`（URL/下载/外链/站内搜等） | `Action::record()` + `TableLogAction` lookup | 近似一致 |
| `search_cat` | `linkRow.SearchCat`（空串会落 NULL） | Actions 插件站内搜维度写入（同名列） | Default diff（NULL vs ''） |
| `search_count` | `linkRow.SearchCount`（可 NULL） | Actions 插件写入（通常无则 -1/0，依实现） | Default diff |
| `time_spent_ref_action` | 由 Redis visit state 计算，cap=1800s（`VisitStateStore.Update()`） | `Visit::getTimeSpentReferrerAction()`，cap=visitStandardLength（`.tmp/matomo/core/Tracker/Visit.php`）并由 `Actions/Columns/TimeSpentRefAction.php`写入 action 行 | **Calc diff（上限不同）** |
| `idaction_product_cat` | `linkRow.ProductCat` | Ecommerce/ActionDimensions/lookup 写入 | 近似一致 |
| `idaction_product_cat2` | `linkRow.ProductCat2` | 同上 | 近似一致 |
| `idaction_product_cat3` | `linkRow.ProductCat3` | 同上 | 近似一致 |
| `idaction_product_cat4` | `linkRow.ProductCat4` | 同上 | 近似一致 |
| `idaction_product_cat5` | `linkRow.ProductCat5` | 同上 | 近似一致 |
| `idaction_product_name` | `linkRow.ProductName` | 同上 | 近似一致 |
| `product_price` | `linkRow.ProductPrice` | 同上（decimal 格式处理在 PHP） | 近似一致 |
| `idaction_product_sku` | `linkRow.ProductSKU` | 同上 | 近似一致 |
| `idaction_event_action` | `linkRow.EventAct` | Events/Actions 维度系统写入 | 近似一致 |
| `idaction_event_category` | `linkRow.EventCat` | Events/Actions 维度系统写入 | 近似一致 |
| `idaction_content_interaction` | `linkRow.ContentInteraction` | Contents 插件写入（`.tmp/matomo/plugins/Contents/Columns/ContentInteraction.php`） | 近似一致 |
| `idaction_content_name` | `linkRow.ContentName` | Contents 插件写入（`.tmp/matomo/plugins/Contents/Columns/ContentName.php`，且 `c_n` 为空会报错） | **校验 diff** |
| `idaction_content_piece` | `linkRow.ContentPiece` | Contents 插件写入（ContentPiece.php） | 近似一致 |
| `idaction_content_target` | `linkRow.ContentTarget` | Contents 插件写入（ContentTarget.php） | 近似一致 |
| `time_dom_completion` | `linkRow.TimeDOMCompletion`（可 NULL） | PagePerformance 插件（仅 pageview；负值异常；超上限丢弃）（`.tmp/matomo/plugins/PagePerformance/Columns/*`） | **校验/条件 diff（关键）** |
| `time_dom_processing` | `linkRow.TimeDOMProcessing` | 同上 | 校验/条件 diff |
| `time_network` | `linkRow.TimeNetwork` | 同上 | 校验/条件 diff |
| `time_on_load` | `linkRow.TimeOnLoad` | 同上 | 校验/条件 diff |
| `time_server` | `linkRow.TimeServer` | 同上 | 校验/条件 diff |
| `time_transfer` | `linkRow.TimeTransfer` | 同上 | 校验/条件 diff |
| `time_spent` | **初始 NULL**；下一次 hit 通过 `updateLinkTimeSpent()` 回填上一条 | v5.5.2 中回填出现于 `CustomDimensionsRequestProcessor.recordLogs()`（`.tmp/matomo/plugins/CustomDimensions/Tracker/CustomDimensionsRequestProcessor.php`），并非所有站点都会触发 | Update 语义 diff |
| `custom_dimension_1` | `nilIfEmpty(linkRow.CustomDimension1)`（空串→NULL） | CustomDimensions 插件：按“已配置/启用/作用域”写入并截断 250（`.tmp/matomo/plugins/CustomDimensions/Tracker/CustomDimensionsRequestProcessor.php`） | **Calc/条件 diff（关键）** |
| `custom_dimension_2` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_3` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_4` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_5` | 同上 | 同上 | Calc/条件 diff |

---

### D) `matomo_log_visit`（Go：`log_visit`）

Go 写入点：`internal/starrocks/multitable.go::insertVisits()`（注意：二进制列 `idvisitor/config_id/location_ip` 使用 `UNHEX(?)` + hex 字符串）。

| 字段 | Go（来源/处理） | PHP（来源/处理） | 差异 |
|---|---|---|---|
| `idvisit` | Redis `INCR visit:id_counter`（`internal/cache/visitstate.go`） | MySQL `AUTO_INCREMENT`（`.tmp/matomo/core/Tracker/Model.php::createVisit()`） | Update 语义 diff |
| `idsite` | `visitRow.SiteID` | `Visit::checkSiteExists()` 校验（失败写 tracking_failure）（`.tmp/matomo/core/Tracker/Visit.php`） | 校验 diff |
| `visit_date` | `visitRow.VisitDate`（YYYY-MM-DD；StarRocks 扩展） | 原表无此列 | StarRocks 扩展 |
| `idvisitor` | `UNHEX(nilIfEmpty(visitRow.VisitorID))` | `Request::getVisitorId()` 选择 cid/_id/3rd cookie/userid 覆盖等（`.tmp/matomo/core/Tracker/Request.php`） | Calc diff（visitor 识别策略不同） |
| `visit_last_action_time` | `visitRow.LastActionTime`；ping 仅更新该值（`VisitStateStore.UpdatePing()`） | `Visit::handleExistingVisit()` 最后更新为 currentTimestamp（`.tmp/matomo/core/Tracker/Visit.php`） | 近似一致 |
| `config_id` | **当前写入 visitorID（见 multitable.go: configHex := nilIfEmpty(r.VisitorID)）** | `Settings::getConfigId()`（md5 raw 8 bytes，含 IP/插件/UA/salt 等；见 `.tmp/matomo/plugins/CoreHome/Tracker/VisitRequestProcessor.php` + `.tmp/matomo/core/Tracker/Settings.php`） | **Calc diff（关键 + Go 实现错误）** |
| `location_ip` | `IPToHexOrNil(visitRow.LocationIP)` → `UNHEX(?)` | `VisitRequestProcessor::processRequestParams()` 写入，后可被 `Tracker.setVisitorIp` 事件匿名化（`.tmp/matomo/plugins/CoreHome/Tracker/VisitRequestProcessor.php`） | 校验/策略 diff |
| `profilable` | `visitorID != "" ? 1 : 0`（`insertVisits()`） | `CoreHome/Columns/Profilable.php`：visitorId 非空则 1，且 once-true 不回退 | 近似一致 |
| `user_id` | `nilIfEmpty(visitRow.UserID)`（空串→NULL） | `Request::getForcedUserId()` + `enable_userid_overwrites_visitorid` 等策略（`.tmp/matomo/core/Tracker/Request.php`）并随 visitProperties 写入 | Calc/策略 diff |
| `visit_first_action_time` | `visitRow.FirstActionTime` | `Visit::handleNewVisit()` 生成并写入（`.tmp/matomo/core/Tracker/Visit.php`） | 一致 |
| `visit_goal_buyer` | Go 仅使用 0/1（ordered） | PHP 有 0/1/2/3（ordered / abandonedCart / orderedThenAbandonedCart）（`.tmp/matomo/plugins/CoreHome/Columns/VisitGoalBuyer.php`） | **Calc diff（口径不全）** |
| `visit_goal_converted` | `visitRow.GoalConverted`（0/1） | `CoreHome/Columns/VisitGoalConverted.php`：新访次 0，转化时置 1 | 近似一致 |
| `visitor_returning` | Redis visitor profile（`VisitorReturning`） | `CoreHome/Columns/VisitorReturning.php`：基于“是否已知访客/是否 returningCustomer” | Calc diff |
| `visitor_seconds_since_first` | `visitRow.VisitorSecondsFirst`（指针；可能 NULL） | `CoreHome/Columns/VisitorSecondsSinceFirst.php` | Update/计算 diff |
| `visitor_seconds_since_order` | `visitRow.VisitorSecondsOrder`（指针；可能 NULL） | `CoreHome/Columns/VisitorSecondsSinceOrder.php` | Update/计算 diff |
| `visitor_count_visits` | `visitRow.VisitorCountVisits` | `CoreHome/Columns/VisitsCount.php` | Update/计算 diff（存储介质不同） |
| `visit_entry_idaction_name` | `visitRow.EntryActionName`（可 NULL） | `Actions/Columns/EntryPageTitle.php`（只在可作为 entry/exit 的 action 时赋值） | Default/Calc diff |
| `visit_entry_idaction_url` | `visitRow.EntryActionURL`（可 NULL） | `Actions/Columns/EntryPageUrl.php`（false/NULL 处理不同） | Default/Calc diff |
| `visit_exit_idaction_name` | `visitRow.ExitActionName`（可 NULL） | `Actions/Columns/ExitPageTitle.php`（false→0） | Default diff（NULL vs 0） |
| `visit_exit_idaction_url` | `visitRow.ExitActionURL`（可 NULL） | `Actions/Columns/ExitPageUrl.php`（false→0） | Default diff（NULL vs 0） |
| `visit_total_actions` | `visitRow.TotalActions`（Go：每个非 ping hit +1，不区分类型；`VisitStateStore.Update()`） | `Actions/Columns/VisitTotalActions.php`（只对 page/outlink/download/search/event 计数） | **Calc diff（关键）** |
| `visit_total_interactions` | `visitRow.TotalInteractions`（当前 visitstate 未维护，通常为 0/NULL） | `Actions/Columns/VisitTotalInteractions.php`（pageview + site search） | **Missing（关键）** |
| `visit_total_searches` | `visitRow.TotalSearches`（仅 isSearch +1） | `Actions/Columns/VisitTotalSearches.php`（site search action +1） | Calc diff |
| `referer_keyword` | `nilIfEmpty(visitRow.RefererKeyword)`（空串→NULL） | Referrers 插件维度系统写入（入口 `.tmp/matomo/plugins/Referrers/Columns/Base.php`） | Default/Calc diff |
| `referer_name` | `nilIfEmpty(visitRow.RefererName)` | 同上 | Default/Calc diff |
| `referer_type` | `visitRow.RefererType`（指针） | Referrers 插件维度系统写入 | Calc diff |
| `referer_url` | `nilIfEmpty(visitRow.RefererURL)` | Referrers 插件维度系统写入 | Default/Calc diff |
| `location_browser_lang` | `nilIfEmpty(visitRow.LocationBrowserLang)`（Go 通常直接存 Accept-Language） | `UserLanguage/Columns/Language.php`：提取主语言 code（隐私） | **Calc diff（关键）** |
| `config_browser_engine` | `nilIfEmpty(visitRow.ConfigBrowserEngine)` | `DevicesDetection/Columns/BrowserEngine.php` | Default diff（空串策略） |
| `config_browser_name` | `nilIfEmpty(visitRow.ConfigBrowserName)` | `DevicesDetection/Columns/BrowserName.php` | Default diff |
| `config_browser_version` | `nilIfEmpty(visitRow.ConfigBrowserVersion)` | `DevicesDetection/Columns/BrowserVersion.php` | Default diff |
| `config_client_type` | `visitRow.ConfigClientType`（int） | `DevicesDetection/Columns/ClientType.php` | 近似一致 |
| `config_device_brand` | `nilIfEmpty(visitRow.ConfigDeviceBrand)` | `DevicesDetection/Columns/DeviceBrand.php` | Default diff |
| `config_device_model` | `nilIfEmpty(visitRow.ConfigDeviceModel)` | `DevicesDetection/Columns/DeviceModel.php` | Default diff |
| `config_device_type` | `visitRow.ConfigDeviceType`（int） | `DevicesDetection/Columns/DeviceType.php` | 近似一致 |
| `config_os` | `nilIfEmpty(visitRow.ConfigOS)` | `DevicesDetection/Columns/Os.php` | Default diff |
| `config_os_version` | `nilIfEmpty(visitRow.ConfigOSVersion)` | `DevicesDetection/Columns/OsVersion.php` | Default diff |
| `visit_total_events` | `visitRow.TotalEvents`（isEvent +1） | `Events/Columns/TotalEvents.php`（event action +1） | 近似一致 |
| `visitor_localtime` | `nilIfEmpty(visitRow.VisitorLocaltime)` | `VisitTime/Columns/LocalTime.php`：`Request::getLocalTime()` | Default diff |
| `visitor_seconds_since_last` | `visitRow.VisitorSecondsLast`（指针；可能 NULL） | `VisitorInterest/Columns/VisitorSecondsSinceLast.php` | Update/计算 diff |
| `config_resolution` | `nilIfEmpty(visitRow.Resolution)` | `Resolution/Columns/Resolution.php`（截断至 9） | Calc diff |
| `config_cookie` | `visitRow.ConfigCookie`（指针） | `DevicePlugins/Columns/PluginCookie.php`：取请求 `cookie` 参数 | 近似一致 |
| `config_flash` | `visitRow.ConfigFlash` | `DevicePlugins/Columns/PluginFlash.php` | 近似一致 |
| `config_java` | `visitRow.ConfigJava` | `DevicePlugins/Columns/PluginJava.php` | 近似一致 |
| `config_pdf` | `visitRow.ConfigPDF` | `DevicePlugins/Columns/PluginPdf.php` | 近似一致 |
| `config_quicktime` | `visitRow.ConfigQuickTime` | `DevicePlugins/Columns/PluginQuickTime.php` | 近似一致 |
| `config_realplayer` | `visitRow.ConfigRealPlayer` | `DevicePlugins/Columns/PluginRealPlayer.php` | 近似一致 |
| `config_silverlight` | `visitRow.ConfigSilverlight` | `DevicePlugins/Columns/PluginSilverlight.php` | 近似一致 |
| `config_windowsmedia` | `visitRow.ConfigWindowsMedia` | `DevicePlugins/Columns/PluginWindowsMedia.php` | 近似一致 |
| `visit_total_time` | `visitRow.TotalTime`（累加 time_spent_ref_action；cap=1800） | `CoreHome/Columns/VisitTotalTime.php`（`1 + now - first_action_time`；新访次默认 `default_time_one_page_visit`） | **Calc diff（关键）** |
| `location_city` | `nilIfEmpty(visitRow.LocationCity)` | UserCountry/GeoIP 插件维度系统写入 | Default/策略 diff |
| `location_country` | `nilIfEmpty(visitRow.LocationCountry)` | UserCountry/GeoIP 插件维度系统写入 | Default/策略 diff |
| `location_latitude` | `visitRow.LocationLatitude`（指针） | UserCountry/GeoIP 插件维度系统写入（可能需要 auth 才允许覆盖） | 校验/策略 diff |
| `location_longitude` | `visitRow.LocationLongitude`（指针） | 同上 | 校验/策略 diff |
| `location_region` | `nilIfEmpty(visitRow.LocationRegion)` | UserCountry/GeoIP 插件维度系统写入 | Default/策略 diff |
| `last_idlink_va` | `visitRow.LastIDLinkVA`（指针） | v5.5.2 中主要由 CustomDimensionsRequestProcessor 维护（且列可能由插件动态增删）（`.tmp/matomo/plugins/CustomDimensions/Tracker/CustomDimensionsRequestProcessor.php`） | Update 语义 diff |
| `ai_agent_name` | `nilIfEmpty(visitRow.AIAgentName)`（当前 Go 基本未赋值） | `AIAgents/Columns/AIAgentName.php`（且可能强制新访次） | **Missing（重要）** |
| `custom_dimension_1` | `nilIfEmpty(visitRow.CustomDimension1)` | CustomDimensions 插件：按站点配置/作用域写入并截断 250 | **Calc/条件 diff（关键）** |
| `custom_dimension_2` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_3` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_4` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_5` | 同上 | 同上 | Calc/条件 diff |

---

### E) `matomo_log_conversion`（Go：`log_conversion`）

Go 写入点：`internal/starrocks/conversion.go::insertConversions()`。

| 字段 | Go（来源/处理） | PHP（来源/处理） | 差异 |
|---|---|---|---|
| `idsite` | `ConversionRow.IDSite` | `GoalManager` 构造 conversion 数组（`.tmp/matomo/core/Tracker/GoalManager.php`） | 一致 |
| `conversion_date` | `ServerTime.Format("2006-01-02")`（StarRocks 扩展） | 原表无此列 | StarRocks 扩展 |
| `idvisit` | Redis visitID | MySQL visitID | Update 语义 diff |
| `idgoal` | Go：order=0/cart=-1/goal=idgoal | PHP 同语义（GoalManager） | 一致 |
| `buster` | Go：order 用 `fnv64a(orderID)%1e6`；目标多次转换多为 0 | PHP：allow_multiple 决定是否使用随机 buster（`.tmp/matomo/core/Tracker/GoalManager.php`） | Calc diff |
| `idvisitor` | `UNHEX(hex)` | BINARY(8) | 一致 |
| `server_time` | `ConversionRow.ServerTime` | `GoalManager` 使用 currentTimestamp/visit_last_action_time | 近似一致 |
| `idaction_url` | `ConversionRow.IDActionURL`（来自当前/最近 action） | `GoalManager` 从当前 action/visit 获取 | 近似一致 |
| `idlink_va` | `ConversionRow.IDLinkVA` | `GoalManager` 从当前 action 获取 | 近似一致 |
| `idorder` | `ConversionRow.IDOrder`（ec_id） | `ec_id` | 一致 |
| `items` | `ConversionRow.Items` | `GoalManager` 解析 | 近似一致 |
| `url` | `ConversionRow.URL` | `GoalManager` 填充 | 近似一致 |
| `revenue` | `ConversionRow.Revenue` | `GoalManager` 计算 | 近似一致 |
| `revenue_shipping` | `ConversionRow.RevenueShipping` | 同上 | 近似一致 |
| `revenue_subtotal` | `ConversionRow.RevenueSubtotal` | 同上 | 近似一致 |
| `revenue_tax` | `ConversionRow.RevenueTax` | 同上 | 近似一致 |
| `revenue_discount` | `ConversionRow.RevenueDiscount` | 同上 | 近似一致 |
| `pageviews_before` | `ConversionRow.PageviewsBefore`（Go 使用 pageview_position） | `Goals/Columns/PageviewsBefore.php`（visit_total_interactions - visit_total_searches；pageview +1） | **Calc diff（重要）** |
| `visitor_returning` | `ConversionRow.VisitorReturning` | `CoreHome/Columns/VisitorReturning.php::onAnyGoalConversion()` | Calc diff（上游差异传导） |
| `visitor_seconds_since_first` | `ConversionRow.VisitorSecondsFirst` | `CoreHome/Columns/VisitorSecondsSinceFirst.php::onAnyGoalConversion()` | Update/计算 diff |
| `visitor_seconds_since_order` | `ConversionRow.VisitorSecondsOrder` | `CoreHome/Columns/VisitorSecondsSinceOrder.php::onAnyGoalConversion()` | Update/计算 diff |
| `visitor_count_visits` | `ConversionRow.VisitorCountVisits` | `CoreHome/Columns/VisitsCount.php::onAnyGoalConversion()` | Update/计算 diff |
| `referer_keyword` | `nilIfEmpty()`（空串→NULL） | visit 维度系统复制到 conversion（`onAnyGoalConversion`） | Default/Calc diff |
| `referer_name` | `nilIfEmpty()` | 同上 | Default/Calc diff |
| `referer_type` | int | 同上 | Calc diff |
| `config_browser_name` | `nilIfEmpty()` | visit 维度系统复制 | Default diff |
| `config_client_type` | int | visit 维度系统复制 | 近似一致 |
| `config_device_brand` | `nilIfEmpty()` | visit 维度系统复制 | Default diff |
| `config_device_model` | `nilIfEmpty()` | visit 维度系统复制 | Default diff |
| `config_device_type` | int | visit 维度系统复制 | 近似一致 |
| `location_city` | `nilIfEmpty()` | visit 维度系统复制 | Default/策略 diff |
| `location_country` | `nilIfEmpty()` | visit 维度系统复制 | Default/策略 diff |
| `location_latitude` | float | visit 维度系统复制 | 校验/策略 diff |
| `location_longitude` | float | visit 维度系统复制 | 校验/策略 diff |
| `location_region` | `nilIfEmpty()` | visit 维度系统复制 | Default/策略 diff |
| `custom_dimension_1` | `nilIfEmpty()` | CustomDimensions 插件 `onAnyGoalConversion`（读取 visit 列） | Calc/条件 diff |
| `custom_dimension_2` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_3` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_4` | 同上 | 同上 | Calc/条件 diff |
| `custom_dimension_5` | 同上 | 同上 | Calc/条件 diff |

---

### F) `matomo_log_conversion_item`（Go：`log_conversion_item`）

Go 写入点：`internal/starrocks/conversion.go::insertConversionItems()`。

| 字段 | Go（来源/处理） | PHP（来源/处理） | 差异 |
|---|---|---|---|
| `idsite` | `ConversionItemRow.IDSite` | `GoalManager::getItemRowEnriched()`（`.tmp/matomo/core/Tracker/GoalManager.php`） | 一致 |
| `item_date` | `ServerTime.Format("2006-01-02")`（StarRocks 扩展） | 原表无此列 | StarRocks 扩展 |
| `idvisitor` | `UNHEX(hex)` | BINARY(8) | 一致 |
| `server_time` | `ConversionItemRow.ServerTime` | 同上 | 近似一致 |
| `idvisit` | Redis visitID | MySQL visitID | Update 语义 diff |
| `idorder` | `ConversionItemRow.IDOrder` | `ec_id`；购物车为 0（GoalManager 注释） | 近似一致 |
| `idaction_sku` | `ConversionItemRow.IDActionSKU`（NOT NULL） | `TableLogAction` lookup（GoalManager） | 近似一致 |
| `idaction_name` | nil→0（`int64PtrToInt`） | lookup 后 cast int | 近似一致 |
| `idaction_category` | nil→0 | 同上 | 近似一致 |
| `idaction_category2` | nil→0 | 同上 | 近似一致 |
| `idaction_category3` | nil→0 | 同上 | 近似一致 |
| `idaction_category4` | nil→0 | 同上 | 近似一致 |
| `idaction_category5` | nil→0 | 同上 | 近似一致 |
| `price` | `ConversionItemRow.Price` | `forceDotAsSeparatorForDecimalPoint` 后写入 | 近似一致 |
| `quantity` | `ConversionItemRow.Quantity` | 解析后写入 | 近似一致 |
| `deleted` | `ConversionItemRow.Deleted`（当前 Go 通常为 0） | PHP 支持购物车更新时对 item 标记 deleted（GoalManager） | Missing |

---

## 3. 高优先级差异总结（影响从大到小）
1. **`log_visit.config_id`（关键 + Go 实现错误）**：Go 当前实际落表写 visitorID；PHP 用 Settings::getConfigId()（md5 raw 8 bytes）且用于访客识别。
2. **`log_link_visit_action.idpageview`（关键缺失）**：Go 固定 NULL；PHP 来自 `pv_id`。
3. **`log_action.hash`（关键口径不一致）**：Go FNV-1a 64 vs PHP CRC32。
4. **`matomo_tracking_failure` 缺失（可观测性缺口）**：Go 没有对应落表。
5. **visit/action 计数与时长口径差异**：`visit_total_actions` / `visit_total_interactions` / `visit_total_time` 等。
6. **CustomDimensions 处理差异**：PHP 按站点配置与作用域写入且截断；Go 固定 1..5 透传。
7. **PagePerformance 校验差异**：PHP 仅 pageview 且做负值/上限校验；Go 直接写。

---

## 4. 备注：如何用本报告定位到代码
- Go：主要看 `internal/starrocks/multitable.go`（insertVisits/insertLinks/updateLinkTimeSpent）与 `internal/starrocks/conversion.go`。
- PHP：主要看 `.tmp/matomo/core/Tracker/Visit.php`、`.tmp/matomo/core/Tracker/Model.php`、`.tmp/matomo/plugins/*/Columns/*.php`、`.tmp/matomo/core/Tracker/GoalManager.php`、`.tmp/matomo/core/Tracker/Failures.php`。

---

## 5. （可选）最小修复清单 + 验证建议（可落地）

### 5.1 最小修复清单（按优先级）
1. **修复 `log_visit.config_id` 落表错误**
   - **现状**：`internal/starrocks/multitable.go::insertVisits()` 把 `config_id` 的 hex 写成了 `visitorID`（`configHex := nilIfEmpty(r.VisitorID)`）。
   - **建议**：
     - 在 `visitRow` 增加 `ConfigID string` 字段；
     - 在 `buildVisitRowFromState()` 把 `state.ConfigID` 赋给 `visitRow.ConfigID`（`internal/cache/visitstate.go` 的 `VisitState` 已有 `ConfigID`）；
     - `insertVisits()` 改为 `configHex := nilIfEmpty(r.ConfigID)`。
   - **对齐目标**：PHP 的 config_id 语义来自 `Settings::getConfigId()`（`.tmp/matomo/core/Tracker/Settings.php`），Go 侧目前 `visitManager.generateConfigID()` 生成 16-hex（8 bytes）已符合列宽，但落表时没用到。

2. **补齐 `log_link_visit_action.idpageview`**
   - **现状**：`internal/starrocks/multitable.go::insertLinks()` 固定写 `nil`。
   - **建议**：把请求参数 `pv_id`（取前 6 个字符）贯穿到 `model.Event` → `linkRow` → `insertLinks()`，写入 `idpageview`。
   - **对齐目标**：PHP `plugins/Actions/Columns/IdPageview.php`。

3. **对齐 `visit_total_time` 口径（如你要求严格对齐）**
   - **现状**：Go 累加每次 hit 的 time_spent_ref_action；PHP 为 `1 + now - visit_first_action_time`，且新访次默认值由 `default_time_one_page_visit` 配置决定（`.tmp/matomo/plugins/CoreHome/Columns/VisitTotalTime.php`）。
   - **建议**：在 visit 更新时按 PHP 公式计算并覆盖写入（注意：这会改变统计口径，需迁移/回填策略）。

4. **对齐 `visit_total_actions` / `visit_total_interactions`**
   - **现状**：Go `visit_total_actions` 对所有非 ping hit +1；`visit_total_interactions` 未维护；PHP 有清晰口径（`.tmp/matomo/plugins/Actions/Columns/VisitTotalActions.php`、`VisitTotalInteractions.php`）。
   - **建议**：
     - 在 Go `VisitStateStore.Update()` 入参中增加 `isDownload/isOutlink` 等标记（或传 actionType）。
     - 按 PHP 规则更新 `TotalActions/TotalInteractions`，并用 `visit_total_interactions` 驱动 `pageview_position` 与 `pageviews_before`。
5. **实现 `matomo_tracking_failure`（如你需要“可查询审计”）**
   - **建议**：新增 StarRocks 表（对齐 `.tmp/matomo/core/Db/Schema/Mysql.php` 的 tracking_failure 结构）并在 Go 的站点校验失败/认证失败处写入（可复用现有 dead-letter/错误链路）。
6. **CustomDimensions 与 PagePerformance 的严格对齐（可选，工作量较大）**
   - **CustomDimensions**：按站点配置决定哪些 `dimensionN` 生效、区分 visit/action scope、截断 250（`.tmp/matomo/plugins/CustomDimensions/Tracker/CustomDimensionsRequestProcessor.php`）。
   - **PagePerformance**：仅 pageview 写入；负值拒绝；-1 不写；超过 16777215 丢弃（`.tmp/matomo/plugins/PagePerformance/Columns/*`）。
### 5.2 验证建议（可复制）
1. **最小验证集（单请求）**：准备 1 组 pageview + 1 组 event + 1 组 site search + 1 组 ecommerce order（含 `ec_items`）请求参数，分别打到 Go Receiver 与 PHP Matomo（同一组请求参数）。
2. **校验 SQL（字段级）**：对同一 `idvisitor`/`idvisit` 查询两端数据库：
   - `log_visit`：重点比对 `config_id / visit_total_time / visit_total_actions / visit_total_interactions / referer_* / location_browser_lang`。
   - `log_link_visit_action`：重点比对 `idpageview / pageview_position / time_spent_ref_action / time_* / custom_dimension_*`。
   - `log_conversion`：重点比对 `buster / pageviews_before / idaction_url / idlink_va`。
3. **回归场景（多请求）**：同一访客 2 次 visit（间隔 >30min）+ 1 次跨天（若启用 midnight 规则），验证 `visitor_seconds_since_*` 与 returning 口径。
