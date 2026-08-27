# Batch 顺序翻译，写入类型并行

HTTP 请求线程只执行解析、决定接收与否所必需的校验、鉴权和排除规则，然后把有效 hit 送入进程内队列；它不得创建或推进 visit、action、visitor profile 等 Redis 业务状态。一个翻译 Worker 按入队顺序处理 Batch，读取上一 Batch 的已发布状态，并在内存中生成本 Batch 的固定待写数据。当前 `tracker.GetOrCreateVisit` 在入队前创建和修改 Redis visit 状态，违反该边界，实施时必须移入异步翻译阶段或拆成不发布业务状态的只读判断。

同一 Batch 的 action、visit、link、conversion、conversion_unique、conversion_item 六类写入可以并行执行，并分别完成重试；一类失败不得取消已经发出的其他写入。六类写入全部到达终态——该类固定 payload 已成功提交，或该类本来为空——之后，才一次性发布本 Batch 的 Redis 业务状态并开始下一 Batch。已经冻结的 payload 若出现 StarRocks 过滤行，按 [ADR 0019](./0019-validate-and-isolate-a-whole-hit-before-freezing-the-batch.md) 阻塞并报警，不能把过滤或丢弃视作终态。当前按 visitor 分片的 `ParallelBatcher` 不接入生产，因为 action 使用全局键、订单唯一性使用 `(idsite, idorder)`，仅按 visitor 分片不能覆盖全部共享状态。只有观测证明单翻译 Worker 是实际瓶颈后，才能另行设计覆盖全部状态键的分片方案。
