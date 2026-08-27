# CONTEXT

本仓库的领域词汇表。只记录术语与其边界，不记实现细节、不记待办。

## 项目目的

本服务有且只有两个目的：

1. **翻译**：把支持范围内的 Matomo PHP 采集行为在 Go 中等价实现。
2. **高效落库**：把采集到的事件尽可能快、尽可能高效地批量写入 StarRocks。

判断任何改动是否值得做，先问它服务于哪一个目的。

## 核心术语

**支持范围** — 本项目明确承诺兼容的 Matomo PHP 采集行为集合。它只包含生产实际需要的行为；范围内以 `.tmp/matomo`（Matomo 5.5.2，未纳入版本管理）为事实源，范围外的插件行为不构成缺陷。

**等价结果** — 在支持范围内，PHP 与 Go 对同一输入给出相同的接受或拒绝及 HTTP 成败语义，并在处理完成后形成相同的业务数据、关联、幂等和回滚结果。内部写入顺序、协议和无业务含义的标识值不要求相同。

**送达** — 应入队 hit 已进入服务进程内的异步处理队列。HTTP 成功只承诺送达，不承诺已经持久化或写入 StarRocks。命中站点排除规则的 hit 按 PHP 语义成功忽略，不入队，也不形成 StarRocks 数据。

**请求级原子入队** — 一次 HTTP 请求解析出的全部应入队 hit 要么全部进入队列，要么一个都不进入。Bulk 中确定性无效或被排除的子请求按 PHP 规则不入队，但不能出现部分应入队 hit 已进入队列、整个 HTTP 请求却因后续入队失败而返回失败的状态。

**入队前验证** — 决定一个 hit 是否有效所必需的格式、鉴权、站点存在性、排除规则、手工 Goal 存在性和订单唯一性检查。配置缓存未命中时允许在 HTTP 路径合并键后批量只读 StarRocks；它不等待任何写入、commit 或 flush，也不发布业务状态。事实源不可用且无法判断有效性时返回 503。

**Hit** — 一次独立打点。Single 请求只含一个 hit；Bulk 的 `requests` 数组中每个有效子请求各是一个 hit。PHP 侧称 Request，不能把一次 Bulk HTTP 调用整体称为一个 hit。

**Visit（访问）** — 同一访客在超时窗口内的连续 hit 序列。落 `matomo_log_visit`，一行一个 visit。

**Action（动作）** — 被访问的 URL 或页面标题等可去重的实体。落 `matomo_log_action`，全局去重，多个 visit 共享同一 action 行。按 Matomo PHP 5.5.2，Action 的身份是规范化后的完整 `name + type`；`hash=CRC32(name)` 只用于缩小数据库查询范围，不能脱离完整 name 单独作为身份。已有重复行时使用最小 `idaction`。

**Action 事实源** — `matomo_log_action` 是 Action 是否存在及其 `idaction` 的事实源。Redis 只缓存已经写入 StarRocks 的完整 Action 身份映射；缓存未命中必须批量回查 StarRocks，不能直接解释为 Action 不存在。

**Link（访问动作）** — 某个 visit 对某个 action 的一次具体触达。落 `matomo_log_link_visit_action`，一行一次触达。是 visit 与 action 的连接。

**Goal（目标）** — 站点配置的转化规则。支持范围包括显式 `idgoal`、电商订单或购物车，以及按 URL、页面标题、事件、外链、下载进行的自动匹配；匹配后形成 conversion，电商请求还可以形成 conversion_item。

**Goal 事实源** — `matomo_goal` 是站点 Goal 配置的事实源。Redis 只保存有期限的配置缓存；缓存未命中必须批量回查 StarRocks，不能解释为该站点没有 Goal。

**Goal 转化** — 翻译 Worker 根据固定的 Goal 配置、当前 hit 和该 visit 的工作状态计算出的 conversion、conversion_unique、conversion_item 待写数据。匹配和去重属于 Batch 翻译，只执行一次；写入重试不得重新匹配 Goal，也不得在必要 StarRocks 写入到达终态前发布相关 Redis 状态。

**Action-scope Custom Dimension（动作范围自定义维度）** — 按站点配置、作用于 Link 的插件行为，当前不属于本项目支持范围。`dimensionN` 不得在缺少站点配置时无条件写入 Link，也不回填上一条 Link 的 `time_spent`；未来只有在生产明确启用后，才能连同配置读取和 PHP 条件语义一起重新纳入。

**Single（单条请求）** — 一次 HTTP 请求只携带一个 hit。

**Bulk（批量请求）** — 一次 HTTP 请求携带多个 hit。PHP 侧对应 BulkTracking 插件。只要请求体是带非空 `requests` 数组的合法 JSON 就按 Bulk 处理，不以 `Content-Type` 为前提。Bulk 只负责拆包、应用外层参数、汇总无效下标和响应；每个子 hit 必须经过与 Single 相同的接收管线。外层 `token_auth` 存在时覆盖子 hit token，不只是缺省值。

