# StarRocks 是 Action 去重事实源，Redis 只作缓存

Matomo PHP 5.5.2 查询 Action 时使用 `hash=CRC32(name) AND name=? AND type=?`，如果已有重复则取最小 `idaction`；hash 只用于缩小查询范围。现有 Go 实现却只用 `hash + type` 作为 Redis key，并把 24 小时缓存未命中直接解释为 Action 不存在。真实隔离 Redis 复现表明，同一 Action 首次写出 TTL 为 86,400 秒，key 到期后再次请求会生成不同 Snowflake ID。生产全表核对时，18,640,782 条 action 中有 396,518 组完整 `(hash,type,name,url_prefix)` 重复，多出 1,864,848 行；重复最多的一组有 240 行，其中 237/239 个相邻 Snowflake 生成时间间隔落在 23 至 25 小时。另有 15,770 个 `hash + type` 桶包含多个不同完整 Action 身份，证明 hash 碰撞也不是纯理论风险。

因此，Redis 只保留已经成功写入 StarRocks 的 Action 映射缓存，`matomo_log_action` 才是去重事实源。一个 Batch 先规范化并去重全部 Action，对新版本完整身份缓存 key 做批量读取；所有缓存未命中合并成一次 StarRocks 查询，按 PHP 的完整条件匹配并复用最小 `idaction`；只有数据库也不存在的 Action 才分配新 ID 并形成 action 待写数据。Redis 映射必须等本 Batch 必要写入全部到达终态后再发布。缓存继续使用 24 小时 TTL 控制工作集内存，但 TTL 到期只会触发数据库回查，不能再制造新 Action。

新实现不读取现有只含 `hash + type` 的旧缓存 key，避免继续采信碰撞或指向重复高 ID 的映射。当前改动先停止制造新的重复，并让后续引用收敛到现有最小 `idaction`；历史重复行及其既有引用不在本次直接删除或改写，必须另做全量影响验证。StarRocks 查询与新 ID 分配之间的跨进程竞态由 ADR 0015 的单活动 Receiver 约束排除；该结论不适用于未来横向扩容。
