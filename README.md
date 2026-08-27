# matomo-receiver

`matomo-receiver` 只解决两件事：

1. 把已确认支持范围内的 Matomo 5.5.2 PHP 采集语义翻译成 Go；
2. 把多个 hit 形成的结果按六种写入类型批量写入 StarRocks。

它不是 Matomo PHP 的完整替代品，也不承诺插件、后台管理或未知 Tracking API 参数兼容。支持范围、术语和有意偏离以 [CONTEXT.md](./CONTEXT.md) 为准；架构决定以 [docs/adr](./docs/adr) 为准。

## 接收与落库合同

HTTP 成功只表示一次请求中的全部有效 hit 已原子送达进程内队列，不表示数据库已经 commit 或 flush。处理是异步的：进程退出时，尚未翻译的队列 hit 允许丢失；服务会尽量排空，并用指标、报警和结构化日志准确暴露损失。

```text
Single / Bulk HTTP
        │
        ├─ 解析、鉴权、站点/排除/订单等入队前验证
        │
        └─ 请求级原子入队 ── HTTP 成功
                    │
                    ▼
             单个翻译 Worker
                    │
          整体校验并冻结一个 Batch
                    │
          Redis 保存当前 Batch 恢复记录
                    │
       ┌────────────┼────────────┐
       ▼            ▼            ▼
    action/visit/link/conversion/conversion_unique/conversion_item
       └──── 六类非空 payload 各一次普通同步 Stream Load ────┘
                    │
          六类全部终态后原子发布 Redis 状态
```

关键边界：

- 正式写入只允许普通同步 Stream Load，不支持运行时 SQL INSERT 回退、2PC 或 Merge Commit。
- 同一 Batch 最多并行写六种类型，但只有一个 Worker 顺序翻译 Batch。
- 固定 payload 使用稳定 label；系统错误在进程存活期间无限重试。
- 坏 hit 在 payload 冻结前整体隔离；StarRocks 出现任何过滤行都会阻塞并报警。
- Redis 单写者租约保证同一环境只有一个活动 Receiver。
- 六表之间是重试补齐的最终一致，不承诺跨表原子事务。

## 端点

| 路径 | 含义 |
|---|---|
| `/matomo.php` | Single/Bulk Tracking 入口 |
| `/matomo.js` | 镜像内的 Matomo JS |
| `/health`、`/healthz` | 仅证明进程存活 |
| `/ready` | Redis、StarRocks、Schema、租约和恢复状态均满足接流量条件 |
| `/metrics` | Prometheus 指标 |

负载均衡、容器和发布验收必须使用 `/ready`，不能使用存活探针代替。

## 本地运行

需要 Go 1.25.4、Redis 和可写的 StarRocks 3.4.x 环境。

```bash
cp env.example .env
# 填写 STARROCKS_DSN、STARROCKS_FE_HTTP、REDIS_*；使用独立测试库和 Redis DB。
go test ./...
docker compose up --build
curl -f http://127.0.0.1:8080/ready
```

六张目标表由 [deploy/starrocks_schema.sql](./deploy/starrocks_schema.sql) 定义。真实链路验证见 [docs/e2e_validation.md](./docs/e2e_validation.md)。

## 生产发布

生产 Compose 在 [deploy/docker](./deploy/docker)。构建脚本拒绝脏工作区，只从完整 Git SHA 构建并推送：

```bash
./build.sh
# 输出 IMAGE_DIGEST_REF=registry.../matomo-receiver@sha256:...
```

把该 digest 写入生产 `.env` 的 `MATOMO_RECEIVER_IMAGE`，再执行定向重建：

```bash
docker compose config
docker compose pull matomo-receiver
docker compose up -d --no-deps matomo-receiver
curl -f http://127.0.0.1:7378/ready
```

不要使用 `latest`、时间戳标签或 `docker compose down`。发布和回滚步骤见 [deploy/docker/README.md](./deploy/docker/README.md)。

## 验证与观测

- TDD 实施计划和发布门槛：[IMPLEMENTATION_PLAN.md](./IMPLEMENTATION_PLAN.md)
- 性能合同和测量方法：[docs/performance.md](./docs/performance.md)
- 指标、日志和报警：[docs/ops_and_observability.md](./docs/ops_and_observability.md)
- Prometheus 规则：[deploy/prometheus-alerts.yml](./deploy/prometheus-alerts.yml)

`docs/php-go-*`、`docs/field_diff_report.md` 等旧文件是历史摸排快照，不代表当前运行合同；出现冲突时，以 `CONTEXT.md`、ADR、当前代码和真实验证结果为准。
