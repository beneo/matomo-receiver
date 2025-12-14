/*
Package tracker 实现 Matomo Tracking API，采用接口驱动的类插件架构。

# 架构决策：为什么不需要 PHP 风格的插件系统

经过对 PHP Matomo 插件架构的深入分析，本项目决定不实现动态插件加载系统，理由如下：

1. 接口注入已足够灵活
  - 所有关键组件（RequestParser、VisitManager、ActionManager 等）都通过接口定义
  - 支持依赖注入，易于提供自定义实现
  - Noop 实现确保功能可选

2. 钩子系统提供行为扩展点
  - 6 个关键阶段的钩子（BeforeParse、AfterParse、BeforeTrack、AfterTrack、OnExclusion、OnError）
  - 支持数据访问和处理中止
  - 已有完整测试覆盖

3. 编译时安全优于运行时插件
  - 类型检查在编译时完成
  - 无反射调用开销
  - 单二进制部署更简单

4. StarRocks SQL 可补充分析类功能
  - 设备检测精化、推荐来源补充分类、会话聚合等
  - 无需在应用层实现所有功能

# PHP Matomo 插件功能覆盖情况

已覆盖（70-80%）：
  - 数据清洗：IP匿名化、URL规范化、参数排除
  - 数据增强：设备检测、GeoIP、推荐来源分类
  - 会话管理：访问状态、动作去重、目标转化

未覆盖（使用外部系统替代）：
  - 触发动作：邮件告警 → Grafana Alerting
  - 自定义报表 → StarRocks SQL / BI 工具

# 扩展方式

1. 实现接口并注入到 Config
2. 使用 HookManager 注册钩子回调
3. 包装现有实现添加增强逻辑

详见 interfaces.go 和 hooks.go 的文档注释。
*/
package tracker

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/beneo/matomo-receiver/internal/tracker/domain"
)

// Config holds tracker configuration and dependencies.
type Config struct {
	Batcher             *ingest.Batcher
	DefaultSendImage    bool
	BacktrackWindow     time.Duration    // Max allowed backtrack time (default 4 hours)
	SiteCache           SiteCache        // Optional: site config cache (nil = allow all)
	ExclusionChecker    ExclusionChecker // Optional: exclusion checker (nil = no exclusions)
	EnableExclusions    bool             // Enable exclusion checking
	VisitManager        VisitManager     // Optional: visit session manager (nil = noop)
	EnableVisitManager  bool             // Enable visit management
	// ActionManager 已删除: Action 管理统一由 Sink 层的 MultiTableSink.collectAllActionsBatch 处理
	Authenticator       Authenticator    // Optional: token authenticator (nil = noop)
	EnableAuth          bool             // Enable authentication
	GoalManager         GoalManager      // Optional: goal/conversion manager (nil = noop)
	EnableGoals         bool             // Enable goal tracking
	MaintenanceMode     bool             // Return 503 for all requests when true
	// Security settings
	RequireAuthForIP    bool // Require auth for cip parameter (default true)
	RequireAuthForTime  bool // Require auth for backdating cdt (default true)
	RequireAuthForCID   bool // Require auth for visitor ID override (default false)
	// IP processing
	IPConfig *IPConfig // IP anonymization and trusted proxy config
	// URL normalization
	URLConfig *URLConfig // URL normalization config
	// Enrichment
	DeviceDetector DeviceDetectorInterface // Optional: UA parser (nil = noop)
	GeoIPLookup    GeoIPLookup             // Optional: GeoIP lookup (nil = noop)
	ReferrerParser ReferrerParser          // Optional: Referrer classifier (nil = noop)
}

// trackerImpl implements the Tracker interface.
type trackerImpl struct {
	batcher             *ingest.Batcher
	responseBuilder     ResponseBuilder
	requestParser       RequestParser
	bulkHandler         *BulkHandler
	siteCache           SiteCache
	exclusionChecker    ExclusionChecker
	visitManager        VisitManager
	// actionManager 已删除: Action 管理由 Sink 负责
	authenticator       Authenticator
	authValidator       *AuthValidator // Validates cip/cdt/cid override permissions
	goalManager         GoalManager
	ipProcessor         *IPProcessor   // IP anonymization and trusted proxy handling
	urlNormalizer       *URLNormalizer // URL normalization
	deviceDetector      DeviceDetectorInterface
	geoIPLookup         GeoIPLookup
	referrerParser      ReferrerParser
	defaultSendImage    bool
	enableExclusions    bool
	enableVisitManager  bool
	// enableActionManager 已删除
	enableAuth          bool
	enableGoals         bool
	maintenanceMode     bool
}

