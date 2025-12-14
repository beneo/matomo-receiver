# php-go-tracker-30 — core/Cookie.php 对比（Cookie 管理）

- **PHP 作用**：读写 Matomo cookie（_pk_id, _pk_ses, matomo_ignore 等），生成访客 ID，控制访客可分析性（profilable）、支持 opt-out/ignore，管理过期和安全属性。
- **Go 对应**：未实现 cookie 处理；访客 ID 仅靠 `_id/cid` 参数，响应不设置 cookie，也不处理 opt-out。
- **差异**：访客连续性依赖客户端传参；无法尊重 opt-out/ignore cookie；profilable 简化为 visitorID 是否存在。
- **改进建议**：实现 cookie 解析/生成（含过期/secure/samesite），在无 `_id` 时生成访客 ID 并下发；支持 matomo_ignore/opt-out，更新 profilable 计算。

## 字段/参数映射详表

| Cookie名称 | PHP用途 | Go实现 | 是否对齐 |
|-----------|--------|--------|---------|
| `_pk_id` | 访客ID | 无 | ❌ |
| `_pk_ses` | 会话ID | 无 | ❌ |
| `matomo_ignore` | Opt-out | 无 | ❌ |
| `mtm_consent` | 同意追踪 | 无 | ❌ |

## 测试覆盖情况对比
- PHP测试：完整cookie读写
- Go测试：无
- **优先级**：中
