# matomo-receiver Docker 部署

## 这是什么

**matomo-receiver** 是 PHP Matomo Tracking API 的 Go 实现，用于高性能数据采集。

### 能做什么

- 接收 matomo.js 发送的追踪请求 (`/matomo.php`)
- 解析访客、页面、事件、转化数据
- 批量写入 StarRocks（兼容 PHP Matomo 表结构）
- 设备检测、GeoIP、Referrer 解析
- Prometheus 指标暴露

### 不能做什么

- **不能**替代 PHP Matomo 后台（报表、配置、用户管理）
- **不能**生成归档报表（需要 PHP Matomo 或 StarRocks 物化视图）
- **不能**管理站点/目标/细分（需要手动写入配置表）

### 典型用法

```
前端 matomo.js  →  matomo-receiver (Go)  →  StarRocks
                                              ↓
                         PHP Matomo 后台  ←  查询报表
```

---

## 快速部署

```bash
# 1. 复制配置模板
cp .env.example .env

# 2. 编辑配置 (填写 StarRocks/Redis 地址和密码)
vim .env

# 3. 启动
docker-compose up -d

# 4. 验证
curl http://localhost:7378/healthz
```

---

## 配置说明

### 必填项

| 变量 | 说明 |
|------|------|
| `STARROCKS_DSN` | StarRocks 连接串: `user:pass@tcp(host:9030)/db` |
| `REDIS_ADDR` | Redis 地址: `host:6379` |
| `REDIS_PASSWORD` | Redis 密码 |

### 可选项

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `BATCH_SIZE` | 500 | 批量写入大小 |
| `BATCH_INTERVAL_MS` | 2000 | 刷新间隔 (毫秒) |
| `ENABLE_GEOIP` | false | 启用 IP 地理位置 |
| `LOG_LEVEL` | info | 日志级别 |

完整配置见 `.env.example`。

---

## 运维命令

```bash
# 查看状态
docker-compose ps

# 查看日志
docker-compose logs -f

# 重启
docker-compose restart

# 更新镜像
docker-compose pull && docker-compose up -d

# 停止
docker-compose down
```

---

## 端点

| 路径 | 说明 |
|------|------|
| `/matomo.php` | 追踪 API (兼容 PHP Matomo) |
| `/matomo.js` | JS 追踪脚本 |
| `/healthz` | 健康检查 |
| `/metrics` | Prometheus 指标 |

---

## 前端集成

### 方式 1: 标准 matomo.js

```html
<!-- 在页面底部添加 -->
<script>
  var _paq = window._paq = window._paq || [];
  _paq.push(['trackPageView']);
  _paq.push(['enableLinkTracking']);
  (function() {
    var u = "//YOUR_SERVER:7378/";
    _paq.push(['setTrackerUrl', u + 'matomo.php']);
    _paq.push(['setSiteId', '1']);
    var d = document, g = d.createElement('script'), s = d.getElementsByTagName('script')[0];
    g.async = true; g.src = u + 'matomo.js'; s.parentNode.insertBefore(g, s);
  })();
</script>
```

### 方式 2: 直接 API 调用

```bash
# 页面浏览
curl "http://YOUR_SERVER:7378/matomo.php?idsite=1&rec=1&action_name=首页&url=https://example.com/"

# 事件追踪
curl "http://YOUR_SERVER:7378/matomo.php?idsite=1&rec=1&e_c=Button&e_a=Click&e_n=登录按钮"

# 带用户ID
curl "http://YOUR_SERVER:7378/matomo.php?idsite=1&rec=1&uid=user123&action_name=个人中心"
```

### 常用参数

| 参数 | 说明 | 示例 |
|------|------|------|
| `idsite` | 站点 ID | `1` |
| `rec` | 必须为 1 | `1` |
| `action_name` | 页面标题 | `首页` |
| `url` | 页面 URL | `https://example.com/` |
| `uid` | 用户 ID | `user123` |
| `e_c` | 事件分类 | `Button` |
| `e_a` | 事件动作 | `Click` |
| `e_n` | 事件名称 | `登录按钮` |
| `_id` | 访客 ID (16位hex) | `abcd1234abcd1234` |

完整参数参考: [Matomo Tracking API](https://developer.matomo.org/api-reference/tracking-api)

---

## 安全提醒

1. `.env` 文件包含密码，**不要提交到 Git**
2. 生产环境建议配置防火墙/安全组
3. StarRocks 用户只需 `INSERT`/`SELECT` 权限
