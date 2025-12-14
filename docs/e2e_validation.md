# 端到端验证步骤（Matomo Tracking → StarRocks）

## 前提
- StarRocks 已创建表（见 `deploy/starrocks_schema.sql`）。
- 服务启动，`STARROCKS_DSN` 指向 StarRocks。

## 跟踪请求
```bash
# Pageview
curl "http://localhost:8080/matomo.php?idsite=1&rec=1&url=https://example.com&action_name=Home&_id=abc123abc123abc1"

# Event
curl "http://localhost:8080/matomo.php?idsite=1&rec=1&e_c=Video&e_a=Play&e_n=Intro&e_v=1.5&_id=abc123abc123abc1"

# Bulk
curl -X POST "http://localhost:8080/matomo.php" \
  -H "Content-Type: application/json" \
  -d '{"requests":["?idsite=1&rec=1&url=https://example.com","?idsite=1&rec=1&e_c=Btn&e_a=Click"]}'
```

## 数据校验（StarRocks）
```sql
-- 查看最近的访问动作
SELECT idsite, idvisit, server_time, idaction_url, idaction_name, idaction_event_category, idaction_event_action, custom_float
FROM log_link_visit_action
ORDER BY server_time DESC
LIMIT 10;

-- 查看访问会话
SELECT idsite, idvisit, visitor_returning, visit_total_actions, visit_total_time
FROM log_visit
ORDER BY visit_first_action_time DESC
LIMIT 10;

-- 查看 action 字典
SELECT idaction, name, type, hash
FROM log_action
ORDER BY idaction DESC
LIMIT 10;
```

## 观测
- `curl http://localhost:8080/metrics` 检查批量写入 metrics。
- 日志包含 request-id，可交叉排查。




