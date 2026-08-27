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
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/beneo/matomo-receiver/internal/tracker/dto"
)

var (
	errHitExcluded       = errors.New("hit excluded")
	errIntakeUnavailable = errors.New("intake validation unavailable")
)

// Config holds tracker configuration and dependencies.
type Config struct {
	Batcher            *ingest.Batcher
	DefaultSendImage   bool
	BacktrackWindow    time.Duration    // Max allowed backtrack time (default 4 hours)
	SiteCache          SiteCache        // Optional: site config cache (nil = allow all)
	ExclusionChecker   ExclusionChecker // Optional: exclusion checker (nil = no exclusions)
	EnableExclusions   bool             // Enable exclusion checking
	VisitManager       VisitManager     // Optional: visit session manager (nil = noop)
	EnableVisitManager bool             // Enable visit management
	// ActionManager 已删除: Action 管理统一由 Sink 层的 MultiTableSink.collectAllActionsBatch 处理
	Authenticator   Authenticator // Optional: token authenticator (nil = noop)
	EnableAuth      bool          // Enable authentication
	GoalManager     GoalManager   // Optional: goal/conversion manager (nil = noop)
	EnableGoals     bool          // Enable goal tracking
	OrderGuard      *OrderGuard   // Source-backed ecommerce order uniqueness
	MaintenanceMode bool          // Return 503 for all requests when true
	// Security settings
	RequireAuthForIP   bool // Require auth for cip parameter (default true)
	RequireAuthForTime bool // Require auth for backdating cdt (default true)
	RequireAuthForCID  bool // Require auth for visitor ID override (default false)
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
	batcher          *ingest.Batcher
	responseBuilder  ResponseBuilder
	requestParser    RequestParser
	bulkHandler      *BulkHandler
	siteCache        SiteCache
	exclusionChecker ExclusionChecker
	visitManager     VisitManager
	// actionManager 已删除: Action 管理由 Sink 负责
	authenticator      Authenticator
	authValidator      *AuthValidator // Validates cip/cdt/cid override permissions
	goalManager        GoalManager
	orderGuard         *OrderGuard
	ipProcessor        *IPProcessor   // IP anonymization and trusted proxy handling
	urlNormalizer      *URLNormalizer // URL normalization
	deviceDetector     DeviceDetectorInterface
	geoIPLookup        GeoIPLookup
	referrerParser     ReferrerParser
	defaultSendImage   bool
	enableExclusions   bool
	enableVisitManager bool
	// enableActionManager 已删除
	enableAuth      bool
	enableGoals     bool
	maintenanceMode bool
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
	if cfg.Batcher != nil {
		cfg.Batcher.SetEnricher(NewEventEnricher(deviceDetector, geoIPLookup, referrerParser))
	}

	bulkHandler := NewBulkHandler(parser, cfg.DefaultSendImage)

	t := &trackerImpl{
		batcher:          cfg.Batcher,
		responseBuilder:  NewResponseBuilder(cfg.DefaultSendImage),
		requestParser:    parser,
		bulkHandler:      bulkHandler,
		siteCache:        siteCache,
		exclusionChecker: exclusionChecker,
		visitManager:     visitManager,
		// actionManager 已删除
		authenticator:      authenticator,
		authValidator:      authValidator,
		goalManager:        goalManager,
		orderGuard:         cfg.OrderGuard,
		ipProcessor:        ipProcessor,
		urlNormalizer:      urlNormalizer,
		deviceDetector:     deviceDetector,
		geoIPLookup:        geoIPLookup,
		referrerParser:     referrerParser,
		defaultSendImage:   cfg.DefaultSendImage,
		enableExclusions:   cfg.EnableExclusions,
		enableVisitManager: cfg.EnableVisitManager,
		// enableActionManager 已删除
		enableAuth:      cfg.EnableAuth,
		enableGoals:     cfg.EnableGoals,
		maintenanceMode: cfg.MaintenanceMode,
	}

	// Bulk only unpacks requests; every child uses the same intake path as Single.
	bulkHandler.SetHitProcessor(t.processHit)

	return t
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
	var bulkTracked int
	var bulkInvalid int
	var bulkInvalidIndices []int
	var singleExcluded bool

	if IsBulkRequest(req) {
		mode = "bulk"
		events, bulkTracked, bulkInvalid, bulkInvalidIndices, sendImage, requestID, err = t.handleBulk(ctx, req)
	} else {
		var evt model.Event
		evt, sendImage, requestID, err = t.handleSingle(ctx, req)
		if err == nil {
			events = append(events, evt)
		} else if errors.Is(err, errHitExcluded) {
			err = nil
			singleExcluded = true
		}
	}

	if err != nil {
		if mode == "single" {
			result := "invalid"
			if errors.Is(err, errIntakeUnavailable) {
				result = "rejected"
			}
			obs.ObserveIntakeHits(mode, result, 1)
		}
		obs.ObserveRequest(mode, false, time.Since(start))
		if errors.Is(err, errIntakeUnavailable) {
			return t.responseBuilder.(*responseBuilder).BuildServiceUnavailableError(requestID), nil
		}
		return t.responseBuilder.BuildError(err, 400, requestID), nil
	}

	if mode == "bulk" {
		obs.ObserveIntakeHits(mode, "invalid", bulkInvalid)
		obs.ObserveIntakeHits(mode, "excluded", bulkTracked-len(events))
	} else if singleExcluded {
		obs.ObserveIntakeHits(mode, "excluded", 1)
	}

	// Enqueue all valid hits from one HTTP request atomically.
	admissionStarted := time.Now()
	if sErr := t.batcher.Enqueue(ctx, events); sErr != nil {
		obs.ObserveQueueAdmission(mode, queueAdmissionMetricResult(sErr), time.Since(admissionStarted))
		t.releaseOrderReservations(events)
		obs.ObserveIntakeHits(mode, "rejected", len(events))
		obs.ObserveRequest(mode, false, time.Since(start))
		if errors.Is(sErr, ingest.ErrRequestTooLarge) {
			return t.responseBuilder.(*responseBuilder).BuildRequestTooLargeError(requestID), nil
		}
		if errors.Is(sErr, ingest.ErrQueueFull) {
			return t.responseBuilder.(*responseBuilder).BuildQueueFullError(requestID), nil
		}
		return t.responseBuilder.BuildError(fmt.Errorf("internal enqueue failed"), 500, requestID), nil
	}

	success = true
	obs.ObserveQueueAdmission(mode, "accepted", time.Since(admissionStarted))
	obs.ObserveIntakeHits(mode, "accepted", len(events))
	obs.ObserveRequest(mode, success, time.Since(start))

	if mode == "bulk" {
		return t.responseBuilder.(*responseBuilder).BuildBulkResponse(
			bulkTracked,
			bulkInvalid,
			bulkInvalidIndices,
			sendImage,
			isCORS,
		), nil
	}
	return t.responseBuilder.BuildSuccess(sendImage, isCORS), nil
}

