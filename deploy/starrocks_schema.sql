-- ============================================================================
-- StarRocks Schema for Matomo Receiver
-- 完全对齐 PHP Matomo 表结构 (matomo_log_* 表)
-- 仅保留 matomo_ 前缀表，主键对齐 MySQL
-- ============================================================================

-- ============================================================================
-- 1. matomo_log_visit - 访问会话表
-- MySQL PRIMARY KEY: idvisit (AUTO_INCREMENT)
-- StarRocks PRIMARY KEY: (idvisit, visit_first_action_time) — 按天分区 + 3 副本
-- ============================================================================
CREATE TABLE IF NOT EXISTS matomo_log_visit (
    -- 主键列必须置于表定义最前（StarRocks 主键表约束）；含分区列 visit_first_action_time
    idvisit BIGINT NOT NULL COMMENT '访问ID (Snowflake生成，对齐MySQL AUTO_INCREMENT)',
    visit_first_action_time DATETIME NOT NULL COMMENT '会话首个动作时间（分区列，建后不可变）',
    idsite INT NOT NULL,
    idvisitor VARCHAR(16) NOT NULL COMMENT 'hex(8字节) - 访客唯一标识',
    visit_last_action_time DATETIME NOT NULL,
    config_id VARCHAR(16) NOT NULL COMMENT 'hex(8字节) - 浏览器指纹哈希',
    location_ip VARCHAR(39) NOT NULL COMMENT 'IP地址文本格式 (IPv4或IPv6)',

    -- 访客标识
    profilable TINYINT COMMENT '可分析标记',
    user_id VARCHAR(200) COMMENT '登录用户ID (uid参数)',

    -- 目标/购买
    visit_goal_buyer TINYINT COMMENT '购买者标记',
    visit_goal_converted TINYINT COMMENT '目标转化标记',

    -- 访客历史
    visitor_returning TINYINT COMMENT '回访标记',
    visitor_seconds_since_first INT COMMENT '距首次访问秒数',
    visitor_seconds_since_order INT COMMENT '距上次订单秒数',
    visitor_count_visits INT NOT NULL COMMENT '访问次数',

    -- Entry/Exit actions
    visit_entry_idaction_name BIGINT COMMENT '入口页面标题的idaction',
    visit_entry_idaction_url BIGINT COMMENT '入口页面URL的idaction',
    visit_exit_idaction_name BIGINT COMMENT '退出页面标题的idaction',
    visit_exit_idaction_url BIGINT COMMENT '退出页面URL的idaction',

    -- 访问统计
    visit_total_actions INT COMMENT '动作总数',
    visit_total_interactions INT COMMENT '交互总数',
    visit_total_searches SMALLINT COMMENT '搜索总数',

    -- 来源 (Referer)
    referer_keyword VARCHAR(255) COMMENT '搜索关键词',
    referer_name VARCHAR(255) COMMENT '来源名称',
    referer_type TINYINT COMMENT '1=直接,2=搜索引擎,3=网站,6=社交,7=广告',
    referer_url VARCHAR(1500) COMMENT '来源URL',

    -- 浏览器/语言
    location_browser_lang VARCHAR(20) COMMENT '浏览器语言',
    config_browser_engine VARCHAR(10) COMMENT '浏览器引擎',
    config_browser_name VARCHAR(40) COMMENT '浏览器名称',
    config_browser_version VARCHAR(20) COMMENT '浏览器版本',

    -- 客户端类型
    config_client_type TINYINT COMMENT '客户端类型',

    -- 设备信息
    config_device_brand VARCHAR(100) COMMENT '设备品牌',
    config_device_model VARCHAR(100) COMMENT '设备型号',
    config_device_type TINYINT COMMENT '0=桌面,1=手机,2=平板',

    -- 操作系统
    config_os CHAR(3) COMMENT 'OS短码',
    config_os_version VARCHAR(100) COMMENT 'OS版本',

    -- 事件/时间
    visit_total_events INT COMMENT '事件总数',
    visitor_localtime VARCHAR(8) COMMENT '访客本地时间 (HH:MM:SS)',
    visitor_seconds_since_last INT COMMENT '距上次访问秒数',

    -- 分辨率/插件
    config_resolution VARCHAR(18) COMMENT '屏幕分辨率',
    config_cookie TINYINT COMMENT 'Cookie支持',
    config_flash TINYINT COMMENT 'Flash支持',
    config_java TINYINT COMMENT 'Java支持',
    config_pdf TINYINT COMMENT 'PDF支持',
    config_quicktime TINYINT COMMENT 'QuickTime支持',
    config_realplayer TINYINT COMMENT 'RealPlayer支持',
    config_silverlight TINYINT COMMENT 'Silverlight支持',
    config_windowsmedia TINYINT COMMENT 'WindowsMedia支持',

    -- AI
    ai_agent_name VARCHAR(40) COMMENT 'AI代理名称',

    -- 访问时长
    visit_total_time INT NOT NULL COMMENT '访问总时长(秒)',

    -- 地理位置
    location_city VARCHAR(255) COMMENT '城市',
    location_country CHAR(3) COMMENT '国家代码',
    location_latitude DECIMAL(9,6) COMMENT '纬度',
    location_longitude DECIMAL(9,6) COMMENT '经度',
    location_region CHAR(3) COMMENT '地区代码',

    -- 最后动作
    last_idlink_va BIGINT COMMENT '最后动作链接ID',

    -- 自定义维度
    custom_dimension_1 VARCHAR(255),
    custom_dimension_2 VARCHAR(255),
    custom_dimension_3 VARCHAR(255),
    custom_dimension_4 VARCHAR(255),
    custom_dimension_5 VARCHAR(255)
)
PRIMARY KEY(idvisit, visit_first_action_time)
PARTITION BY date_trunc('day', visit_first_action_time)
DISTRIBUTED BY HASH(idvisit) BUCKETS 3
PROPERTIES(
    "replication_num" = "3",
    "enable_persistent_index" = "true"
);

