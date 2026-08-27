# Matomo PHP→Go 异步批量写入实施计划

本计划执行 [CONTEXT.md](CONTEXT.md) 与 [docs/adr/](docs/adr/) 已确认的合同，取代已废弃的协调式 2PC 计划。实施严格按 TDD 垂直切片推进：每次只在一个已确认的公开测试边界写一条红测，观察其因能力缺失而失败，再写最小实现使其通过；不先批量编写测试，不以私有函数或内部调用次数作为验收依据。

## 公开测试边界

1. **HTTP 边界**：通过真实 Hertz 路由调用 `/matomo.php`、`/ready`、`/health` 和 `/metrics`，观察状态码、响应体、响应头和已接收 hit；不直接测试 handler 私有函数。
2. **接收队列边界**：通过面向 Tracker 的请求级 `Enqueue(ctx, hits)` 与面向 Worker 的批量读取/关闭接口，观察请求原子性、hit 顺序、容量、100 ms 有界等待和 shutdown 统计；不检查 channel、锁或 goroutine 数量。
3. **Batch 处理边界**：把支持范围 hit 交给真实翻译协调器，外部 Redis 使用真实协议测试实例，StarRocks 使用 HTTP 协议测试端或隔离真库；观察六类固定 payload、稳定 label、状态可见性和恢复结果，不 mock 仓库内部 translator/cache/writer。
4. **Stream Load 协议边界**：通过真实 HTTP 请求/响应验证重定向认证、严格模式、label 状态机、固定 payload 重放和错误分类；最终再用隔离真库验证生产 3.4.5 行为。
5. **生命周期边界**：通过服务启动、就绪、租约丢失、重启和关闭接口，观察恢复发生在就绪之前、第二实例不接流量、队列丢失与可恢复 Batch 被分别计量。
6. **数据结果边界**：对 `.tmp/matomo` 5.5.2 中支持范围的确定输入，比较已知 PHP 结果夹具与 Go 经完整 Batch 链路写出的六表业务结果；数据库是本服务的外部输出，因此隔离真库验收允许只读查询最终行，但不以内部构造函数输出替代端到端结果。

以上边界确认后才允许写第一条业务测试。

## Slice 0：基线与工作区隔离

目标：保证后续红绿结果可解释，并保留两批既有脏工作区修改。

- 固定 `GOTOOLCHAIN=go1.25.4`。
- 记录当前分支、HEAD、主干和远端 refs；不把 origin 空 refs 误报成已推送。
- 运行当前 focused tests 与全套测试，分别记录真实通过项和无本地 StarRocks 导致的既有失败。
- 建立精确文件归属清单：生产镜像已有但未提交的修改、前一会话未部署修改、本次实现修改。
- 不清理、不 reset、不覆盖用户既有改动；最终按文件和 hunk 精确暂存。

完成标准：基线失败可复现，工作区来源清单可用于最终拆分提交。

## Slice 1：统一 Single/Bulk 接收与请求级原子入队

首条 tracer bullet：一个含两个有效 hit 的 Bulk 在队列只剩一个 hit 容量时返回 503，两个 hit 都没有进入队列。

随后逐条红绿：

- Single 与 Bulk 子 hit 经过同一解析、IP、URL、鉴权、站点、排除、手工 Goal 和订单验证。
- Bulk 的确定性无效子 hit 被跳过，其余有效 hit 一次性入队；默认 JSON 返回准确 `tracked/invalid`，`send_image=0` 返回 204。
- Bulk `sent_at`、`cdt`、`cdo` 不改变服务端事件时间；外层 token 只继承为待验证输入。
- 任意格式正确但事实源不存在的 token 不能获得权限；事实源不可用返回 503，不 fail-open。
- 队列满最多等待 100 ms，响应带 `Retry-After`；超大 Bulk 永远不部分入队。
- HTTP 成功路径不创建/推进 Visit、Action 或任何 Redis 业务状态，也不执行设备、GeoIP、referrer 富化。

完成标准：HTTP 只承担“有效 hit 请求级原子送达”，Single/Bulk 不再有两套业务流程。

## Slice 2：单 Worker 顺序翻译与候选 hit 整体验证

