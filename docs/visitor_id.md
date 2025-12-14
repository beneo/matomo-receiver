# Visitor ID (idvisitor) 生成逻辑

## 概述

Visitor ID 是 Matomo 用来识别唯一访客的 16 字符十六进制标识符。它存储在客户端 cookie 中（`_pk_id` cookie 的第一部分），并在每次请求时通过 `_id` 参数发送。

## 生成规则

### 1. 客户端提供 `_id` 参数（推荐）

当客户端（通常是 matomo.js）提供了 `_id` 参数时，直接使用该值：

```
https://analytics.buguk12.com/matomo.php?_id=d494dfc5e68d42c7&...
```

**格式要求**：
- 必须是 **16 个字符**
- 必须是 **十六进制字符**（0-9, a-f）
- 例如：`d494dfc5e68d42c7`, `a6d87fd26dfc7a36`

**验证正则**：
```go
^[0-9a-f]{16}$
```

### 2. 服务端自动生成（fallback）

如果客户端没有提供 `_id` 参数，服务端会自动生成一个随机的 visitor ID：

```go
// internal/tracker/fingerprint/visitor_id.go
func GenerateVisitorID() (string, error) {
    // 生成 8 个随机字节
    bytes := make([]byte, 8)
    _, err := rand.Read(bytes)
    if err != nil {
        return "", err
    }

    // 转换为 16 字符的十六进制字符串
    return hex.EncodeToString(bytes), nil
}
```

**示例生成结果**：
```
dae613b2b0e77f74
c4673907e31bde18
a6d87fd26dfc7a36
43f40359d7baaf91
8d4373f94a08a299
```

## 与 config_id 的区别

| 字段 | visitor_id (_id) | config_id |
|------|------------------|-----------|
| **用途** | 识别唯一访客 | 识别浏览器配置/设备指纹 |
| **长度** | 16 字符（8 字节） | 16 字符（8 字节） |
| **生成方式** | 随机生成 | MD5 哈希（OS + Browser + IP + Plugins + Salt） |
| **存储位置** | Cookie + 请求参数 `_id` | 每次请求重新计算 |
| **持久性** | 长期（直到 cookie 过期） | 24 小时轮换 |
| **隐私性** | 随机，无个人信息 | 包含设备指纹信息 |

## 完整请求示例

```http
POST /matomo.php?
  action_name=编辑预约表单
  &idsite=1
  &rec=1
  &_id=d494dfc5e68d42c7        # Visitor ID (16 hex chars)
  &uid=user_123                 # User ID (可选)
  &url=http://example.com/page
  &res=1728x1117
  &pv_id=jKUy41                 # Pageview ID (6 chars)
  &pdf=1&qt=0&cookie=1
```

## 实现细节

### PHP Matomo 实现

```php
// core/Tracker/Visit.php
public static function generateUniqueVisitorId()
{
    return substr(Common::generateUniqId(), 0, Tracker::LENGTH_HEX_ID_STRING);
}

// core/Common.php
public static function generateUniqId()
{
    return bin2hex(random_bytes(16));  // 生成 32 字符，取前 16
}
```

### Go 实现

```go
// internal/tracker/request.go
visitorID := values.Get("_id")
if visitorID != "" {
    // 验证格式
    if !visitorIDRegex.MatchString(visitorID) {
        return nil, fmt.Errorf("visitor ID must be 16 hexadecimal characters")
    }
    req.VisitorID = visitorID
} else {
    // 自动生成
    generatedID, err := fingerprint.GenerateVisitorID()
    if err != nil {
        return nil, fmt.Errorf("failed to generate visitor ID: %w", err)
    }
    req.VisitorID = generatedID
}
```

## 数据库存储

Visitor ID 在数据库中存储为 **BINARY(8)** 类型：

```sql
-- log_visit 表
CREATE TABLE log_visit (
    idvisit BIGINT,
    idsite INT,
    visitor_id BINARY(8),  -- 存储为二进制
    ...
);

-- 插入时使用 UNHEX() 转换
INSERT INTO log_visit (visitor_id, ...)
VALUES (UNHEX('d494dfc5e68d42c7'), ...);

-- 查询时使用 HEX() 转换
SELECT HEX(visitor_id) as visitor_id FROM log_visit;
```

## Cookie 格式

Matomo 的第一方 cookie (`_pk_id`) 格式：

```
_pk_id.{idsite} = {visitor_id}.{creation_time}.{visit_count}.{current_timestamp}.{last_visit_timestamp}
```

**示例**：
```
_pk_id.1 = d494dfc5e68d42c7.1734019798.1.1734019798.1734019798
           ^^^^^^^^^^^^^^^^  ^^^^^^^^^^  ^  ^^^^^^^^^^  ^^^^^^^^^^
           visitor_id        创建时间     访问次数  当前时间戳   上次访问
```

## 测试

```bash
# 运行 visitor ID 生成测试
go test -v ./internal/tracker/fingerprint -run TestGenerateVisitorID

# 性能测试
go test -bench=BenchmarkGenerateVisitorID ./internal/tracker/fingerprint
```

## 参考资料

- [Matomo Developer Docs - PHP Tracker](https://developer.matomo.org/api-reference/PHP-Matomo-Tracker)
- [How does Matomo detect unique visitors?](https://matomo.org/faq/general/faq_21418/)
- Matomo Source: `core/Tracker/Visit.php::generateUniqueVisitorId()`
- Matomo Source: `core/Common.php::generateUniqId()`

## 总结

1. **优先使用客户端提供的 `_id` 参数**（来自 cookie）
2. **格式要求**：16 字符十六进制字符串
3. **自动生成**：使用加密安全的随机数生成器
4. **数据库存储**：BINARY(8)，使用 UNHEX/HEX 转换
5. **与 config_id 不同**：visitor_id 是随机的，config_id 是基于设备指纹的哈希