// New creates a new Tracker instance.
func New(cfg Config) Tracker {
	backtrackWindow := cfg.BacktrackWindow
	if backtrackWindow == 0 {
		backtrackWindow = 4 * time.Hour
	}

	parser := NewRequestParser(backtrackWindow)

	// Use noop implementations if not provided
	siteCache := cfg.SiteCache
	if siteCache == nil {
		siteCache = NewNoopSiteCache()
	}

	exclusionChecker := cfg.ExclusionChecker
	if exclusionChecker == nil {
		exclusionChecker = NewNoopExclusionChecker()
	}

	visitManager := cfg.VisitManager
	if visitManager == nil {
		visitManager = NewNoopVisitManager()
	}

	// actionManager 已删除: Action 管理由 MultiTableSink 统一处理
	// 参考: internal/starrocks/multitable.go:collectAllActionsBatch

	authenticator := cfg.Authenticator
	if authenticator == nil {
		authenticator = NewNoopAuthenticator()
	}

	goalManager := cfg.GoalManager
	if goalManager == nil {
		goalManager = NewNoopGoalManager()
	}

	// Security: Default to requiring auth for IP and time overrides
	requireAuthForIP := cfg.RequireAuthForIP
	requireAuthForTime := cfg.RequireAuthForTime
	// If not explicitly set but auth is enabled, default to true for security
	if cfg.EnableAuth && !requireAuthForIP {
		requireAuthForIP = true
	}
	if cfg.EnableAuth && !requireAuthForTime {
		requireAuthForTime = true
	}

	authValidator := NewAuthValidator(
		authenticator,
		requireAuthForIP,
		requireAuthForTime,
		cfg.RequireAuthForCID,
		backtrackWindow,
	)

	// IP processing
	ipProcessor := NewIPProcessor(cfg.IPConfig)

	// URL normalization
	urlNormalizer := NewURLNormalizer(cfg.URLConfig)

	// Enrichment components (use noop if not provided)
	deviceDetector := cfg.DeviceDetector
	if deviceDetector == nil {
		deviceDetector = &NoopDeviceDetector{}
	}
	geoIPLookup := cfg.GeoIPLookup
	if geoIPLookup == nil {
		geoIPLookup = &NoopGeoIPLookup{}
	}
	referrerParser := cfg.ReferrerParser
	if referrerParser == nil {
		referrerParser = &NoopReferrerParser{}
	}

	return &trackerImpl{
		batcher:             cfg.Batcher,
		responseBuilder:     NewResponseBuilder(cfg.DefaultSendImage),
		requestParser:       parser,
		bulkHandler:         NewBulkHandler(parser, cfg.DefaultSendImage),
		siteCache:           siteCache,
		exclusionChecker:    exclusionChecker,
		visitManager:        visitManager,
		// actionManager 已删除
		authenticator:       authenticator,
		authValidator:       authValidator,
		goalManager:         goalManager,
		ipProcessor:         ipProcessor,
		urlNormalizer:       urlNormalizer,
		deviceDetector:      deviceDetector,
		geoIPLookup:         geoIPLookup,
		referrerParser:      referrerParser,
		defaultSendImage:    cfg.DefaultSendImage,
		enableExclusions:    cfg.EnableExclusions,
		enableVisitManager:  cfg.EnableVisitManager,
		// enableActionManager 已删除
		enableAuth:          cfg.EnableAuth,
		enableGoals:         cfg.EnableGoals,
		maintenanceMode:     cfg.MaintenanceMode,
	}
}

