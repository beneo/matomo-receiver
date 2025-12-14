# php-go-tracker-02 — Tracker 核心文件对比

覆盖 `piwik.php` 引入的核心 tracker 相关 PHP 文件，对应 Go 实现与差异。仅文档，无代码改动。

## core/Tracker.php
- **PHP**：入口控制器；创建 RequestSet、处理 bulk/single、插件钩子、异常封装。
- **Go**：`internal/tracker/tracker.go` 负责 Parse→Enrich→Auth/Exclusion→Visit/Action→Batcher，bulk/single 由 `IsBulkRequest` 分支；无插件钩子，错误直接返回 Response。
- **差异**：缺少插件触发顺序、异常钩子（`onTrackerException`）、档案/invalidations。若需扩展点，可在 Go 增加 middleware 或 observer 钩子。

## core/Tracker/Request.php
- **PHP**：封装查询/POST/HEADER，包含字段访问、元数据、时间戳、token_auth、安全检查（如 enforce parameter list）。
- **Go**：`internal/tracker/request.go` 解析 query/post、headers、IP override、时间解析、参数验证，输出 `ParsedRequest`；元数据存储通过字段直接传递。
- **差异**：PHP 支持 whitelist 参数与自定义时间戳保护；Go 有 `auth_validator` 对 cip/cdt/cid 校验，但无参数白名单、无 legacy bulk format 验证。

## core/Tracker/Cache.php
- **PHP**：`Piwik\Tracker\Cache` 读取 site/goal settings、plugins 缓存到文件或内存。
- **Go**：无统一 cache 类；分散：`internal/cache/sitecache.go`（Redis）、ActionCache/VisitState/TokenAuth。无文件缓存、无插件配置缓存。
- **差异**：Go 缺“全局 tracker cache”统一入口；若需兼容 plugin 读取，可增加 facade。

## core/Request/AuthenticationToken.php
- **PHP**：封装 token_auth 验证规则、匿名设置。
- **Go**：`internal/tracker/authenticator.go` + `auth_validator.go`；flag `ENABLE_AUTH` 控制是否验证。允许匿名但可强制 `RequireAuthForIP/Time`.
- **差异**：PHP 支持 token scope（user/site 访问）；Go 目前仅缓存 token valid/invalid，缺少权限模型/用户维度。

## core/Tracker/Cache.php （访客/站点缓存）
- **PHP**：也负责访客匹配缓存（识别 returning visitor）。
- **Go**：VisitorProfile/VisitState 分布在 Redis；识别逻辑在 VisitManager/VisitStateStore。
- **差异**：无文件层缓存；Redis 是唯一持久层。

## core/Cookie.php
- **PHP**：读写 first-party/third-party cookies（访客 ID、session 信息）。
- **Go**：当前不读写 cookie，仅接受 `_id/cid` 参数；返回响应无 Set-Cookie。
- **改进建议**：如需与 JS tracker 行为一致，可解析/设置 `matomo_sessid` / `piwik_ignore` 等 cookie，并在缺少 `_id` 时生成访客 ID。

## core/API/CORSHandler.php
- **PHP**：统一设置 CORS 头、处理 preflight。
- **Go**：`tracker.Handle` 中仅对 OPTIONS 返回空响应；未统一设置 `Access-Control-Allow-Origin` 等。
- **改进建议**：仿 PHP 增加全局 CORS handler（允许 GET/POST/OPTIONS，允许 `Authorization, Content-Type` 等），避免浏览器预检失败。

## 小结
- Tracker 主流程已在 Go 中重建，但 PHP 依赖的插件钩子、cookie、token 权限、统一缓存、CORS 细节未覆盖。按需逐项补齐可提升兼容性。

## 字段/参数映射详表

