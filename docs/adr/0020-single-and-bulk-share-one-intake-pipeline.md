# Single 与 Bulk 共用一条接收管线

当前 Single 会执行可信代理 IP 处理、URL 规范化、鉴权、排除检查，并在入队前创建或推进 Visit；Bulk 却只解析和富化子请求，把外层 `token_auth` 直接标成已认证，允许外层 `sent_at` 覆盖事件时间，然后由 `Tracker.Handle` 逐 hit 入队。最终 Bulk 还走 Single 的 GIF/204 成功响应，已经存在的 `BuildBulkResponse` 没有生产调用。由此，同一个 hit 放进 Single 或 Bulk 会得到不同的安全校验、时间、业务状态和 HTTP 响应；队列中途满还会留下半个 Bulk。

实现只保留一条逐 hit 接收管线。Single 直接进入该管线；只要请求体是带非空 `requests` 数组的合法 JSON，Bulk 层就负责拆包、把外层 token 覆盖到每个子 hit、保留原始下标，并把每个子 hit 送入同一管线，不要求特定 `Content-Type`。接收管线按固定顺序执行参数解析、可信代理 IP、URL 规范化、真实鉴权、站点存在性、排除规则、手工 Goal 和订单唯一性检查。格式正确但事实源中不存在的 token 不获得权限，普通 hit 按匿名继续；尝试覆盖 `cip` 等受保护参数时才因权限不足无效。确定性无效的 Bulk 子 hit 按 PHP 规则跳过；命中排除规则的子 hit 计成功但不入队；事实源或系统故障使有效性无法判断时，整个 HTTP 请求返回 503。所有应入队 hit 完成检查后按 [ADR 0011](./0011-enqueue-each-http-request-atomically.md) 一次性入队。接收阶段不得创建或推进 Visit、Action、visitor profile、Goal 或订单业务状态；设备识别、GeoIP、referrer 分类及全部 PHP→Go 业务翻译都在异步 Worker 中执行。

Single 和 Bulk 的事件时间都取同一次 HTTP 请求的服务端接收时间，忽略 `cdt`、`cdo` 和 Bulk `sent_at`。Bulk 外层 token 是对每个子 hit 生效的待验证输入，覆盖子 hit token，但不能直接设置 `IsAuthenticated`。生产实时核对时 `matomo_user_token_auth` 与 `matomo_access` 表均存在但都是 0 行，所以当前没有任何 token 可以获得权限；匿名接收仍由配置控制，未来新增 token 后按事实表验证，不能恢复“任意 32 位十六进制 token 有效”的兼容分支。

Bulk 默认返回 Matomo BulkTracking 形状的 JSON `status/tracked/invalid`。`tracked` 包含已原子入队的 hit 和按排除规则成功忽略的 hit，不表示已经写入数据库；即使全部子请求确定性无效，也返回 HTTP 200、`tracked=0` 和准确的 `invalid`。外层 `send_image=0` 与 PHP 一样返回 204 空响应，而不是切换成图片；只有经事实源确认的 PHP `SUPERUSER` 等价权限才可以看到 `invalid_indices`。队列容量不足时一个应入队 hit 都不入队并返回 503，不能返回部分 tracked。这样保留对外批量协议与异步送达根基，同时去掉两套逐渐分叉的处理逻辑。

把富化和 Visit 处理移出 HTTP 会改变内部延迟分布，并要求队列元素保留翻译所需的原始字段；但它缩短请求临界路径，也确保 HTTP 成功只依赖送达所需判断。继续维护专用 Bulk 业务路径会永久制造 PHP 语义和安全差异，因此不采用。
