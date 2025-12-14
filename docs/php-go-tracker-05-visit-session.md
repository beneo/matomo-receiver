# php-go-tracker-05 — Visit/Session 管理对比

比较 PHP 访客识别、会话更新逻辑与 Go 的 VisitState/VisitManager 实现。

## 会话创建与续期
- **PHP**：`Tracker/Visit.php` 依据 cookie/idvisitor 识别访客，判断 30 分钟超时、新访、强制 new_visit，更新 visit_last_action_time，记录 visit 入口/出口、返回访客计数。
- **Go**：`internal/cache/visitstate.go` + `VisitManager`（可选启用）。支持 new_visit 参数、30 分钟默认超时、返回访客计数（VisitorProfileStore），记录 entry/exit/last_action_time。
- **差异**：Go 未读写 Matomo cookies，仅依赖 `_id/cid`；未有“访客未找到则 abort”的逻辑，默认创建新访。

## 访客识别/历史
- **PHP**：访客表/日志结合 cookie，填充 visitor_returning、visitor_count_visits、visitor_seconds_since_first/last/order。  
- **Go**：`VisitorProfileStore`（Redis）存 first/last visit & last order；VisitState 计算返回访客与 seconds_since_*。  
- **差异**：Go 缺持久化到 DB 的 visitor 表，全部在 Redis；访客画像错误不阻塞写入（PHP 抛异常）。

## Entry/Exit Actions
- **PHP**：第一次动作设 entry，后续每动作更新 exit；写入 log_visit 的 entry/exit idaction。  
- **Go**：VisitState 跟踪 Entry/Exit（visitstate.go:286-308）；sink_adapter 写入 visit 表，multitable 仍写 nil。  
- **建议**：在 multitable insert 时使用 state.Entry/Exit 写入，保持与 sink_adapter 一致。

## Time Spent 计算
- **PHP**：当前请求时间 - visit_last_action_time，0 下限，1800 上限；写入 visitProperties.time_spent_ref_action，并在 log_link_visit_action/time_spent_ref_action 中落地；下一动作更新上一条 time_spent。  
- **Go**：VisitState.Update 计算 timeSpent（0~1800），写入当前 link 的 time_spent_ref_action；缺少“回写上一条 time_spent”的 UPDATE。

## UTM/Referrer/Resolution/IP 等首次捕获
- **PHP**：首次动作捕获 UTM/referrer/resolution/ip/ua，并存入 visit。  
- **Go**：`VisitStateStore.SetInitialFields` 在新访时设置 UTM、referrer、resolution、client_ip、browser_lang；device/geo/referrer enrichment 由 tracker.enrichRequest 完成。行为一致。

## Session Cookie 与 profilable
- **PHP**：设置 first-party/third-party cookie；profilable 基于 cookie 存在。  
- **Go**：profilable 在写入时简单用 visitor_id 非空判断；不设置 cookie。可考虑解析/生成 `mtm_consent`/`_pk_id` 等 cookie，提升一致性。

## 安全与排除
- **PHP**：bot/exclusion 在 Tracker 层，可能拒绝 visit。  
- **Go**：`ExclusionChecker`（可选）在 tracker 层；VisitManager 不处理排除逻辑。行为近似。

## 建议汇总
1. **补 cookie 支持**：解析 `_pk_id/_pk_ses`，在缺少 `_id` 时生成 visitorID，提升访客连贯性。
2. **同步 entry/exit 写入**：在 multitable insert 中使用 VisitState 的 entry/exit。
3. **回写 time_spent**：增加"下一动作更新上一条 link 的 time_spent"的批量更新逻辑。
4. **访客画像可选持久化**：如需更强一致性，可将 VisitorProfile 写 StarRocks/DB 以便查询校正。
5. **错误策略**：参考 PHP，访客画像失败可记录日志但不影响主链路；当前行为已一致。

## 字段/参数映射详表

