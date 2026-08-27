# 生产 Docker Compose 部署

此目录是当前生产发布入口。`docker-compose.yml` 只重建 `matomo-receiver`，网段固定为 `172.78.3.0/24`，与同机 `sync-data` 的 `172.78.2.0/24` 分离。

## 首次配置

```bash
cp .env.example .env
chmod 600 .env
# 填写真实依赖地址和凭据；MATOMO_RECEIVER_IMAGE 必须是 repo@sha256:digest。
docker compose config >/dev/null
```

`.env` 不得提交、上传到镜像或输出到日志。

## 发布

本地已完成代码、真集群、性能和 Linux 镜像验证后：

```bash
./build.sh
# 记录脚本输出的 IMAGE_DIGEST_REF
```

若启动前 Schema 核验报告 `matomo_log_action.hash` 或 conversion `buster`
仍为 `INT`，先按阶段执行
[`../migrations/20260827_unsigned_identity_columns.sql`](../migrations/20260827_unsigned_identity_columns.sql)。
不得整文件盲跑；两个在线 Schema Change 必须等到 `FINISHED`，conversion 的影子表
必须在 receiver 停止接收后核对行数再 `SWAP`，旧表保留到发布验收结束。

认证只能在取得与 Matomo 一致的 `MATOMO_SALT` 且事实表可查询时启用。若生产
`matomo_user_token_auth` 与 `matomo_access` 均为空且没有可核实的 salt，应显式配置
`ENABLE_AUTH=false`，不能生成临时 salt 冒充兼容认证。

服务器上先保存旧 digest 和只读状态，再更新 `.env` 的 `MATOMO_RECEIVER_IMAGE`：

```bash
cd /home/admin/work/matomo-receiver
docker compose config --images
docker inspect matomo-receiver --format '{{.Image}}'
curl -f http://127.0.0.1:7378/ready

docker compose pull matomo-receiver
docker compose up -d --no-deps matomo-receiver
```

不要执行 `docker compose down`，不要修改或重建 `sync-data`，不要清理同机镜像或日志。

## 验收

```bash
docker compose ps
docker inspect matomo-receiver --format '{{.Config.Image}} {{.Image}} {{.State.Health.Status}}'
curl -f http://127.0.0.1:7378/health
curl -f http://127.0.0.1:7378/ready
curl -fsS http://127.0.0.1:7378/metrics
docker compose logs --since=10m --tail=500 matomo-receiver
```

必须确认：

- 容器引用与预期 registry digest 一致；
- `/ready` 为 200，单写者租约为持有状态；
- 没有待恢复 Batch、意外过滤、恢复安全限制或持续重试；
- 发送独立验收 hit 后，HTTP 送达、六表预期行和 Redis 状态均精确成立；
- `sync-data-app` 容器 ID、镜像和状态未改变。

## 回滚

把 `MATOMO_RECEIVER_IMAGE` 恢复为发布前记录的 digest，再执行同样的 `pull` 与 `up -d --no-deps`。回滚后重复完整验收，并记录新旧容器 ID。进程内尚未翻译的 hit 可能在重启中丢失，这是已接受但必须观测的合同边界。
