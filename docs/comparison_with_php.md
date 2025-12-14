# Go 实现 vs Matomo PHP（核心 Tracker）对齐报告

对比基于 `.tmp/matomo/core/Tracker*.php` 与 Go 端当前实现（`internal/handler`, `internal/cache`, `internal/starrocks`）。聚焦全量 Matomo Tracking API 兼容及 StarRocks 写入。

更细粒度的 **逐表/逐字段差异矩阵** 见：`docs/field_diff_report.md`（包括 `log_visit/log_link_visit_action/log_action/log_conversion/log_conversion_item/tracking_failure`）。

## PHP 文件 → Go 模块映射表

| PHP 文件 | Go 文件 | 状态 | 说明 |
|----------|---------|------|------|
| `matomo.php` / `piwik.php` | `cmd/server/main.go` | 已存在 | 应用入口、HTTP 服务 |
| — | `internal/bootstrap/` | 待实现 | 配置/日志/metrics/trace 依赖装配 |
| `core/Tracker.php` | `internal/tracker/tracker.go` | ✅ Phase 1 | 主调度器，CORS 预检，请求处理 |
| `core/Tracker/Request.php` | `internal/tracker/request.go` | ✅ Phase 2 | 参数解析、严格验证、新参数支持 |
| `core/Tracker/Visit*.php` | `internal/tracker/visit.go` | ✅ Phase 5 | 访客判定、time_spent、entry/exit、ping |
| `core/Tracker/VisitProperties.php` | `internal/tracker/domain/visit.go` | ✅ Phase 1 | 访问状态领域模型 |
| `core/Tracker/Action*.php` | `internal/tracker/action.go` | ✅ Phase 6 | action 去重、ID 分配、字典缓存 |
| — | `internal/tracker/domain/action.go` | ✅ Phase 1 | Action 领域模型 |
| `core/Tracker/Response.php` | `internal/tracker/response.go` | ✅ Phase 1 | CORS 头、Cache-Control、响应策略 |
| `plugins/BulkTracking/*` | `internal/tracker/bulk.go` | ✅ Phase 3 | bulk payload 解析、部分失败容错 |
| `core/Tracker/Cache.php` | `internal/tracker/sitecache.go`, `internal/cache/sitecache.go` | ✅ Phase 4 | 站点/option/goal 缓存 |
| `core/Tracker/VisitExcluded.php` | `internal/tracker/exclusion.go` | ✅ Phase 4 | Bot/IP/UA 排除规则 |
| `core/Tracker/GoalManager.php` | `internal/tracker/goal.go` | ✅ Phase 8 | 目标自动匹配 |
| — | `internal/tracker/domain/conversion.go` | ✅ Phase 8 | 转化领域模型 |
| — | `internal/tracker/auth.go` | ✅ Phase 7 | Authenticator 完整实现 (token 验证, 权限检查) |
| — | `internal/tracker/interfaces.go` | ✅ Phase 1 | 所有 tracker 接口定义 |
| — | `internal/tracker/dto/request.go` | ✅ Phase 1 | 原始请求 DTO |
| — | `internal/tracker/dto/response.go` | ✅ Phase 1 | 响应 DTO |
| — | `internal/tracker/dto/bulk.go` | ✅ Phase 1 | Bulk 请求 DTO |
| — | `internal/tracker/domain/event.go` | ✅ Phase 1 | 扩展事件领域模型 |
| — | `internal/handler/adapter.go` | ✅ Phase 1 | Hertz -> Tracker 适配器 |
| — | `internal/cache/visitstate.go` | 已存在 | Redis 访问状态存储 |
| — | `internal/cache/actioncache.go` | 已存在 | Redis Action ID 缓存 |
| — | `internal/starrocks/multitable.go` | 已存在 | 多表写入 |
| — | `internal/starrocks/conversion.go` | 已存在 | 转化写入 |
| — | `internal/starrocks/sink_adapter.go` | ✅ Phase 9 | tracker.Sink 适配器 |

### 迁移阶段状态

