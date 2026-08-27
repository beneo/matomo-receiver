-- Matomo receiver unsigned identity migration for StarRocks 3.4.5.
--
-- IMPORTANT: execute one phase at a time. Do not pipe this whole file into a
-- client. Capture every query result in the release record. The old receiver
-- remains compatible with BIGINT, so Phase 1 can finish before the image
-- cutover. Phase 2 requires receiver admission to be stopped.

-- --------------------------------------------------------------------------
-- Phase 0: read-only preflight.
-- --------------------------------------------------------------------------
SELECT COUNT(*) AS action_rows,
       SUM(hash < 0) AS legacy_signed_action_rows,
       MIN(hash) AS min_hash,
       MAX(hash) AS max_hash
FROM matomo_log_action;

SELECT COUNT(*) AS conversion_rows,
       SUM(buster < 0) AS negative_busters
FROM matomo_log_conversion;

SELECT COUNT(*) AS conversion_unique_rows,
       SUM(buster < 0) AS negative_busters
FROM matomo_log_conversion_unique;

-- --------------------------------------------------------------------------
-- Phase 1: online widening. Execute both ALTER statements, then wait until
-- both SHOW jobs are FINISHED. Do not rewrite legacy negative action hashes;
-- the receiver queries both signed and unsigned CRC32 representations.
-- --------------------------------------------------------------------------
ALTER TABLE matomo_log_action
MODIFY COLUMN hash BIGINT NOT NULL;

ALTER TABLE matomo_log_conversion_unique
MODIFY COLUMN buster BIGINT NOT NULL;

SHOW ALTER TABLE COLUMN
WHERE TableName = 'matomo_log_action'
ORDER BY CreateTime DESC
LIMIT 1;

SHOW ALTER TABLE COLUMN
WHERE TableName = 'matomo_log_conversion_unique'
ORDER BY CreateTime DESC
LIMIT 1;

-- --------------------------------------------------------------------------
-- Phase 2: stop receiver admission before this phase. The PRIMARY KEY column
-- matomo_log_conversion.buster cannot be modified in place on StarRocks
-- 3.4.5, so build a compatible shadow table and copy all rows.
--
-- CREATE intentionally has no IF NOT EXISTS. A pre-existing shadow table is
-- an unresolved prior migration and must be inspected instead of overwritten.
-- --------------------------------------------------------------------------
CREATE TABLE matomo_log_conversion_buster_bigint_20260827 (
    idvisit BIGINT NOT NULL,
    idgoal INT NOT NULL COMMENT '目标ID (0=订单,-1=购物车)',
    buster BIGINT NOT NULL COMMENT 'PHP 无符号 32 位哈希或同一目标多次转化的序号',
    idsite INT NOT NULL,
    idvisitor VARCHAR(16) NOT NULL COMMENT 'hex(8字节) - 访客ID',
    server_time DATETIME NOT NULL,
    idaction_url BIGINT COMMENT '转化发生时的URL action ID',
    idlink_va BIGINT COMMENT '关联的log_link_visit_action ID',
    idorder VARCHAR(100) COMMENT '订单ID',
    items SMALLINT COMMENT '商品数量',
    url VARCHAR(4096) NOT NULL COMMENT '转化URL',
    revenue FLOAT COMMENT '收入',
    revenue_shipping DOUBLE COMMENT '运费',
    revenue_subtotal DOUBLE COMMENT '小计',
    revenue_tax DOUBLE COMMENT '税费',
    revenue_discount DOUBLE COMMENT '折扣',
    pageviews_before SMALLINT COMMENT '转化前浏览的页面数',
    visitor_returning TINYINT COMMENT '回访标记',
    visitor_seconds_since_first INT COMMENT '距首次访问秒数',
    visitor_seconds_since_order INT COMMENT '距上次订单秒数',
    visitor_count_visits INT NOT NULL COMMENT '访问次数',
    referer_keyword VARCHAR(255) COMMENT '搜索关键词',
    referer_name VARCHAR(255) COMMENT '来源名称',
    referer_type TINYINT COMMENT '来源类型',
    config_browser_name VARCHAR(40) COMMENT '浏览器名称',
    config_client_type TINYINT COMMENT '客户端类型',
    config_device_brand VARCHAR(100) COMMENT '设备品牌',
    config_device_model VARCHAR(100) COMMENT '设备型号',
    config_device_type TINYINT COMMENT '设备类型',
    location_city VARCHAR(255) COMMENT '城市',
    location_country CHAR(3) COMMENT '国家代码',
    location_latitude DECIMAL(9,6) COMMENT '纬度',
    location_longitude DECIMAL(9,6) COMMENT '经度',
    location_region CHAR(3) COMMENT '地区代码',
    custom_dimension_1 VARCHAR(255),
    custom_dimension_2 VARCHAR(255),
    custom_dimension_3 VARCHAR(255),
    custom_dimension_4 VARCHAR(255),
    custom_dimension_5 VARCHAR(255),
    INDEX idx_log_conversion_idsite (idsite) USING BITMAP,
    INDEX idx_log_conversion_idgoal (idgoal) USING BITMAP
)
PRIMARY KEY(idvisit, idgoal, buster)
DISTRIBUTED BY HASH(idvisit) BUCKETS 10
PROPERTIES(
    "replication_num" = "3",
    "enable_persistent_index" = "true"
);

INSERT INTO matomo_log_conversion_buster_bigint_20260827
SELECT * FROM matomo_log_conversion;

-- These two counts must be equal before SWAP.
SELECT COUNT(*) AS current_rows FROM matomo_log_conversion;
SELECT COUNT(*) AS shadow_rows FROM matomo_log_conversion_buster_bigint_20260827;

ALTER TABLE matomo_log_conversion
SWAP WITH matomo_log_conversion_buster_bigint_20260827;

-- --------------------------------------------------------------------------
-- Phase 3: post-migration read-only checks. Keep the shadow table: after SWAP
-- it contains the old INT schema and is the immediate rollback target.
-- --------------------------------------------------------------------------
SELECT TABLE_NAME, COLUMN_NAME, DATA_TYPE, COLUMN_KEY
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = DATABASE()
  AND TABLE_NAME IN (
      'matomo_log_action',
      'matomo_log_conversion',
      'matomo_log_conversion_unique'
  )
  AND COLUMN_NAME IN ('hash', 'buster')
ORDER BY TABLE_NAME, COLUMN_NAME;

SELECT COUNT(*) AS migrated_rows FROM matomo_log_conversion;
SELECT COUNT(*) AS rollback_rows FROM matomo_log_conversion_buster_bigint_20260827;

-- Rollback, only while the receiver is stopped:
-- ALTER TABLE matomo_log_conversion
-- SWAP WITH matomo_log_conversion_buster_bigint_20260827;