func queueAdmissionMetricResult(err error) string {
	switch {
	case errors.Is(err, ingest.ErrRequestTooLarge):
		return "too_large"
	case errors.Is(err, ingest.ErrQueueFull):
		return "full"
	case errors.Is(err, ingest.ErrBatcherClosed):
		return "closed"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled"
	default:
		return "error"
	}
}

func (t *trackerImpl) releaseOrderReservations(events []model.Event) {
	if t.orderGuard == nil {
		return
	}
	for i := range events {
		event := &events[i]
		if event.GoalID != nil && *event.GoalID == 0 && event.HasEcommerceOrder() {
			t.orderGuard.Release(OrderKey{SiteID: event.SiteID, OrderID: event.EcommerceID})
		}
	}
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

	evt, err := t.processHit(ctx, req)
	return evt, sendImage, requestID, err
}

// processHit runs the shared Single/Bulk intake path for one hit.
func (t *trackerImpl) processHit(ctx context.Context, req *RequestMeta) (model.Event, error) {

	// Apply IP processing before parsing
	// This extracts real client IP from X-Forwarded-For if behind trusted proxy
	realIP, _ := t.ipProcessor.ProcessIP(req.RemoteIP, req.Headers)
	req.RemoteIP = realIP

	// Parse request
	parsed, err := t.requestParser.Parse(ctx, req)
	if err != nil {
		return model.Event{}, err
	}

	// Apply URL normalization
	if parsed.URL != "" {
		parsed.URL = t.urlNormalizer.Normalize(parsed.URL)
	}
	if parsed.Referer != "" {
		parsed.Referer = t.urlNormalizer.Normalize(parsed.Referer)
	}

	// Handle authentication and security validation
	var authResult *AuthResult
	if t.enableAuth {
		var err error
		authResult, err = t.authenticator.Authenticate(ctx, parsed.TokenAuth, parsed.SiteID)
		if err != nil {
			return model.Event{}, fmt.Errorf("%w: authentication failed: %v", errIntakeUnavailable, err)
		}
		parsed.IsAuthenticated = authResult.IsValid

		// Validate sensitive parameter overrides (cip, cdt, cid)
		// This is the critical security check missing from previous implementation
		if err := t.authValidator.ValidateRequest(ctx, parsed, authResult); err != nil {
			return model.Event{}, err
		}
	} else {
		// Even without auth enabled, create empty result for validation
		authResult = &AuthResult{IsValid: false}
		// Still validate - this will reject cip/cdt overrides if not authenticated
		if err := t.authValidator.ValidateRequest(ctx, parsed, authResult); err != nil {
			return model.Event{}, err
		}
	}

	// Site existence is source-backed intake validation, independent of whether
	// exclusion rules are enabled. A nil site is a deterministic invalid hit;
	// an error means validity cannot currently be decided.
	site, err := t.siteCache.GetSite(ctx, parsed.SiteID)
	if err != nil {
		return model.Event{}, fmt.Errorf("%w: site lookup failed: %v", errIntakeUnavailable, err)
	}
	if site == nil {
		return model.Event{}, fmt.Errorf("site %d not found", parsed.SiteID)
	}

	if t.enableExclusions {
		excluded, reason := t.exclusionChecker.ShouldExclude(ctx, parsed, site)
		if excluded {
			return model.Event{}, fmt.Errorf("%w: %s", errHitExcluded, reason)
		}
	}

	if t.enableGoals && parsed.GoalID != nil && *parsed.GoalID > 0 {
		goals, err := t.siteCache.GetGoals(ctx, parsed.SiteID)
		if err != nil {
			return model.Event{}, fmt.Errorf("%w: goal lookup failed: %v", errIntakeUnavailable, err)
		}
		found := false
		for _, goal := range goals {
			if goal != nil && !goal.Deleted && goal.IDGoal == *parsed.GoalID {
				found = true
				break
			}
		}
		if !found {
			return model.Event{}, fmt.Errorf("idGoal %d does not exist", *parsed.GoalID)
		}
	}

	if parsed.GoalID != nil && *parsed.GoalID == 0 && isEcommerceOrderID(parsed.EcommerceID) {
		if t.orderGuard == nil {
			return model.Event{}, fmt.Errorf("%w: order fact source is not configured", errIntakeUnavailable)
		}
		key := OrderKey{SiteID: parsed.SiteID, OrderID: parsed.EcommerceID}
		if err := t.orderGuard.Reserve(ctx, key); err != nil {
			if errors.Is(err, ErrDuplicateOrder) {
				return model.Event{}, fmt.Errorf("order %q already exists", parsed.EcommerceID)
			}
			return model.Event{}, fmt.Errorf("%w: order lookup failed: %v", errIntakeUnavailable, err)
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

	// Action IDs 将由 Sink 在批处理时创建和填充
	// 参考: internal/starrocks/multitable.go:collectAllActionsBatch

	return evt, nil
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
		RefererURL:        p.RefererURL,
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
		IsPing:            p.IsPing,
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
func (t *trackerImpl) handleBulk(
	ctx context.Context,
	req *RequestMeta,
) ([]model.Event, int, int, []int, bool, string, error) {
	requestID := generateRequestID(req)
	if err := t.prefetchBulkSites(ctx, req); err != nil {
		return nil, 0, 0, nil, false, requestID,
			fmt.Errorf("%w: site lookup failed: %v", errIntakeUnavailable, err)
	}
	if err := t.prefetchBulkAuth(ctx, req); err != nil {
		return nil, 0, 0, nil, false, requestID,
			fmt.Errorf("%w: authentication lookup failed: %v", errIntakeUnavailable, err)
	}
	if err := t.prefetchBulkGoals(ctx, req); err != nil {
		return nil, 0, 0, nil, false, requestID,
			fmt.Errorf("%w: goal lookup failed: %v", errIntakeUnavailable, err)
	}
	orderKeys, err := t.prefetchBulkOrders(ctx, req)
	if err != nil {
		return nil, 0, 0, nil, false, requestID,
			fmt.Errorf("%w: order lookup failed: %v", errIntakeUnavailable, err)
	}
	if t.orderGuard != nil {
		defer t.orderGuard.DiscardPrefetched(orderKeys)
	}

	result, err := t.bulkHandler.Process(ctx, req)
	if err != nil {
		if result != nil {
			t.releaseOrderReservations(result.Events)
		}
		return nil, 0, 0, nil, false, requestID, err
	}

	var invalidIndices []int
	if result.TokenAuth != "" {
		authResult, authErr := t.authenticator.Authenticate(ctx, result.TokenAuth, 0)
		if authErr == nil && authResult.IsValid && authResult.IsSuperUser {
			invalidIndices = result.InvalidIndices
		}
	}

	return result.Events, result.Tracked, result.Invalid, invalidIndices, result.SendImage, requestID, nil
}

func (t *trackerImpl) prefetchBulkSites(ctx context.Context, req *RequestMeta) error {
	prefetcher, ok := t.siteCache.(SitePrefetcher)
	if !ok {
		return nil
	}

	var body dto.BulkRequest
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil
	}
	unique := make(map[int64]struct{}, len(body.Requests))
	for _, rawRequest := range body.Requests {
		values, err := ParseBulkRequestString(rawRequest)
		if err != nil {
			continue
		}
		siteID, err := strconv.ParseInt(values.Get("idsite"), 10, 64)
		if err == nil && siteID > 0 {
			unique[siteID] = struct{}{}
		}
	}
	siteIDs := make([]int64, 0, len(unique))
	for siteID := range unique {
		siteIDs = append(siteIDs, siteID)
	}
	slices.Sort(siteIDs)
	return prefetcher.PrefetchSites(ctx, siteIDs)
}

func (t *trackerImpl) prefetchBulkAuth(ctx context.Context, req *RequestMeta) error {
	prefetcher, ok := t.authenticator.(AuthPrefetcher)
	if !ok {
		return nil
	}

	var body dto.BulkRequest
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil
	}
	queries := make([]AuthFactQuery, 0, len(body.Requests)+1)
	if body.TokenAuth != "" {
		queries = append(queries, AuthFactQuery{Token: body.TokenAuth, SiteID: 0})
	}
	for _, rawRequest := range body.Requests {
		values, err := ParseBulkRequestString(rawRequest)
		if err != nil {
			continue
		}
		siteID, err := strconv.ParseInt(values.Get("idsite"), 10, 64)
		if err != nil || siteID <= 0 {
			continue
		}
		token := values.Get("token_auth")
		if body.TokenAuth != "" {
			token = body.TokenAuth
		}
		if token != "" {
			queries = append(queries, AuthFactQuery{Token: token, SiteID: siteID})
		}
	}
	return prefetcher.PrefetchAuth(ctx, queries)
}

func (t *trackerImpl) prefetchBulkGoals(ctx context.Context, req *RequestMeta) error {
	if !t.enableGoals {
		return nil
	}
	prefetcher, ok := t.siteCache.(GoalPrefetcher)
	if !ok {
		return nil
	}

	var body dto.BulkRequest
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil
	}
	unique := make(map[int64]struct{}, len(body.Requests))
	for _, rawRequest := range body.Requests {
		values, err := ParseBulkRequestString(rawRequest)
		if err != nil {
			continue
		}
		goalID, err := strconv.Atoi(values.Get("idgoal"))
		if err != nil || goalID <= 0 {
			continue
		}
		siteID, err := strconv.ParseInt(values.Get("idsite"), 10, 64)
		if err == nil && siteID > 0 {
			unique[siteID] = struct{}{}
		}
	}
	siteIDs := make([]int64, 0, len(unique))
	for siteID := range unique {
		siteIDs = append(siteIDs, siteID)
	}
	slices.Sort(siteIDs)
	return prefetcher.PrefetchGoals(ctx, siteIDs)
}

