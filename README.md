# Matomo StarRocks Receiver

[English](#english) | [中文](#chinese)

<a name="english"></a>
## 🚀 Introduction

**Matomo Receiver** is a high-performance, drop-in replacement for the standard PHP Matomo Tracker (`matomo.php`) written in **Go**. It is designed to handle massive traffic loads by writing analytics data directly into **StarRocks** (a high-performance analytical database), bypassing the traditional MySQL bottleneck.

It maintains **100% API compatibility** with the standard Matomo JavaScript Tracker, ensuring seamless integration with existing frontend implementations.

## ✨ Key Features

- **High Performance**: Built with Go (Hertz framework) and StarRocks, capable of handling tens of thousands of requests per second per node.
- **StarRocks Native**: Writes normalized data directly to StarRocks (`log_visit`, `log_action`, `log_link_visit_action`, `log_conversion`).
- **State Management**: Uses **Redis** for efficient visitor session tracking, action deduplication, and caching.
- **Modular Architecture**: Feature flags to enable/disable specific tracking modules (Visits, Actions, Goals, Exclusions).
- **Security**: Built-in IP/Time validation, strict type checking, and token authentication support.
- **Observability**: Native integration with **Prometheus** (metrics) and **OpenTelemetry** (tracing).

## 📊 Compatibility & Differences

### 1. Database Schema Differences
We have optimized the schema for StarRocks OLAP scenarios compared to the original PHP MySQL schema:

| Feature | PHP Matomo (MySQL) | Go Receiver (StarRocks) | Reason |
|---------|-------------------|-------------------------|--------|
| **Visitor ID** | `BINARY(8)` | `VARCHAR(16)` | Better readability and querying in StarRocks. |
| **Config ID** | `BINARY(8)` | `VARCHAR(16)` | Fingerprint hash, string is easier to debug. |
| **IP Address** | `VARBINARY(16)` | `VARCHAR(64)` | Human-readable storage, supports IPv4/IPv6. |
| **Locations** | `CHAR(3)` | `VARCHAR/CHAR` | Standard ISO codes. |

### 2. Missing Fields (Intentional)
The following fields from the PHP version are **NOT** currently collected or stored to maintain high throughput and reduce storage bloat:

- **Legacy/Plugin Fields**: `config_browser_engine`, `visitor_localtime`, `config_client_type`, `config_cookie`, `config_flash`, `config_java`.
- **Calculated Metrics**: `visit_total_interactions`, `time_network`, `time_server`, `time_transfer` (detailed performance timings are simplified).
- **Latency Fields**: `visitor_seconds_since_*` (calculated at query time if needed).

These fields are typically rarely used in modern analytics or can be derived during analysis.

## 🛠 Configuration

The service is configured purely via Environment Variables.

### Core Settings
| Env Variable | Default | Description |
|--------------|---------|-------------|
| `BIND_ADDR` | `:8080` | HTTP listen address |
| `LOG_LEVEL` | `info` | Log level (debug, info, warn, error) |
| `REDIS_ADDR` | `localhost:6379` | Redis connection address |
| `STARROCKS_DSN` | - | **Required**. MySQL DSN (e.g., `root:@tcp(fe:9030)/matomo`) |

### Feature Flags
| Env Variable | Default | Description |
|--------------|---------|-------------|
| `ENABLE_VISIT_MANAGER` | `false` | Enable session/visit tracking |
| `ENABLE_ACTION_MANAGER` | `false` | Enable action deduplication & storage |
| `ENABLE_GOALS` | `false` | Enable goal/conversion tracking |
| `ENABLE_EXCLUSIONS` | `false` | Enable IP/UA exclusion rules |
| `ENABLE_AUTH` | `false` | Enable `token_auth` validation |

### Observability
| Env Variable | Default | Description |
|--------------|---------|-------------|
| `METRICS_PATH` | `/metrics` | Prometheus metrics endpoint |
| `OTEL_EXPORTER` | `` | OTLP endpoint for tracing (e.g., `localhost:4317`) |

## 🐳 Docker Usage

```bash
docker run -d \
  -p 8080:8080 \
  -e STARROCKS_DSN="user:pass@tcp(starrocks-fe:9030)/matomo" \
  -e REDIS_ADDR="redis:6379" \
  -e ENABLE_VISIT_MANAGER=true \
  -e ENABLE_ACTION_MANAGER=true \
  my-matomo-receiver
```

---

<a name="chinese"></a>
## 🚀 简介 (Introduction)

**Matomo Receiver** 是一个高性能的 **Go** 语言实现的 Matomo 追踪器 (`matomo.php`) 替代方案。它专为高并发流量设计，直接将分析数据写入 **StarRocks**（高性能 OLAP 数据库），绕过了传统 MySQL 的写入瓶颈。

它保持了与标准 Matomo JavaScript Tracker 的 **100% API 兼容性**，确保前端无需修改代码即可无缝迁移。

## ✨ 核心特性

- **高性能**: 基于 Go (Hertz) 和 StarRocks 构建，单节点可处理数万 QPS。
- **StarRocks 原生**: 数据直接写入 StarRocks 标准表 (`log_visit`, `log_action` 等)，支持实时分析。
- **状态管理**: 使用 **Redis** 进行高效的访客会话追踪、动作去重和缓存。
- **模块化架构**: 通过特性开关 (Feature Flags) 灵活启用/禁用追踪模块（访客、动作、目标、排除规则）。
- **安全性**: 内置 IP/时间校验，严格的类型检查和 Token 认证支持。
- **可观测性**: 原生集成 **Prometheus** (指标) 和 **OpenTelemetry** (链路追踪)。

## 📊 兼容性与差异说明

### 1. 数据库 Schema 差异
针对 StarRocks OLAP 场景，我们对原始 PHP MySQL Schema 进行了优化：

| 功能 | PHP Matomo (MySQL) | Go Receiver (StarRocks) | 原因 |
|------|-------------------|-------------------------|------|
| **访客 ID** | `BINARY(8)` | `VARCHAR(16)` | StarRocks 中字符串查询和阅读体验更佳，牺牲少量存储换取易用性。 |
| **Config ID** | `BINARY(8)` | `VARCHAR(16)` | 浏览器指纹 Hash，字符串格式便于调试。 |
| **IP 地址** | `VARBINARY(16)` | `VARCHAR(64)` | 可读格式存储，支持 IPv4/IPv6。 |
| **地理位置** | `CHAR(3)` | `VARCHAR/CHAR` | 使用标准 ISO 代码。 |

### 2. 缺失字段 (有意为之)
为了保证极高的写入吞吐量并减少存储膨胀，以下 PHP 版本中的字段目前 **不会** 被采集或存储：

- **遗留/插件字段**: `config_browser_engine` (浏览器引擎), `visitor_localtime` (本地时间), `config_client_type`, `config_cookie`, `config_flash` 等过时插件检测。
- **衍生指标**: `visit_total_interactions` (交互总数), `time_network`, `time_server` (详细的页面性能计时被简化)。
- **时间间隔**: `visitor_seconds_since_*` (通常可在查询时计算，无需物理存储)。

这些字段在现代分析场景中使用率极低，去除它们有助于大幅提升系统性能。

## 🛠 配置说明

服务完全通过环境变量进行配置。

### 核心设置
| 环境变量 | 默认值 | 说明 |
|----------|--------|------|
| `BIND_ADDR` | `:8080` | HTTP 监听地址 |
| `LOG_LEVEL` | `info` | 日志级别 (debug, info, warn, error) |
| `REDIS_ADDR` | `localhost:6379` | Redis 连接地址 |
| `STARROCKS_DSN` | - | **必填**。MySQL 协议连接串 (如 `root:@tcp(fe:9030)/matomo`) |

### 功能开关
| 环境变量 | 默认值 | 说明 |
|----------|--------|------|
| `ENABLE_VISIT_MANAGER` | `false` | 启用访客会话/Visit 追踪 |
| `ENABLE_ACTION_MANAGER` | `false` | 启用动作 (URL/标题) 去重与存储 |
| `ENABLE_GOALS` | `false` | 启用目标转化追踪 |
| `ENABLE_EXCLUSIONS` | `false` | 启用 IP/UA 排除规则 |
| `ENABLE_AUTH` | `false` | 启用 `token_auth` 权限验证 |

### 可观测性
| 环境变量 | 默认值 | 说明 |
|----------|--------|------|
| `METRICS_PATH` | `/metrics` | Prometheus 指标暴露路径 |
| `OTEL_EXPORTER` | `` | OTLP 链路追踪端点 (如 `localhost:4317`) |

## 🐳 Docker 使用

```bash
docker run -d \
  -p 8080:8080 \
  -e STARROCKS_DSN="user:pass@tcp(starrocks-fe:9030)/matomo" \
  -e REDIS_ADDR="redis:6379" \
  -e ENABLE_VISIT_MANAGER=true \
  -e ENABLE_ACTION_MANAGER=true \
  my-matomo-receiver
```