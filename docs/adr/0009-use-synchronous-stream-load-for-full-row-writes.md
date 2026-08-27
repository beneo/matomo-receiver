# 全行批量写入采用普通同步 Stream Load

action、visit、link、conversion、conversion_unique、conversion_item 六类全行待写数据，各自在一个 Batch 内合并，并在有数据时各发起一次普通同步 Stream Load。每个请求使用由 `batch_id` 和写入类型确定的稳定 label；系统失败只用同一 label 重放同一份固定待写数据。实现不使用 Stream Load 事务接口，也不启用 Merge Commit：本项目不要求跨表原子性，当前单 Worker 没有同表并发请求需要合并，Merge Commit 忽略调用方 label 也不符合固定数据幂等重试契约。

正式二进制只装配 Stream Load；多行 SQL INSERT 不再作为配置级运行时回滚路径，避免两套可部署写入语义长期漂移。若发布验收需要 A/B，只能在隔离测试工具中复用同一套行构造，对同一数据做真集群结果比较。PHP 的逐 hit INSERT 只用于理解业务流程，不满足本项目的批量写入目的。普通同步 Stream Load 只有在六类写入结果、过滤行定位、稳定 label 重试以及实际批量分布下的真集群性能全部通过后，才允许发布。
