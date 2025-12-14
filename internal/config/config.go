package config

import (
	"os"
	"strconv"
	"time"
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	BindAddr               string
	StarRocksDSN           string
	LogVisitTable           string
	LogActionTable          string
	LogLinkTable            string
	LogConversionTable      string
	LogConversionOrderTable string
	LogConversionItemTable  string
	BatchSize              int
	BatchInterval          time.Duration
	BatchQueue             int
	LogLevel               string
	MatomoJSPath           string
	MetricsPath            string
	OTELExporter           string
	Env                    string
	ShutdownTimeout        time.Duration
	FlushTimeout           time.Duration
	ResponseSendImage      bool
	// Redis configuration
	RedisAddr         string
	RedisPassword     string
	RedisDB           int
	// Visit session timeout in seconds (default 1800 = 30 minutes)
	VisitTimeout time.Duration
	// IP processing
	TrustedProxies        string // Comma-separated list of trusted proxy IPs/CIDRs
	EnableIPAnonymization bool
	IPAnonymizeMaskIPv4   int // Number of octets to mask (default 2)
	IPAnonymizeMaskIPv6   int // Number of groups to mask (default 3)
	// URL normalization
	URLExcludeParams string // Comma-separated list of query params to remove
	URLKeepFragment  bool   // Keep URL fragments (default false)
	// Maintenance mode
	MaintenanceMode bool
	// Feature flags for tracker modules
	EnableVisitManager      bool // Enable visit session management
	// ActionManager 已删除: Action 创建和去重现在由 MultiTableSink.collectAllActionsBatch 统一处理
	// 原因: Tracker 的 ActionManager 与 Sink 的批处理 pipeline 职责重叠，导致 actions 只在 Redis 创建但不写数据库
	// 参考: internal/starrocks/multitable.go:collectAllActionsBatch
	EnableAuth              bool // Enable token authentication
	EnableExclusions        bool // Enable IP/UA/Bot exclusion rules
	EnableGoals             bool // Enable goal/conversion tracking
	EnableHeuristicAttr     bool // Enable heuristic visitor attribution (default false)
	// Auth security settings
	RequireAuthForIP   bool          // Require admin auth for cip parameter
	RequireAuthForTime bool          // Require auth for backdating cdt
	BacktrackWindow    time.Duration // Max allowed backtrack without auth (default 4h)
	// Data enrichment
	EnableDeviceDetector bool   // Enable UA/device detection (default true)
	EnableGeoIP          bool   // Enable GeoIP lookup (default false, requires MMDB file)
	GeoIPDBPath          string // Path to GeoLite2-City.mmdb or compatible database
	EnableReferrerParser bool   // Enable referrer classification (default true)

	// Browser fingerprinting
	MatomoSalt string // Global salt for config_id generation (matches PHP Matomo's getSalt())

	// GeoIP Auto-Update
	GeoIPAutoReload  bool   // Enable daily reload of GeoIP database (default true)
	GeoIPReloadHour  int    // Hour of day to reload (0-23, default 3 for 3 AM)
	GeoIPAutoUpdate  bool   // Enable monthly download from MaxMind (default false)
	GeoIPLicenseKey  string // MaxMind license key (required for auto-update)
	GeoIPUpdateDay   int    // Day of month to update (1-28, default 1)
	GeoIPUpdateHour  int    // Hour of day to update (0-23, default 2 for 2 AM)

	// Performance optimization
	// Stream Load (高吞吐量写入)
	StarRocksWriteMode string // write mode: insert | stream_load (default: insert)
	StarRocksFEHTTP    string // FE HTTP 地址，如 "fe-host:8030" (Stream Load 模式需要)
	StreamLoadTimeout  time.Duration

	// Stream Load 最佳实践配置 (基于 StarRocks 官方文档)
	StreamLoadCompression     bool    // 启用 GZIP 压缩 (减少 60-80% 带宽)
	StreamLoadMaxFilterRatio  float64 // 最大容错率 0-1 (默认 0，严格模式)
	StreamLoadStrictMode      bool    // 严格模式 (默认 true)
	StreamLoadMaxRetries      int     // 最大重试次数 (默认 3)
	StreamLoadRetryBackoffMs  int     // 重试退避时间 (毫秒，默认 1000)

	// Merge Commit (StarRocks v3.4+) - 合并多个并发请求到单个事务
	// 适用于高并发写入场景，显著减少事务开销
	StreamLoadMergeCommit         bool // 启用 Merge Commit
	StreamLoadMergeCommitAsync    bool // 异步模式 (true=立即返回，false=等待提交)
	StreamLoadMergeCommitInterval int  // 合并窗口大小 (毫秒，推荐 5000-60000)
	StreamLoadMergeCommitParallel int  // 导入并行度 (受 BE 节点数限制)

	// Parallel Batcher (多 Worker 并行处理)
	EnableParallelBatcher bool // 启用多 Worker Batcher (default false)
	BatcherWorkerCount    int  // Worker 数量，0 表示使用 CPU 核心数

	// Redis Pipeline (批量 Redis 操作)
	EnableRedisPipeline bool // 启用 Redis Pipeline 批量操作 (default true)

	// Snowflake ID 生成
	MachineID int64 // Snowflake 机器 ID (0-1023), 0 = 自动从主机名派生
}