// Handle processes a tracking request and returns the response.
// This is the main entry point matching PHP core/Tracker.php.
func (t *trackerImpl) Handle(ctx context.Context, req *RequestMeta) (*Response, error) {
	// 创建请求处理 span
	ctx, span := obs.StartSpan(ctx, "tracker.handle",
		attribute.String("method", req.Method),
	)
	defer span.End()

	start := time.Now()
	mode := "single"
	success := false

	// Check maintenance mode - return 503 Service Unavailable
	if t.maintenanceMode {
		obs.ObserveRequest(mode, false, time.Since(start))
		return &Response{
			StatusCode:  503,
			ContentType: "application/json",
			Body:        []byte(`{"status":"maintenance"}`),
			Headers:     map[string]string{"Cache-Control": "no-store"},
		}, nil
	}

	// Handle CORS preflight (OPTIONS request)
	// Matches PHP core/Tracker.php:110-121
	if req.Method == "OPTIONS" {
		return t.responseBuilder.BuildCORSPreflight(), nil
	}

	// Determine if this is a CORS request (non-GET)
	isCORS := req.Method != "GET"

	// Detect bulk vs single request
	var events []model.Event
	var sendImage bool
	var err error
	var requestID string

	if IsBulkRequest(req) {
		mode = "bulk"
		events, sendImage, requestID, err = t.handleBulk(ctx, req)
	} else {
		var evt model.Event
		evt, sendImage, requestID, err = t.handleSingle(ctx, req)
		if err == nil {
			events = append(events, evt)
		}
	}

	if err != nil {
		obs.ObserveRequest(mode, false, time.Since(start))
		return t.responseBuilder.BuildError(err, 400, requestID), nil
	}

	// Submit events to batcher
	for _, evt := range events {
		if sErr := t.batcher.Submit(ctx, evt); sErr != nil {
			obs.ObserveRequest(mode, false, time.Since(start))
			if errors.Is(sErr, ingest.ErrQueueFull) {
				return t.responseBuilder.(*responseBuilder).BuildQueueFullError(requestID), nil
			}
			return t.responseBuilder.BuildError(fmt.Errorf("internal enqueue failed"), 500, requestID), nil
		}
	}

	success = true
	obs.ObserveRequest(mode, success, time.Since(start))

	return t.responseBuilder.BuildSuccess(sendImage, isCORS), nil
}

// handleSingle processes a single tracking request.
func (t *trackerImpl) handleSingle(ctx context.Context, req *RequestMeta) (model.Event, bool, string, error) {
	requestID := generateRequestID(req)
	sendImage := t.defaultSendImage

	// Parse query params
	values := req.QueryParams
	if values == nil {
		values = url.Values{}
	}

	// Check send_image parameter
	if si := values.Get("send_image"); si != "" {
		sendImage = si != "0" && strings.ToLower(si) != "false"
	}

	// Apply IP processing before parsing
	// This extracts real client IP from X-Forwarded-For if behind trusted proxy
	realIP, _ := t.ipProcessor.ProcessIP(req.RemoteIP, req.Headers)
	req.RemoteIP = realIP

	// Parse request
	parsed, err := t.requestParser.Parse(ctx, req)
	if err != nil {
		return model.Event{}, sendImage, requestID, err
	}

	// Apply URL normalization
	if parsed.URL != "" {
		parsed.URL = t.urlNormalizer.Normalize(parsed.URL)
	}
	if parsed.Referer != "" {
		parsed.Referer = t.urlNormalizer.Normalize(parsed.Referer)
	}

	// Enrich request with device detection, GeoIP, and referrer classification
	t.enrichRequest(parsed)

	// Handle authentication and security validation
	var authResult *AuthResult
	if t.enableAuth {
		var err error
		authResult, err = t.authenticator.Authenticate(ctx, parsed.TokenAuth, parsed.SiteID)
		if err != nil {
			return model.Event{}, sendImage, requestID, fmt.Errorf("authentication failed: %w", err)
		}
		if !authResult.IsValid && parsed.TokenAuth != "" {
			return model.Event{}, sendImage, requestID, errors.New("invalid token_auth")
		}
		parsed.IsAuthenticated = authResult.IsValid

		// Validate sensitive parameter overrides (cip, cdt, cid)
		// This is the critical security check missing from previous implementation
		if err := t.authValidator.ValidateRequest(ctx, parsed, authResult); err != nil {
			return model.Event{}, sendImage, requestID, err
		}
	} else {
		// Even without auth enabled, create empty result for validation
		authResult = &AuthResult{IsValid: false}
		// Still validate - this will reject cip/cdt overrides if not authenticated
		if err := t.authValidator.ValidateRequest(ctx, parsed, authResult); err != nil {
			return model.Event{}, sendImage, requestID, err
		}
	}

	// Check exclusions if enabled
	if t.enableExclusions {
		// Get site config for exclusion rules
		site, err := t.siteCache.GetSite(ctx, parsed.SiteID)
		if err != nil {
			// Site not found or error - could reject or allow
			// For now, we allow (backward compat)
		} else {
			excluded, reason := t.exclusionChecker.ShouldExclude(ctx, parsed, site)
			if excluded {
				return model.Event{}, sendImage, requestID, errors.New("excluded: " + reason)
			}
		}
	}

	// Handle visit management if enabled
	var isNewVisit bool
	var visit *domain.Visit
	if t.enableVisitManager {
		v, newVisit, err := t.visitManager.GetOrCreateVisit(ctx, parsed)
		visit = v // Assign to outer variable for later use
		if err != nil {
			// Non-fatal, log and continue without visit data
		} else {
			isNewVisit = newVisit
			// Populate parsed request with visit data
			parsed.ForceNewVisit = parsed.ForceNewVisit || isNewVisit
		}

		// Record for heuristic attribution if this is a new visit
		// PHP: After creating visit, record it for future heuristic matching
		if isNewVisit && visit != nil {
			if err := t.visitManager.RecordHeuristicAttribution(ctx, visit); err != nil {
				// Non-fatal, just log
				// obs.Log("failed to record heuristic attribution", err)
			}
		}
	}

	// Action 管理已从 Tracker 移除
	// ======================================
	// 原设计: Tracker 调用 ActionManager.ResolveActions() 预创建 actions 到 Redis
	// 问题:   Tracker 创建 actions 但不写数据库，导致 Sink 跳过插入
	// 新设计: Sink 的 MultiTableSink.collectAllActionsBatch() 统一负责 action 创建和持久化
	// 优势:   批处理优化 (N*M → 3 次 Redis 调用)，职责清晰，数据一致性
	// ======================================

	// Convert ParsedRequest to model.Event for backward compat with batcher
	evt := parsedRequestToModelEvent(parsed)
	evt.NewVisit = isNewVisit

	// Pass visit ID to sink to avoid second GetOrCreate (prevents race condition)
	if visit != nil {
		evt.IDVisit = visit.IDVisit
	}

	// Action IDs 将由 Sink 在批处理时创建和填充
	// 参考: internal/starrocks/multitable.go:collectAllActionsBatch

	return evt, sendImage, requestID, nil
}

