# 翻译一次，重试固定的待写数据

每个 Batch 只执行一次 PHP→Go 行为翻译和状态计算，生成按写入类型分组且内容固定的待写数据；某项写入失败时只重放对应数据，不重新翻译原始 hit。固定数据、稳定 labels、各类完成状态和最终绝对值 Redis 状态在第一次 StarRocks 写入前进入 [Batch 恢复记录](./0018-recover-the-current-translated-batch-before-state-publication.md)。这样可避免重试或重启后重复推进 visit 状态、计数和 conversion 等副作用，并允许不同写入类型独立落库；代价是写入完成前需要保留和持久化完整快照。