| PHP 类/方法 | Go 对应 | 数据类型/签名 | 是否对齐 | 备注 |
|-------------|---------|-------------|---------|------|
| **core/Tracker.php** ||||
| `Tracker::main()` | `trackerImpl.Handle()` | `(Context, *RequestMeta) → (*Response, error)` | ⚠️ | Go返回Response，PHP直接输出 |
| `Tracker::getRequestSet()` | `BulkHandler.Parse()` | RequestSet迭代 | ⚠️ | Go解析为事件切片 |
| `Tracker::track()` | `track()` 内部方法 | 单请求处理 | ✅ | 流程对齐 |
| `Tracker::outputAccessControlHeaders()` | `Response.SetCORSHeaders()` | CORS头设置 | ⚠️ | Go部分实现 |
| `onTrackerException` 钩子 | 无 | 插件钩子 | ❌ | Go无异常钩子 |
| **core/Tracker/Request.php** ||||
| `Request::getParam($name)` | `ParsedRequest` 字段 | 参数访问 | ✅ | Go用结构体字段 |
| `Request::getMetadata($name)` | 无 | 元数据存取 | ❌ | Go无通用元数据 |
| `Request::getTimestamp()` | `ParsedRequest.EventTime` | `time.Time` | ✅ | 类型对齐 |
| `Request::getTokenAuth()` | 从query/header解析 | `string` | ✅ | 实现对齐 |
| `Request::getPluginParams()` | 插件字段解析 | `config_*` 字段 | ⚠️ | Go无插件扩展参数 |
| `Request::enforceKnownParams()` | 无 | 参数白名单 | ❌ | Go未实现白名单 |
| **core/Tracker/Cache.php** ||||
| `Cache::getCacheWebsiteAttributes()` | `SiteCache.Get()` | 站点配置 | ⚠️ | Go仅Redis，无文件缓存 |
| `Cache::getCacheGoals()` | `GoalManager` 内部 | 目标缓存 | ⚠️ | Go默认未启用 |
| `Cache::getPluginTracker()` | 无 | 插件追踪器 | ❌ | Go无插件缓存 |
| **core/Request/AuthenticationToken.php** ||||
| `AuthenticationToken::authenticateSuperUser()` | 无 | 超级用户验证 | ❌ | Go仅验证token存在 |
| `AuthenticationToken::getTokenAuth()` | `Authenticator.Validate()` | token获取 | ⚠️ | Go无用户身份 |
| **core/Cookie.php** ||||
| `Cookie::get($name)` | 无 | Cookie读取 | ❌ | Go不处理cookie |
| `Cookie::set($name, $value)` | 无 | Cookie写入 | ❌ | Go不写cookie |
| **core/API/CORSHandler.php** ||||
| `CORSHandler::handle()` | `Response.SetCORSHeaders()` | CORS处理 | ⚠️ | Go未统一处理预检 |
| `CORSHandler::configureHeaders()` | 硬编码在dto | header配置 | ⚠️ | Go无可配置CORS |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Unit/Tracker/TrackerTest.php` - Tracker核心单元测试
  - `tests/PHPUnit/Unit/Tracker/RequestTest.php` - Request类测试（~200行）
  - `tests/PHPUnit/Unit/Tracker/CacheTest.php` - Cache测试
  - `tests/PHPUnit/Integration/TrackerResponseTest.php` - 响应格式集成测试
- **覆盖范围**：单元测试为主，部分集成测试
- **关键测试场景**：
  - RequestSet解析（单条/批量）
  - 参数类型转换与默认值
  - token_auth验证流程
  - 异常捕获与错误响应
  - Cache命中与失效
  - Cookie设置与读取

### Go 测试
- **测试文件**：
  - `internal/tracker/request_test.go` - 请求解析测试（710行）
  - `internal/tracker/bulk_test.go` - Bulk处理测试（310行）
  - `internal/tracker/auth_test.go` - 认证测试
  - 无专门的Cache测试文件
- **覆盖范围**：单元测试为主
- **关键测试场景**：
  - 必需字段验证（idsite、rec）
  - VisitorID格式验证（16字符hex）
  - 时间参数解析（cdt、h/m/s）
  - Bulk请求字符串解析（多种前缀）
  - token_auth从query/header提取
- **测试工具**：标准库testing、table-driven tests

### 测试差距
- ❌ **缺失**：统一Cache层测试（Go缓存分散）
- ❌ **缺失**：Cookie处理测试（Go未实现）
- ❌ **缺失**：插件钩子触发测试（Go hooks_test.go覆盖但无插件扩展测试）
- ❌ **缺失**：CORS预检完整测试
- ⚠️ **部分覆盖**：错误响应格式测试（Go测试较少边界情况）
- **优先级**：高 - 补充Cookie和Cache测试（如实现）；中 - 扩展错误场景测试
