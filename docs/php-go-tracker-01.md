# php-go-tracker-01 — Matomo PHP 引入链 vs Go 实现

对 `.tmp/matomo/matomo.php` → `piwik.php` 中每个 `require_once` 进行角色说明与 Go 实现对比，帮助定位缺失/差异点。仅描述，不改代码。

## 顶层入口
- `matomo.php` → `piwik.php`：PHP 入口，设置路径常量并进入 tracker；Go 入口为 `cmd/server/main.go`，初始化 Redis、StarRocks、Tracker，再启动 Hertz 服务器。

## bootstrap / 环境
- `core/bootstrap.php`：加载 DI/常量、错误处理。  
  - Go：`cmd/server/main.go` 初始化日志、Tracer、配置；错误处理在 Hertz middleware。
- `core/SettingsServer.php`：标记 tracker 请求，读取 server 级设置。  
  - Go：`config/config.go` 从 env 加载，未区分“tracker API”标记。
- `core/SettingsPiwik.php` / `core/Config.php`：读取 INI/Option 配置。  
  - Go：仅 env 配置；无 runtime option 表。

## Tracker 核心
- `core/Tracker.php`：主控制器，解析请求、路由、加载模块。  
  - Go：`internal/tracker/tracker.go` 负责 Parse → Enrich → Auth/Exclusion → Visit/Action → Batcher。
- `core/Tracker/Request.php`：包装请求、访问参数。  
  - Go：`internal/tracker/request.go` 解析 query/form/headers，含安全校验。
- `core/Tracker/Cache.php`：命名数据缓存。  
  - Go：无专门 cache 文件；ActionCache/VisitState/TokenCache 在 `internal/cache/`。
- `core/Cookie.php`：处理 Matomo cookies。  
  - Go：尚无 cookie 解析/设置；依赖前端传参。

## 插件与钩子
- `core/Plugin.php` / `core/Plugin/Manager.php` / `core/Plugin/Controller*.php` / `core/Singleton.php`：插件生命周期、钩子、API 控制器。  
  - Go：无插件体系，逻辑内建（VisitManager/ActionManager/Goals）。缺少动态扩展与钩子。
- `core/Request/AuthenticationToken.php`：token_auth 校验。  
  - Go：`internal/tracker/authenticator.go` + `auth_validator.go`；需启用 `ENABLE_AUTH`。

## 工具/公共
- `core/Common.php`, `core/UrlHelper.php`, `core/Url.php`, `core/IP.php`, `core/Piwik.php`：基础工具、异常、IP 处理、URL 规范化、监控。  
  - Go：对应分散在 `internal/tracker/url_normalizer.go`, `ip_processor.go`, `referrer_parser.go`，缺少部分工具与全局异常体系。

## Tracker 辅助
- `core/API/CORSHandler.php`：处理 CORS。  
  - Go：`tracker.Handle` 分支 OPTIONS；Hertz 默认 header，可按需补充。
- `core/Application/Environment`（在 piwik.php 中 new）：初始化 DI、DB、插件。  
  - Go：无全局容器；组件在 main 中手动装配。

## 处理链（Handler/RequestSet）
- `Piwik\Tracker\Handler\Factory::make()` & `Tracker::main($handler, $requestSet)`：构造 handler（Web/Bulk/CLI），迭代 RequestSet。  
  - Go：`tracker.Handle` 检测 bulk vs single，直接交给 `BulkHandler` / `RequestParser`，没有 Handler 抽象。

## 差异与改进提示
- 插件/钩子缺失：若需自定义维度、内容跟踪扩展，需在 Go 侧显式实现，不支持 PHP 插件生态。
- Cookie 支持缺口：PHP 依赖 first-party/third-party cookie 识别访客；Go 仅看 `_id/cid`，可考虑解析 `matomo_sessid/piwik_visitor`。
- Option/Settings：PHP 可热加载 `option` 表及 config.ini；Go 只有 env，缺少运行时动态配置。
- Handler 抽象：Go 目前写死 Web 路径；若要 CLI/Queue 入口，需要抽象类似 Handler。
- CORS/Headers：PHP 有专门 CORSHandler；Go 仅处理 OPTIONS，可对比 PHP 默认 header 补全（Cache-Control, X-Frame-Options 等）。

