# php-go-tracker-07 — 鉴权与安全对比

比较 PHP Matomo 跟踪端的鉴权/安全处理与 Go 实现的异同。

## token_auth / Authentication
- **PHP**：`core/Request/AuthenticationToken.php` + Tracker 内部校验；可配置匿名/必需 token；token 关联用户/站点权限。  
- **Go**：`internal/tracker/authenticator.go` + `auth_validator.go`，受 `ENABLE_AUTH` 控制；TokenCache 仅缓存是否有效，无用户/权限模型。默认允许匿名，token 提供时校验。
- **差异**：Go 缺少用户/站点权限校验，token 仅作存在性验证；无 API 用户概念。

## 敏感参数校验
- **PHP**：`cip`/`cdt`/`cid` 等敏感参数需认证或受安全策略限制。  
- **Go**：`auth_validator.go` 检查 cip/cdt/backdate 窗口，`RequireAuthForIP/Time` 控制；默认更严格（需要 token 时才允许 override）。
- **差异**：参数白名单/黑名单未实现；PHP 有更多历史兼容路径。

## Exclusion / Bot 检测
- **PHP**：核心 + `plugins/Referrers`/`BotTracker` 规则，支持 IP/UA 黑名单、DoNotTrack。  
- **Go**：`ExclusionChecker`（可选 `ENABLE_EXCLUSIONS`），支持基础 IP/UA 排除，DoNotTrack 未提及；依赖 SiteCache 配置。
- **差异**：规则库更简化；缺少自定义/插件扩展的排除规则与过滤器。

## CORS / CSRF
- **PHP**：`API/CORSHandler` 统一设置允许来源、方法、headers。  
- **Go**：仅处理 OPTIONS；未统一设置允许头/来源。需要时可按 PHP 行为补齐。

## 输入验证/限流
- **PHP**：参数长度、类型校验分散在 Request/Action；无内建限流但可由前置代理实现。  
- **Go**：`request.go` 做格式校验（idsite、id/cid、event params）；无限流/速率控制。可在 Hertz middleware 或反向代理层实现。

## 日志与审计
- **PHP**：异常捕获、debug 选项；部分操作记录。  
- **Go**：使用 hlog + zap，错误直接返回 Response；无专门审计日志。可在 tracker 层添加审计（token 使用、拒绝原因）。

## HTTPS/传输
- **PHP**：依赖服务器配置；自身不强制。  
- **Go**：同样依赖部署；未在代码强制 HTTPS/Origin 检查。

## 建议
1. **Token 权限模型**：若需要站点/用户级权限，扩展 token 表或缓存，携带站点列表并在 tracker 验证。
2. **CORS 统一处理**：添加全局 CORS middleware，允许 GET/POST/OPTIONS，配置允许来源与常用头。
3. **Exclusion 扩展**：补 DoNotTrack、可配置 UA/IP 黑名单，暴露规则接口以模拟 PHP 插件扩展。
4. **限流/防滥用**：在入口添加速率限制（按 IP/访客/站点），防止批量滥用。
5. **审计日志**：记录拒绝原因（auth/exclusion/security），便于排查。
6. **敏感参数白名单**：对超长/未知参数进行截断或拒绝，提升防护。

## 字段/参数映射详表

| PHP 功能/字段 | Go 对应 | 是否对齐 | 备注 |
|-------------|---------|---------|------|
| token_auth存在性验证 | `Authenticator.Validate()` | ✅ | 基础验证 |
| token权限范围 | 无 | ❌ | 无用户/站点权限 |
| cip/cdt/cid校验 | `AuthValidator` | ✅ | 敏感参数校验 |
| IP/UA排除规则 | `ExclusionChecker` | ⚠️ | 基础规则，缺扩展 |
| DoNotTrack | 无 | ❌ | 未实现 |
| CORS配置 | 硬编码 | ⚠️ | 不可配置 |
| 限流 | 无 | ❌ | 未实现 |

## 测试覆盖情况对比

### PHP 测试
- `tests/PHPUnit/Unit/Plugin/UsersManagerTest.php` - 用户权限
- `tests/PHPUnit/Unit/Tracker/SecurityTest.php` - 安全功能

### Go 测试
- `internal/tracker/auth_test.go` - 认证测试
- `internal/tracker/exclusion_test.go` - 排除测试

### 测试差距
- ❌ **缺失**：权限模型测试、限流测试、CORS配置测试
- **优先级**：高
