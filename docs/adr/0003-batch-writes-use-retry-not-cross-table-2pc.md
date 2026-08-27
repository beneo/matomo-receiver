# 批量写入采用部分成功后补齐

一个 Batch 对不同表或不同写入类型的操作可以独立成功，不使用协调式跨表 2PC，也不回滚已经成功的写入；失败部分通过重试补齐，补齐期间允许数据暂时不完整。该选择优先保证批量吞吐，并与“HTTP 只承诺进程内送达、允许进程级丢失”的边界一致。依据 [ADR 0018](./0018-recover-the-current-translated-batch-before-state-publication.md)，进程在补齐前退出时由下一个租约持有者用恢复记录继续重放；只有恢复记录本身不可用、丢失或无法恢复时，部分成功才可能成为永久缺失。报警和日志必须区分可恢复的当前 Batch 与已永久丢失的未翻译队列 hit。本决定取代 [ADR 0001](./0001-cross-table-atomicity-via-coordinated-2pc.md)。
