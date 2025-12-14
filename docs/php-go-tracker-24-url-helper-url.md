# php-go-tracker-24 — core/UrlHelper.php & core/Url.php 对比（URL 处理）

- **PHP 作用**：URL 构建/解析、参数增删、排序、host/port 规范化、编码修正；提供“外部链接/下载/搜索”检测辅助。
- **Go 对应**：`internal/tracker/url_normalizer.go` 支持去除特定参数/保留 fragment；`request.go` 基于 net/url 解析 query/form。
- **差异**：未处理参数排序/重复参数、host 大小写/端口规范化、双重编码修正；外链/下载识别仅依赖参数，不做 URL 检测。
- **改进建议**：扩展 url_normalizer：统一 host/port、参数排序与去重复、解码/再编码；增加辅助函数识别外链/下载，贴近 PHP UrlHelper 行为。

## 字段/参数映射详表

| PHP 方法/功能 | Go 对应 | 是否对齐 | 备注 |
|-------------|---------|---------|------|
| `UrlHelper::getLossyUrl()` | `url.go:NormalizeURL()` | ⚠️ | Go缺参数排序 |
| `UrlHelper::getQueryFromUrl()` | `url.Parse().Query()` | ✅ | 标准库 |
| `UrlHelper::getHostFromUrl()` | `url.Parse().Host` | ✅ | 标准库 |
| 参数排除列表 | `Config.URLExcludeParams` | ✅ | 可配置 |
| Fragment保留 | `Config.URLKeepFragment` | ✅ | 可配置 |
| 参数排序 | 无 | ❌ | 缺失 |
| 双重编码修正 | 无 | ❌ | 缺失 |

## 测试覆盖情况对比

### PHP 测试
- `tests/PHPUnit/Unit/UrlHelperTest.php` - URL处理测试

### Go 测试
- `internal/tracker/url_test.go` - URL规范化测试

### 测试差距
- ⚠️ 需补充：参数排序、编码修正
- **优先级**：低