首条 tracer bullet：同一 visitor 的两个 pageview 按入队顺序形成一个 Visit、两条 Link，第二条引用第一条 Action；StarRocks 写入失败前 Redis 已发布状态保持不变。

随后逐条红绿：

- Worker 按队列顺序组 Batch，同一时刻只翻译一个 Batch。
- 设备、GeoIP、referrer 富化及 Visit/visitor profile 计算移入异步翻译。
- 每个 hit 先生成六类派生行和下一状态候选；完整行 Schema 与业务关系全部有效后才合并进 Batch。
- 任一派生行无效时整体隔离来源 hit，后续 hit 从未推进的工作状态继续。
- `updateLinkTimeSpent` 与 action-scope Custom Dimension 行为从正式路径删除，只保留当前 Link 的 `time_spent_ref_action`。
- 启动时读取六张生产目标表契约，不匹配则不就绪。

完成标准：翻译是一次性的纯候选→提交过程，不在写库前泄漏业务状态。

## Slice 3：Action、Goal 与电商事实源语义

首条 tracer bullet：Redis Action 缓存为空但 StarRocks 已有同名同类型 Action 时，Batch 复用最小 `idaction`，不产生新 Action 行。

随后逐条红绿：

- Action 身份使用规范化完整 `name + type`，CRC32 只缩小查询；旧 `hash+type` key 不再读取。
- Action、Goal、购物车、商品和订单缓存未命中时按 Batch 合并键批量回查 StarRocks。
- 显式 Goal、自动 Goal、`allow_multiple`、默认 revenue 和 visit 内去重对齐 PHP 支持范围。
- 购物车更新、购物车转订单、商品删除/迁移生成固定的完整 UPSERT/DELETE 变更。
- `(idsite,idorder)` 已落库事实与进程内预留共同阻止重复订单。

完成标准：缓存到期或重启不再制造重复 Action、漏 Goal 或重复订单。

## Slice 4：固定 Batch、六路同步 Stream Load 与无限重试

首条 tracer bullet：Link 首次 Stream Load 网络结果不确定后，重试请求使用完全相同的 label 和 body，直到 `FINISHED`，并且不会重新翻译 hit。

随后逐条红绿：

- 一个 Batch 生成 action、visit、link、conversion、conversion_unique、conversion_item 六类固定 payload；空类型直接终态。
- 第一次发送前固定 `batch_id`、各类 label、序列化字节和绝对状态发布内容。
- 六类非空写入并行；一类失败不取消已发出的其他类型，失败类型独立退避重试。
- `Success`、`Label Already Exists + FINISHED`、`Publish Timeout` 按已验证语义终结；`RUNNING` 继续确认。
- 正式请求强制 `strict_mode=true`、`max_filter_ratio=0`；任何过滤阻塞 Batch 并报警。
- 不启用事务 Stream Load、Merge Commit 或 attempt/elapsed-time 丢弃上限。
- 多行 SQL INSERT 仅允许在隔离测试工具中作为发布前 A/B 对照，不进入正式二进制或运行配置。

完成标准：进程存活时固定 Batch 不因系统故障主动丢弃，状态仍不可见。

## Slice 5：恢复记录与 Redis 原子状态发布

首条 tracer bullet：三类写入成功、第四类失败后进程重启，新实例在不重新翻译的情况下用原 label/body 补齐六类写入，再一次性发布状态并删除恢复记录。

随后逐条红绿：

- 第一次 StarRocks 写入前把固定 payload、labels、完成状态、来源映射和绝对 Redis 状态持久化。
- 恢复记录写入失败时阻塞，不绕过继续写库；大小、压缩大小、年龄和耗时可观察。
- 启动取得租约后先恢复，再进入 ready。
- 六类终态后以一个 Redis `MULTI/EXEC` 执行绝对赋值并删除恢复记录；不使用可重复累加命令。
- EXEC 响应不确定时重放同一组绝对赋值仍安全。

完成标准：当前已翻译 Batch 的部分提交不会让下一个 Batch 基于旧状态继续污染数据。

## Slice 6：单写者租约、过载、关闭与就绪

