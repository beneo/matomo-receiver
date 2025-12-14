# php-go-tracker-28 — core/Tracker/Cache.php 对比（缓存）

- **PHP 作用**：统一 tracker 缓存站点配置/目标/插件状态，使用文件/内存缓存以减少 DB 查询；提供失效/重建逻辑。
- **Go 对应**：缓存分散：`cache.SiteCache`（Redis）、`ActionCache`、`VisitStateStore`、`VisitorProfileStore` 等；无统一 “TrackerCache” 抽象。
- **差异**：无文件缓存 fallback；失效策略分散；无法一次性清空/重建所有 tracker 缓存。
- **改进建议**：提供缓存 facade（site/goal/action/visitor），支持统一失效与状态监控；根据需要添加本地缓存或文件缓存以减轻 Redis 依赖。

## 字段/参数映射详表

| 缓存类型 | PHP实现 | Go实现 | 是否对齐 |
|---------|--------|--------|---------|
| 站点配置 | 文件+内存 | Redis | ⚠️ |
| 目标配置 | 文件+内存 | Redis(部分) | ⚠️ |
| Action字典 | DB+内存 | Redis | ⚠️ |
| 访客状态 | 无专门缓存 | Redis | ✅ |
| 统一失效 | 支持 | 分散 | ❌ |

## 测试覆盖情况对比
- PHP：缓存命中、失效测试
- Go：`actioncache_test.go` 等分散测试
- **优先级**：中