## 字段/参数映射详表

| PHP 组件/概念 | Go 对应 | 数据类型 | 是否对齐 | 备注 |
|-------------|---------|---------|---------|------|
| `matomo.php` / `piwik.php` | `cmd/server/main.go` | 入口文件 | ⚠️ | Go为单二进制，无PHP式入口文件 |
| `core/bootstrap.php` | `main.go` 初始化代码 | 启动流程 | ⚠️ | Go无DI容器，手动装配组件 |
| `core/SettingsServer.php` | `config/config.go` | 配置类 | ⚠️ | Go仅env配置，无tracker标记 |
| `core/Config.php` | `config.Load()` | 配置读取 | ❌ | Go无INI/Option表支持 |
| `core/Tracker.php` | `tracker/tracker.go` | 主控制器 | ✅ | 流程类似但无插件钩子 |
| `core/Tracker/Request.php` | `tracker/request.go` | 请求封装 | ✅ | 字段对齐，但无白名单 |
| `core/Tracker/Cache.php` | `cache/` 多个文件 | 缓存层 | ⚠️ | 分散实现，无统一入口 |
| `core/Cookie.php` | 无 | Cookie管理 | ❌ | Go未实现cookie读写 |
| `core/Plugin/Manager.php` | `tracker/hooks.go` | 插件管理 | ⚠️ | Go用接口+钩子替代动态插件 |
| `core/Request/AuthenticationToken.php` | `tracker/auth.go` | Token验证 | ⚠️ | Go仅验证存在性，无权限模型 |
| `core/Common.php` | 分散在各包 | 工具类 | ⚠️ | Go无集中工具类 |
| `core/API/CORSHandler.php` | `tracker/response.go` | CORS处理 | ⚠️ | Go仅基础CORS，不完整 |
| `Tracker\Handler\*` | 无专门抽象 | Handler接口 | ❌ | Go写死Web路径 |
| RequestSet迭代 | `BulkHandler` 解析 | Bulk处理 | ⚠️ | 实现方式不同 |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Integration/TrackerTest.php` - Tracker核心集成测试
  - `tests/PHPUnit/Unit/Tracker/RequestTest.php` - 请求解析单元测试
  - `tests/PHPUnit/Unit/Plugin/ManagerTest.php` - 插件管理测试
  - `tests/PHPUnit/System/TrackerResponseTest.php` - 端到端响应测试
- **覆盖范围**：单元测试、集成测试、系统测试（含Fixtures）
- **关键测试场景**：
  - 必需参数验证（idsite、rec）
  - Bulk请求解析与错误容错
  - 插件钩子触发顺序
  - Cookie读写与访客识别
  - 异常捕获与响应格式

### Go 测试
- **测试文件**：
  - `internal/tracker/request_test.go` - 请求解析（710行）
  - `internal/tracker/bulk_test.go` - Bulk处理（310行）
  - `cmd/server/main_test.go` - 主入口测试
  - `internal/tracker/hooks_test.go` - 钩子系统测试
- **覆盖范围**：单元测试、部分集成测试
- **关键测试场景**：
  - 必需字段验证（idsite、rec、visitor_id格式）
  - Bulk请求字符串解析（多种前缀格式）
  - 时间解析与回溯窗口验证
  - 钩子触发与中断机制
- **测试工具**：标准库testing、table-driven tests

### 测试差距
- ❌ **缺失**：端到端系统测试（HTTP→StarRocks完整链路）
- ❌ **缺失**：Cookie解析与设置测试（Go未实现）
- ❌ **缺失**：配置热加载测试（Go未实现）
- ❌ **缺失**：插件生命周期测试（Go无动态插件）
- ⚠️ **部分覆盖**：错误响应格式测试（缺少多种Content-Type）
- **优先级**：高 - 建议增加端到端集成测试；中 - 补充错误场景覆盖
