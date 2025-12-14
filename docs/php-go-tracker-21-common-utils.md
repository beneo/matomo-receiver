# php-go-tracker-21 — core/Common.php 对比（通用工具）

- **PHP 作用**：集中提供参数清洗、类型转换、随机/安全函数、异常包装、路径/文件辅助、调试输出等静态工具，被全局广泛依赖。
- **Go 对应**：无集中 Common；各功能分散在 `url_normalizer.go`、`ip_processor.go`、`binary.go` 等文件。
- **差异**：缺少统一入口可能导致重复实现；但分包更符合 Go 风格。
- **改进建议**：整理常用工具（字符串/时间/随机/网络）到小型 internal/util 包，减少重复并便于测试；保持显式依赖，避免 PHP 式巨石 Common。

## 字段/参数映射详表

| PHP Common方法 | Go 对应 | 位置 | 是否对齐 |
|-------------|---------|------|---------|
| `Common::sanitizeInputValue()` | 分散在各parser | tracker | ⚠️ |
| `Common::getRequestVar()` | `QueryParams.Get()` | 标准库 | ✅ |
| `Common::mb_substr()` | UTF-8原生支持 | - | ✅ |
| `Common::generateUniqId()` | `uuid.New()` | 第三方库 | ✅ |
| `Common::hashStringToInt()` | `fnv.New64a()` | 标准库 | ✅ |

## 测试覆盖情况对比

### PHP 测试
- `tests/PHPUnit/Unit/CommonTest.php`

### Go 测试
- 工具分散，无统一测试

### 测试差距
- ⚠️ 需补充：工具函数集中测试
- **优先级**：低