**接收管线** — Single hit 与 Bulk 子 hit 共用的入队前处理：解析、可信代理 IP 处理、URL 规范化、真实鉴权、站点与排除规则、手工 Goal 和订单唯一性验证。格式正确但事实源中不存在的 token 按 PHP 语义只是不授予权限，普通 hit 继续按匿名处理；只有它尝试覆盖 `cip` 等受保护参数时才因权限不足无效。命中排除规则的 hit 返回成功但不入队。接收管线不创建或推进 Visit、Action、visitor profile、Goal 或订单业务状态，也不执行设备、GeoIP、referrer 等业务富化；后两类工作属于异步翻译。

**Bulk tracked** — Bulk 响应中的 `tracked` 表示被成功处理的子 hit 数：应入队 hit 已原子进入进程内队列，命中排除规则的 hit 已成功忽略；它不表示 StarRocks 已提交。确定性无效的子请求计入 `invalid`；即使全部子请求无效，也返回 HTTP 200 和 `tracked=0`。默认返回与 Matomo BulkTracking 相同形状的 JSON `status/tracked/invalid`；外层 `send_image=0` 表示不发送响应体并返回 204，不表示返回图片。只有 PHP `SUPERUSER` 等价权限可以看到 `invalid_indices`。

**Batch（批次）** — 服务端积攒后一次性写库的事件集合。与 Bulk 无关：一个 Bulk 里的 hit 可能落在不同 Batch，一个 Batch 也可能来自多个 Bulk。**不要混用这两个词。**

**批量落库** — 把多个 hit 产生的同类状态变化合并后写入 StarRocks，是正式落库路径的硬要求。PHP 的逐 hit 存储流程只用于识别应读取的旧状态和应产生的结果，不是需要复制的写入方式。

**待写数据** — 一个 Batch 经过一次翻译计算后形成的、按写入类型分组且内容固定的数据。失败重试复用同一份待写数据，不重新执行翻译或状态计算。

**Batch 恢复记录** — 翻译完成、第一次 StarRocks 写入开始前持久化到 Redis 的当前 Batch 快照，包含 batch_id、六类固定待写数据、稳定 labels、绝对值状态发布内容和必要的行来源信息。同一活动 Receiver 同时最多有一个恢复记录；它只用于恢复已经翻译的当前 Batch，不包含仍在 HTTP 进程队列中的 hit，也不把送达承诺升级为持久队列。

**全行写入** — 为一行业务记录提供完整目标列的 UPSERT。当前共有 action、visit、link、conversion、conversion_unique、conversion_item 六种；主键迁移时，同一写入类型还可以携带只负责删除旧主键的 DELETE 操作，但不能用缺列 UPSERT 冒充全行。上一行 `time_spent` 部分更新不在其中，也不再属于支持范围。

**订单身份** — 电商订单在全局业务上的身份是 `(idsite,idorder)`，不是 conversion 的 `(idvisit,idgoal,buster)` 主键。`matomo_log_conversion_unique` 是已落库订单身份的事实源；进程内待处理订单预留只防止队列中的重复，不能替代事实源。

**稳定 label** — 由 `batch_id` 和写入类型唯一确定的 Stream Load label。同一份待写数据的所有首次发送、网络结果不确定后的重发以及系统失败重试都使用同一 label；不得为重试生成新 label。

**翻译 Worker** — 按入队顺序把 hit 翻译为待写数据的单个异步执行者。它可以在一个 Batch 内并行发起不同写入类型，但不能并行翻译多个 Batch；下一 Batch 只能读取上一 Batch 已发布的 Redis 业务状态。

**活动 Receiver** — 已持有单写者租约、允许接收 hit 并执行翻译和落库的服务实例。同一环境任一时刻只能有一个活动 Receiver；其他实例不得接流量或处理队列。本项目当前不承诺多实例横向处理。

**单写者租约** — Redis 中用于强制单活动 Receiver 约束的有期限所有权。实例只有在取得并持续续约租约时才能保持就绪；租约丢失必须停止接收并退出，同时留下指标、日志和报警。它是阻止误部署并发写的运行保护，不把当前状态算法提升为多实例安全算法。

**已发布状态** — Redis 中可供后续 Batch 读取的状态，只能描述已经完成必要 StarRocks 写入的数据。翻译期间产生的新状态先保留在 Batch 的工作数据和恢复记录中，不能提前覆盖已发布状态。一个 Batch 的所有状态以绝对值通过同一次 Redis 原子事务发布，事务同时删除该 Batch 的恢复记录。

**批次最终一致** — 一个 Batch 产生的各类批量写入可以先后成功；已经成功的写入不回滚，失败部分通过重试补齐。补齐期间允许数据暂时不完整。

