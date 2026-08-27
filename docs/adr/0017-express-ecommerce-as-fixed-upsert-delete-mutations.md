# 用固定 UPSERT 与 DELETE 表变更表达电商状态迁移

生产两个站点当前均配置 `ecommerce=0`，conversion、conversion_unique、conversion_item 三张表均为零行；但电商订单与购物车已经明确纳入支持范围，不能以当前没有数据为由实现一套不同于 PHP 的追加模型。Matomo PHP 5.5.2 对 `idgoal=0` 且没有 `ec_id` 的请求维护同一 visit 的购物车 conversion `(idvisit,-1,0)` 和按 SKU 的商品集合；后续购物车请求更新该行和商品，缺失商品标记为 deleted。带 `ec_id` 的订单若存在购物车，会把购物车 conversion 迁移为 `(idvisit,0,buster)`，并把商品主键中的 `idorder=0` 迁移为真实订单号；没有购物车时直接创建订单。订单 buster 是订单号 MD5 前八个十六进制字符转无符号整数，订单的真正全局唯一约束仍是 `(idsite,idorder)`。

StarRocks Primary Key UPSERT 不能自行改变主键。翻译 Worker 必须读取当前 visit 的已发布购物车和商品状态；缓存未命中时，对本 Batch 涉及的 visit 和订单键批量回查 conversion、conversion_item、conversion_unique。每个 hit 按顺序推进 Batch 工作状态，最终为每张表生成内容固定的变更集合：普通新增或更新使用完整全行 UPSERT，购物车转订单等主键迁移同时包含旧主键 DELETE 和新主键完整 UPSERT。商品清单的新增、更新、deleted 标记及主键迁移同样在 translation 阶段一次算定，写入重试不得重新读取或重新计算。

生产 StarRocks 3.4.5 已用复制真实 conversion 与 conversion_item 结构的两个隔离数据库验证：同一次普通同步 Stream Load 通过 `__op` 混合 DELETE 和 UPSERT 后，旧购物车键消失且只保留新订单键；conversion 与包含全部必填 action 列的 item 均成功，使用相同稳定 label 重放返回 `Label Already Exists / FINISHED` 且行数不变。第一次故意缺少 item 必填列的严格模式请求被明确拒绝，也证明正式 payload 必须复用完整全行构造器，不能沿用当前不完整的 Stream Load 行结构。两个隔离数据库均已删除并复查不存在。

把购物车和订单都当成追加事件会残留旧主键、重复当前购物车并破坏 PHP 查询结果；使用 SQL 逐行 UPDATE/DELETE 又违背批量落库目的。因此只采用同表、同 Batch、固定 payload 的批量 UPSERT/DELETE，不恢复逐记录写入，也不引入跨表事务。
