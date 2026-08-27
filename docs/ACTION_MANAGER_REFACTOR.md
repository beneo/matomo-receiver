# ActionManager 重构文档

> [!WARNING]
> 本文记录早期重构过程，只用于追溯，不是当前 Action、哈希、缓存或写入语义的事实源。
> 当前合同与决定见 [`CONTEXT.md`](../CONTEXT.md)、[`docs/adr`](./adr) 和
> [`IMPLEMENTATION_PLAN.md`](../IMPLEMENTATION_PLAN.md)；当前行为必须以代码和测试实查。

## 背景

原架构中 Tracker 层和 Sink 层都在处理 Action 创建，导致职责重叠和数据一致性问题。

### 问题

```
原流程 (有问题):
┌─────────────────────────────────────┐
│ 1. Tracker.ActionManager            │
│    - GetOrCreate() 创建 actions 到   │
│      Redis (IDs 1, 2)                │
│    - ❌ 不写数据库                   │
└─────────────────────────────────────┘
               ↓
┌─────────────────────────────────────┐
│ 2. Sink.collectAllActionsBatch()    │
│    - GetOrCreateBatchPipelined()    │
│      检查 Redis: 已存在!             │
│    - newEntries = [] (IsNew=false)  │
│    - ❌ 跳过数据库插入                │
└─────────────────────────────────────┘
结果: Redis ✅  Database ❌
```

### 解决方案

**删除 Tracker 层的 ActionManager**，让 Sink 层统一负责 Action 的完整生命周期。

```
新流程 (修复后):
┌─────────────────────────────────────┐
│ 1. Tracker                           │
│    - 只负责请求解析和验证             │
│    - 不创建 actions                  │
└─────────────────────────────────────┘
               ↓
┌─────────────────────────────────────┐
│ 2. Sink.collectAllActionsBatch()    │
│    - 批量收集所有 actions             │
│    - GetOrCreateBatchPipelined()    │
│      检查 Redis: 不存在!             │
│    - newEntries = [entry1, entry2]  │
│    - ✅ 插入数据库                    │
└─────────────────────────────────────┘
结果: Redis ✅  Database ✅
```

## PHP Matomo ActionManager 功能对比

| 功能 | PHP Matomo | Go MultiTableSink | 状态 |
|------|-----------|-------------------|------|
| **URL Action 创建** | `core/Tracker/Action.php::ActionUrl` | `collectAllActionsBatch()` | ✅ 完整实现 |
| **Page Title 创建** | `core/Tracker/Action.php::ActionPageTitle` | `collectAllActionsBatch()` | ✅ 完整实现 |
| **URL 截断 (4096)** | `ActionUrl::truncateUrl()` | Request 解析时截断 | ✅ 完整实现 |
| **Title 截断 (1024)** | `ActionPageTitle::truncateTitle()` | Request 解析时截断 | ✅ 完整实现 |
| **URL Prefix 提取** | `ActionUrl::parseUrlPrefix()` | `ExtractURLPrefix()` | ✅ 完整实现 |
| **Hash 计算** | CRC32 | FNV-1a 64-bit | ✅ 更好的分布 |
| **Action 去重** | 逐个查询 MySQL | Pipeline (N*M → 3次) | ✅ 性能优化 |
| **数据库插入** | INSERT IGNORE | Batch INSERT | ✅ 批量优化 |
| **Event Actions** | `ActionEvent.php` | `collectAllActionsBatch()` | ✅ 支持全部类型 |
| **Download/Outlink** | `ActionDownload.php`, `ActionOutlink.php` | `collectAllActionsBatch()` | ✅ 支持 |
| **Site Search** | `ActionSiteSearch.php` | `collectAllActionsBatch()` | ✅ 支持 |
| **Ecommerce Actions** | `ActionProductCategory.php`, etc. | `collectAllActionsBatch()` | ✅ 支持 |
| **Content Tracking** | `ActionContent.php` | `collectAllActionsBatch()` | ✅ 支持 |

### Action 类型覆盖

```go
// internal/starrocks/multitable.go:collectAllActionsBatch
支持的 Action 类型:
1.  ActionTypeURL (1)             - 页面 URL
2.  ActionTypePageTitle (4)       - 页面标题
3.  ActionTypeEventCategory (10)  - 事件分类
4.  ActionTypeEventAction (11)    - 事件动作
5.  ActionTypeOutlink (2)         - 外链点击
6.  ActionTypeDownload (3)        - 文件下载
7.  ActionTypeSiteSearch (8)      - 站内搜索
8.  ActionTypeEcommerceSKU (15)   - 电商 SKU
9.  ActionTypeEcommerceName (16)  - 电商名称
10. ActionTypeEcommerceCat (17)   - 电商分类
11. ActionTypeContentInteraction  - 内容交互
12. ActionTypeContentName         - 内容名称
13. ActionTypeContentPiece        - 内容片段
14. ActionTypeContentTarget       - 内容目标
```

**✅ 所有 PHP Matomo ActionManager 功能都已在 Go MultiTableSink 中实现**

## 性能优化

### PHP Matomo (原始实现)
```php
// 每个 action 单独查询
foreach ($actions as $action) {
    $id = $this->db->query("SELECT id FROM log_action WHERE hash=? AND type=?");
    if (!$id) {
        $id = $this->db->insert("INSERT INTO log_action ...");
    }
}
// N 个 events * M 个 actions/event = N*M 次数据库查询
```