- **Phase 1 (✅ 已完成)**: 包骨架 + 接口 + 领域模型 + 响应构建器 + Hertz 适配器
- **Phase 2 (✅ 已完成)**: 请求解析迁移 (`pv_id`, `ping`, `pf_*`, `c_*`, `_ref/_rcn/_rck`, 自定义维度等新参数)
  - 严格验证: `idsite` 正整数、`rec=1` 必须、visitor ID 16-hex 格式、`idgoal` 整数格式
- **Phase 3 (✅ 已完成)**: Bulk 追踪 PHP 兼容
  - 专用 `bulk.go` 处理器
  - Bulk 级别 `token_auth` 传播
  - 部分失败容错 (跳过无效请求)
  - `send_image` 多级覆盖 (默认 < bulk < request)
- **Phase 4 (✅ 已完成)**: 站点缓存 + 排除规则
  - `internal/cache/sitecache.go` - Redis 站点配置缓存
  - `internal/tracker/sitecache.go` - SiteCache 接口实现
  - `internal/tracker/exclusion.go` - 排除检查器 (IP/UA/Bot)
  - IP 排除: 精确匹配、CIDR、通配符
  - UA 排除: 子字符串匹配 (大小写不敏感)
  - Bot 检测: 70+ 已知 bot 模式
- **Phase 5 (✅ 已完成)**: 访问管理完善
  - `internal/tracker/visit.go` - VisitManager 完整实现
  - `internal/cache/visitorcount.go` - 访客计数存储 (visitor_returning, visitor_count_visits)
  - 支持 ping 心跳请求 (不增加 action 计数)
  - Entry/Exit action 追踪
  - ConfigID 浏览器指纹生成
  - 访问状态缓存扩展 (entry/exit, visitor recognition)
  - 特性开关: `ENABLE_VISIT_MANAGER=true`
- **Phase 6 (✅ 已完成)**: Action 管理完善
  - `internal/tracker/action.go` - ActionManager 完整实现
  - 支持 10+ action 类型 (URL, Title, Event, Outlink, Download, Search, Content)
  - Redis 字典缓存 (GetOrCreate 模式)
  - Action 去重器 (批量请求内去重)
  - 字符串截断 (URL 4096, Name 1024)
  - 特性开关: `ENABLE_ACTION_MANAGER=true`
- **Phase 7 (✅ 已完成)**: token_auth 认证
  - `internal/tracker/auth.go` - Authenticator 完整实现
  - `internal/cache/tokenauthcache.go` - Token 缓存
  - 支持 32-hex 格式 token 验证
  - Super User token 支持
  - 权限级别: None, View, Write, Admin, SuperUser
  - IP/Time/VisitorID 覆盖权限检查
  - AuthValidator 请求验证器
  - 特性开关: `ENABLE_AUTH=true`
- **Phase 8 (✅ 已完成)**: 转化和目标
  - `internal/tracker/goal.go` - GoalManager 完整实现
  - `internal/tracker/domain/conversion.go` - Conversion/ConversionItem 领域模型
  - 支持显式目标 (idgoal 参数)
  - 自动目标匹配 (URL/Title/Event/Outlink/Download 模式)
  - 模式类型: contains, exact, regex
  - 大小写敏感/不敏感匹配
  - 电商支持: 订单 (GoalIDOrder=0), 购物车 (GoalIDCart=-1)
  - ec_items JSON 解析 (SKU, Name, Category 1-5, Price, Quantity)
  - 多转化控制 (AllowMultiple 配置)
  - 特性开关: `ENABLE_GOALS=true`
- **Phase 9 (✅ 已完成)**: Schema 更新
  - `deploy/starrocks_schema.sql` - 补齐缺失字段
  - log_visit: 添加 entry/exit action IDs, config_id
  - log_link_visit_action: 添加 idpageview（注意：当前写入链路可能仍为 NULL，详见 `docs/field_diff_report.md`）
  - log_conversion: 添加 idaction_url, referer_*, visitor_* 等字段（以 schema 为准）
  - `internal/starrocks/sink_adapter.go` - 新 tracker.Sink 适配器
  - 支持 domain.Event 和 domain.Conversion 模型写入
