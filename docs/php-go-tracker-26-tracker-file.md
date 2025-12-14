# php-go-tracker-26 — core/Tracker.php 对比（主流程）

- **PHP 作用**：主控制器，处理单条/批量请求，调用 Request/Processor/Plugins，管理 visit/action 写入，处理错误、归档失效、事件触发。
- **Go 对应**：`internal/tracker/tracker.go`：Parse→Normalize→Enrich→Auth/Exclusion→Visit/Action→Batcher；BulkHandler 负责批量解析；无归档逻辑。
- **差异**：缺少插件钩子、归档失效通知、异常事件；错误直接转 Response；Bulk 容错策略不同（PHP per-request，Go 可能整体失败）。
- **改进建议**：增加 hook/observer 以扩展；对齐 Bulk 容错；如需归档失效通知，可在写入后触发异步事件。

## 字段/参数映射详表

| PHP 方法/属性 | Go 对应 | 数据类型/签名 | 是否对齐 | 备注 |
|-------------|---------|-------------|---------|------|
| **core/Tracker.php** ||||
| `Tracker::$countOfLoggedRequests` | 无 | 计数器 | ❌ | Go不跟踪已处理数 |
| `Tracker::main($handler, $requestSet)` | `trackerImpl.Handle()` | 主入口 | ⚠️ | Go无Handler抽象 |
| `Tracker::track($request)` | `track()` 内部方法 | 单请求处理 | ✅ | 流程对齐 |
| `Tracker::shouldRecordRequest()` | `ExclusionChecker.ShouldExclude()` | 排除检查 | ⚠️ | Go可选启用 |
| `Tracker::trackRequest($request)` | `enrichRequest() + ProcessVisitAction()` | 请求处理链 | ✅ | 流程对齐 |
| `Tracker::outputResponse()` | 返回`*Response` | 响应输出 | ⚠️ | Go返回对象，不直接输出 |
| `Tracker::initCorePiwikInTrackerMode()` | `main()` 初始化 | 核心初始化 | ⚠️ | Go在启动时完成 |
| `Tracker::invalidateTrackingCache()` | 无 | 归档失效通知 | ❌ | Go无归档机制 |
| **钩子/事件** ||||
| `Tracker.detectRequestRequiresAuth` | `AuthValidator.Validate()` | 认证检查钩子 | ⚠️ | Go无钩子，直接调用 |
| `Tracker.isExcludedVisit` | `ExclusionChecker` | 排除钩子 | ⚠️ | Go接口模式 |
| `Tracker.newTrackerAction` | `ProcessVisitAction()` | 动作创建钩子 | ⚠️ | Go无插件扩展点 |
| `Tracker.recordAction` | `Batcher.Add()` | 动作记录钩子 | ⚠️ | Go无钩子通知 |
| `onTrackerException` | 无 | 异常钩子 | ❌ | Go用error返回 |
| **Bulk处理** ||||
| `Tracker::getRequestSet()` | `BulkHandler.Parse()` | 请求集合 | ⚠️ | Go解析为切片 |
| `RequestSet::restoreState()` | 无 | 状态恢复 | ❌ | Go无状态恢复 |
| `RequestSet::getRequests()` | `[]*ParsedRequest` | 请求迭代 | ✅ | 返回切片 |
| **错误处理** ||||
| `Tracker::handleFatalErrors()` | `recovery` middleware | Fatal错误 | ⚠️ | Go用panic/recover |
| `Tracker::getTrackerException()` | error返回 | 异常封装 | ⚠️ | Go无异常对象 |
| `Tracker::exitWithException()` | 返回error Response | 异常退出 | ⚠️ | Go不中断流程 |

## 测试覆盖情况对比

### PHP 测试
- **测试文件**：
  - `tests/PHPUnit/Integration/TrackerTest.php` - 主流程集成测试（~500行）
  - `tests/PHPUnit/Unit/Tracker/TrackerTest.php` - Tracker单元测试
  - `tests/PHPUnit/System/OneVisitorTwoVisitsTest.php` - 系统级测试
  - `tests/PHPUnit/System/BulkTrackingTest.php` - Bulk系统测试
- **覆盖范围**：单元、集成、系统测试全覆盖
- **关键测试场景**：
  - 单请求完整流程（Parse→Track→Store）
  - Bulk请求批量处理与容错
  - 排除规则（bot、IP、UA）
  - 插件钩子触发顺序
  - 异常捕获与错误响应
  - 归档失效通知

### Go 测试
- **测试文件**：
  - `internal/tracker/request_test.go` - 请求解析（710行）
  - `internal/tracker/bulk_test.go` - Bulk处理（310行）
  - `internal/tracker/exclusion_test.go` - 排除逻辑测试
  - `internal/tracker/hooks_test.go` - 钩子系统测试
  - 无端到端主流程测试
- **覆盖范围**：单元测试为主，缺少集成/系统测试
- **关键测试场景**：
  - 请求解析各种参数组合
  - Bulk字符串解析（前缀处理）
  - 排除规则匹配（IP/UA）
  - 钩子触发与中断
- **测试工具**：标准库testing、table-driven tests

### 测试差距
- ❌ **缺失**：端到端主流程测试（HTTP→Tracker→StarRocks）
- ❌ **缺失**：Bulk容错场景测试（单条失败不影响其他）
- ❌ **缺失**：插件钩子集成测试（Go hooks测试但无完整链路）
- ❌ **缺失**：归档失效通知测试（Go未实现）
- ⚠️ **部分覆盖**：错误处理测试（Go测试解析错误但缺少运行时错误）
- **优先级**：高 - 增加端到端集成测试；高 - Bulk容错测试；中 - 扩展错误场景