-- ============================================================================
-- 2. matomo_log_action - 动作字典表
-- MySQL PRIMARY KEY: idaction (AUTO_INCREMENT)
-- StarRocks PRIMARY KEY: idaction
-- ============================================================================
CREATE TABLE IF NOT EXISTS matomo_log_action (
    idaction BIGINT NOT NULL COMMENT '动作ID (Snowflake生成，对齐MySQL AUTO_INCREMENT)',
    name VARCHAR(4096) COMMENT '动作名称/URL',
    hash INT NOT NULL COMMENT 'name的hash值 (CRC32对齐PHP)',
    type TINYINT COMMENT '1=URL,4=页面标题,10=事件类别,11=事件动作,12=事件名称',
    url_prefix TINYINT COMMENT 'URL前缀类型：0=http://,1=https://'
)
PRIMARY KEY(idaction)
DISTRIBUTED BY HASH(idaction) BUCKETS 10
PROPERTIES(
    "replication_num" = "3",
    "enable_persistent_index" = "true"
);

-- ============================================================================
-- 3. matomo_log_link_visit_action - 访问动作关联表
-- MySQL PRIMARY KEY: idlink_va (AUTO_INCREMENT)
-- StarRocks PRIMARY KEY: (idlink_va, server_time) — 按天分区 + 3 副本
-- ============================================================================
CREATE TABLE IF NOT EXISTS matomo_log_link_visit_action (
    -- 主键列置于最前（StarRocks 主键表约束）；含分区列 server_time
    idlink_va BIGINT NOT NULL COMMENT '动作链接ID (Snowflake生成)',
    server_time DATETIME NOT NULL COMMENT '动作服务器时间（分区列，每 idlink_va 不可变）',
    idsite INT NOT NULL,
    idvisitor VARCHAR(16) NOT NULL COMMENT 'hex(8字节) - 访客ID',
    idvisit BIGINT NOT NULL,

    -- 动作引用
    idaction_url_ref BIGINT COMMENT '来源页面URL的idaction',
    idaction_name_ref BIGINT COMMENT '来源页面标题的idaction',
    custom_float DOUBLE COMMENT '事件值 (e_v)',

    -- 位置
    pageview_position INT COMMENT '此次访问中的第几次页面浏览',

    -- Pageview ID
    idpageview CHAR(6) COMMENT '页面浏览唯一标识 (pv_id)',

    -- 动作
    idaction_name BIGINT COMMENT '页面标题的idaction',
    idaction_url BIGINT COMMENT '当前页面URL的idaction',

    -- 站内搜索
    search_cat VARCHAR(200) COMMENT '搜索分类',
    search_count INT COMMENT '搜索结果数量',

    -- 停留时间
    time_spent_ref_action INT COMMENT '在前一页面停留时间(秒)',

    -- 产品追踪
    idaction_product_cat BIGINT COMMENT '产品分类',
    idaction_product_cat2 BIGINT COMMENT '产品分类2',
    idaction_product_cat3 BIGINT COMMENT '产品分类3',
    idaction_product_cat4 BIGINT COMMENT '产品分类4',
    idaction_product_cat5 BIGINT COMMENT '产品分类5',
    idaction_product_name BIGINT COMMENT '产品名称',
    product_price DOUBLE COMMENT '产品价格',
    idaction_product_sku BIGINT COMMENT '产品SKU',

    -- 事件追踪
    idaction_event_action BIGINT COMMENT '事件动作ID',
    idaction_event_category BIGINT COMMENT '事件类别ID',

    -- 内容追踪
    idaction_content_interaction BIGINT,
    idaction_content_name BIGINT,
    idaction_content_piece BIGINT,
    idaction_content_target BIGINT,

    -- 性能计时 (来自 pf_* 参数)
    time_dom_completion INT COMMENT 'DOM完成时间(ms)',
    time_dom_processing INT COMMENT 'DOM处理时间(ms)',
    time_network INT COMMENT '网络时间(ms)',
    time_on_load INT COMMENT 'onLoad时间(ms)',
    time_server INT COMMENT '服务器响应时间(ms)',
    time_transfer INT COMMENT '传输时间(ms)',

    -- 停留时间 (通过 Partial Update 回填)
    time_spent INT COMMENT '停留时间(秒) - 由下一次动作回填',

    -- 自定义维度
    custom_dimension_1 VARCHAR(255),
    custom_dimension_2 VARCHAR(255),
    custom_dimension_3 VARCHAR(255),
    custom_dimension_4 VARCHAR(255),
    custom_dimension_5 VARCHAR(255)
)
PRIMARY KEY(idlink_va, server_time)
PARTITION BY date_trunc('day', server_time)
DISTRIBUTED BY HASH(idlink_va) BUCKETS 3
PROPERTIES(
    "replication_num" = "3",
    "enable_persistent_index" = "true"
);