- **Phase 10 (✅ 已完成)**: 清理和文档 - 移除旧 handler 实现和特性开关

---

## 2024-12-10 深度代码审查发现 (Deep Code Review Findings)

基于对 Go 代码与 `.tmp/matomo/core/*` 源码的逐行比对，确认以下核心差异点与缺失项：

### 1. 访客识别与归因 (Visitor Recognition)

- **差异点**：当前 StarRocks 落表 `log_visit.config_id` 在 `internal/starrocks/multitable.go::insertVisits()` 中仍使用 `visitorID` 作为 fallback（与 PHP `Settings::getConfigId()` 不一致），需要以 `docs/field_diff_report.md` 为准。

- **✅ 已修复 (2024-12-10)**：**启发式归因 (Heuristic Attribution)**。
  - Go (`visit.go`, `cache/heuristicattr.go`): 新增启发式访客归因功能
  - 当 Cookie 丢失时，基于 `config_id` + IP 在 30 分钟时间窗口内查找匹配访客
  - 使用 Redis 缓存存储访客指纹，支持高效查找和合并
  - 配置: `ENABLE_HEURISTIC_ATTR=true` (默认关闭，需要显式启用)
  - PHP 对比: 行为与 `Visit.php::findRecentVisit()` 逻辑一致

### 2. Cookie 管理 (Cookies)

- **缺失 (Missing)** (P2)：**服务端 Cookie 设置**。
  - PHP (`Tracker.php`, `Visit.php`): 显式调用 `setThirdPartyCookie` 设置 `Set-Cookie` 响应头 (支持 `use_third_party_id_cookie`)。
  - Go (`response.go`): 无任何 Cookie 设置逻辑。这是一个 Stateless Receiver 设计，完全依赖客户端 (JS) 维护 Cookie。如果业务依赖 Tracker 域名的作为 3rd Party Cookie 桥梁，此功能在 Go 端缺失。

### 3. 时间与回溯校验 (Timestamp & Backdating)

- **一致点**：`request.go` 现已正确解析 `cdo` (Clock Delta, 客户端时间偏差) 和 `cdt` (自定义时间)。
- **✅ 已修复 (2024-12-10)**：**鉴权约束已对齐 PHP**。
  - `tracker.go:handleSingle()` 现调用 `AuthValidator.ValidateRequest()` (line 274/281)
  - 超过 `BACKTRACK_WINDOW_HOURS` (默认 4h) 的回溯时间需要 token_auth
  - 未来时间 (>5分钟) 需要认证
  - 配置: `REQUIRE_AUTH_FOR_TIME=true` (默认启用)

- **差异 (Difference)** (P3)：**有效窗口检查**。
  - PHP: 检查时间是否在"过去10年"到"未来"之间。
  - Go: 仅检查回溯窗口和未来容忍度，无"过去10年"硬限制。

### 4. 敏感参数覆盖保护 (Parameter Protection)

- **✅ 已修复 (2024-12-10)**：**`cip` 伪造已阻止**。
  - `request.go` 设置 `HasClientIPOverride=true` 标记 cip 参数使用
  - `tracker.go:handleSingle()` 调用 `AuthValidator.ValidateRequest()` 检查权限
  - 未认证请求使用 cip 参数将返回错误: "IP override requires authentication with admin rights"
  - 配置: `REQUIRE_AUTH_FOR_IP=true` (默认启用)

### 5. 排除规则 (Exclusions)

- **一致点**：IP、CIDR、User-Agent、Bot 排除均已完美对齐 PHP 逻辑。

- **✅ 已修复 (2024-12-10)**：**通用参数排除 (Generic Parameter Exclusion)**。
  - Go (`exclusion.go`): 新增 `NewExclusionCheckerWithParams()` 支持参数排除规则
  - 支持 `urlref=@google` (前缀匹配)、`url=/regex/` (正则匹配)、`url=exact` (精确匹配)
  - 当前支持 referer URL (`urlref`) 和 action URL (`url`) 排除
  - Note: 完整 Matomo 兼容性需要 raw query 参数访问（待未来版本实现）

### 6. 字符集处理 (Charset)