// parsedRequestToModelEvent converts a ParsedRequest to model.Event for backward compatibility.
func parsedRequestToModelEvent(p *ParsedRequest) model.Event {
	evt := model.Event{
		EventID:           uuid.NewString(),
		SiteID:            p.SiteID,
		VisitorID:         p.VisitorID,
		UserID:            p.UserID,
		EventType:         p.EventType,
		ActionName:        p.ActionName,
		URL:               p.URL,
		Referer:           p.Referer,
		EventCategory:     p.EventCategory,
		EventAction:       p.EventAction,
		EventName:         p.EventName,
		EventValue:        p.EventValue,
		LinkURL:           p.LinkURL,
		DownloadURL:       p.DownloadURL,
		SearchKeyword:     p.SearchKeyword,
		SearchCategory:    p.SearchCategory,
		SearchCount:       p.SearchCount,
		ProductCategory:   p.ProductCategory,
		ProductSKU:        p.ProductSKU,
		ProductName:       p.ProductName,
		ProductPrice:      p.ProductPrice,
		EcommerceID:       p.EcommerceID,
		EcommerceItems:    p.EcommerceItems,
		EcommerceSubtotal: p.EcommerceSubtotal,
		EcommerceTax:      p.EcommerceTax,
		EcommerceShipping: p.EcommerceShipping,
		EcommerceDiscount: p.EcommerceDiscount,
		GoalID:            p.GoalID,
		Revenue:           p.Revenue,
		UTMSource:         p.UTMSource,
		UTMMedium:         p.UTMMedium,
		UTMCampaign:       p.UTMCampaign,
		UTMContent:        p.UTMContent,
		UTMTerm:           p.UTMTerm,
		UserAgent:         p.UserAgent,
		AcceptLang:        p.AcceptLang,
		ScreenRes:         p.ScreenRes,
		ClientIP:          p.ClientIP,
		Rand:              p.Rand,
		CustomVars:        p.CustomVars,
		EventTime:         p.EventTime,
		NewVisit:          p.ForceNewVisit,
		PageviewID:        p.PageviewID,
		// Device detection (enriched)
		ConfigBrowserName:    p.ConfigBrowserName,
		ConfigBrowserVersion: p.ConfigBrowserVersion,
		ConfigOS:             p.ConfigOS,
		ConfigOSVersion:      p.ConfigOSVersion,
		ConfigDeviceType:     p.ConfigDeviceType,
		ConfigDeviceBrand:    p.ConfigDeviceBrand,
		ConfigDeviceModel:    p.ConfigDeviceModel,
		ConfigBrowserEngine:  p.ConfigBrowserEngine,
		ConfigClientType:     p.ConfigClientType,
		// Plugin detection
		ConfigCookie:       p.ConfigCookie,
		ConfigFlash:        p.ConfigFlash,
		ConfigJava:         p.ConfigJava,
		ConfigPDF:          p.ConfigPDF,
		ConfigQuickTime:    p.ConfigQuickTime,
		ConfigRealPlayer:   p.ConfigRealPlayer,
		ConfigSilverlight:  p.ConfigSilverlight,
		ConfigWindowsMedia: p.ConfigWindowsMedia,
		// Performance timing
		TimeNetwork:       p.NetworkTime,
		TimeServer:        p.ServerTime,
		TimeTransfer:      p.TransferTime,
		TimeDOMProcessing: p.DOMProcessing,
		TimeDOMCompletion: p.DOMComplete,
		TimeOnLoad:        p.OnLoadTime,
		// Content tracking
		ContentName:        p.ContentName,
		ContentPiece:       p.ContentPiece,
		ContentTarget:      p.ContentTarget,
		ContentInteraction: p.ContentInteraction,
		// Custom dimensions
		CustomDimensions: p.CustomDimensions,
		// Visitor local time
		VisitorLocaltime: p.VisitorLocaltime,
		// GeoIP (enriched)
		LocationCountry:   p.LocationCountry,
		LocationRegion:    p.LocationRegion,
		LocationCity:      p.LocationCity,
		LocationLatitude:  p.LocationLatitude,
		LocationLongitude: p.LocationLongitude,
		// Referrer classification (enriched)
		RefererType:    p.RefererType,
		RefererName:    p.RefererName,
		RefererKeyword: p.RefererKeyword,
	}
	evt.EnsureTimestamps(p.ReceivedAt)
	return evt
}

