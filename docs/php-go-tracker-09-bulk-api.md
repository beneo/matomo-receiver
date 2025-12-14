# php-go-tracker-09 — Bulk Tracking API 对比

对比 PHP Bulk Tracking API 与 Go 批量处理路径，关注输入格式、校验、错误处理与写入策略。

## PHP Bulk 处理
- **入口**：`piwik.php` → Tracker；`RequestSet` 解析 `requests` 数组（JSON-encoded query strings）或单条 query，逐条调用 Tracker main pipeline。
- **校验**：每条 request 独立解析/校验；出错的请求返回错误但不会阻塞其他条。
- **写入**：逐条写 DB（visit 更新 + action 插入），无批量 SQL。
- **响应**：包含 processed 数、errors 列表；可携带 `send_image`。

## Go Bulk 处理
- **入口**：`internal/tracker/bulk_handler.go`（通过 `IsBulkRequest` 检测 `requests` 数组或 `request` 字段）；返回 `BulkResult`。
- **校验**：逐条 `RequestParser.Parse`，聚合 events；任何解析错误会返回错误并停止该 bulk（当前实现通常整体失败）。
- **写入**：解析后的 events 推入 `Batcher`，由 `MultiTableSink` 批量写 StarRocks。
- **响应**：成功时返回透明 1x1 或空；错误时返回 400 JSON。

## 关键差异
- **错误隔离**：PHP per-request 容错，单条失败不影响其他；Go 若 parse 中途错误，会导致整批失败（需确认 BulkHandler 行为，当前倾向整体错误）。
- **节流/大小限制**：PHP 默认最大 50 条（可配置）；Go 未见硬限制（受 Batcher 队列容量影响）。大批可能导致写入延迟或失败。
- **时序/会话**：PHP 按顺序处理，可影响 time_spent；Go 解析后批量入队，批写可能无序（但 LinkID 基于 EventID，VisitState 在 Redis 仍按时间序处理）。需确保按事件时间排序入队。
- **send_image / token_auth**：PHP 支持 bulk 内单条 token；Go BulkHandler 默认使用外层 token，未对每条单独验证。
- **gzip/压缩**：PHP 接受 gzip；Go 依赖 Hertz 是否启用自动解压（默认支持）；未在 BulkHandler 特别处理。

## 改进建议
1. **容错策略**：仿 PHP，记录并跳过错误条目，返回部分成功结果；避免整批失败。
2. **批量大小限制**：设置合理上限（如 50/100），超出时返回错误或拆分处理，防止内存/写入压力。
3. **排序与时间一致性**：对 bulk 内事件按 event_time 排序再入队，降低 time_spent 计算偏差。
4. **Per-request token 支持**：允许每条携带 token_auth，或在外层未提供时尝试内层，贴近 PHP 行为。
5. **响应细节**：提供 processed/error 统计，便于客户端排查。
6. **防重/幂等**：可利用 event_id 去重（缓存近期 event_id），减少重复上报。

## 字段/参数映射详表

| Bulk字段 | PHP类型 | Go类型 | 是否对齐 |
|---------|--------|--------|---------|
| `requests` | `string[]` | `[]string` | ✅ |
| `token_auth` | `string` | `string` | ✅ |
| 单条失败处理 | 跳过继续 | 整批失败 | ❌ |
| 批量大小限制 | 默认50 | 无限制 | ❌ |

## 测试覆盖情况对比
- PHP：Bulk容错、大小限制测试
- Go：`bulk_test.go` 基础解析测试
- **优先级**：高
