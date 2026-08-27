# 固定 label 重试到写入终态

生产 StarRocks 3.4.5 的隔离库实测表明：失败的 Stream Load label 可以复用，每次复用会创建新事务；首个事务仍在运行时，同 label 请求返回 `Label Already Exists` 和 `ExistingJobStatus=RUNNING`；首个事务完成后，同 label 请求返回 `ExistingJobStatus=FINISHED`，重复请求没有多写数据。因此，一个 `batch_id + 写入类型` 只使用一个稳定 label，所有网络结果不确定和系统失败都以该 label 重放同一份固定待写数据。`Success` 与 `Label Already Exists + FINISHED` 是成功终态；`Label Already Exists + RUNNING` 退避后继续确认；`Publish Timeout` 表示事务已经提交但数据暂未可见，作为成功终态单独计量。其他网络、HTTP、响应解析和 StarRocks 系统失败，在进程存活期间使用有上限的退避无限重试，不设置会主动丢批的 attempt 或 elapsed-time 上限。

同一轮实测还表明：`strict_mode=true`、`max_filter_ratio=1` 时，混合批次会提交有效行并过滤坏行；但六类写入并行后，被过滤行的依赖行和状态可能已经在其他表提交，不能据此安全完成 Batch。正式写入因此改用 `strict_mode=true`、`max_filter_ratio=0`，并在固定 payload 形成前按来源 hit 完整验证和隔离。Stream Load 仍记录过滤计数、ErrorURL、拒绝原因和原始拒绝行，并映射回恢复记录中的 event ID；任何过滤行都属于意外过滤，不是成功或坏行终态，当前 Batch 保留恢复记录、阻塞状态发布并按系统故障退避报警。不能凭 Message 子串删除固定 payload 中的一行继续处理。

真集群上的 `information_schema.loads` 和 `information_schema.stream_loads` 会被最后一次同 label 重复请求产生的 `CANCELLED/TxnId=-1` 记录遮住，不能单独作为原事务提交真相，只用于观测和排障。提交判断以当前 Stream Load 请求返回的 `Status` 与 `ExistingJobStatus` 为准。生产六张目标表实查均为 Primary Key 表，且集群 `label_keep_max_second=259200`；即使成功 label 三天后过期，单 Worker 顺序处理下重放固定全行数据仍是幂等 upsert。
