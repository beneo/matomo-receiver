# Matomo PHP 侧适配（稳定 release + StarRocks）

## 选择 Matomo 分支
- 使用官方稳定 release（如最新 LTS tag），避免 dev 分支。
- 保持后台 UI/权限体系不变，只调整数据源。

## 数据库连接
- StarRocks 通过 MySQL 协议直连；在 Matomo 配置中替换原 MySQL DSN：
  - host: `starrocks-fe`
  - port: `9030`（MySQL 端口）
  - user/pass: 只读账号（建议限制库/表权限）
- 建议为 Matomo 使用专用数据库/schema，对应 `deploy/starrocks_schema.sql` 中的表。

## 兼容性与查询注意
- 避免使用不被 StarRocks 支持的 MySQL 方言特性（如部分函数/存储过程）。
- 报表查询可通过物化视图/聚合表提升性能（已提供 MV 示例：`mv_matomo_daily_visits`）。
- 若 Matomo 插件自定义 SQL，需检查是否使用了不兼容的函数；必要时改为等价的 StarRocks 支持函数。

## 写入与迁移
- Go/Hertz 接收层负责写入 StarRocks。
- Matomo PHP 侧只读 StarRocks，保持表结构一致即可，无需迁移脚本。

## 表结构与主键设计（完全对齐 matomo_ 前缀）

### 表清单
| 表名 | MySQL 主键 | StarRocks 主键 | 说明 |
|------|-----------|----------------|------|
| `matomo_log_visit` | `idvisit` | `idvisit` | 访问会话 |
| `matomo_log_action` | `idaction` | `idaction` | 动作字典 |
| `matomo_log_link_visit_action` | `idlink_va` | `idlink_va` | 访问动作关联 |
| `matomo_log_conversion` | `(idvisit, idgoal, buster)` | `(idvisit, idgoal, buster)` | 目标转化 |
| `matomo_log_conversion_item` | `(idvisit, idorder, idaction_sku)` | `(idvisit, idorder, idaction_sku)` | 电商购物车项 |
| `matomo_tracking_failure` | `(idsite, idfailure)` | `(idsite, idfailure)` | 追踪失败记录 |
| `matomo_log_conversion_unique` | - | `(idsite, idorder)` | 订单唯一性表（双写，ETL去重） |

### 主键模型
- StarRocks 采用 **PRIMARY KEY** 表模型，天然支持 UPSERT（同主键重复 INSERT 自动变 UPDATE）。
- 主键列完全对齐 MySQL 原始定义，确保语义一致。

### 分区列（StarRocks 扩展）
分区列为 StarRocks 专用字段，**不在主键中**，需由写入端从时间字段派生（格式 `YYYY-MM-DD`）：
- `visit_date` ← `visit_first_action_time` 的日期
- `action_date` ← `server_time` 的日期
- `conversion_date` ← `server_time` 的日期
- `item_date` ← `server_time` 的日期

## 订单唯一性（idsite, idorder）

### 问题
MySQL `matomo_log_conversion` 有 `unique(idsite, idorder)` 约束，但 StarRocks 单表只能有一组键列。

### 解决方案：双写 + ETL 去重
1. **双写**：同时写入 `matomo_log_conversion` 和 `matomo_log_conversion_unique`，无锁、高吞吐。
2. **ETL 去重**：查询/归档时按 `(idsite, idorder)` + `server_time` 取最新记录。

### 写入流程（无锁）
```
1. 写入 matomo_log_conversion（PK: idvisit,idgoal,buster → UPSERT）
2. 写入 matomo_log_conversion_unique（PK: idsite,idorder → UPSERT，自动保留最新）
```

### ETL/查询
```sql
-- 订单维度报表：直接查 order 表（每个订单只有一条最新记录）
SELECT idsite, idorder, revenue, server_time
FROM matomo_log_conversion_unique;

-- 如需关联主表其他维度：
SELECT c.*
FROM matomo_log_conversion c
INNER JOIN matomo_log_conversion_unique o
  ON c.idsite = o.idsite 
  AND c.idorder = o.idorder 
  AND c.idvisit = o.idvisit
  AND c.idgoal = o.idgoal
  AND c.buster = o.buster
WHERE c.idorder IS NOT NULL;
```

## 安全与权限
- 使用只读账号连接 StarRocks（PHP 侧）。
- DSN 通过环境/配置文件注入，避免写死内网地址与凭据。

## 回滚策略
- 保留原 MySQL 连接配置，切换失败时可回退到旧库。