// handleBulk processes a bulk tracking request.
func (t *trackerImpl) handleBulk(ctx context.Context, req *RequestMeta) ([]model.Event, bool, string, error) {
	requestID := generateRequestID(req)

	result, err := t.bulkHandler.Process(ctx, req)
	if err != nil {
		return nil, false, requestID, err
	}

	return result.Events, result.SendImage, requestID, nil
}

// generateRequestID generates or extracts a request ID.
func generateRequestID(req *RequestMeta) string {
	if id := req.Headers["X-Request-ID"]; id != "" {
		return id
	}
	return uuid.NewString()
}

// enrichRequest populates device, GeoIP, and referrer fields in ParsedRequest.
// This is aligned with PHP Matomo's enrichment logic.
func (t *trackerImpl) enrichRequest(req *ParsedRequest) {
	// 1. Device detection from User-Agent
	if req.UserAgent != "" {
		result := t.deviceDetector.Parse(req.UserAgent)
		req.ConfigBrowserName = result.BrowserShortName
		req.ConfigBrowserVersion = result.BrowserVersion
		req.ConfigOS = result.OSShortName
		req.ConfigOSVersion = result.OSVersion
		req.ConfigDeviceType = result.DeviceType
		// Extended device fields
		req.ConfigDeviceBrand = result.Brand
		req.ConfigBrowserEngine = result.BrowserEngine
		req.ConfigClientType = result.ClientTypeInt

		// Device model with PHP Matomo fallback logic:
		// PHP: if model is empty and device type is known, use "generic {device_type}"
		if result.Model != "" {
			req.ConfigDeviceModel = result.Model
		} else if result.DeviceName != "" && result.DeviceName != "unknown" {
			req.ConfigDeviceModel = "generic " + result.DeviceName
		}
	}

	// 2. GeoIP lookup from client IP
	if req.ClientIP != "" {
		result, err := t.geoIPLookup.Lookup(req.ClientIP)
		if err == nil && result != nil {
			req.LocationCountry = result.CountryCode
			req.LocationRegion = result.RegionCode
			req.LocationCity = result.CityName
			req.LocationLatitude = result.Latitude
			req.LocationLongitude = result.Longitude
		}
	}

	// 3. Referrer classification
	// Use RefererURL if set (from _ref parameter), otherwise use Referer (from urlref parameter)
	refURL := req.RefererURL
	if refURL == "" {
		refURL = req.Referer
	}
	result := t.referrerParser.Parse(refURL, req.URL, req.UTMSource)
	req.RefererType = result.Type
	// Only override RefererName and RefererKeyword if not already set from request params
	if req.RefererName == "" && result.Name != "" {
		req.RefererName = result.Name
	}
	if req.RefererKeyword == "" && result.Keyword != "" {
		req.RefererKeyword = result.Keyword
	}
}
