# php-go-tracker-16 — core/Request/AuthenticationToken.php 对比（鉴权）

- **PHP 作用**：校验 token_auth，映射到用户/权限（超级用户、站点访问列表），控制是否允许匿名，支持过期/禁用检查。
- **Go 对应**：`internal/tracker/authenticator.go` + `auth_validator.go`，仅判定 token 是否有效（缓存），无用户身份与站点权限概念。
- **差异与风险**：缺少角色/权限控制（如仅允许部分 site），无法记录 who/why；token 概念被弱化为布尔值。
- **改进建议**：在 TokenCache 中携带用户/站点列表，AuthValidator 检查 site 授权；记录鉴权结果到日志/指标；支持 token 过期/禁用配置。

## 字段/参数映射详表

| PHP 字段/方法 | Go 对应 | 是否对齐 |
|-------------|---------|---------|
| `token_auth`参数 | `ParsedRequest.TokenAuth` | ✅ |
| 用户身份映射 | 无 | ❌ |
| 站点权限列表 | 无 | ❌ |
| 超级用户标记 | 无 | ❌ |
| Token过期时间 | 无 | ❌ |

## 测试覆盖情况对比
- PHP测试：完整权限验证
- Go测试：仅存在性验证
- **优先级**：高
