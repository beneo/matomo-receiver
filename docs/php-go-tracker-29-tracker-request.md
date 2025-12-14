# php-go-tracker-29 — core/Tracker/Request.php 对比（请求封装）

- **PHP 作用**：封装 HTTP 请求，提供参数访问、元数据存取、时间戳处理（cdt/backdate）、token 获取、IP/UA/header 访问；支持参数白名单、异常包装。
- **Go 对应**：`internal/tracker/request.go` 将 query/post/headers 解析为 `ParsedRequest`，处理时间（cdt/cdo/hms）、敏感参数校验（cip/cdt）、event 类型判定、UA/IP 提取。
- **差异**：PHP 元数据可由插件存取；Go 直接用结构字段，无通用元数据存储；无参数白名单/legacy 容错；bulk 单条 token 未单独校验。
- **改进建议**：添加通用 metadata map 以便扩展；实现参数白名单/长度限制；在 Bulk 内支持 per-request token 和独立错误收集。

## 字段/参数映射详表

| PHP 字段/方法 | Go 对应 | 数据类型 | 是否对齐 | 备注 |
|-------------|---------|---------|---------|------|
| **core/Tracker/Request.php** ||||
| `Request::$params` | `RequestMeta.QueryParams` | `url.Values` | ✅ | 参数存储 |
| `Request::$tokenAuth` | `ParsedRequest.TokenAuth` | `string` | ✅ | Token提取 |
| `Request::$isAuthenticated` | `AuthValidator` 返回 | `bool` | ⚠️ | Go分离到验证器 |
| `Request::$metadata` | 无 | `map[string]interface{}` | ❌ | Go无元数据存储 |
| **参数访问** ||||
| `getParam($name, $default)` | 结构体字段 | 各类型 | ⚠️ | Go用字段，不支持动态key |
| `getParams()` | `QueryParams` | `url.Values` | ✅ | 全部参数 |
| `getRawParams()` | `QueryParams` | `url.Values` | ✅ | 原始参数 |
| `hasParam($name)` | `QueryParams.Has()` | `bool` | ✅ | 参数存在性 |
| **类型转换** ||||
| `getIntegerParam($name)` | 解析为`int64` | `int64` | ✅ | 整数提取 |
| `getFloatParam($name)` | 解析为`*float64` | `*float64` | ✅ | 浮点数提取 |
| `getBoolParam($name)` | 解析为`bool` | `bool` | ✅ | 布尔值提取 |
| `getArrayParam($name)` | JSON解析 | `[]T` | ⚠️ | Go需显式声明类型 |
| **时间处理** ||||
| `getTimestamp()` | `ParsedRequest.EventTime` | `time.Time` | ✅ | 事件时间 |
| `getCurrentTimestamp()` | `time.Now()` | `time.Time` | ✅ | 当前时间 |
| `getCustomTimestamp()` | `cdt` 参数解析 | `time.Time` | ✅ | 自定义时间 |
| `isTimestampValid()` | `AuthValidator` 检查 | `bool` | ⚠️ | Go在验证器中 |
| **安全/校验** ||||
| `enforceKnownParams($whitelist)` | 无 | 参数白名单 | ❌ | Go未实现 |
| `getTokenAuth()` | `parseTokenAuth()` | `string` | ✅ | 从query/header提取 |
| `shouldTriggerBotTracker()` | `ExclusionChecker` | `bool` | ⚠️ | Go用排除器 |
| `isEmptyRequest()` | 无专门方法 | `bool` | ❌ | Go在解析时判断 |
| **元数据** ||||
| `setMetadata($name, $value)` | 无 | 元数据设置 | ❌ | Go不支持 |
| `getMetadata($name)` | 无 | 元数据读取 | ❌ | Go不支持 |
| **其他** ||||
| `getUserAgent()` | `ParsedRequest.UserAgent` | `string` | ✅ | UA提取 |
| `getClientIp()` | `ParsedRequest.ClientIP` | `string` | ✅ | IP提取（含代理处理） |
| `getReferer()` | `ParsedRequest.Referer` | `string` | ✅ | Referer提取 |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Unit/Tracker/RequestTest.php` - Request类单元测试（~300行）
  - `tests/PHPUnit/Integration/Tracker/RequestTest.php` - 集成测试
- **覆盖范围**：单元测试为主，部分集成测试
- **关键测试场景**：
  - 各类型参数获取与默认值
  - 时间戳解析与验证（cdt、cdt+回溯）
  - token_auth从多种来源提取（query、header、POST）
  - 参数白名单enforcement
  - IP提取（含X-Forwarded-For）
  - 元数据设置与读取
  - 空请求检测
  - 非法参数值处理

### Go 测试
- **测试文件**：
  - `internal/tracker/request_test.go` - 请求解析测试（710行）
- **覆盖范围**：单元测试，非常全面
- **关键测试场景**：
  - 必需字段验证（idsite、rec）
  - VisitorID格式验证（16字符hex、大小写、非法字符）
  - 时间解析：cdt（多种格式）、h/m/s、cdo
  - 事件类型判定（pageview、event、outlink、download、search）
  - UTM参数提取
  - 性能计时参数（pf_*）
  - 电商参数（ec_*）
  - 自定义维度（dimension1-5）
  - 产品追踪参数（_pk*）
  - IP覆盖（cip）与认证要求
- **测试工具**：标准库testing、table-driven tests（大量用例表）

### 测试差距
- ❌ **缺失**：参数白名单enforcement测试（Go未实现）
- ❌ **缺失**：元数据存取测试（Go未实现）
- ❌ **缺失**：空请求检测测试
- ⚠️ **部分覆盖**：token_auth从多种来源提取（Go测试可能不全面）
- ✅ **优势**：Go测试更全面覆盖参数解析边界情况（710行vs ~300行）
- **优先级**：低 - Go测试覆盖已很充分；中 - 如实现白名单则需补充测试