**写入终态** — 一类固定待写数据已经完整成功提交；空写入类型天然处于终态。固定 payload 形成前已隔离的坏 hit 不属于待写数据；Stream Load 出现任何过滤行都不是终态。只有一个 Batch 的六类写入全部到达终态，才能发布该 Batch 的 Redis 业务状态。

**候选 hit 状态变更** — 翻译 Worker 根据当前工作状态为一个 hit 计算出的全部派生行和下一状态，但尚未合并进 Batch。它先作为一个整体通过业务关系和六张目标表的完整行契约验证；只有全部有效时，才能推进工作状态并进入固定待写数据。

**坏 hit** — 候选 hit 状态变更中至少一条派生行违反确定的业务或目标表契约，导致该 hit 的全部派生行和状态推进在固定 payload 形成前被一起隔离。它不阻塞同 Batch 其他有效 hit，但必须留下可定位、脱敏的原因、来源 event ID 和报警。

**意外过滤** — 已通过本地完整验证并进入固定待写数据的行仍被 StarRocks 过滤。它表示本地验证器缺陷、序列化缺陷或生产 Schema 漂移，是阻塞当前 Batch 的系统故障；不能当成坏 hit 自动丢弃，也不能发布该 Batch 状态。

**首次触点归因** — visit 的 UTM、referer、user_id 取该 visit **第一个** hit 的值，后续 hit 不得覆盖。与之相对的是"末次归因"。

**富化（Enrichment）** — 从 hit 的原始参数推导出的字段：设备识别（User-Agent）、地理位置（IP）、来源分类（referrer）。只在 visit 的首次触点计算一次。

**访客本地时钟** — `h`/`m`/`s` 参数，落 `visitor_localtime` 列。**不是事件时间**，两者互不影响。

## 与 PHP 的有意偏离

记录在此的偏离是**决定**，不是缺陷。修改前先确认理由是否仍成立。

**不采信 `cdt` / `cdo` / Bulk `sent_at`（自定义事件时间）** — 客户端发来的是不带时区的本地时间字符串，服务端按自身时区解析会错记；且任意客户端都可伪造这些值。Single 与 Bulk 中每个 hit 的事件时间一律取该 HTTP 请求的服务端接收时间。

**异步确认允许进程级丢失** — HTTP 在有效 hit 送达后即可成功返回，不等待 StarRocks commit 或 flush。实现应尽量降低丢失，但 HTTP 成功不提供持久恢复承诺：仍在进程内队列、尚未形成 Batch 恢复记录的 hit，可能因进程退出永久丢失；已经翻译的当前 Batch 由恢复记录尽力补齐。任何丢失都由准确指标、报警和日志暴露。

**进程存活时不主动丢批** — 网络、HTTP、响应解析或 StarRocks 系统失败不设置重试次数上限，始终以稳定 label 重放固定待写数据，并使用有上限的退避控制频率。只要进程仍在运行，不能因为重试次数或持续时间耗尽而丢弃已经送达的 Batch；持续失败通过队列积压、HTTP 503、指标、日志和报警暴露。只有固定 payload 形成前已确认并整体隔离的坏 hit，或进程退出、优雅退出 deadline 到期时仍未翻译的队列 hit，才直接落入允许永久丢失的边界；已经持久化恢复记录的当前 Batch 留给下次租约持有者补齐。

**过载不伪装成功** — 队列容量按 hit 数计算。一次请求在默认 100 ms 的有界等待内仍无法原子入队时，返回带 `Retry-After` 的 HTTP 503，并记录拒绝 hit 数和报警；不得丢弃后返回成功，也不得等待 StarRocks flush。优雅退出先停止接收请求，再在统一 shutdown deadline 内排空队列并完成当前 Batch；deadline 到期时，必须分别记录未翻译队列 hit 数与已留存恢复记录的当前 Batch hit 数，不能把两者都报告成永久丢失。

**不保证 Batch 跨表原子性** — Batch 采用部分成功后重试补齐，不为不同表之间提供共同提交或共同回滚。进程在补齐完成前退出时，下一个租约持有者先用恢复记录重放固定 payload；只有恢复记录本身不可用、丢失或无法恢复时，部分成功才可能成为永久缺失。恢复机制缩小风险窗口，但不把六类写入变成原子事务。

**不支持 action-scope CustomDimensions 的 `time_spent` 回填** — 当前生产没有任何 Custom Dimension 配置，PHP 在这种条件下不会更新上一条 link 的 `time_spent`。本服务只保留当前 link 的 `time_spent_ref_action`，不再执行 `updateLinkTimeSpent`。未来若生产启用 action-scope Custom Dimension，必须连同站点配置读取和 PHP 的条件语义一起重新纳入支持范围。
