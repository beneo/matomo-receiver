# php-go-tracker-10 — 隐私 / GDPR 对比

梳理 PHP Matomo 的隐私机制与 Go 实现的现状差异，涵盖数据最小化、匿名化、删除请求等。

## IP 匿名化
- **PHP**：PrivacyManager 插件支持 IPv4/IPv6 掩码、强制不存储完整 IP、DoNotTrack 处理。  
- **Go**：`ip_processor.go` 支持掩码配置（EnableIPAnonymization, masks），可信代理处理；未实现 DoNotTrack/强制不存储 IP 的开关。
- **差异**：缺少 PrivacyManager 全套策略（尊重 DNT、按站点配置掩码）。

## 数据删除 / 访客清除
- **PHP**：提供 Data Subject 删除/导出 API（GDPR），可匿名化或删除指定访客数据；依赖 plugin + DB 操作。  
- **Go**：无对应 API；VisitState/VisitorProfile 在 Redis，StarRocks 中的历史记录无清除接口。
- **建议**：设计访客删除/匿名化接口，执行 StarRocks DELETE 或 Mask，并清除 Redis 画像/状态。

## Cookie 与 Consent
- **PHP**：可禁用 cookies、尊重 consent，提供 opt-out iframe；`matomo_ignore` cookie。  
- **Go**：不写 cookie，不处理 consent；不支持 opt-out。若需要一致性，应解析/设置忽略 cookie，并提供 opt-out endpoint。

## 数据保留策略
- **PHP**：数据保留/删除计划（PrivacyManager 设置），按天删除旧日志/归档。  
- **Go**：无内建保留计划；依赖 StarRocks TTL/外部任务。
- **建议**：利用 StarRocks 分区 + TTL/DELETE TASK，实现日志保留期；提供配置化保留天数。

## PII 最小化
- **PHP**：提供日志匿名化、搜索词去标识、用户ID处理等选项。  
- **Go**：未实现自动匿名化；解析到的 uid/keyword 原样入库。可考虑增加：hash uid（可选）、清洗 search keyword，或可配置字段掩码。

## DoNotTrack / Opt-out
- **PHP**：若启用 DNT 且访客发送 DNT，会拒绝记录。  
- **Go**：无 DNT 检查；可在 RequestParser/ExclusionChecker 增加。

## 数据导出
- **PHP**：GDPR 导出访客数据。  
- **Go**：无导出接口；需自建查询/导出服务。

## 建议优先级
1. **IP/DoNotTrack**：补 DNT 检查与"强制不存储 IP"开关，按站点配置掩码。  
2. **删除/匿名化 API**：提供访客 ID 级删除/遮罩，清理 Redis 与 StarRocks。  
3. **数据保留**：基于 StarRocks 分区/TTL 落地保留策略。  
4. **Cookie/Consent**：支持 opt-out/ignore cookie，遵循 consent，再决定是否记录。  
5. **PII 清洗**：可配置 hash uid、清洗 search keyword/URL 参数。  
6. **导出**：若需合规，提供访客数据导出接口或文档说明如何查询导出。

## 字段/参数映射详表

| 隐私功能 | PHP实现 | Go实现 | 是否对齐 |
|---------|--------|--------|---------|
| IP匿名化 | ✅ 可配置掩码 | ✅ 配置掩码 | ✅ |
| DoNotTrack | ✅ 支持 | ❌ 未实现 | ❌ |
| 访客删除API | ✅ GDPR | ❌ 未实现 | ❌ |
| 数据保留策略 | ✅ 自动删除 | ❌ 需手动 | ❌ |
| Opt-out cookie | ✅ 支持 | ❌ 未实现 | ❌ |
| PII匿名化 | ✅ 可配置 | ❌ 未实现 | ❌ |

## 测试覆盖情况对比
- PHP测试：完整GDPR合规测试
- Go测试：仅IP匿名化测试
- **优先级**：高（如需合规）
