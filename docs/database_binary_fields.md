# 数据库二进制字段说明

## 为什么看到 `0x25F134E030E70E6D` 格式？

这是 **正确的存储格式**！Matomo 的某些字段（visitor ID, config ID, IP）存储为二进制类型。

## 二进制字段列表

| 字段名 | 类型 | 说明 | 示例（二进制） | 示例（十六进制字符串） |
|--------|------|------|----------------|----------------------|
| `idvisitor` | VARBINARY(8) | 访客 ID | `0x25F134E030E70E6D` | `25f134e030e70e6d` |
| `config_id` | VARBINARY(8) | 浏览器指纹 | `0xAB12CD34EF567890` | `ab12cd34ef567890` |
| `location_ip` | VARBINARY(16) | IP 地址 | `0xC0A80001...` | IPv4/IPv6 |

## 正确的查询方式

### ❌ 错误：直接查询（显示为乱码或 0x 前缀）

```sql
SELECT idvisitor, config_id FROM log_visit LIMIT 3;
```

**输出**：
```
idvisitor           config_id
0x25F134E030E70E6D  0xAB12CD34EF567890
```

### ✅ 正确：使用 HEX() 转换

```sql
SELECT
    idvisit,
    LOWER(HEX(idvisitor)) as visitor_id,
    LOWER(HEX(config_id)) as config_id,
    user_id
FROM log_visit
LIMIT 3;
```

**输出**：
```
idvisit  visitor_id          config_id           user_id
1        25f134e030e70e6d    ab12cd34ef567890    user_0
2        7ca985d57f8125c9    cd34ef567890ab12    user_1
3        aa6f8b69c88a26a5    ef567890ab12cd34    user_2
```

## 插入数据时的转换

### 代码中使用 UNHEX() 插入

```go
// internal/starrocks/multitable.go:1061-1068
// 构建 SQL 占位符时，对二进制字段使用 UNHEX()
placeholderParts := make([]string, len(cols))
for i := range cols {
    if i == 3 || i == 5 || i == 6 { // idvisitor, config_id, location_ip
        placeholderParts[i] = "UNHEX(?)"  // ← 转换十六进制字符串为二进制
    } else {
        placeholderParts[i] = "?"
    }
}
```

**生成的 SQL**：
```sql
INSERT INTO log_visit (
    idvisit, idsite, visit_date,
    idvisitor,           -- 索引 3
    visit_last_action_time,
    config_id,           -- 索引 5
    location_ip,         -- 索引 6
    ...
) VALUES (
    ?, ?, ?,
    UNHEX(?),           -- 将 "25f134e030e70e6d" 转换为二进制
    ?,
    UNHEX(?),           -- 将 "ab12cd34ef567890" 转换为二进制
    UNHEX(?),           -- 将 IP 十六进制转换为二进制
    ...
)
```

## 完整示例

### 1. 插入数据

```go
// Go 代码
visitorID := "25f134e030e70e6d"  // 16字符十六进制字符串
configID := "ab12cd34ef567890"   // 16字符十六进制字符串

// 传递给 SQL（UNHEX 会自动转换）
args := []interface{}{
    idvisit,
    idsite,
    visitDate,
    visitorID,    // 传递字符串
    lastActionTime,
    configID,     // 传递字符串
    locationIP,
    // ...
}
```

**执行的 SQL**：
```sql
INSERT INTO log_visit (..., idvisitor, ..., config_id, ...)
VALUES (..., UNHEX('25f134e030e70e6d'), ..., UNHEX('ab12cd34ef567890'), ...)
```

**数据库存储**：
```
idvisitor = 0x25F134E030E70E6D  (8字节二进制)
config_id = 0xAB12CD34EF567890  (8字节二进制)
```

### 2. 查询数据（可读格式）

```sql
-- 方式1：小写十六进制（推荐，与 Matomo PHP 一致）
SELECT
    idvisit,
    LOWER(HEX(idvisitor)) as visitor_id,
    LOWER(HEX(config_id)) as config_id
FROM log_visit
WHERE idsite = 1
LIMIT 5;
```

