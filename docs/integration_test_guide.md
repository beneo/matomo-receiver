# 集成测试运行指南

## ✅ 全功能集成测试

`TestIntegration100Requests` 是一个**全功能集成测试**，启用所有 Matomo Receiver 功能。

### 🎯 测试覆盖

#### ✅ 启用的核心功能

| 功能 | 状态 | 说明 |
|------|------|------|
| **VisitManager** | ✅ 启用 | 访问会话管理、visitor_count_visits |
| **ActionManager** | ✅ 启用 | Action 去重、ID 缓存 |
| **Authenticator** | ✅ 启用 | Token 验证（测试模式允许匿名） |
| **ExclusionChecker** | ✅ 启用 | IP/UA/Bot 过滤 |
| **GoalManager** | ✅ 启用 | 目标转化跟踪 |
| **DeviceDetector** | ✅ 启用 | uasurfer + slipros/devicedetector |
| **GeoIP** | ⚠️ 可选 | 需要 GeoLite2-City.mmdb |
| **ReferrerParser** | ✅ 启用 | 来源分类（搜索/社交/网站） |

#### ✅ 数据增强

- 🌍 **GeoIP 查询**: 国家、城市、经纬度
- 📱 **设备检测**: 品牌、型号、浏览器、OS
- 🔗 **来源分析**: 搜索引擎、社交媒体、外链

#### ✅ 测试场景

- 50 条 Pageviews (5 个访客 × 10 页)
- 20 条新访客 Pageviews (5 个访客 × 4 页)
- 10 条 Events (按钮点击、视频播放等)
- 5 条站内搜索
- 5 条目标转化 (订单、表单提交等)
- 10 条 Ecommerce (购物车、订单)

**总计**: 100 条请求，模拟真实用户行为

---

## 🚀 快速开始

### 1️⃣ 启动依赖服务

#### Redis (本地)
```bash
# macOS (Homebrew)
brew services start redis

# Linux (systemd)
sudo systemctl start redis

# 验证
redis-cli ping
# 输出: PONG
```

#### StarRocks (Docker) ⭐
```bash
# 拉取镜像
docker pull starrocks/allin1-ubuntu:3.3-latest

# 启动 StarRocks (All-in-One 模式)
docker run -d \
  --name starrocks-test \
  -p 9030:9030 \
  -p 8030:8030 \
  starrocks/allin1-ubuntu:3.3-latest

# 等待启动 (约 30-60 秒)
docker logs -f starrocks-test

# 验证连接
mysql -h 127.0.0.1 -P 9030 -uroot
```

#### 创建数据库
```sql
CREATE DATABASE IF NOT EXISTS matomo;
USE matomo;

-- 导入表结构
SOURCE deploy/starrocks_schema.sql;
```

### 2️⃣ 运行集成测试

```bash
# 使用默认配置（本地 Redis + Docker StarRocks）
go test -tags=integration ./internal/starrocks -v -run TestIntegration100Requests

# 自定义配置
REDIS_ADDR=10.0.0.1:6379 \
STARROCKS_HOST=192.168.1.100 \
STARROCKS_PORT=9030 \
STARROCKS_DB=matomo \
go test -tags=integration ./internal/starrocks -v -run TestIntegration100Requests
```

---

## 🔧 环境变量配置

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `REDIS_ADDR` | `127.0.0.1:6379` | Redis 地址 |
| `STARROCKS_HOST` | `127.0.0.1` | StarRocks 主机 |
| `STARROCKS_PORT` | `9030` | StarRocks MySQL 协议端口 |
| `STARROCKS_DB` | `matomo` | 数据库名称 |

---

## 📊 测试输出示例