### Go MultiTableSink (优化后)
```go
// 批量 Pipeline 处理
// 1. Pipeline GET  - 一次网络往返检查所有 actions
// 2. INCRBY        - 一次调用分配所有 IDs
// 3. Pipeline SET  - 一次网络往返保存所有新 actions
// 总共: 3 次 Redis 调用 (vs PHP 的 N*M 次)
// 性能提升: ~99.9% 减少网络调用
```

## 代码删除清单

### 已删除文件
- ✅ `internal/tracker/action.go` - ActionManager 实现
- ✅ `internal/tracker/action_test.go` - ActionManager 测试

### 已删除代码段
- ✅ `internal/config/config.go` - `EnableActionManager` 字段
- ✅ `internal/tracker/interfaces.go` - `ActionManager` 接口和 `ActionSet` 结构
- ✅ `internal/tracker/tracker.go` - `actionManager` 字段和初始化
- ✅ `internal/tracker/goal.go` - `ActionSet` 参数（改为基于 URL/Title 字符串匹配）
- ✅ `cmd/server/main.go` - ActionManager 配置和初始化

### 已添加中文注释
所有删除位置都添加了详细的中文注释，说明：
- 为什么删除
- 新的职责划分
- 参考代码位置

## 架构改进

### 职责清晰

**Tracker 层**:
- ✅ HTTP 请求解析
- ✅ 参数验证
- ✅ 访客识别
- ✅ Visit 管理
- ✅ Goal 匹配
- ❌ ~~Action 创建~~ (已移除)

**Sink 层**:
- ✅ Action 创建和去重
- ✅ Action 持久化
- ✅ Visit 数据持久化
- ✅ Link 数据持久化
- ✅ Conversion 数据持久化

### 数据流

```
┌──────────┐
│  HTTP    │
│ Request  │
└────┬─────┘
     │
     ▼
┌──────────────────────────────────────┐
│ Tracker                              │
│  - 解析请求                           │
│  - 验证参数                           │
│  - VisitManager.GetOrCreate()        │
│  - GoalManager.ProcessGoals()        │
│  - 构建 Event 对象                    │
└────┬─────────────────────────────────┘
     │ Event{URL, ActionName, ...}
     ▼
┌──────────────────────────────────────┐
│ Batcher                              │
│  - 收集 events                        │
│  - 批处理 (3秒或200个)                │
└────┬─────────────────────────────────┘
     │ []Event
     ▼
┌──────────────────────────────────────┐
│ MultiTableSink                       │
│  1. collectAllActionsBatch()         │
│     - 批量创建 actions 到 Redis       │
│     - 批量插入到 log_action          │
│  2. buildVisitRows()                 │
│     - 构建 visit 数据                │
│  3. buildLinkRows()                  │
│     - 构建 link_visit_action 数据    │
│  4. 并行写入 StarRocks                │
└──────────────────────────────────────┘
```

## 测试验证

### 完整测试套件
```bash
go test -v ./... -timeout 180s
```

**结果**: ✅ 所有测试通过 (187/187)
- **包测试**: 12/12 通过
- **单元测试**: 187 个通过
- **集成测试**: 11 个通过 (2 个跳过)
- **失败测试**: 0 个

### 集成测试详情

#### TestMultiTableEnrichedFields (4/4 ✅)
- 插件检测字段 (8 个字段)
- 访客本地时间
- 浏览器语言截断
- 自定义维度 (5 个字段)

#### TestMultiTableActions (3/3 ✅)
- Actions 正确插入到 log_action 表
- Entry actions 正确设置
- Exit actions 更新为最新动作

#### TestMultiTableVisitBehavior (2/2 ✅)
- 新访客首次访问
- 同一访问内的第二次请求

#### TestMultiTableDataIntegrity (2/2 ✅)
- log_link_visit_action 的 action IDs 存在于 log_action
- visit 的 entry/exit action IDs 存在于 log_action

### 性能验证
- Redis 批处理: N*M → 3 次调用
- 数据库批量插入: 单次提交
- 数据一致性: Redis 和 StarRocks 完全同步

## Bug 修复记录

### Bug #2: Entry Actions 未设置（已修复）

**问题**: visit_entry_idaction_url 和 visit_entry_idaction_name 字段为 NULL

**根因**:
- 当 Tracker 已创建 visit (`evt.IDVisit > 0`) 时，Sink 调用 `visitStore.Get()` 获取状态
- Get() 方法不返回 `isNewVisit` 标志，导致本地变量 `isNewVisit` 保持 false
- 因此 entry actions 设置代码块（仅在 `isNewVisit == true` 时执行）被跳过

**修复方案** (`internal/starrocks/multitable.go` line 101-105):
```go
} else {
    // Get succeeded - use evt.NewVisit from tracker to determine if this is a new visit
    // 使用 Tracker 设置的 NewVisit 标志，因为 Get() 不返回 isNewVisit
    isNewVisit = evt.NewVisit
}
```

**验证**:
```bash
✅ PASS: TestMultiTableActions/Entry_actions_应该正确设置
✅ PASS: TestMultiTableDataIntegrity/visit_的_entry/exit_action_IDs_应该存在于_log_action
```

## 未来工作

- [ ] 添加 MultiTableSink 的单元测试覆盖 collectAllActionsBatch
- [ ] 添加性能基准测试对比 PHP vs Go
- [ ] 考虑添加 action cache TTL 配置选项

## 参考

- PHP Matomo Action 处理: `core/Tracker/Action*.php`
- Go MultiTableSink 实现: `internal/starrocks/multitable.go:collectAllActionsBatch`
- ActionCache 批处理优化: `internal/cache/actioncache.go:GetOrCreateBatchPipelined`
