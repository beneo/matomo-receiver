# php-go-tracker-03 — 工具与插件体系对比

对 `piwik.php` 引入的 Common/Url/IP/Plugin 相关文件与 Go 的对应实现进行差异梳理。

## Common / Helpers
- **core/Common.php**：全局工具（参数过滤、随机数、时间、异常包装、类型转换）。  
  - **Go**：工具分散在各包，未集中封装；错误直接返回，缺少统一的异常封装/日志辅助。
- **core/UrlHelper.php & core/Url.php**：URL 规范化、查询参数处理、host/path 解析。  
  - **Go**：`internal/tracker/url_normalizer.go` 处理去参/保留 fragment，`RequestParser` 解析 query/form；缺少完整 URL helper（如 host/port 处理、参数排序、多次编码解码）。
- **core/IP.php**：IPv4/IPv6 处理、掩码、私网识别。  
  - **Go**：`internal/tracker/ip_processor.go` 支持可信代理、匿名化掩码配置；可补充私网判定/格式化方法与更完整的掩码策略。
- **core/Piwik.php**：核心常量、翻译、调试开关。  
  - **Go**：无全局常量模块；配置与日志开关散落在 env 与 logger。

## Plugin 系统
- **core/Plugin.php / Plugin/Manager.php / Plugin/Controller*.php**：插件生命周期、激活/禁用、事件钩子、API 控制器。  
  - **Go**：无插件框架；所有功能内建（VisitManager/ActionManager/Goals）。缺少可插拔/Hook 机制，无法动态加载第三方扩展。
- **core/Singleton.php**：单例基类。  
  - **Go**：依靠 package 级单例或依赖注入；无统一单例管理。
- **plugins/Actions/…** 等在 tracker 阶段的插件：通过维度钩子 `onNewAction/onExistingVisit` 等写字段。  
  - **Go**：字段写入直接编码在 VisitState/Action 构建；无“维度”接口。若要扩展（例如自定义维度、内容追踪外的扩展），需显式改代码。

## Config / Option
- **core/Config.php & core/SettingsPiwik.php**：INI + DB option 组合配置，可热更新。  
  - **Go**：`internal/config/config.go` 仅 env；无 option 表、无热加载。需要动态配置时需新建存储层。

## Bootstrap / Environment
- **core/bootstrap.php & Piwik\Application\Environment**：初始化 DI、路径、错误处理、插件加载、DB 连接。  
  - **Go**：`cmd/server/main.go` 手工 wiring（Redis/StarRocks/Tracker）；无 DI 容器/模块化装配。若要拓展多入口或测试替换实现，需引入 DI 框架或简单的工厂层。

## 改进建议（按优先级）
1. **URL/IP 工具补全**：补充 host/port 规范化、私网判定、参数排序，复用到 tracker 输入校验，提升与 PHP 一致性。
2. **配置热加载/Option 支持**：若需要运行时改配置，引入 option 存储（Redis/DB）并在 tracker 初始化时加载，模仿 PHP Config/Option。
3. **可插拔 Hook**：设计轻量事件总线（如 BeforeParse/AfterEnrich/BeforeInsert），便于后续扩展自定义维度或审计。
4. **CORS/Headers 常量化**：将常用头、响应行为集中封装，减少分散实现。
5. **Cookie 统一处理**：引入 cookie 工具（解析/生成 visitorid/session），与 URL/IP 工具同层封装，便于 tracker 使用。

## 字段/参数映射详表

| PHP 组件 | Go 对应 | 是否对齐 | 备注 |
|---------|---------|---------|------|
| 插件系统 | `hooks.go` + 接口 | ⚠️ | Go用接口替代动态插件 |
| 配置INI/Option | env变量 | ❌ | Go无热加载 |
| DI容器 | 手动装配 | ❌ | Go无DI框架 |
| 工具类Common | 分散各包 | ⚠️ | Go无集中工具 |

## 测试覆盖情况对比
- PHP：插件生命周期、配置热加载测试
- Go：hooks基础测试
- **优先级**：中