-- ============================================================================
-- 4. matomo_log_conversion - 目标转化表
-- MySQL PRIMARY KEY: (idvisit, idgoal, buster)
-- MySQL UNIQUE KEY: (idsite, idorder) -> 由 matomo_log_conversion_unique 表保证
-- StarRocks PRIMARY KEY: (idvisit, idgoal, buster)
-- ============================================================================
CREATE TABLE IF NOT EXISTS matomo_log_conversion (
    idvisit BIGINT NOT NULL,
    idgoal INT NOT NULL COMMENT '目标ID (0=订单,-1=购物车)',
    buster INT NOT NULL COMMENT '同一目标多次转化的序号',

    -- 非主键字段
    idsite INT NOT NULL,
    idvisitor VARCHAR(16) NOT NULL COMMENT 'hex(8字节) - 访客ID',
    server_time DATETIME NOT NULL,

    -- 动作关联
    idaction_url BIGINT COMMENT '转化发生时的URL action ID',
    idlink_va BIGINT COMMENT '关联的log_link_visit_action ID',

    -- 电商
    idorder VARCHAR(100) COMMENT '订单ID',
    items SMALLINT COMMENT '商品数量',
    url VARCHAR(4096) NOT NULL COMMENT '转化URL',
    revenue FLOAT COMMENT '收入',
    revenue_shipping DOUBLE COMMENT '运费',
    revenue_subtotal DOUBLE COMMENT '小计',
    revenue_tax DOUBLE COMMENT '税费',
    revenue_discount DOUBLE COMMENT '折扣',

    -- 归因
    pageviews_before SMALLINT COMMENT '转化前浏览的页面数',

    -- 访客历史
    visitor_returning TINYINT COMMENT '回访标记',
    visitor_seconds_since_first INT COMMENT '距首次访问秒数',
    visitor_seconds_since_order INT COMMENT '距上次订单秒数',
    visitor_count_visits INT NOT NULL COMMENT '访问次数',

    -- 来源
    referer_keyword VARCHAR(255) COMMENT '搜索关键词',
    referer_name VARCHAR(255) COMMENT '来源名称',
    referer_type TINYINT COMMENT '来源类型',

    -- 设备信息
    config_browser_name VARCHAR(40) COMMENT '浏览器名称',
    config_client_type TINYINT COMMENT '客户端类型',
    config_device_brand VARCHAR(100) COMMENT '设备品牌',
    config_device_model VARCHAR(100) COMMENT '设备型号',
    config_device_type TINYINT COMMENT '设备类型',

    -- 地理位置
    location_city VARCHAR(255) COMMENT '城市',
    location_country CHAR(3) COMMENT '国家代码',
    location_latitude DECIMAL(9,6) COMMENT '纬度',
    location_longitude DECIMAL(9,6) COMMENT '经度',
    location_region CHAR(3) COMMENT '地区代码',

    -- 自定义维度
    custom_dimension_1 VARCHAR(255),
    custom_dimension_2 VARCHAR(255),
    custom_dimension_3 VARCHAR(255),
    custom_dimension_4 VARCHAR(255),
    custom_dimension_5 VARCHAR(255)
)
PRIMARY KEY(idvisit, idgoal, buster)
DISTRIBUTED BY HASH(idvisit) BUCKETS 10
PROPERTIES(
    "replication_num" = "3",
    "enable_persistent_index" = "true"
);