首条 tracer bullet：两个实例连接同一 Redis 时只有租约持有者 `/ready` 返回 200，另一实例不接受 `/matomo.php`。

随后逐条红绿：

- 唯一 owner token 获取和续约租约；丢失租约立即退出 ready、停止接收并终止。
- StarRocks/Redis/Schema/恢复未完成时 `/ready` 非 200；`/health` 只表示进程存活。
- shutdown 先停 HTTP，再在统一 deadline 内排空队列和完成当前 Batch。
- deadline 到期分别记录未翻译队列 hit、已有恢复记录 Batch hit 和确认最终丢失。
- 启动连接 StarRocks 的短暂失败按退避重试并保持不就绪，不 `Fatalf` 退出后依赖容器碰运气。

完成标准：单活动实例约束由运行时事实强制，退出边界与数据分类可证。

## Slice 7：可观测性与断档报警

首条 tracer bullet：一次成功写入后 `/metrics` 的 `matomo_receiver_last_successful_flush_timestamp` 更新；超过阈值不写时断档条件可直接计算。

指标与结构化日志至少覆盖：

- HTTP 接收/拒绝请求数和 hit 数、模式、状态、耗时。
- 队列容量/深度、最老 hit 年龄、等待、503、shutdown 丢失。
- Batch 翻译、坏 hit、六类行数、尝试、重试、成功、过滤、耗时、稳定 label。
- 恢复记录存在、年龄、hit 数、原始/压缩大小、恢复次数和结果。
- 租约 owner/续约/丢失、ready 状态原因。
- 每类最后成功写入时间与全链路最后成功 flush 时间。
- 日志不逐 hit 记录成功，不输出 payload、token、Redis/StarRocks 密码或可识别 visitor 数据。

完成标准：重现 11 天无写入时，十分钟内能由指标直接报警，日志保留窗口不再被成功请求刷掉。

## Slice 8：PHP 夹具、真集群与性能验收

- 从 `.tmp/matomo` 5.5.2 取支持范围的确定输入和独立已知结果，覆盖 pageview、event、search、outlink、download、Visit 延续、显式/自动 Goal、购物车、订单和商品迁移。
- 在独立 StarRocks 数据库跑完整 HTTP→队列→翻译→六路 Stream Load→Redis 发布链路；每次精确建库、精确删库并复查无残留。
- 在隔离测试工具中对同一行构造运行多行 SQL INSERT 与 Stream Load A/B；正式二进制始终只装配 Stream Load。
- 持续 1,354 个支持范围 hit/s，覆盖解析、入队、翻译、六路写入和状态发布；队列不得持续增长，记录 CPU、内存、Redis、SR 请求与延迟。
- `go test ./...` 的真实结果分别报告；无本地 StarRocks 导致的 untagged integration 失败不能写成通过。

完成标准：业务等价和吞吐门槛都由真实链路证据证明，不用模拟数字替代。

## Slice 9：删除冲突路径、文档和配置

- 正式装配只保留统一接收、单 Worker 和六路普通 Stream Load。
- 删除或停用有限重试、Merge Commit、ParallelBatcher、多实例按 visitor 路由、2PC 接线、`updateLinkTimeSpent` 与伪 Stream Load payload。
- 更新 README、`env.example`、性能/连接/运维文档，删除“批量原子”“三次重试”“水平扩展安全”等过时自述。
- build 版本改为可追溯 git SHA；保留用户生产镜像已有改动并明确提交归属。

完成标准：代码、默认配置、运行文档与 ADR 只描述同一条生产路径。

## Slice 10：审计提交与合并主干

- 按来源和能力拆分小提交，精确暂存，不夹带无法解释的既有修改。
- 每个提交核对 diff、测试证据和无凭据泄漏。
- 实时验证仓库实际主干与远端 refs；用户要求的最终目标是 `master`，不能把 feature branch 或仅本地工作误报成完成。
- 合并后证明主干 HEAD、工作区状态和可用的远端 SHA；若远端仍无 heads 或无推送授权，明确报告该外部边界，不伪造闭环。

完成标准：实现与文档进入经验证的实际主干，所有未纳入修改仍被完整保留且来源清楚。