// Load reads configuration from environment variables with sensible defaults.
func Load() Config {
	return Config{
		BindAddr:               getEnv("BIND_ADDR", ":8080"),
		StarRocksDSN:           os.Getenv("STARROCKS_DSN"),
		LogVisitTable:           getEnv("LOG_VISIT_TABLE", "matomo_log_visit"),
		LogActionTable:          getEnv("LOG_ACTION_TABLE", "matomo_log_action"),
		LogLinkTable:            getEnv("LOG_LINK_VISIT_ACTION_TABLE", "matomo_log_link_visit_action"),
		LogConversionTable:      getEnv("LOG_CONVERSION_TABLE", "matomo_log_conversion"),
		LogConversionOrderTable: getEnv("LOG_CONVERSION_ORDER_TABLE", "matomo_log_conversion_unique"),
		LogConversionItemTable:  getEnv("LOG_CONVERSION_ITEM_TABLE", "matomo_log_conversion_item"),
		BatchSize:              getEnvInt("BATCH_SIZE", 200),
		BatchInterval:          getEnvDurationMs("BATCH_INTERVAL_MS", 3000),
		BatchQueue:             getEnvInt("BATCH_QUEUE", 5000),
		LogLevel:               getEnv("LOG_LEVEL", "info"),
		MatomoJSPath:           getEnv("MATOMO_JS_PATH", "./.tmp/matomo/matomo.js"),
		MetricsPath:            getEnv("METRICS_PATH", "/metrics"),
		OTELExporter:           os.Getenv("OTEL_EXPORTER_ENDPOINT"),
		Env:                    getEnv("APP_ENV", "dev"),
		ShutdownTimeout:        getEnvDurationMs("SHUTDOWN_TIMEOUT_MS", 5000),
		FlushTimeout:           getEnvDurationMs("FLUSH_TIMEOUT_MS", 3000),
		ResponseSendImage:      getEnvBool("SEND_IMAGE_DEFAULT", false),
		// Redis
		RedisAddr:         getEnv("REDIS_ADDR", "localhost:6379"),
		RedisPassword:     os.Getenv("REDIS_PASSWORD"),
		RedisDB:      getEnvInt("REDIS_DB", 0),
		VisitTimeout: getEnvDurationSec("VISIT_TIMEOUT", 1800),
		// IP processing
		TrustedProxies:        os.Getenv("TRUSTED_PROXIES"),
		EnableIPAnonymization: getEnvBool("ENABLE_IP_ANONYMIZATION", false),
		IPAnonymizeMaskIPv4:   getEnvInt("IP_ANONYMIZE_MASK_IPV4", 2),
		IPAnonymizeMaskIPv6:   getEnvInt("IP_ANONYMIZE_MASK_IPV6", 3),
		// URL normalization
		URLExcludeParams: os.Getenv("URL_EXCLUDE_PARAMS"),
		URLKeepFragment:  getEnvBool("URL_KEEP_FRAGMENT", false),
		// Maintenance mode
		MaintenanceMode: getEnvBool("MAINTENANCE_MODE", false),
		// Feature flags for tracker modules
		// Core features - enabled by default
		EnableVisitManager:      getEnvBool("ENABLE_VISIT_MANAGER", true),
		// EnableActionManager 已删除: Action 管理统一由 MultiTableSink 的批处理 pipeline 负责
		EnableExclusions:        getEnvBool("ENABLE_EXCLUSIONS", true),
		EnableGoals:             getEnvBool("ENABLE_GOALS", true),
		EnableHeuristicAttr:     getEnvBool("ENABLE_HEURISTIC_ATTR", true),
		// Optional features - user-controlled
		EnableAuth:              getEnvBool("ENABLE_AUTH", false),
		// Auth security settings (default true for security)
		RequireAuthForIP:   getEnvBool("REQUIRE_AUTH_FOR_IP", true),
		RequireAuthForTime: getEnvBool("REQUIRE_AUTH_FOR_TIME", true),
		BacktrackWindow:    getEnvDurationHour("BACKTRACK_WINDOW_HOURS", 4),
		// Data enrichment
		EnableDeviceDetector: getEnvBool("ENABLE_DEVICE_DETECTOR", true),
		EnableGeoIP:          getEnvBool("ENABLE_GEOIP", false),
		GeoIPDBPath:          os.Getenv("GEOIP_DB_PATH"),
		EnableReferrerParser: getEnvBool("ENABLE_REFERRER_PARSER", true),

		// Browser fingerprinting
		MatomoSalt: getEnv("MATOMO_SALT", ""),

		// GeoIP Auto-Update
		GeoIPAutoReload: getEnvBool("GEOIP_AUTO_RELOAD", true),
		GeoIPReloadHour: getEnvInt("GEOIP_RELOAD_HOUR", 3),
		GeoIPAutoUpdate: getEnvBool("GEOIP_AUTO_UPDATE", false),
		GeoIPLicenseKey: os.Getenv("GEOIP_LICENSE_KEY"),
		GeoIPUpdateDay:  getEnvInt("GEOIP_UPDATE_DAY", 1),
		GeoIPUpdateHour: getEnvInt("GEOIP_UPDATE_HOUR", 2),

		// Performance optimization
		StarRocksWriteMode:    getEnv("STARROCKS_WRITE_MODE", "insert"), // insert | stream_load
		StarRocksFEHTTP:       os.Getenv("STARROCKS_FE_HTTP"),           // 如 "fe-host:8030"
		StreamLoadTimeout:     getEnvDurationMs("STREAM_LOAD_TIMEOUT_MS", 30000),

		// Stream Load 最佳实践
		StreamLoadCompression:     getEnvBool("STREAM_LOAD_COMPRESSION", false),
		StreamLoadMaxFilterRatio:  getEnvFloat("STREAM_LOAD_MAX_FILTER_RATIO", 0),
		StreamLoadStrictMode:      getEnvBool("STREAM_LOAD_STRICT_MODE", true),
		StreamLoadMaxRetries:      getEnvInt("STREAM_LOAD_MAX_RETRIES", 3),
		StreamLoadRetryBackoffMs:  getEnvInt("STREAM_LOAD_RETRY_BACKOFF_MS", 1000),

		// Merge Commit (StarRocks v3.4+)
		StreamLoadMergeCommit:         getEnvBool("STREAM_LOAD_MERGE_COMMIT", false),
		StreamLoadMergeCommitAsync:    getEnvBool("STREAM_LOAD_MERGE_COMMIT_ASYNC", false),
		StreamLoadMergeCommitInterval: getEnvInt("STREAM_LOAD_MERGE_COMMIT_INTERVAL_MS", 5000),
		StreamLoadMergeCommitParallel: getEnvInt("STREAM_LOAD_MERGE_COMMIT_PARALLEL", 2),

		EnableParallelBatcher: getEnvBool("ENABLE_PARALLEL_BATCHER", false),
		BatcherWorkerCount:    getEnvInt("BATCHER_WORKER_COUNT", 0), // 0 = CPU 核心数
		EnableRedisPipeline:   getEnvBool("ENABLE_REDIS_PIPELINE", true),

		MachineID: int64(getEnvInt("MACHINE_ID", 0)), // 0 = 自动从主机名派生
	}
}

func getEnvFloat(key string, def float64) float64 {
	if v := os.Getenv(key); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return def
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getEnvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func getEnvDurationMs(key string, def int) time.Duration {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(n) * time.Millisecond
		}
	}
	return time.Duration(def) * time.Millisecond
}

func getEnvBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if parsed, err := strconv.ParseBool(v); err == nil {
			return parsed
		}
	}
	return def
}

func getEnvDurationSec(key string, def int) time.Duration {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(n) * time.Second
		}
	}
	return time.Duration(def) * time.Second
}

func getEnvDurationHour(key string, def int) time.Duration {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(n) * time.Hour
		}
	}
	return time.Duration(def) * time.Hour
}