-- ============================================================================
-- 4b. matomo_log_conversion_unique - 订单唯一性表
-- 用于实现 MySQL `unique(idsite, idorder)` 约束
-- 由于 StarRocks PRIMARY KEY 表只能有一个主键，无法同时支持两个唯一约束
-- 因此采用双写策略：log_conversion (idvisit,idgoal,buster) + log_conversion_unique (idsite,idorder)
-- 同一订单重复写入 → UPSERT 自动保留最新
-- ============================================================================
CREATE TABLE IF NOT EXISTS matomo_log_conversion_unique (
    idsite INT NOT NULL,
    idorder VARCHAR(100) NOT NULL COMMENT '订单ID（站点内唯一）',

    -- 与 matomo_log_conversion 一致的主键字段
    idvisit BIGINT NOT NULL,
    idgoal INT NOT NULL COMMENT '目标ID (0=订单,-1=购物车)',
    buster INT NOT NULL COMMENT '同一目标多次转化的序号',

    -- 与 matomo_log_conversion 一致的字段
    idvisitor VARCHAR(16) NOT NULL COMMENT 'hex(8字节) - 访客ID',
    server_time DATETIME NOT NULL,

    -- 动作关联
    idaction_url BIGINT COMMENT '转化发生时的URL action ID',
    idlink_va BIGINT COMMENT '关联的log_link_visit_action ID',

    -- 电商
    items SMALLINT COMMENT '商品数量',
    url VARCHAR(4096) NOT NULL COMMENT '转化URL',
    revenue FLOAT COMMENT '收入',
    revenue_shipping DOUBLE COMMENT '运费',
    revenue_subtotal DOUBLE COMMENT '小计',
    revenue_tax DOUBLE COMMENT '税费',
    revenue_discount DOUBLE COMMENT '折扣',

    -- 归因
    pageviews_before SMALLINT COMMENT '转化前浏览的页面数',

    -- 访客历史
    visitor_returning TINYINT COMMENT '回访标记',
    visitor_seconds_since_first INT COMMENT '距首次访问秒数',
    visitor_seconds_since_order INT COMMENT '距上次订单秒数',
    visitor_count_visits INT NOT NULL COMMENT '访问次数',

    -- 来源
    referer_keyword VARCHAR(255) COMMENT '搜索关键词',
    referer_name VARCHAR(255) COMMENT '来源名称',
    referer_type TINYINT COMMENT '来源类型',

    -- 设备信息
    config_browser_name VARCHAR(40) COMMENT '浏览器名称',
    config_client_type TINYINT COMMENT '客户端类型',
    config_device_brand VARCHAR(100) COMMENT '设备品牌',
    config_device_model VARCHAR(100) COMMENT '设备型号',
    config_device_type TINYINT COMMENT '设备类型',

    -- 地理位置
    location_city VARCHAR(255) COMMENT '城市',
    location_country CHAR(3) COMMENT '国家代码',
    location_latitude DECIMAL(9,6) COMMENT '纬度',
    location_longitude DECIMAL(9,6) COMMENT '经度',
    location_region CHAR(3) COMMENT '地区代码',

    -- 自定义维度
    custom_dimension_1 VARCHAR(255),
    custom_dimension_2 VARCHAR(255),
    custom_dimension_3 VARCHAR(255),
    custom_dimension_4 VARCHAR(255),
    custom_dimension_5 VARCHAR(255)
)
PRIMARY KEY(idsite, idorder)
DISTRIBUTED BY HASH(idsite) BUCKETS 10
PROPERTIES(
    "replication_num" = "3",
    "enable_persistent_index" = "true"
);