func (t *trackerImpl) prefetchBulkOrders(ctx context.Context, req *RequestMeta) ([]OrderKey, error) {
	var body dto.BulkRequest
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil, nil
	}
	keys := make([]OrderKey, 0, len(body.Requests))
	for _, rawRequest := range body.Requests {
		values, err := ParseBulkRequestString(rawRequest)
		if err != nil {
			continue
		}
		goalID, err := strconv.Atoi(values.Get("idgoal"))
		if err != nil || goalID != 0 {
			continue
		}
		orderID := values.Get("ec_id")
		if !isEcommerceOrderID(orderID) {
			continue
		}
		siteID, err := strconv.ParseInt(values.Get("idsite"), 10, 64)
		if err == nil && siteID > 0 {
			keys = append(keys, OrderKey{SiteID: siteID, OrderID: orderID})
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	if t.orderGuard == nil {
		return keys, fmt.Errorf("order fact source is not configured")
	}
	return keys, t.orderGuard.Prefetch(ctx, keys)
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
		} else if err != nil {
			// 查询失败通常是库缺失/损坏这类持续性故障，按请求量打 Info 会刷屏；
			// 用 Debug 保留排障能力，故障本身应由 GeoIP 加载日志与指标暴露。
			hlog.Debugf("geoip lookup failed: err=%v", err)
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
