# 从 StarRocks 读取 Goal，并在 Batch 翻译阶段生成转化

生产 `matomo_goal` 当前有一条启用的 URL 自动匹配规则，三张转化表当前均为空。按该规则对现有 link 和 action 全量核对可找到 165 条匹配 link、涉及 4 个 visit；但 `matomo_goal` 没有可用于证明规则创建时间的字段，所以这些历史 hit 当时是否应产生转化无法确认。无论历史影响如何，当前 Go 实现的生产路径都不能执行 Goal：HTTP 入口没有调用 `ProcessGoals`，Goal Redis 缓存未命中直接返回空列表，仓库中 `SetGoals` 也没有任何生产调用。即使打开 `ENABLE_GOALS`，现有代码仍不会从事实源取得自动 Goal；显式 `idgoal` 和电商逻辑同样因为入口未调用而不生效。

Goal 属于本项目支持范围，包括显式 `idgoal`、电商订单或购物车，以及 URL、页面标题、事件、外链、下载的自动匹配。`matomo_goal` 是 Goal 配置事实源，Redis 只作五分钟缓存。翻译 Worker 对一个 Batch 涉及的站点先批量读取缓存，合并所有未命中的站点后批量查询 StarRocks，再使用固定配置、当前 hit 和 visit 工作状态完成匹配与去重。匹配结果与其他业务行一起固化为 conversion、conversion_unique、conversion_item 待写数据；不同写入类型可以并行发送，但失败重试只重放固定待写数据，不重新执行 Goal 匹配。

Goal 配置缓存和与转化相关的 Redis 业务状态只能在本 Batch 必要 StarRocks 写入全部到达终态后发布。不能继续使用仅存在于当前进程的 `convertedGoals` map 作为事实，因为它会在写入前推进状态、重启即丢失，也不能判断数据库或上一 Batch 已存在的转化。按 Matomo PHP 5.5.2，手工 `idgoal>0` 必须先确认 Goal 存在且不产生 action/link；普通 Goal 的 `allow_multiple=0` 固定使用 `buster=0`，已有同 visit 转化时保留第一次；`allow_multiple=1` 则每次匹配都形成一条 conversion，buster 只承担同一 visit/goal 下的行区分，具体值可以不同于 PHP 的随机数，但必须在翻译时一次生成并随固定待写数据重放。生产当前 Goal 正是 `allow_multiple=1`，默认收入为 10，现有 Go 配置转换却遗漏了 `pattern_type`、`allow_multiple` 等字段，实施时必须补全。

不支持 Goal 会让生产中已经启用的规则继续静默失效，违背 PHP 到 Go 的翻译目的；依赖外部程序预填 Redis 则在仓库和运行链路中都没有可验证契约；把 Goal 处理放回 HTTP 线程又会破坏“HTTP 成功只表示进程内送达”的异步根基。因此三者均不采用。