-- ============================================================================
-- 5. matomo_log_conversion_item - 电商购物车项表
-- MySQL PRIMARY KEY: (idvisit, idorder, idaction_sku)
-- StarRocks PRIMARY KEY: (idvisit, idorder, idaction_sku)
-- ============================================================================
CREATE TABLE IF NOT EXISTS matomo_log_conversion_item (
    idvisit BIGINT NOT NULL,
    idorder VARCHAR(100) NOT NULL COMMENT '订单ID',
    idaction_sku BIGINT NOT NULL COMMENT '商品SKU',

    -- 非主键字段
    idsite INT NOT NULL,
    idvisitor VARCHAR(16) NOT NULL COMMENT 'hex(8字节) - 访客ID',
    server_time DATETIME NOT NULL,

    -- 商品信息 (idaction 引用)
    idaction_name BIGINT NOT NULL COMMENT '商品名称',
    idaction_category BIGINT NOT NULL COMMENT '商品分类',
    idaction_category2 BIGINT NOT NULL COMMENT '商品分类2',
    idaction_category3 BIGINT NOT NULL COMMENT '商品分类3',
    idaction_category4 BIGINT NOT NULL COMMENT '商品分类4',
    idaction_category5 BIGINT NOT NULL COMMENT '商品分类5',

    price DOUBLE NOT NULL COMMENT '商品价格',
    quantity INT NOT NULL COMMENT '数量',
    deleted TINYINT NOT NULL COMMENT '删除标记'
)
PRIMARY KEY(idvisit, idorder, idaction_sku)
DISTRIBUTED BY HASH(idvisit) BUCKETS 10
PROPERTIES(
    "replication_num" = "3",
    "enable_persistent_index" = "true"
);

-- ============================================================================
-- 6. matomo_tracking_failure - 追踪失败记录表
-- MySQL PRIMARY KEY: (idsite, idfailure)
-- StarRocks PRIMARY KEY: (idsite, idfailure)
-- ============================================================================
CREATE TABLE IF NOT EXISTS matomo_tracking_failure (
    idsite BIGINT NOT NULL,
    idfailure SMALLINT NOT NULL,
    date_first_occurred DATETIME NOT NULL,
    request_url VARCHAR(65535) NOT NULL COMMENT 'MEDIUMTEXT -> VARCHAR(65535)'
)
PRIMARY KEY(idsite, idfailure)
DISTRIBUTED BY HASH(idsite) BUCKETS 10
PROPERTIES(
    "replication_num" = "3",
    "enable_persistent_index" = "true"
);

-- ============================================================================
-- 7. 索引 (BITMAP - 仅低基数列)
-- 说明：
--   - StarRocks PRIMARY KEY 表主键列自带排序索引，无需额外创建
--   - BITMAP 索引仅适合低基数列 (idsite, type, referer_type 等)
--   - 高基数列 (idvisitor, hash) 不适合 BITMAP，可用 Bloom Filter
--   - StarRocks BITMAP 不支持复合索引，需分别创建单列索引
--   - StarRocks 不支持 IF NOT EXISTS，重复创建会报错，需先检查
-- ============================================================================

-- matomo_log_visit
CREATE INDEX idx_log_visit_idsite ON matomo_log_visit (idsite) USING BITMAP;
CREATE INDEX idx_log_visit_returning ON matomo_log_visit (visitor_returning) USING BITMAP;
CREATE INDEX idx_log_visit_referer_type ON matomo_log_visit (referer_type) USING BITMAP;
CREATE INDEX idx_log_visit_device_type ON matomo_log_visit (config_device_type) USING BITMAP;

-- matomo_log_action
CREATE INDEX idx_log_action_type ON matomo_log_action (type) USING BITMAP;

-- matomo_log_link_visit_action
CREATE INDEX idx_log_link_idsite ON matomo_log_link_visit_action (idsite) USING BITMAP;

-- matomo_log_conversion
CREATE INDEX idx_log_conversion_idsite ON matomo_log_conversion (idsite) USING BITMAP;
CREATE INDEX idx_log_conversion_idgoal ON matomo_log_conversion (idgoal) USING BITMAP;

-- matomo_log_conversion_unique
CREATE INDEX idx_log_conversion_unique_idsite ON matomo_log_conversion_unique (idsite) USING BITMAP;

-- matomo_log_conversion_item
CREATE INDEX idx_log_item_idsite ON matomo_log_conversion_item (idsite) USING BITMAP;

-- ============================================================================
-- 8. Bloom Filter (高基数列精确匹配)
-- 说明：
--   - Bloom Filter 适合高基数列的等值查询 (WHERE idvisitor = X)
--   - 可快速判断某值"一定不存在"，减少磁盘扫描
--   - 与 BITMAP 互补：BITMAP 用于低基数，Bloom Filter 用于高基数
-- ============================================================================

-- idvisitor: 8字节访客唯一标识，高基数，常用于按访客查询历史访问
ALTER TABLE matomo_log_visit SET ("bloom_filter_columns" = "idvisitor");

-- idvisitor 在 log_link_visit_action 也常用于 JOIN
ALTER TABLE matomo_log_link_visit_action SET ("bloom_filter_columns" = "idvisitor");
