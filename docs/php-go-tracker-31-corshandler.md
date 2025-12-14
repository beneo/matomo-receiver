# php-go-tracker-31 — core/API/CORSHandler.php 对比（跨域）

- **PHP 作用**：统一设置 `Access-Control-Allow-Origin/Methods/Headers`，处理预检与缓存；尊重 Settings（允许来源列表）。
- **Go 对应**：tracker.Handle 对 OPTIONS 返回空响应；未统一设置允许头/方法/来源。
- **差异**：跨域策略未集中，可能导致浏览器预检失败或过于宽松。
- **改进建议**：添加全局 CORS middleware：可配置允许来源（通配或白名单）、方法（GET/POST/OPTIONS）、headers（Authorization, Content-Type 等）、预检缓存时间；暴露配置项以匹配 PHP 行为。

## 字段/参数映射详表

| CORS Header | PHP设置 | Go设置 | 是否对齐 |
|------------|--------|--------|---------|
| `Access-Control-Allow-Origin` | 可配置 | 硬编码`*` | ⚠️ |
| `Access-Control-Allow-Methods` | 可配置 | 硬编码 | ⚠️ |
| `Access-Control-Allow-Headers` | 可配置 | 硬编码 | ⚠️ |
| `Access-Control-Max-Age` | 可配置 | 硬编码 | ⚠️ |

## 测试覆盖情况对比
- PHP测试：CORS配置测试
- Go测试：基础OPTIONS测试
- **优先级**：中
