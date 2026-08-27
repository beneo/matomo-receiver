# Docker 构建与发布合同

本文只记录当前可执行的发布合同。生产步骤以 [deploy/docker/README.md](../deploy/docker/README.md) 为准。

## 构建

- Builder 固定为 Go 1.25.4，Builder 和 Runtime 都锁定 OCI digest。
- 仅从干净、已提交的工作区构建；版本号是完整 Git SHA。
- registry 标签为 `git-<40位SHA>`，不生成 `latest`。
- 发布引用使用 registry 返回的 `repo@sha256:<digest>`，不依赖标签可变性。
- 镜像以非 root 用户运行，容器使用 init 转发信号。

`./build.sh` 完成构建与推送并打印 `IMAGE_DIGEST_REF`。构建失败、工作区脏或无法解析 registry digest 时脚本必须失败。

## Compose

- `MATOMO_RECEIVER_IMAGE` 必须是 digest 引用。
- 只重建 `matomo-receiver` 服务，不执行 `docker compose down`，避免影响无关网络和容器。
- `stop_grace_period` 必须大于 `SHUTDOWN_TIMEOUT_MS`。
- 健康检查使用 `/ready`；`/health` 只做存活检查。
- `json-file` 同时配置 `max-size` 和 `max-file`。
- 生产网段不得与同机 `sync-data` 的 `172.78.2.0/24` 冲突；当前 Receiver 使用 `172.78.3.0/24`。

## 回滚

回滚不是重新打标签。把 `.env` 中 `MATOMO_RECEIVER_IMAGE` 恢复为上一个已验证 digest，然后定向执行：

```bash
docker compose pull matomo-receiver
docker compose up -d --no-deps matomo-receiver
curl -f http://127.0.0.1:7378/ready
```

保留发布前后的 digest、容器 ID、启动时间、`/ready`、六类最后成功时间和恢复记录状态作为审计证据。
