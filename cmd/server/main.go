package main

import (
	"context"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/middlewares/server/recovery"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/hertz-contrib/obs-opentelemetry/provider"
	hertztracing "github.com/hertz-contrib/obs-opentelemetry/tracing"
	zaplog "github.com/hertz-contrib/logger/zap"
	"github.com/hertz-contrib/requestid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/config"
	"github.com/beneo/matomo-receiver/internal/handler"
	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/beneo/matomo-receiver/internal/starrocks"
	"github.com/beneo/matomo-receiver/internal/tracker"
)

// Version 通过 -ldflags 在构建时注入
var Version = "dev"

func init() {
	// 设置时区为 Asia/Shanghai，确保 time.Now() 和 time.Local 使用北京时间
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		// 如果加载失败，使用固定偏移量 UTC+8
		loc = time.FixedZone("CST", 8*3600)
	}
	time.Local = loc
}

func main() {
	cfg := config.Load()
	setupLogger(cfg.LogLevel)
	obs.InitMetrics()

	// 初始化 Snowflake ID 生成器
	if err := idgen.Initialize(cfg.MachineID); err != nil {
		hlog.Fatalf("初始化 Snowflake ID 生成器失败: %v", err)
	}
	hlog.Infof("Snowflake ID 生成器初始化完成，机器 ID: %d", cfg.MachineID)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 初始化 OpenTelemetry Provider (统一管理 tracing)
	if cfg.OTELExporter != "" {
		p := provider.NewOpenTelemetryProvider(
			provider.WithServiceName("matomo-receiver"),
			provider.WithExportEndpoint(cfg.OTELExporter),
			provider.WithInsecure(),
		)
		defer p.Shutdown(ctx) // nolint:errcheck
		hlog.Infof("OpenTelemetry tracing enabled, exporter: %s", cfg.OTELExporter)
	}

	// Initialize Redis
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{
		Addr:     cfg.RedisAddr,
		Password: cfg.RedisPassword,
		DB:       cfg.RedisDB,
	})
	if err != nil {
		hlog.Fatalf("connect redis failed: %v", err)
	}
	defer redisClient.Close() // nolint:errcheck
	hlog.Infof("connected to redis at %s", cfg.RedisAddr)

	// Initialize visitor profile store for cross-session visitor tracking
	visitorProfileStore := cache.NewVisitorProfileStore(redisClient)

	// Initialize visit state store and action cache
	visitStore := cache.NewVisitStateStore(redisClient, cfg.VisitTimeout, visitorProfileStore)
	actionCache := cache.NewActionCache(redisClient, 0) // use default TTL

	srClient, err := starrocks.New(ctx, cfg.StarRocksDSN)
	if err != nil {
		hlog.Fatalf("connect starrocks failed: %v", err)
	}
	defer srClient.Close() // nolint:errcheck

	// 使用多表模式 (PHP Matomo 兼容)
	// log_conversion, log_conversion_unique 和 log_conversion_item 使用 PRIMARY KEY 支持自动 UPSERT
	sink := starrocks.NewMultiTableSinkWithConversions(
		srClient,
		cfg.LogVisitTable,
		cfg.LogActionTable,
		cfg.LogLinkTable,
		cfg.LogConversionTable,
		cfg.LogConversionOrderTable,
		cfg.LogConversionItemTable,
		visitStore,
		actionCache,
		visitorProfileStore,
	)
	sink.SetMatomoSalt(cfg.MatomoSalt)
	hlog.Infof("using multi-table mode (log_visit, log_action, log_link_visit_action, log_conversion, log_conversion_unique)")

	batcher := ingest.NewBatcher(sink, cfg.BatchSize, cfg.BatchInterval, cfg.BatchQueue, cfg.FlushTimeout)
	batcher.Start()
	defer batcher.Close()

	// 创建带 tracing 支持的 Hertz server
	tracer, tracerCfg := hertztracing.NewServerTracer()
	h := server.New(
		server.WithHostPorts(cfg.BindAddr),
		server.WithMaxRequestBodySize(2<<20),
		tracer, // 添加 tracer 选项
	)

	// 配置 Hertz ClientIP 函数以正确处理代理链
	// 只有当 RemoteAddr 落在 TrustedCIDRs 内时，才信任 X-Forwarded-For / X-Real-IP
	if trustedCIDRs := parseTrustedCIDRs(cfg.TrustedProxies); len(trustedCIDRs) > 0 {
		opts := app.ClientIPOptions{
			RemoteIPHeaders: []string{"X-Forwarded-For", "X-Real-IP"},
			TrustedCIDRs:    trustedCIDRs,
		}
		h.SetClientIPFunc(app.ClientIPWithOption(opts))
		hlog.Infof("Hertz ClientIP configured with trusted proxies: %s", cfg.TrustedProxies)
	} else {
		hlog.Info("No trusted proxies configured, using RemoteAddr directly")
	}

	h.Use(recovery.Recovery())
	h.Use(hertztracing.ServerMiddleware(tracerCfg)) // 自动 HTTP tracing
	h.Use(requestid.New())
	h.Use(loggingMiddleware())

	healthHandler := func(ctx context.Context, c *app.RequestContext) {
		now := time.Now()
		c.JSON(200, map[string]interface{}{
			"status":   "ok",
			"version":  Version,
			"time":     now.Format("2006-01-02 15:04:05"),
			"timezone": now.Location().String(),
		})
	}
	h.GET("/health", healthHandler)
	// /healthz 别名：兼容 deploy 文档与既有外部监控探针（改名 /health 前的老路径）
	h.GET("/healthz", healthHandler)

	h.StaticFile("/matomo.js", cfg.MatomoJSPath)
	h.GET(cfg.MetricsPath, obs.MetricsHandler())

	// Initialize tracker with all modules based on feature flags
	// 6 Core Modules Assembly (per Matomo PHP architecture):
	//
	// Module               | Purpose                                   | Feature Flag
	// --------------------|-------------------------------------------|----------------------
	// VisitManager        | Visitor session management (new/returning, visitor_count_visits) | ENABLE_VISIT_MANAGER
	// ActionManager       | [已删除] Action 管理由 Sink 层统一处理 (MultiTableSink.collectAllActionsBatch)
	// Authenticator       | Token validation (verify token_auth)                              | ENABLE_AUTH
	// ExclusionChecker    | Exclusion rules (IP blacklist, Bot detection)                    | ENABLE_EXCLUSIONS
	// GoalManager         | Goal conversion (auto-match url/title to generate conversions)    | ENABLE_GOALS
	// SiteCache           | Site configuration caching (matomo_site table)                   | Shared by multiple modules
	//
	// Default: All modules are no-op (empty implementation), activated by environment variables
	// Security validations (cip/cdt protection) always active regardless of ENABLE_AUTH flag
	trackerCfg := tracker.Config{
		Batcher:          batcher,
		DefaultSendImage: cfg.ResponseSendImage,
		MaintenanceMode:  cfg.MaintenanceMode,
		BacktrackWindow:  cfg.BacktrackWindow,
		// Security settings
		RequireAuthForIP:   cfg.RequireAuthForIP,
		RequireAuthForTime: cfg.RequireAuthForTime,
		// Feature flags
		EnableExclusions:    cfg.EnableExclusions,
		EnableVisitManager:  cfg.EnableVisitManager,
		// EnableActionManager 已删除: Action 管理由 Sink 负责
		EnableAuth:          cfg.EnableAuth,
		EnableGoals:         cfg.EnableGoals,
		// IP processing config
		IPConfig: &tracker.IPConfig{
			TrustedProxies:      tracker.ParseTrustedProxies(cfg.TrustedProxies),
			EnableAnonymization: cfg.EnableIPAnonymization,
			AnonymizeMaskIPv4:   cfg.IPAnonymizeMaskIPv4,
			AnonymizeMaskIPv6:   cfg.IPAnonymizeMaskIPv6,
		},
		// URL normalization config
		URLConfig: &tracker.URLConfig{
			ExcludeParams: tracker.ParseExcludeParams(cfg.URLExcludeParams),
			KeepFragment:  cfg.URLKeepFragment,
		},
	}

	// Wire up real implementations when enabled
	var siteCacheImpl tracker.SiteCache
	if cfg.EnableExclusions || cfg.EnableVisitManager || cfg.EnableGoals {
		// Site cache is required by multiple modules
		siteCacheStore := cache.NewSiteCacheStore(redisClient, 5*time.Minute)
		siteCacheImpl = tracker.NewSiteCache(siteCacheStore)
		trackerCfg.SiteCache = siteCacheImpl
		hlog.Info("enabled site cache")
	}

	if cfg.EnableExclusions {
		trackerCfg.ExclusionChecker = tracker.NewExclusionChecker()
		hlog.Info("enabled exclusion checking")
	}

	if cfg.EnableVisitManager {
		visitorCountStore := cache.NewVisitorCountStore(redisClient, 0) // 0 = default TTL
		var heuristicAttrStore *cache.HeuristicAttributionStore
		if cfg.EnableHeuristicAttr {
			heuristicAttrStore = cache.NewHeuristicAttributionStore(redisClient, 30*time.Minute)
			hlog.Info("enabled heuristic visitor attribution")
		}
		trackerCfg.VisitManager = tracker.NewVisitManager(tracker.VisitConfig{
			VisitStateStore:       visitStore,
			VisitorCountStore:     visitorCountStore,
			HeuristicAttrStore:    heuristicAttrStore,
			VisitTimeout:          cfg.VisitTimeout,
			EnableHeuristicAttr:   cfg.EnableHeuristicAttr,
			MatomoSalt:            cfg.MatomoSalt,
		})
		hlog.Info("enabled visit management")
	}

	// ActionManager 已从 Tracker 删除
	// Action 管理现在由 Sink 层的 MultiTableSink.collectAllActionsBatch 统一处理
	// 优势: 批处理优化 (N*M → 3 次 Redis), 职责清晰, 数据一致性

	if cfg.EnableAuth {
		tokenCache := cache.NewTokenAuthCache(redisClient, 10*time.Minute)
		trackerCfg.Authenticator = tracker.NewAuthenticator(tracker.AuthConfig{
			TokenCache:     tokenCache,
			AllowAnonymous: true, // Allow requests without token for backward compat
		})
		hlog.Info("enabled token authentication")
	}

	if cfg.EnableGoals && siteCacheImpl != nil {
		// GoalManager needs site cache to load goal configurations
		trackerCfg.GoalManager = tracker.NewGoalManager(tracker.GoalManagerConfig{
			SiteCache: siteCacheImpl,
		})
		hlog.Info("enabled goal tracking")
	}

	// Data enrichment components
	if cfg.EnableDeviceDetector {
		deviceDetector, err := tracker.NewDeviceDetector("")
		if err != nil {
			hlog.Warnf("failed to init device detector: %v (disabled)", err)
		} else {
			trackerCfg.DeviceDetector = deviceDetector
			hlog.Info("enabled device detector")
		}
	}

	var geoIPUpdater *tracker.GeoIPUpdater
	if cfg.EnableGeoIP && cfg.GeoIPDBPath != "" {
		geoIP, err := tracker.NewGeoIPLookup(cfg.GeoIPDBPath)
		if err != nil {
			hlog.Warnf("failed to init GeoIP: %v (disabled)", err)
		} else {
			trackerCfg.GeoIPLookup = geoIP
			defer geoIP.Close() // nolint:errcheck
			hlog.Infof("enabled GeoIP with database: %s", cfg.GeoIPDBPath)

			// Initialize GeoIP auto-updater if GeoIP is enabled
			if reloadable, ok := geoIP.(tracker.ReloadableGeoIPLookup); ok {
				geoIPUpdater = tracker.NewGeoIPUpdater(tracker.GeoIPUpdaterConfig{
					EnableAutoReload: cfg.GeoIPAutoReload,
					ReloadHour:       cfg.GeoIPReloadHour,
					EnableAutoUpdate: cfg.GeoIPAutoUpdate,
					LicenseKey:       cfg.GeoIPLicenseKey,
					UpdateDay:        cfg.GeoIPUpdateDay,
					UpdateHour:       cfg.GeoIPUpdateHour,
					DBPath:           cfg.GeoIPDBPath,
				}, reloadable)
				geoIPUpdater.Start()
				defer geoIPUpdater.Stop()
			}
		}
	}

	if cfg.EnableReferrerParser {
		referrerParser, err := tracker.NewReferrerParser()
		if err != nil {
			hlog.Warnf("failed to init referrer parser: %v (disabled)", err)
		} else {
			trackerCfg.ReferrerParser = referrerParser
			hlog.Info("enabled referrer parser")
		}
	}

	t := tracker.New(trackerCfg)
	adapter := handler.NewTrackerAdapter(t)
	h.GET("/matomo.php", adapter.Handle)
	h.POST("/matomo.php", adapter.Handle)
	h.OPTIONS("/matomo.php", adapter.Handle) // CORS preflight

	go func() {
		h.Spin()
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := h.Shutdown(shutdownCtx); err != nil {
		hlog.Errorf("shutdown failed: %v", err)
	}
	time.Sleep(100 * time.Millisecond) // allow pending logs to flush
}

