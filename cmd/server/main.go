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
	"github.com/cloudwego/hertz/pkg/common/hlog"
	zaplog "github.com/hertz-contrib/logger/zap"
	"github.com/hertz-contrib/obs-opentelemetry/provider"
	"github.com/hertz-contrib/requestid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/config"
	"github.com/beneo/matomo-receiver/internal/handler"
	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/lifecycle"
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
	readiness := lifecycle.NewReadiness("starting")
	tracking := newTrackingSwitch(readiness)
	h := newReceiverHTTPServer(cfg, readiness, tracking)
	go func() {
		if runErr := h.Run(); runErr != nil && ctx.Err() == nil {
			readiness.SetNotReady("http_server_failed")
			hlog.Errorf("HTTP server stopped unexpectedly: %v", runErr)
			stop()
		}
	}()

	// Initialize Redis
	readiness.SetNotReady("redis_connecting")
	redisClient, err := retryStartupDependency(
		ctx,
		cfg.StartupRetryInterval,
		func(context.Context) (*cache.RedisClient, error) {
			return cache.NewRedisClient(cache.RedisConfig{
				Addr:     cfg.RedisAddr,
				Password: cfg.RedisPassword,
				DB:       cfg.RedisDB,
			})
		},
		func(attempt int, retryErr error) {
			if attempt == 1 || attempt%30 == 0 {
				hlog.Warnf("Redis startup attempt %d failed: %v", attempt, retryErr)
			}
		},
	)
	if err != nil {
		readiness.SetNotReady("redis_unavailable")
		hlog.Warnf("startup stopped before Redis became available: %v", err)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		_ = h.Shutdown(shutdownCtx)
		return
	}
	defer redisClient.Close() // nolint:errcheck
	hlog.Infof("connected to redis at %s", cfg.RedisAddr)

	instanceID, hostnameErr := os.Hostname()
	if hostnameErr != nil || strings.TrimSpace(instanceID) == "" {
		instanceID = "unknown-host"
	}
	lease, err := lifecycle.NewSingleWriterLease(
		redisClient.Client(),
		cfg.SingleWriterLeaseKey,
		instanceID,
		cfg.SingleWriterLeaseTTL,
	)
	if err != nil {
		readiness.SetNotReady("lease_configuration_error")
		hlog.Errorf("configure single-writer lease failed: %v", err)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		_ = h.Shutdown(shutdownCtx)
		return
	}
	readiness.SetNotReady("lease_not_held")
	hlog.Infof("waiting for single-writer lease: instance=%s", lease.InstanceID())
	for {
		acquired, acquireErr := lease.Acquire(ctx)
		if acquireErr != nil {
			readiness.SetNotReady("lease_acquire_error")
			hlog.Warnf("single-writer lease acquisition failed: instance=%s err=%v", lease.InstanceID(), acquireErr)
		} else if acquired {
			break
		} else {
			readiness.SetNotReady("lease_not_held")
		}
		timer := time.NewTimer(cfg.SingleWriterAcquireInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
			defer cancel()
			_ = h.Shutdown(shutdownCtx)
			return
		case <-timer.C:
		}
	}
	hlog.Infof("acquired single-writer lease: instance=%s", lease.InstanceID())
	readiness.SetNotReady("initializing")
	serviceCtx, serviceCancel := context.WithCancel(ctx)
	defer serviceCancel()
	leaseCtx, leaseCancel := context.WithCancel(context.Background())
	defer leaseCancel()
	defer func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if releaseErr := lease.Release(releaseCtx); releaseErr != nil {
			hlog.Errorf("release single-writer lease failed: instance=%s err=%v", lease.InstanceID(), releaseErr)
		}
	}()
	leaseErrors := lease.Maintain(leaseCtx)
	go func() {
		if leaseErr, ok := <-leaseErrors; ok && leaseErr != nil {
			readiness.SetNotReady("lease_lost")
			hlog.Errorf("single-writer lease lost: instance=%s err=%v", lease.InstanceID(), leaseErr)
			serviceCancel()
		}
	}()

	// Initialize visitor profile store for cross-session visitor tracking
	visitorProfileStore := cache.NewVisitorProfileStore(redisClient)

	// Initialize visit state store and action cache
	visitStore := cache.NewVisitStateStore(redisClient, cfg.VisitTimeout, visitorProfileStore)
	actionCache := cache.NewActionCache(redisClient, 0) // use default TTL

	databaseName, err := receiverDatabaseName(cfg.StarRocksDSN)
	if err != nil {
		readiness.SetNotReady("starrocks_configuration_error")
		hlog.Errorf("configure starrocks database failed: %v", err)
		return
	}
	readiness.SetNotReady("starrocks_connecting")
	srClient, err := retryStartupDependency(
		serviceCtx,
		cfg.StartupRetryInterval,
		func(attemptCtx context.Context) (*starrocks.Client, error) {
			return starrocks.New(attemptCtx, cfg.StarRocksDSN)
		},
		func(attempt int, retryErr error) {
			if attempt == 1 || attempt%30 == 0 {
				hlog.Warnf("StarRocks startup attempt %d failed: %v", attempt, retryErr)
			}
		},
	)
	if err != nil {
		readiness.SetNotReady("starrocks_unavailable")
		hlog.Warnf("startup stopped before StarRocks became available: %v", err)
		return
	}
	defer srClient.Close() // nolint:errcheck
	receiverTables := starrocks.ReceiverTables{
		Action:           cfg.LogActionTable,
		Visit:            cfg.LogVisitTable,
		Link:             cfg.LogLinkTable,
		Conversion:       cfg.LogConversionTable,
		ConversionUnique: cfg.LogConversionOrderTable,
		ConversionItem:   cfg.LogConversionItemTable,
	}
	readiness.SetNotReady("schema_verification")
	_, err = retryStartupDependency(
		serviceCtx,
		cfg.StartupRetryInterval,
		func(attemptCtx context.Context) (struct{}, error) {
			return struct{}{}, starrocks.VerifyReceiverSchema(attemptCtx, srClient.DB(), databaseName, receiverTables)
		},
		func(attempt int, retryErr error) {
			if attempt == 1 || attempt%30 == 0 {
				hlog.Errorf("StarRocks schema verification attempt %d failed: %v", attempt, retryErr)
			}
		},
	)
	if err != nil {
		readiness.SetNotReady("schema_incompatible")
		hlog.Warnf("startup stopped before StarRocks schema became compatible: %v", err)
		return
	}
	hlog.Infof("verified six-table receiver schema in database %s", databaseName)

	actionFactSource, err := starrocks.NewSQLActionFactSource(srClient.DB(), cfg.LogActionTable)
	if err != nil {
		readiness.SetNotReady("action_source_configuration_error")
		hlog.Errorf("configure action fact source failed: %v", err)
		return
	}
	actionCache.SetFactSource(actionFactSource)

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
	ecommerceCartSource, err := starrocks.NewSQLEcommerceCartFactSource(
		srClient.DB(),
		cfg.LogConversionTable,
		cfg.LogConversionItemTable,
	)
	if err != nil {
		readiness.SetNotReady("ecommerce_source_configuration_error")
		hlog.Errorf("configure ecommerce cart fact source failed: %v", err)
		return
	}
	sink.SetEcommerceCartFactSource(ecommerceCartSource)
	orderFactSource, err := tracker.NewSQLOrderFactSource(srClient.DB(), cfg.LogConversionOrderTable)
	if err != nil {
		readiness.SetNotReady("order_source_configuration_error")
		hlog.Errorf("configure order fact source failed: %v", err)
		return
	}
	orderGuard := tracker.NewOrderGuard(orderFactSource)
	sink.SetOrderGuard(orderGuard)

	recoveryStore, err := starrocks.NewBatchRecoveryStore(
		redisClient.Client(),
		cfg.BatchRecoveryKey,
		cfg.SingleWriterLeaseKey,
		lease.OwnerToken(),
	)
	if err != nil {
		readiness.SetNotReady("batch_recovery_configuration_error")
		hlog.Errorf("configure fixed batch recovery failed: %v", err)
		return
	}
	streamConfig, configErr := receiverStreamLoadConfig(cfg)
	if configErr != nil {
		readiness.SetNotReady("stream_load_configuration_error")
		hlog.Errorf("configure Stream Load failed: %v", configErr)
		return
	}
	streamClient := starrocks.NewStreamLoadClient(streamConfig)
	defer streamClient.Close() // nolint:errcheck
	sink.SetStreamLoadClient(streamClient)
	sink.SetBatchRecoveryStore(recoveryStore)

	readiness.SetNotReady("batch_recovery")
	recovered, recoveryErr := retryStartupDependency(
		serviceCtx,
		cfg.StartupRetryInterval,
		func(attemptCtx context.Context) (bool, error) {
			return finishRecoveredBatch(
				attemptCtx,
				sink,
				cfg.FlushTimeout,
				time.Duration(cfg.StreamLoadRetryBackoffMs)*time.Millisecond,
			)
		},
		func(attempt int, retryErr error) {
			if attempt == 1 || attempt%30 == 0 {
				hlog.Errorf("fixed batch recovery attempt %d failed: %v", attempt, retryErr)
			}
		},
	)
	if recoveryErr != nil {
		readiness.SetNotReady("batch_recovery_incomplete")
		hlog.Warnf("startup stopped while recovering fixed batch: %v", recoveryErr)
		return
	}
	if recovered {
		hlog.Info("completed pending fixed batch before serving")
	}
	hlog.Info("using six-table ordinary synchronous Stream Load")

	batcher := ingest.NewBatcher(sink, cfg.BatchSize, cfg.BatchInterval, cfg.BatchQueue, cfg.FlushTimeout)
	batcher.Start()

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
		EnableExclusions:   cfg.EnableExclusions,
		EnableVisitManager: cfg.EnableVisitManager,
		// EnableActionManager 已删除: Action 管理由 Sink 负责
		EnableAuth:  cfg.EnableAuth,
		EnableGoals: cfg.EnableGoals,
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
	trackerCfg.OrderGuard = orderGuard

	// Wire up real implementations when enabled
	var siteCacheImpl tracker.SiteCache
	if cfg.EnableExclusions || cfg.EnableVisitManager || cfg.EnableGoals {
		// Site cache is required by multiple modules
		siteCacheStore := cache.NewSiteCacheStore(redisClient, 5*time.Minute)
		siteFactSource, err := tracker.NewSQLSiteFactSource(srClient.DB(), "matomo_site")
		if err != nil {
			readiness.SetNotReady("site_source_configuration_error")
			hlog.Errorf("configure site fact source failed: %v", err)
			return
		}
		goalFactSource, err := tracker.NewSQLGoalFactSource(srClient.DB(), "matomo_goal")
		if err != nil {
			readiness.SetNotReady("goal_source_configuration_error")
			hlog.Errorf("configure goal fact source failed: %v", err)
			return
		}
		siteCacheImpl = tracker.NewSiteCacheWithFactSources(siteCacheStore, siteFactSource, goalFactSource)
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
			VisitStateStore:     visitStore,
			VisitorCountStore:   visitorCountStore,
			HeuristicAttrStore:  heuristicAttrStore,
			VisitTimeout:        cfg.VisitTimeout,
			EnableHeuristicAttr: cfg.EnableHeuristicAttr,
			MatomoSalt:          cfg.MatomoSalt,
		})
		hlog.Info("enabled visit management")
	}

	// ActionManager 已从 Tracker 删除
	// Action 管理现在由 Sink 层的 MultiTableSink.collectAllActionsBatch 统一处理
	// 优势: 批处理优化 (N*M → 3 次 Redis), 职责清晰, 数据一致性

	if cfg.EnableAuth {
		tokenCache := cache.NewTokenAuthCache(redisClient, 10*time.Minute)
		authFactSource, err := tracker.NewSQLAuthFactSource(
			srClient.DB(),
			cfg.MatomoSalt,
			"matomo_user_token_auth",
			"matomo_user",
			"matomo_access",
		)
		if err != nil {
			readiness.SetNotReady("auth_source_configuration_error")
			hlog.Errorf("configure authentication fact source failed: %v", err)
			return
		}
		trackerCfg.Authenticator = tracker.NewAuthenticator(tracker.AuthConfig{
			TokenCache:     tokenCache,
			FactSource:     authFactSource,
			AllowAnonymous: true, // Allow requests without token for backward compat
		})
		hlog.Info("enabled token authentication")
	}

	if cfg.EnableGoals && siteCacheImpl != nil {
		sink.SetGoalProvider(siteCacheImpl)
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
	tracking.SetTarget(adapter.Handle)
	readiness.SetReady()
	hlog.Infof("receiver ready: instance=%s write_mode=%s", lease.InstanceID(), cfg.StarRocksWriteMode)

	<-serviceCtx.Done()
	if readiness.Snapshot().Ready {
		readiness.SetNotReady("shutting_down")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := h.Shutdown(shutdownCtx); err != nil {
		hlog.Errorf("shutdown failed: %v", err)
	}
	shutdownStats := batcher.CloseContext(shutdownCtx)
	if shutdownStats.Drained {
		hlog.Info("shutdown drained all accepted hits")
		return
	}
	observationCtx, observationCancel := context.WithTimeout(context.Background(), time.Second)
	defer observationCancel()
	recoveryPending, recoveryErr := recoveryStore.Pending(observationCtx)
	if recoveryErr != nil {
		hlog.Errorf("shutdown recovery status unknown: err=%v", recoveryErr)
	}
	classifications := shutdownHitClassifications(shutdownStats, recoveryPending, recoveryErr)
	observeShutdownHitClassifications(classifications)
	hlog.Errorf(
		"shutdown deadline expired: queued_hits_final_loss=%d current_batch_hits=%d recovery_pending=%t current_batch_recoverable=%d current_batch_final_loss=%d current_batch_recovery_unknown=%d",
		classifications["queued_final_loss"],
		shutdownStats.CurrentBatchHits,
		recoveryPending,
		classifications["current_batch_recoverable"],
		classifications["current_batch_final_loss"],
		classifications["current_batch_recovery_unknown"],
	)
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
		format := "%s %s status=%d duration=%s rid=%s"
		args := []any{string(c.Method()), c.FullPath(), c.Response.StatusCode(), time.Since(start), rid}
		switch classifyRequestLog(c.Response.StatusCode()) {
		case requestLogError:
			hlog.CtxErrorf(ctx, format, args...)
		case requestLogWarn:
			hlog.CtxWarnf(ctx, format, args...)
		default:
			// Successful tracking traffic is high-volume evidence carried by
			// metrics; keeping it below info preserves the incident log window.
			hlog.CtxDebugf(ctx, format, args...)
		}
	}
}

type requestLogSeverity uint8

const (
	requestLogDebug requestLogSeverity = iota
	requestLogWarn
	requestLogError
)

func classifyRequestLog(status int) requestLogSeverity {
	if status >= 500 {
		return requestLogError
	}
	if status >= 400 {
		return requestLogWarn
	}
	return requestLogDebug
}

// parseTrustedCIDRs 解析可信代理 CIDR 列表
// 输入格式: "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16"
func parseTrustedCIDRs(s string) []*net.IPNet {
	if s == "" {
		return nil
	}
	var cidrs []*net.IPNet
	for cidr := range strings.SplitSeq(s, ",") {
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
