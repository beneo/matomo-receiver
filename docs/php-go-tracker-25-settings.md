# php-go-tracker-25 — SettingsPiwik/SettingsServer 对比（配置层）

- **PHP 作用**：统一读取 config.ini.php 与 DB option，提供全局/服务器配置（tracker 开关、路径、安全策略），支持动态更新与分环境覆盖。
- **Go 对应**：`internal/config/config.go` 仅从环境变量读取一次；无 option 表、无分层配置。
- **差异**：缺少运行时改配置/站点级覆盖；修改需重启。部分 PHP 开关（如匿名化、DNT）需手动实现。
- **改进建议**：引入 option 存储（Redis/DB）与热加载，支持站点级配置；提供默认值与覆盖顺序（env > option > default）以贴近 PHP。

## 字段/参数映射详表
| PHP Settings | Go Config | 是否对齐 |
|-------------|---------|---------|
| INI文件 | env变量 | ⚠️ |
| Option表 | 无 | ❌ |
| 热加载 | 需重启 | ❌ |
| 站点级配置 | 全局配置 | ❌ |

## 测试覆盖情况对比
- PHP：配置加载、覆盖顺序测试
- Go：`config_test.go` 仅测试env解析
- **优先级**：中