| PHP 字段/方法 | Go 对应 | 数据类型 | 是否对齐 | 备注 |
|-------------|---------|---------|---------|------|
| **log_visit表核心字段** ||||
| `idvisit` | `Visit.IDVisit` | `int64` | ✅ | Redis自增计数器 |
| `visitor_id` | `Visit.VisitorID` | `string(16 hex)` | ✅ | 16字符hex |
| `visit_first_action_time` | `Visit.FirstActionTime` | `time.Time` | ✅ | 首次动作时间 |
| `visit_last_action_time` | `Visit.LastActionTime` | `time.Time` | ✅ | 最后动作时间 |
| `visit_total_actions` | `Visit.TotalActions` | `int` | ✅ | 动作总数 |
| `visit_total_time` | `Visit.TotalTime` | `int` | ✅ | 访问时长（秒） |
| `visit_total_events` | `Visit.TotalEvents` | `int` | ✅ | 事件总数 |
| `visit_entry_idaction_url` | `Visit.EntryActionURL` | `*int64` | ✅ | 入口URL ID |
| `visit_entry_idaction_name` | `Visit.EntryActionName` | `*int64` | ✅ | 入口标题ID |
| `visit_exit_idaction_url` | `Visit.ExitActionURL` | `*int64` | ✅ | 出口URL ID |
| `visit_exit_idaction_name` | `Visit.ExitActionName` | `*int64` | ✅ | 出口标题ID |
| `visitor_returning` | `Visit.VisitorReturning` | `int` | ✅ | 0=新,1=回访 |
| `visitor_count_visits` | `Visit.VisitorCountVisits` | `int` | ✅ | 访问次数 |
| `visitor_seconds_since_first` | 计算字段 | `int` | ✅ | 距首次访问秒数 |
| `visitor_seconds_since_last` | 计算字段 | `int` | ✅ | 距上次访问秒数 |
| `visitor_seconds_since_order` | 计算字段 | `int` | ✅ | 距上次订单秒数 |
| **VisitState（Redis缓存）** ||||
| `last_action_url_ref` | `VisitState.LastActionURLRef` | `*int64` | ✅ | 上一动作URL |
| `last_action_name_ref` | `VisitState.LastActionNameRef` | `*int64` | ✅ | 上一动作标题 |
| `utm_source/medium/campaign/content/term` | `VisitState.UTM*` | `string` | ✅ | UTM参数（首次捕获） |
| `referer_type/name/url/keyword` | `VisitState.Referer*` | `int/string` | ✅ | 来源信息（首次捕获） |
| `resolution` | `VisitState.Resolution` | `string` | ✅ | 屏幕分辨率 |
| `config_id` | `VisitState.ConfigID` | `string` | ✅ | 浏览器指纹 |
| `visitor_localtime` | `VisitState.VisitorLocaltime` | `string` | ✅ | 访客本地时间 |
| **VisitorProfile（Redis）** ||||
| PHP无对应（数据在log_visit） | `VisitorProfile.FirstVisit` | `time.Time` | ⚠️ | Go独立存储 |
| PHP无对应 | `VisitorProfile.LastVisit` | `time.Time` | ⚠️ | Go独立存储 |
| PHP无对应 | `VisitorProfile.LastOrder` | `*time.Time` | ⚠️ | Go独立存储 |
| PHP无对应 | `VisitorProfile.TotalVisits` | `int` | ⚠️ | Go独立存储 |
| **Cookie（PHP专有）** ||||
| `_pk_id` cookie | 无 | `string` | ❌ | Go不读写cookie |
| `_pk_ses` cookie | 无 | `string` | ❌ | Go不读写cookie |
| `mtm_consent` cookie | 无 | `string` | ❌ | Go不读写cookie |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Integration/Tracker/VisitTest.php` - Visit创建与更新
  - `tests/PHPUnit/System/OneVisitorTwoVisitsTest.php` - 多次访问场景
  - `tests/PHPUnit/System/TrackerTest.php` - 完整会话追踪
- **覆盖范围**：单元、集成、系统测试
- **关键测试场景**：
  - 新访客创建
  - 访客识别（cookie）
  - 30分钟超时判定
  - new_visit强制新访
  - entry/exit action设置
  - time_spent计算
  - 返回访客计数

### Go 测试
- **测试文件**：
  - `internal/tracker/visit_test.go` - Visit管理测试（~440行）
  - `internal/cache/visitstate.go`相关测试（可能在其他文件）
- **覆盖范围**：单元测试为主
- **关键测试场景**：
  - NoopVisitManager行为
  - ConfigID生成（浏览器指纹）
  - Visit基础创建（可能）
- **测试工具**：标准库testing

### 测试差距
- ❌ **缺失**：完整的VisitState CRUD测试（GetOrCreate、Update、Timeout）
- ❌ **缺失**：Cookie解析测试（Go未实现）
- ❌ **缺失**：多次访问会话识别测试
- ❌ **缺失**：30分钟超时与强制new_visit测试
- ❌ **缺失**：entry/exit action完整链路测试
- ⚠️ **部分覆盖**：ConfigID生成测试（仅基础测试）
- **优先级**：高 - 增加VisitState完整测试；高 - 多访问场景测试；中 - Cookie测试（如实现）
