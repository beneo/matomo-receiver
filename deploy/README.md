# Linux 生产部署指南

## 快速部署

```bash
# 1. 编译
make build

# 2. 下载 GeoIP 数据库
make geoip

# 3. 上传到服务器
scp -r bin/ data/ deploy/ env.example user@server:/tmp/matomo-receiver/

# 4. 在服务器上安装
ssh user@server
cd /tmp/matomo-receiver
sudo bash deploy/install.sh

# 5. 配置
sudo vim /opt/matomo-receiver/.env

# 6. 启动
sudo systemctl start matomo-receiver
```

## 目录结构

```
/opt/matomo-receiver/
├── bin/
│   └── matomo-receiver    # 二进制文件
├── data/
│   └── GeoLite2-City.mmdb # GeoIP 数据库
├── logs/                  # 日志目录（如启用文件日志）
├── config/                # 额外配置
└── .env                   # 环境变量配置
```

## 常用命令

```bash
# 启动/停止/重启
sudo systemctl start matomo-receiver
sudo systemctl stop matomo-receiver
sudo systemctl restart matomo-receiver

# 查看状态
sudo systemctl status matomo-receiver

# 查看日志（实时）
sudo journalctl -u matomo-receiver -f

# 查看最近1小时日志
sudo journalctl -u matomo-receiver --since '1 hour ago'

# 查看今天日志
sudo journalctl -u matomo-receiver --since today

# 查看错误日志
sudo journalctl -u matomo-receiver -p err

# 检查健康状态
curl http://localhost:8080/healthz
```

## 配置说明

编辑 `/opt/matomo-receiver/.env`：

```bash
# 必填
STARROCKS_DSN=user:password@tcp(starrocks-host:9030)/analytics
REDIS_ADDR=redis-host:6379

# 可选 - GeoIP
ENABLE_GEOIP=true
GEOIP_DB_PATH=/opt/matomo-receiver/data/GeoLite2-City.mmdb

# 可选 - 性能
BATCH_SIZE=200
BATCH_INTERVAL_MS=3000

# 可选 - 日志级别
LOG_LEVEL=info
```

## 日志管理

### 使用 journald（默认）

日志自动写入 systemd journal，保留 7 天。

```bash
# 查看日志
journalctl -u matomo-receiver

# 导出日志
journalctl -u matomo-receiver --since today > /tmp/today.log

# 磁盘占用
journalctl --disk-usage
```

### 日志轮转配置

已安装 `/etc/logrotate.d/matomo-receiver`：
- 每天轮转
- 保留 7 天
- 自动压缩

## 监控

### Prometheus 指标

```bash
curl http://localhost:8080/metrics
```

### 健康检查

```bash
# HTTP 健康检查
curl -f http://localhost:8080/healthz

# 用于负载均衡器
curl -s http://localhost:8080/healthz | jq .
```

## 故障排查

```bash
# 检查服务状态
sudo systemctl status matomo-receiver

# 检查端口
sudo ss -tlnp | grep 8080

# 检查进程
ps aux | grep matomo-receiver

# 检查配置
sudo cat /opt/matomo-receiver/.env

# 检查权限
ls -la /opt/matomo-receiver/

# 测试连接
curl -v http://localhost:8080/healthz
```

## 更新部署

```bash
# 1. 编译新版本
make build

# 2. 上传
scp bin/matomo-receiver user@server:/tmp/

# 3. 替换并重启
ssh user@server
sudo systemctl stop matomo-receiver
sudo cp /tmp/matomo-receiver /opt/matomo-receiver/bin/
sudo chown matomo:matomo /opt/matomo-receiver/bin/matomo-receiver
sudo systemctl start matomo-receiver
```

## 卸载

```bash
sudo bash /opt/matomo-receiver/deploy/uninstall.sh
```