**输出**：
```
idvisit  visitor_id          config_id
1        25f134e030e70e6d    ab12cd34ef567890
2        7ca985d57f8125c9    cd34ef567890ab12
```

### 3. 按 visitor_id 查询

```sql
-- 需要使用 UNHEX() 转换查询条件
SELECT
    idvisit,
    LOWER(HEX(idvisitor)) as visitor_id,
    visit_total_actions
FROM log_visit
WHERE idvisitor = UNHEX('25f134e030e70e6d')
AND idsite = 1;
```

## 常见查询场景

### 场景1：查看所有访客及其访问次数

```sql
SELECT
    LOWER(HEX(idvisitor)) as visitor_id,
    COUNT(*) as visit_count,
    SUM(visit_total_actions) as total_actions
FROM log_visit
WHERE idsite = 1
GROUP BY idvisitor
ORDER BY visit_count DESC
LIMIT 10;
```

### 场景2：查找特定访客的所有访问

```sql
SELECT
    idvisit,
    visit_first_action_time,
    visit_total_actions,
    LOWER(HEX(idvisitor)) as visitor_id,
    user_id
FROM log_visit
WHERE idvisitor = UNHEX('25f134e030e70e6d')
ORDER BY visit_first_action_time DESC;
```

### 场景3：统计不同设备指纹的访客数

```sql
SELECT
    LOWER(HEX(config_id)) as device_fingerprint,
    COUNT(DISTINCT idvisitor) as unique_visitors,
    COUNT(*) as total_visits
FROM log_visit
WHERE idsite = 1
GROUP BY config_id
ORDER BY unique_visitors DESC
LIMIT 10;
```

## 与 Matomo PHP 的对比

| 操作 | PHP Matomo | Go matomo-receiver |
|------|------------|-------------------|
| **插入** | `UNHEX('...')` | `UNHEX(?)` + 参数 |
| **查询** | `HEX(idvisitor)` | `HEX(idvisitor)` |
| **存储** | VARBINARY(8) | VARBINARY(8) |
| **格式** | 小写十六进制 | 小写十六进制 |

## 为什么使用二进制而非字符串？

**优势**：
1. ✅ **节省空间**：8 字节 vs 16 字节（字符串）
2. ✅ **查询性能**：二进制比较比字符串比较快
3. ✅ **索引效率**：更小的索引占用
4. ✅ **兼容 PHP Matomo**：完全一致的表结构

**示例对比**：
```
字符串存储：'25f134e030e70e6d' = 16 字节 (每字符 1 字节)
二进制存储：0x25F134E030E70E6D = 8 字节  (每字节 1 字节)
空间节省：50%
```

## 工具脚本

### 批量转换查询结果

```bash
# 查询并格式化输出
mysql -h 127.0.0.1 -P 9030 -uroot matomo -e "
SELECT
    idvisit,
    LOWER(HEX(idvisitor)) as visitor_id,
    LOWER(HEX(config_id)) as config_id,
    user_id,
    visit_total_actions
FROM log_visit
WHERE idsite = 1
LIMIT 10;
" | column -t
```

### Python 辅助函数

```python
import binascii

def hex_to_binary(hex_str: str) -> bytes:
    """将十六进制字符串转换为二进制（用于插入）"""
    return binascii.unhexlify(hex_str)

def binary_to_hex(binary: bytes) -> str:
    """将二进制转换为十六进制字符串（用于显示）"""
    return binascii.hexlify(binary).decode('ascii').lower()

# 示例
visitor_id_hex = "25f134e030e70e6d"
visitor_id_bin = hex_to_binary(visitor_id_hex)
print(f"Binary: {visitor_id_bin.hex()}")  # 输出: 25f134e030e70e6d
```

## 总结

✅ **`0x25F134E030E70E6D` 是正确的存储格式**（二进制）
✅ **使用 `HEX(idvisitor)` 查询可读格式**
✅ **使用 `UNHEX(?)` 插入二进制数据**
✅ **节省 50% 存储空间，提升查询性能**
✅ **完全兼容 PHP Matomo 的表结构**
