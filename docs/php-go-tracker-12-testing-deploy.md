# php-go-tracker-12 — 测试与部署对比

比较 PHP Matomo 与 Go 版本在测试策略、部署形态、配置方式上的差异。

## 测试策略
- **PHP**：大量 PHPUnit/System/UI 测试覆盖 tracker、插件、归档；有 fixtures（OmniFixture 等）和期望 XML/JSON。  
- **Go**：单元/集成测试分布于 `internal/...`，覆盖 ActionCache、VisitState、StarRocks client；缺少端到端 tracker 测试与回归数据集。
- **差异**：Go 没有等价的 System/UI 回归；缺少 bulk/goal/ecommerce 真实轨迹验证。
- **建议**：引入端到端测试（模拟 HTTP hit→StarRocks），可重用 Matomo fixtures 或生成对照数据；增加 time_spent/entry-exit/goal/ecommerce 覆盖。

## 部署形态
- **PHP**：在 Web/PHP-FPM 环境运行，依赖 MySQL/Redis/GeoIP，插件目录可动态扩展；配置通过 INI/DB。  
- **Go**：单一二进制 + Hertz 服务，依赖 Redis/StarRocks/可选 GeoIP；配置通过环境变量（`config/config.go`）。无插件目录。
- **差异**：Go 部署更简单但缺少插件热扩展；配置不可 DB 驱动。  
- **建议**：提供容器镜像示例与 Helm/Compose；记录必需/可选依赖（Redis/StarRocks/GeoIP 数据库）。

## 配置管理
- **PHP**：config.ini.php + option 表，可热修改；插件可写配置 UI。  
- **Go**：环境变量读取，不支持热更与 DB 配置；需重启生效。  
- **建议**：如需动态配置，可引入 option 存储（Redis/DB）与热更新机制，或提供配置文件读取层。

## 迁移/升级
- **PHP**：`core/Updates` 提供逐版本迁移，自动执行 DB schema 变更。  
- **Go**：无迁移框架；StarRocks schema 通过 `deploy/starrocks_schema.sql` 手工维护。  
- **建议**：引入迁移工具（Atlas/Flyway）管理表变更；在发布说明中列出必需迁移。

## 运行监控/观测
- **PHP**：依赖 Web/PHP-FPM 指标；Matomo 自身日志。  
- **Go**：内置 Prometheus/OTEL（`internal/obs`），需暴露 `/metrics`。  
- **差异**：PHP 无内建 Prom；Go 可直接集成监控。

## 打包/镜像
- **PHP**：源码部署或打包 tarball，插件可下载。  
- **Go**：可构建静态二进制/容器镜像；需包含 `.tmp/matomo` 资源（matomo.js）。  
- **建议**：在镜像中嵌入/挂载 matomo.js；文档说明版本对齐。

## QA 建议
1. 建立对照数据集：使用 Matomo fixtures 生成日志，对比 PHP/Go 产出表，自动比对字段差异。
2. 增加负载/并发测试：验证 VisitState Redis 锁与 StarRocks 批写性能。
3. 发布检查清单：配置项、迁移 SQL、GeoIP 数据库、设备检测资源、监控端点验证。

## 字段/参数映射详表

| 部署方式 | PHP | Go |
|---------|-----|-----|
| 部署形态 | 源码/tarball | 单二进制 |
| 配置方式 | INI+DB | env变量 |
| 依赖管理 | Composer | Go modules |
| 热更新 | 支持 | 需重启 |

## 测试覆盖情况对比
- PHP：完整系统测试+Fixtures
- Go：单元+部分集成测试
- **优先级**：高
