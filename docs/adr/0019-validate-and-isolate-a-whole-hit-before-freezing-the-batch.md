# 在固定 Batch 前验证并整体隔离坏 hit

一个 hit 可以同时派生 Action、Visit、Link、普通 conversion、订单唯一行和商品行，并推进 Visit、visitor profile、Goal 与订单工作状态。若让六类并行 Stream Load 各自以 `max_filter_ratio=1` 过滤坏行，Action 或 Visit 被过滤时其 Link 可能已经提交，conversion 被过滤时 conversion_unique、item 或 Visit 转化标记也可能已经提交；即使只有 Link 被过滤，最终 Redis Visit 计数和上一动作引用仍已包含该 hit。因此，“StarRocks 拒绝哪一行就丢哪一行”不能保持业务关系，也不能安全到达写入终态。

翻译 Worker 按 hit 顺序执行纯候选步骤：读取当前 Batch 工作状态，计算该 hit 的全部派生表变更和下一状态，但先不修改工作状态。候选变更使用启动时从六张生产目标表核对过的契约验证全部列名、类型、长度、精度、非空、主键、日期范围、十六进制字段、UPSERT/DELETE 形状及内部引用；业务规则验证站点、Action、Visit、Goal、订单和商品关系。只有候选整体有效时，才把其表变更合并进待写集合并推进工作状态。任一派生行无效时，整个来源 hit 隔离，工作状态保持原值，后续 hit 从未包含该坏 hit 的状态继续翻译。

服务启动时必须实时读取并对比六张目标表的列、类型、可空性、主键和分区关键契约；不匹配时保持不就绪。正式 Stream Load 使用 `strict_mode=true`、`max_filter_ratio=0`。若通过本地验证的固定 payload 仍出现过滤行，说明验证器、序列化器或生产 Schema 契约存在缺陷：保留 Batch 恢复记录和原 payload，不发布状态，按系统失败退避并立即报警。自动删除固定 payload 中的行、重新翻译来源 hit 或补偿其他并行表都会破坏固定数据和稳定 label 契约，因此不采用。

该方案的代价是验证器漏判会阻塞单 Worker；但这种阻塞会通过 503、恢复记录年龄和意外过滤报警明确暴露，并保留可修复的固定证据。相比之下，让有效表行与被过滤依赖行永久分叉虽然吞吐继续，却会静默制造无法由重试补齐的业务损坏，风险更高。