func setupLogger(level string) {
	// 配置 JSON 编码器 (结构化日志)
	encoderConfig := zapcore.EncoderConfig{
		TimeKey:        "ts",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}

	// 创建 JSON 格式 logger，添加 caller 信息
	logger := zaplog.NewLogger(
		zaplog.WithCoreEnc(zapcore.NewJSONEncoder(encoderConfig)),
		zaplog.WithCoreWs(zapcore.AddSync(os.Stdout)),
		zaplog.WithCoreLevel(zap.NewAtomicLevelAt(getZapLevel(level))),
		zaplog.WithZapOptions(zap.AddCaller(), zap.AddCallerSkip(3)),
	)
	hlog.SetLogger(logger)
	hlog.SetLevel(getHlogLevel(level))
}

func getZapLevel(level string) zapcore.Level {
	switch level {
	case "debug":
		return zapcore.DebugLevel
	case "info":
		return zapcore.InfoLevel
	case "warn":
		return zapcore.WarnLevel
	case "error":
		return zapcore.ErrorLevel
	default:
		return zapcore.InfoLevel
	}
}

func getHlogLevel(level string) hlog.Level {
	switch level {
	case "debug":
		return hlog.LevelDebug
	case "info":
		return hlog.LevelInfo
	case "warn":
		return hlog.LevelWarn
	case "error":
		return hlog.LevelError
	default:
		return hlog.LevelInfo
	}
}

func loggingMiddleware() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		start := time.Now()
		c.Next(ctx)
		rid := requestid.Get(c)
		// 使用 CtxInfof 自动关联 trace ID
		hlog.CtxInfof(ctx, "%s %s status=%d duration=%s rid=%s",
			string(c.Method()), c.FullPath(), c.Response.StatusCode(), time.Since(start), rid)
	}
}

// parseTrustedCIDRs 解析可信代理 CIDR 列表
// 输入格式: "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
func parseTrustedCIDRs(s string) []*net.IPNet {
	if s == "" {
		return nil
	}
	var cidrs []*net.IPNet
	for _, cidr := range strings.Split(s, ",") {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			hlog.Warnf("invalid trusted proxy CIDR %q: %v", cidr, err)
			continue
		}
		cidrs = append(cidrs, ipNet)
	}
	return cidrs
}