- **缺失 (Missing)** (P3): **4-byte UTF-8 清洗**。
  - PHP: 对于不支持 utf8mb4 的 DB，会替换 4字节 emoji 为 。
  - Go: 直接透传。假设下游 StarRocks 均支持 utf8mb4。

## 入口 require 链路核对 (matomo.php / piwik.php)

- core/bootstrap.php：Go 在 `cmd/server/main.go` 做日志/metrics/Redis/StarRocks 初始化，但没有 Matomo 式插件加载、时区/配置文件装配或安装检查。
- core/Request/AuthenticationToken.php：✅ `internal/tracker/auth.go` 已实现，`main.go` 根据 `ENABLE_AUTH=true` 注入 Authenticator。
- core/Plugin/*：未实现 Matomo 插件框架/控制器；采集路由直接调用 tracker。
- core/Exception/NotYetInstalledException.php：无安装检测/提示页面，StarRocks 失败直接 fatal。
- core/Common.php / core/Piwik.php：未迁移全局助手/常量，输入清洗和调试开关分散。
- core/IP.php：✅ `internal/tracker/ip.go` 已串联到 `tracker.go:handleSingle()` (line 242-243)，支持可信代理和 IP 匿名化。
- core/UrlHelper.php / core/Url.php：✅ `internal/tracker/url.go` 已串联到 `tracker.go:handleSingle()` (line 252-257)，URL/Referer 规范化生效。
- core/SettingsPiwik.php / SettingsServer.php：未读取 Matomo option/config，配置仅来自 env，未设置 tracker 请求标记。
- core/Tracker.php / Tracker/Cache.php / Tracker/Request.php：✅ 功能在 tracker 包中重写，模块可通过特性开关注入；send_image 默认 false。
- core/Cookie.php：Go 不设置任何 Cookie/opt-out/ignore-cookie（设计决定：Stateless Receiver）。
- core/API/CORSHandler.php：已在 `tracker/response.go` 覆盖 CORS，但 Origin 固定为 *，未按请求回显。

## 运行时装配状态（cmd/server/main.go）

**✅ 已修复 (2024-12-10)**：`main.go` 现根据特性开关注入所有模块：

```go
// 特性开关 (环境变量)
ENABLE_EXCLUSIONS=true      → ExclusionChecker
ENABLE_VISIT_MANAGER=true   → VisitManager
ENABLE_ACTION_MANAGER=true  → ActionManager
ENABLE_AUTH=true            → Authenticator
ENABLE_GOALS=true           → GoalManager

// 安全设置 (默认启用)
REQUIRE_AUTH_FOR_IP=true    → cip 参数需要 admin 权限
REQUIRE_AUTH_FOR_TIME=true  → 回溯时间需要认证
BACKTRACK_WINDOW_HOURS=4    → 免认证回溯窗口

// IP/URL 处理 (始终生效)
TRUSTED_PROXIES=...         → 可信代理列表
ENABLE_IP_ANONYMIZATION=... → IP 匿名化
URL_EXCLUDE_PARAMS=...      → URL 参数过滤
```

- **安全验证始终生效**：即使不开启 `ENABLE_AUTH`，`AuthValidator.ValidateRequest()` 仍会拒绝未认证的 cip/cdt 覆盖
- **IP/URL 处理始终生效**：IPProcessor 和 URLNormalizer 在每个请求中调用
- 默认配置下模块为 no-op，通过环境变量渐进启用

## StarRocks 表设计差异

### log_conversion 双写策略

PHP Matomo 的 `log_conversion` 表有两个唯一约束：
- PRIMARY KEY: `(idvisit, idgoal, buster)`
- UNIQUE KEY: `(idsite, idorder)`

由于 StarRocks PRIMARY KEY 表只能有一个主键，Go 实现采用**双写策略**：

| 表 | PRIMARY KEY | 用途 |
|---|------------|------|
| `log_conversion` | `(idvisit, idgoal, buster)` | 转化去重 |
| `log_conversion_unique` | `(idsite, idorder)` | 订单去重 |

详见 `docs/php-go-tracker-13-schema-mapping.md`。

## 附加缺失/简化功能（采集侧）

- 服务端 Cookie：Matomo PHP 会回写 `_pk_id/_pk_ses`；Go 不设置 Cookie，完全依赖客户端 JS（设计决定）。
- 设备识别：未接入 DeviceDetector/UA 解析，未输出 device_type/os/browser/model。
- GeoIP：未做 MaxMind GeoIP 查找；location_country/region/city 缺失。
- 插件/钩子：仅有轻量 HookManager，不支持 Matomo 标准插件事件。
- Campaign Attribution：仅提取 UTM/rcn/rck，未实现 "首次/最后来源" 归因模型与域名白名单校验。
- ✅ 可信代理/IP 匿名化：已串联 `ip.go` 处理；DoNotTrack/ignore-cookie 未实现。
- ✅ URL/Referer 归一：已串联 `url.go` 处理；Referer 类型/来源库未对齐 Matomo 内置分类。
- Custom Dimensions 定义：解析了 `dimension*` 参数，但未加载 `matomo_custom_dimensions` 定义（作用域/空值策略）。
- Tracking Failure：未实现 `matomo_tracking_failure` 落表；错误直接返回 4xx/5xx。
- Scheduled Archive：Matomo core:archive 任务不在采集服务内，依赖下游 StarRocks 物化视图或其他离线流程。

## 可采用的开源 Go 模块（替代手写）

**推荐库（活跃维护 3 年以上）:**

- **GeoIP**: `github.com/oschwald/geoip2-golang` (MaxMind GeoLite2/GeoIP2 数据库)
  - ⭐ 2.5k+ stars, 维护活跃, 支持 IPv4/IPv6
  - 用法: `record.Country.Names["en"]` 获取国家名

- **UA/设备解析**: `github.com/ua-parser/uap-go` (Yahoo UAParser 正则规则)
  - ⭐ 1.5k+ stars, 社区活跃, YML 规则更新频繁
  - 替代: `github.com/mssola/user_agent` (简单快速)

- **Referer 分类**: `github.com/snowplow/referer-parser/go`
  - ⭐ 500+ stars, Snowplow 维护, 识别 50+ 搜索引擎

- **Bot 检测**:
  - 方案 1: UA 解析 + 维护 bot 列表（结合 uap-go 的 device.family == "Bot"）
  - 方案 2: `github.com/mileusna/useragent` 专门用于设备检测

- **可信代理/IP 提取**: `github.com/gin-contrib/requestid` 或手写
  - 基于 X-Forwarded-For, X-Real-IP 提取真实 IP
  - 叠加自定义白名单和匿名化规则

**选择原则**:

1. GitHub stars > 500 (社区验证)
2. 最近 6 个月内有提交 (维护活跃)
3. Go 1.19+ 兼容 (现代 Go 特性)
4. 依赖少 (降低供应链风险)

## 总结建议

Go 实现已在核心业务逻辑（Action/Visit/Goal/Ecommerce）上达到极高的对齐度。

### ✅ 已修复的高风险问题 (2024-12-10)

1. **cip/cdt 伪造已阻止**：`AuthValidator.ValidateRequest()` 现在在每个请求中调用，未认证请求无法覆盖 IP 或回溯时间
2. **模块装配已完成**：`main.go` 根据特性开关注入所有模块，安全验证始终生效

### 剩余差异（按优先级）

| 优先级 | 功能 | 状态 | 说明 |
|--------|------|------|------|
| P2 | 服务端 Cookie | 不实现 | 设计决定：Stateless Receiver，依赖客户端 JS |
| P3 | 设备/GeoIP | 未实现 | 可通过开源库扩展 |
| P3 | 10年范围检查 | 未实现 | 仅检查回溯窗口 |
| P3 | 4-byte UTF-8 | 未实现 | 假设 StarRocks 支持 utf8mb4 |

## 2024-12-11 字段级深度对比 (Detailed Field Comparison)

更详细的字段级对比报告（Go vs PHP）已生成，涵盖 log_visit, log_action, log_link_visit_action, log_conversion 等表的字段来源、转换逻辑和差异分析。

详情请见：[Matomo Field Comparison Report](field_diff_report.md)
