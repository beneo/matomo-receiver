# 部署入口

当前生产发布只使用 [docker/README.md](./docker/README.md) 和 [docker/docker-compose.yml](./docker/docker-compose.yml)。

`systemd/`、`install.sh`、`uninstall.sh` 等文件是早期二进制部署遗留物，不属于当前发布路径，也没有经过本轮容器、单写者租约、恢复记录和 `/ready` 合同验收。不要将它们与生产 Compose 混用。
