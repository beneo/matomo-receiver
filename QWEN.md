# Matomo Receiver 事实源索引

本文件只负责指路，不重复描述实现。修改、审核、发布前，按以下优先级核对：

1. 真实代码、测试输出、运行时配置、StarRocks/Redis 实查结果；
2. [CONTEXT.md](./CONTEXT.md)：产品边界与已确认合同；
3. [docs/adr](./docs/adr)：已采纳及被取代的架构决策；
4. [IMPLEMENTATION_PLAN.md](./IMPLEMENTATION_PLAN.md)：实现与验收门禁；
5. [README.md](./README.md)、[deploy/README.md](./deploy/README.md) 与 [deploy/docker/README.md](./deploy/docker/README.md)：当前构建、配置和发布操作。

`docs/php-go-tracker-*`、`docs/handoff.md`、`docs/ACTION_MANAGER_REFACTOR.md`、旧审查报告和旧路线图是历史调查材料，不是当前行为或发布依据。内容与上述事实源冲突时，以实时查核和更高优先级事实源为准。

## 当前不可绕过的边界

- HTTP 成功只表示整个请求已原子送达进程内队列；StarRocks 写入异步完成。
- 只有一个 Worker。默认按最多 1000 hit 冻结一个 Batch；每种非空写入类型最多发起一次普通同步 Stream Load，六种类型可以并行。
- 正式二进制只允许 `stream_load`；不提供运行时 SQL `INSERT` 回滚模式，不使用 2PC 或 Merge Commit。
- 重试必须保持同一 label 和同一 body；六种写入全部终态成功后，才发布 Redis 绝对状态。
- 构建使用 Go 1.25.4；发布镜像使用完整 Git SHA 标签和 registry digest，不使用 `latest`。
- 任何 Standards 或 Spec 审核阻断、测试失败、Schema 不兼容、镜像不可复现，都禁止合并和发布。

## 最小验证命令

```bash
GOTOOLCHAIN=local go test -count=1 ./...
GOTOOLCHAIN=local go vet ./...
GOTOOLCHAIN=local go test -race -count=1 ./...
```

涉及 StarRocks 的结论必须使用独立测试库和真实 Stream Load 复现；不得用 mock、抽样或自述代替发布证据。