```
=== RUN   TestIntegration100Requests
🔧 Configuration:
  Redis: 127.0.0.1:6379
  StarRocks: 127.0.0.1:9030/matomo

📡 Connecting to Redis...
✅ Redis connected

📡 Connecting to StarRocks...
✅ StarRocks connected

🏗️  Setting up full-featured tracker (ALL features enabled)...
  ✅ DeviceDetector (uasurfer + slipros/devicedetector)
  ✅ GeoIP enabled
  ✅ Referrer parser enabled
  ✅ VisitManager (with visitor_count_visits)
  ✅ ActionManager (action deduplication)
  ✅ Authenticator (token validation, anonymous allowed)
  ✅ ExclusionChecker (IP/UA/Bot filtering)
  ✅ GoalManager (goal conversions)
✅ Full-featured tracker initialized

Generating and sending 100 requests...
Waiting for async writes to complete...

=== 字段覆盖率报告 ===

log_visit 字段覆盖率: 45/62 (72.6%)
  ✅ idvisit: 10 非空
  ✅ config_browser_name: 10 非空
  ✅ config_device_brand: 10 非空 (Apple, Samsung, ...)
  ✅ location_country: 10 非空
  ...

log_link_visit_action 字段覆盖率: 38/52 (73.1%)
  ✅ idlink_va: 100 非空
  ✅ idaction_url: 85 非空
  ✅ time_spent: 45 非空
  ...

log_conversion 字段覆盖率: 35/42 (83.3%)
  ✅ idgoal: 15 非空
  ✅ revenue: 10 非空
  ...

--- PASS: TestIntegration100Requests (6.23s)
PASS
```

---

## 🐛 常见问题

### ❌ Redis not available

**错误**:
```
Redis not available: dial tcp 127.0.0.1:6379: connect: connection refused
```

**解决**:
```bash
# 启动 Redis
brew services start redis  # macOS
sudo systemctl start redis # Linux
```

---

### ❌ StarRocks not available

**错误**:
```
StarRocks not available: dial tcp 127.0.0.1:9030: connect: connection refused
Hint: Start with Docker:
  docker run -d -p 9030:9030 -p 8030:8030 starrocks/allin1-ubuntu:3.3-latest
```

**解决**:
```bash
# 检查 StarRocks 容器状态
docker ps -a | grep starrocks

# 如果已停止，重新启动
docker start starrocks-test

# 如果不存在，创建新容器
docker run -d --name starrocks-test \
  -p 9030:9030 -p 8030:8030 \
  starrocks/allin1-ubuntu:3.3-latest

# 等待启动
sleep 60
```

---

### ⚠️ GeoIP disabled

**警告**:
```
⚠️  GeoIP disabled: open ../../data/GeoLite2-City.mmdb: no such file or directory
```

**影响**: `location_country`, `location_city` 字段为空

**解决** (可选):
```bash
# 下载 GeoLite2 数据库 (需要注册 MaxMind 账号)
# https://dev.maxmind.com/geoip/geolite2-free-geolocation-data

# 放置到指定路径
mkdir -p data
mv ~/Downloads/GeoLite2-City.mmdb data/
```

---

## 📈 性能基准

**测试环境**:
- M2 Max, 32GB RAM
- Redis 7.0 (本地)
- StarRocks 3.3 (Docker)

**结果**:
- **100 条请求处理**: ~3-5 秒
- **平均延迟**: ~30-50ms/请求
- **吞吐量**: ~20-30 请求/秒 (单线程)

---

## 🎯 验证数据

测试完成后，可以手动验证数据：

```sql
USE matomo;

-- 查看访问统计
SELECT COUNT(*) as visits,
       COUNT(DISTINCT HEX(idvisitor)) as unique_visitors
FROM log_visit
WHERE idsite = 99;

-- 查看设备品牌分布
SELECT config_device_brand, COUNT(*) as cnt
FROM log_visit
WHERE idsite = 99
GROUP BY config_device_brand
ORDER BY cnt DESC;

-- 查看目标转化
SELECT idgoal, COUNT(*) as conversions, SUM(revenue) as total_revenue
FROM log_conversion
WHERE idsite = 99
GROUP BY idgoal;

-- 查看事件追踪
SELECT la.name as event_category, COUNT(*) as cnt
FROM log_link_visit_action lva
JOIN log_action la ON lva.idaction_event_category = la.idaction
WHERE lva.idsite = 99 AND la.type = 10
GROUP BY la.name;
```

---

## 🧹 清理测试数据

```sql
-- 删除测试站点数据
DELETE FROM log_visit WHERE idsite = 99;
DELETE FROM log_link_visit_action WHERE idsite = 99;
DELETE FROM log_conversion WHERE idsite = 99;
DELETE FROM log_conversion_item WHERE idsite = 99;
```

```bash
# 清理 Redis 缓存
redis-cli FLUSHDB
```

---

## 📚 相关文档

- [StarRocks 安装文档](https://docs.starrocks.io/docs/deployment/deploy_manually/)
- [Redis 安装文档](https://redis.io/docs/getting-started/)
- [GeoIP 数据库下载](https://dev.maxmind.com/geoip/geolite2-free-geolocation-data)
- [Matomo Tracking API](https://developer.matomo.org/api-reference/tracking-api)
