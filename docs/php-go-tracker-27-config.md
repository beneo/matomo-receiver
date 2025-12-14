# php-go-tracker-27 — core/Config.php 对比（配置读取）

- **PHP 作用**：解析 config.ini.php，支持 sections/override，缓存到内存；可与 option 表叠加，提供写回能力（某些设置）。
- **Go 对应**：`internal/config/config.go` 静态解析环境变量，赋默认值；无文件/DB 叠加，也无写回。
- **差异**：无法分层覆盖/按环境配置；更新需重启。PHP 配置项更多（归档、隐私、插件开关）。
- **改进建议**：支持配置文件读取（YAML/INI）+ env 覆盖；提供可选 option 叠加与热加载，以接近 PHP 体验。

## 字段/参数映射详表

| 配置项 | PHP来源 | Go来源 | 是否对齐 |
|-------|--------|--------|---------|
| 数据库连接 | config.ini | env | ⚠️ |
| Tracker开关 | option表 | env | ❌ |
| 站点配置 | DB | Redis(部分) | ⚠️ |
| 热加载 | 支持 | 不支持 | ❌ |

## 测试覆盖情况对比
- PHP：配置加载、优先级测试
- Go：`config_test.go` env解析测试
- **优先级**：中
