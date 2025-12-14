# php-go-tracker-15 — core/bootstrap.php 对比（环境启动）

- **PHP 作用**：定义路径常量、注册 autoloader、设置错误/异常处理、初始化 DI 容器与前置配置（时区、mbstring 等），保证后续 require 的类可自动加载。
- **Go 对应**：`cmd/server/main.go` 手工装配 Redis/StarRocks/Cache/Tracker，初始化日志与 OTEL；编译期已打包依赖，无运行期 autoload。
- **差异与风险**：无统一入口钩子（仅 Hertz recovery），初始化顺序分散，缺少“依赖自检+插件加载”阶段。
- **改进建议**：设计启动 pipeline（配置→依赖检查→服务装配→路由装配），集中 panic/错误处理，启动时检查必需文件与外部依赖健康，预留插件/扩展注册点。

## 字段/参数映射详表

| PHP 组件/函数 | Go 对应 | 数据类型/签名 | 是否对齐 | 备注 |
|-------------|---------|-------------|---------|------|
| **core/bootstrap.php** ||||
| `define('PIWIK_DOCUMENT_ROOT')` | 无 | 路径常量 | ❌ | Go编译期确定路径 |
| `require_once 'autoloader.php'` | Go模块系统 | 类加载 | N/A | Go无需autoload |
| `set_error_handler()` | `recover()` + middleware | 错误处理 | ⚠️ | Go用panic/recover |
| `set_exception_handler()` | middleware捕获 | 异常处理 | ⚠️ | Go无异常，用error |
| `mb_internal_encoding('UTF-8')` | Go默认UTF-8 | 编码设置 | ✅ | Go原生UTF-8 |
| `date_default_timezone_set()` | `time.LoadLocation()` | 时区设置 | ⚠️ | Go显式传Location |
| **Environment初始化** ||||
| `Environment::init()` | `main()` 初始化代码 | DI容器初始化 | ❌ | Go无DI容器 |
| `Environment::getContainer()` | 手动传递依赖 | 依赖获取 | ❌ | Go用接口注入 |
| `Database::get()` | `sql.Open()` | 数据库连接 | ⚠️ | Go直接传DB实例 |
| `PluginManager::getInstance()` | `Config.Hooks` | 插件加载 | ⚠️ | Go用钩子替代 |
| **cmd/server/main.go** ||||
| Redis初始化 | `cache.NewRedisClient()` | `*redis.Client` | ✅ | Go实现 |
| StarRocks初始化 | `starrocks.NewClient()` | DB连接 | ✅ | Go实现 |
| Tracker初始化 | `tracker.New()` | Tracker实例 | ✅ | Go实现 |
| 日志初始化 | `hlog.SetLogger()` | Logger配置 | ✅ | Go实现 |
| OTEL初始化 | `obs.InitTracer()` | Tracer配置 | ✅ | Go实现 |
| 路由注册 | `h.GET/POST()` | HTTP路由 | ✅ | Go实现 |
| Graceful shutdown | `signal.Notify()` | 优雅关闭 | ✅ | Go实现 |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Unit/BootstrapTest.php` - Bootstrap单元测试（推测）
  - `tests/PHPUnit/Integration/EnvironmentTest.php` - 环境初始化测试（推测）
  - 系统测试通过完整启动覆盖bootstrap流程
- **覆盖范围**：单元测试、集成测试、系统测试
- **关键测试场景**：
  - 路径常量正确性
  - Autoloader正确加载类
  - 错误/异常处理器注册
  - DI容器依赖解析
  - 数据库连接可用性
  - 插件按顺序加载

### Go 测试
- **测试文件**：
  - `cmd/server/main_test.go` - 主入口测试（覆盖部分启动逻辑）
  - `internal/config/config_test.go` - 配置加载测试
  - 无专门的启动流程集成测试
- **覆盖范围**：单元测试为主
- **关键测试场景**：
  - 配置环境变量解析
  - 默认值设置
  - 基本的HTTP服务器启动（可能）
- **测试工具**：标准库testing

### 测试差距
- ❌ **缺失**：完整启动流程集成测试（配置→依赖初始化→健康检查）
- ❌ **缺失**：依赖初始化失败场景测试（Redis/StarRocks不可用）
- ❌ **缺失**：Graceful shutdown测试（信号处理、资源清理）
- ❌ **缺失**：配置热加载测试（Go未实现）
- ⚠️ **部分覆盖**：日志/OTEL初始化测试（可能在obs包）
- **优先级**：高 - 增加启动失败场景测试；中 - 补充优雅关闭测试
