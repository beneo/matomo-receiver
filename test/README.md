# Matomo Receiver 集成测试

本目录包含 Matomo Receiver 的集成测试，用于验证完整的请求处理流程和数据正确性。

## 测试覆盖范围

### 1. EnrichedFields 测试 (`TestMultiTableEnrichedFields`)
- ✅ 插件检测字段（8个）：cookie, pdf, flash, java, quicktime, realplayer, silverlight, windowsmedia
- ✅ 访客本地时间（visitor_localtime）
- ✅ 浏览器语言截断（location_browser_lang）
- ✅ 自定义维度（custom_dimension_1-5）

### 2. Action 管理测试 (`TestMultiTableActions`)
- ✅ Actions 插入到 log_action 表
- ✅ Entry actions 正确设置（首次访问）
- ✅ Exit actions 更新为最新动作

### 3. 访问行为测试 (`TestMultiTableVisitBehavior`)
- ✅ 新访客首次访问
- ✅ 同一访问内的多次请求
- ⏭️ 回访访客（30分钟后新访问） - 需手动测试

### 4. 数据完整性测试 (`TestMultiTableDataIntegrity`)
- ✅ log_link_visit_action 的 action IDs 存在于 log_action
- ✅ visit 的 entry/exit action IDs 存在于 log_action

## 前置要求

1. `REDIS_TEST_ADDR` 指向隔离 Redis，`REDIS_TEST_DB` 必须是大于 0 的专用 DB；测试只执行 `FLUSHDB`
2. `STARROCKS_TEST_DSN` 指向名称以 `matomo_receiver_test_` 开头的隔离数据库
3. `MATOMO_RECEIVER_TEST_SERVER_URL` 指向使用上述同一组隔离存储的 Receiver

## 运行测试

### 快速开始

```bash
# 运行所有集成测试
./test/run_integration_tests.sh
```

### 手动运行

```bash
# 运行所有测试
go test -tags=integration -v ./test

# 只运行单元测试（跳过集成测试）
go test -v ./test

# 运行特定测试
go test -tags=integration -v ./test -run TestMultiTableEnrichedFields

# 运行特定子测试
go test -tags=integration -v ./test -run TestMultiTableEnrichedFields/插件检测字段
```

## 测试场景

测试使用预定义的场景（`test_helpers.go`）：

1. **NewVisitorFirstVisit**: 新访客首次访问
2. **SameVisitTwoPageviews**: 同一访问内浏览2个页面（间隔10秒）
3. **CustomDimensionsScenario**: 自定义维度测试
4. **LongBrowserLanguageScenario**: 长浏览器语言截断测试
5. **ReturningVisitorNewVisit**: 回访访客新访问（需等待31分钟）

## 测试数据清理

这些测试带 `integration` build tag，默认 `go test ./...` 不会执行。显式运行后，测试会在每个子测试前执行破坏性清理：
- 清空 `REDIS_TEST_DB` 指定的 Redis 逻辑库
- 清空 `STARROCKS_TEST_DSN` 隔离库中的 `log_visit`, `log_action`, `log_link_visit_action`, `log_conversion`

## 已知问题

当前测试会暴露以下 bugs：

1. **log_action 表为空** - Actions 在 Redis 中创建但未插入 StarRocks
2. **Entry actions 为 NULL** - 首次访问时 entry action 未正确设置
3. **visit_total_actions 计数错误** - 显示 3 但实际只有 2 次请求

## 测试输出示例

```
=== RUN   TestMultiTableEnrichedFields
=== RUN   TestMultiTableEnrichedFields/插件检测字段
    integration_multitable_test.go:230: 运行场景: 新访客首次访问 - 新访客第一次访问网站，发送单个请求
    integration_multitable_test.go:234: 发送请求 1/1
    integration_multitable_test.go:241: 等待批处理完成...
--- PASS: TestMultiTableEnrichedFields (5.50s)
    --- PASS: TestMultiTableEnrichedFields/插件检测字段 (5.50s)
```

## 扩展测试

要添加新的测试场景：

1. 在 `test_helpers.go` 中定义新的 `TestScenario`
2. 在 `integration_multitable_test.go` 中添加测试用例
3. 使用 `RunScenario()` 执行场景
4. 使用 `tdb.query*()` 方法验证数据

## 故障排查

### 测试失败：连接 StarRocks 失败
```bash
# 检查 StarRocks 是否运行
docker ps | grep starrocks

# 检查 StarRocks 端口
docker exec starrocks mysql -h127.0.0.1 -P9030 -uroot -e "SELECT 1"
```

### 测试失败：连接 Redis 失败
```bash
# 检查 Redis 是否运行
redis-cli ping
```

### 测试失败：连接服务器失败
```bash
# 检查服务器是否在端口 8080 监听
lsof -i :8080

# 启动服务器
./bin/matomo-receiver
```

## 性能考虑

- 每个集成测试需要 5-15 秒（包括批处理等待时间）
- 完整测试套件约需 1-2 分钟
- 使用 `-short` 标志可跳过集成测试，用于快速反馈
