# 必要的 StarRocks 写入完成后再发布 Redis 状态

Batch 翻译期间只推进工作状态；visit 状态、action 映射、visitor profile、Goal/订单状态等新状态，必须等六类固定待写数据全部到达终态后，才能发布到 Redis 供后续 Batch 使用。发布内容只使用可重复执行的绝对赋值，并与删除当前 Batch 恢复记录放在同一次 Redis `MULTI/EXEC` 中；不能包含 `HINCRBY` 等重放会再次推进状态的命令。这样可防止后续 hit 基于数据库中不存在的 visit、link、action 或 conversion 继续计算，也避免状态发布到一半被下一 Batch 读取；代价是写入期间要保留完整工作状态并串行翻译 Batch。该顺序不影响 HTTP 异步确认。
