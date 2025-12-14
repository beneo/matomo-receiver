# Visitor ID 生成逻辑（完整版）

## 你的质疑是对的！

之前的实现确实过于简单，直接生成随机 visitor_id 无法识别无 cookie 访客。现在已修复。

## 完整的生成流程

### 1. 有 Cookie（90% 的情况）✅

```
浏览器 → 从 cookie 读取 → _id=d494dfc5e68d42c7 → 服务端使用
```

### 2. 无 Cookie + 启用启发式归因 ✅

```mermaid
graph TD
    A[请求到达] --> B{有 _id 参数?}
    B -->|是| C[使用 _id]
    B -->|否| D{启用 HeuristicAttr?}
    D -->|是| E[基于 config_id + IP 查找]
    E --> F{找到匹配?}
    F -->|是| G[复用匹配的 visitor_id]
    F -->|否| H[生成新的随机 visitor_id]
    D -->|否| H
```

**关键**：基于设备指纹（config_id）+ IP 地址，在 30 分钟内查找是否有匹配的访客。

### 3. 无 Cookie + 未启用归因 ⚠️

```
每次生成新的随机 visitor_id（无法追踪同一访客）
```

## 代码实现

### 修复前的问题 ❌

```go
// request.go - 太早生成！
if visitorID == "" {
    req.VisitorID = generateRandomID()  // ← 直接生成
}

// visit.go - 永远不会执行
if req.VisitorID == "" {  // ← 已经有值了
    matched := findByConfigId(...)
}
```

### 修复后的逻辑 ✅

```go
// 1. request.go - 只设置来自 cookie 的 ID
if visitorID != "" {
    req.VisitorID = visitorID
}
// 如果没有 _id，保持为空，交给 VisitManager 处理

// 2. visit.go - 启发式归因
if req.VisitorID == "" {
    // Step 1: 尝试基于 config_id + IP 匹配
    if enableHeuristicAttr {
        matched := heuristicAttrStore.FindMatchingVisitor(
            siteID,
            configID,  // 设备指纹
            ip,
            window: 30 * time.Minute,  // 30分钟窗口
        )
        if matched != nil {
            req.VisitorID = matched.VisitorID  // ← 复用！
        }
    }

    // Step 2: 如果还是没有，才生成随机 ID
    if req.VisitorID == "" {
        req.VisitorID = generateRandomVisitorID()
    }
}
```

## 启发式归因详解

### 什么是启发式归因（Heuristic Attribution）？

当访客的 cookie 丢失时（清除 cookie、隐私模式等），通过设备指纹和 IP 地址识别是否是同一访客。

### 匹配条件

```go
// HeuristicAttributionData
type HeuristicAttributionData struct {
    VisitorID  string    // 要复用的 visitor_id
    ConfigID   string    // 设备指纹（OS + Browser + Plugins + IP）
    IP         string    // IP 地址
    FirstSeen  time.Time
    LastSeen   time.Time
}
```

**匹配规则**：
```
相同的 config_id（设备指纹）
+ 相同的 IP 地址
+ 时间窗口内（默认 30 分钟）
= 认为是同一个访客
```

### 实际案例

```
场景1：用户清除 cookie 后 5 分钟内返回
  10:00 - 首次访问，visitor_id=aaaa..., config_id=1234, IP=192.168.1.100
  10:05 - 清除 cookie 后访问
          → 检测到 config_id=1234, IP=192.168.1.100
          → 找到 10:00 的记录（5分钟内）
          → 复用 visitor_id=aaaa...  ✅

场景2：用户 2 小时后返回（超过 30 分钟窗口）
  10:00 - 首次访问，visitor_id=aaaa...
  12:00 - 清除 cookie 后访问
          → 超过 30 分钟窗口
          → 生成新的 visitor_id=bbbb...  ⚠️

场景3：同一设备但 IP 变化（切换网络）
  10:00 - 家里 WiFi，IP=192.168.1.100
  10:05 - 切换到手机热点，IP=192.168.43.1
          → IP 不匹配
          → 生成新的 visitor_id  ⚠️
```

## 配置项

### 启用启发式归因

**环境变量**：
```bash
ENABLE_HEURISTIC_ATTR=true
```

**效果**：
- ✅ 能识别清除 cookie 后的回访（30分钟内）
- ✅ 减少唯一访客数的虚高
- ⚠️ 可能误判（同一 IP 的不同用户）

### 时间窗口

默认 30 分钟（与 Matomo PHP 一致）：
```go
DefaultAttributionWindow = 30 * time.Minute
```

**权衡**：
- 窗口过短：识别率低
- 窗口过长：误判率高（同一设备多个用户）

## 隐私考虑

### Config ID 的隐私保护

1. **24 小时轮换**：config_id 每天变化（通过 fingerprintHash 加盐）
2. **匿名 IP**：默认使用匿名化后的 IP（`_anonymize_ip=1`）
3. **有限回溯**：只在 30 分钟内查找，不是长期跟踪

### 与传统 Fingerprinting 的区别

| 特性 | Matomo Config ID | 传统 Fingerprinting |
|------|-----------------|-------------------|
| **目的** | 短期会话识别 | 长期跨站跟踪 |
| **有效期** | 24 小时 | 永久 |
| **跨站** | 否 | 是 |
| **可逆性** | 哈希后无法还原 | 可能泄露设备信息 |

## 数据库存储

### log_visit 表

```sql
CREATE TABLE log_visit (
    idvisit BIGINT,
    idvisitor VARBINARY(8),  -- visitor_id (随机 or 启发式复用)
    config_id VARBINARY(8),  -- 设备指纹（用于启发式匹配）
    location_ip VARBINARY(16), -- IP 地址（用于启发式匹配）
    ...
);
```

### Redis 缓存（启发式归因）

```
Key: heuristic_attr:{siteID}:{configID}:{IP}
Value: {"visitor_id":"aaaa...","config_id":"1234","ip":"..."}
TTL: 30 分钟（自动过期）
```

## 性能影响

### 启用启发式归因的开销

```
每次无 cookie 请求：
  1. Redis GET: heuristic_attr:{siteID}:{configID}:{IP}  (~1ms)
  2. 如果匹配，复用 visitor_id
  3. 如果不匹配，生成随机 ID 并 SET (~1ms)

总开销: ~2ms
```

### 建议

- **启用** - 如果关心访客去重准确性
- **禁用** - 如果流量极大且不在意少量重复计数

## 测试验证

### 单元测试

```bash
go test ./internal/cache -run TestHeuristicAttribution
```

### 集成测试

```bash
# 模拟无 cookie 访客
curl "http://localhost:8080/matomo.php?
  idsite=1&rec=1
  &action_name=Test
  &url=http://example.com
  # ← 没有 _id 参数
" -H "User-Agent: Mozilla/5.0..." \
  -H "X-Forwarded-For: 192.168.1.100"

# 5 分钟后再次请求（相同 UA 和 IP）
# 应该复用同一个 visitor_id
```

### 查询验证

```sql
-- 查看启发式归因匹配情况
SELECT
    HEX(config_id) as config_id,
    HEX(location_ip) as ip,
    COUNT(DISTINCT idvisitor) as unique_visitors,
    COUNT(*) as total_visits,
    COUNT(*) / COUNT(DISTINCT idvisitor) as reuse_ratio
FROM log_visit
WHERE idsite = 1
GROUP BY config_id, location_ip
HAVING total_visits > 1
ORDER BY reuse_ratio DESC;
```

## 参考资料

- [Matomo FAQ: How does Matomo detect unique visitors?](https://matomo.org/faq/general/faq_21418/)
- [Matomo Cookieless Tracking](https://matomo.org/cookie-consent-banners/)
- [Does Matomo use a fingerprint?](https://matomo.org/faq/general/how-is-the-visitor-config_id-processed/)
- Matomo Source: `core/Tracker/Visit.php::recognizeTheVisitor()`

## 总结

✅ **不是"随机"那么简单！**

完整流程：
1. **优先使用 cookie 中的 visitor_id**（matomo.js 提供）
2. **无 cookie 时，尝试启发式匹配**（config_id + IP，30分钟内）
3. **匹配成功，复用 visitor_id**
4. **匹配失败，才生成新的随机 visitor_id**

这样既能识别无 cookie 的回访，又能保护隐私（24小时轮换 + 有限回溯）。
