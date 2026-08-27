/*
interfaces.go 定义 tracker 的核心接口，支持依赖注入和松耦合。

# 设计哲学

所有主要组件遵循接口隔离原则：
  - 小而专注的接口（1-3 个方法）
  - 每个接口代表单一职责
  - 可选功能提供 Noop 实现
  - Config 结构体统一注入所有依赖

# 为什么使用接口而非插件

对比动态插件和接口注入：

	方面        动态插件         接口注入
	类型安全    运行时检查       编译时检查 ✓
	性能        反射开销         直接调用 ✓
	部署        插件管理         单二进制 ✓
	测试        难以Mock         易于Mock ✓

# Noop 实现

每个接口都有对应的 Noop 实现（如 NoopSiteCache），用于：
 1. 功能未启用时的安全默认行为
 2. 可选组件的占位符
 3. 测试时的 Mock 基础

New() 构造函数会自动为 nil 接口值提供 Noop 实现。

# 主要接口列表

  - Tracker: 主入口
  - RequestParser: 请求解析
  - VisitManager: 访问会话管理
  - ActionManager: 动作字典管理
  - SiteCache: 网站配置缓存
  - ExclusionChecker: 排除规则检查
  - Authenticator: 令牌认证
  - Sink: 存储后端
  - DeviceDetectorInterface: 设备检测
  - GeoIPLookup: 地理IP查询
  - ReferrerParser: 推荐来源分析
*/
package tracker

import (
	"context"
	"net/url"
	"time"

	"github.com/beneo/matomo-receiver/internal/tracker/domain"
)

// Tracker is the main entry point for processing tracking requests.
type Tracker interface {
	// Handle processes a tracking request and returns the response.
	Handle(ctx context.Context, req *RequestMeta) (*Response, error)
}

// RequestMeta contains HTTP-level information extracted by the handler.
type RequestMeta struct {
	Method      string
	Headers     map[string]string
	QueryParams url.Values
	Body        []byte
	RemoteIP    string
	ReceivedAt  time.Time
}

// Response encapsulates the tracking response.
type Response struct {
	StatusCode  int
	ContentType string
	Body        []byte
	Headers     map[string]string
}

// ParsedRequest is the validated request ready for processing.
type ParsedRequest struct {
	SiteID        int64
	VisitorID     string
	UserID        string
	ActionName    string
	URL           string
	Referer       string
	EventType     string
	EventCategory string
	EventAction   string
	EventName     string
	EventValue    *float64

	// Outlink/Download
	LinkURL     string
	DownloadURL string

	// Site Search
	SearchKeyword  string
	SearchCategory string
	SearchCount    *int

	// Content tracking
	ContentName        string
	ContentPiece       string
	ContentTarget      string
	ContentInteraction string

	// Performance timing
	NetworkTime   *int
	ServerTime    *int
	TransferTime  *int
	DOMProcessing *int
	DOMComplete   *int
	OnLoadTime    *int

	// Product view (non-ecommerce product tracking)
	ProductCategory string   // _pkc
	ProductSKU      string   // _pks
	ProductName     string   // _pkn
	ProductPrice    *float64 // _pkp

	// Ecommerce
	EcommerceID       string
	EcommerceItems    string
	EcommerceSubtotal *float64
	EcommerceTax      *float64
	EcommerceShipping *float64
	EcommerceDiscount *float64

	// Goals
	GoalID  *int
	Revenue *float64

	// Campaign
	UTMSource   string
	UTMMedium   string
	UTMCampaign string
	UTMContent  string
	UTMTerm     string

	// Referer source
	RefererURL       string
	RefererName      string
	RefererKeyword   string
	RefererTimestamp *int64

	// Device/Browser (raw values from request)
	UserAgent  string
	AcceptLang string
	ScreenRes  string
	ClientIP   string
	Rand       string

	// Device detection results (populated by enrichment)
	ConfigBrowserName    string // Browser short name (e.g., "CH", "FF")
	ConfigBrowserVersion string // Browser version (e.g., "120.0")
	ConfigOS             string // OS short name (e.g., "WIN", "MAC", "AND")
	ConfigOSVersion      string // OS version (e.g., "10", "14.2")
	ConfigDeviceType     int    // Device type (0=desktop, 1=smartphone, 2=tablet, etc.)
	ConfigDeviceBrand    string // Device brand (e.g., "Apple", "Samsung")
	ConfigDeviceModel    string // Device model (e.g., "iPhone", "Galaxy S21")
	ConfigBrowserEngine  string // Browser engine (e.g., "Blink", "Gecko", "WebKit")
	ConfigClientType     int    // Client type (0=browser, 1=bot, 2=mobile app)

	// Plugin detection (from request params)
	ConfigCookie       *int // cookie param - Cookie support
	ConfigFlash        *int // fla param - Flash support
	ConfigJava         *int // java param - Java support
	ConfigPDF          *int // pdf param - PDF support
	ConfigQuickTime    *int // qt param - QuickTime support
	ConfigRealPlayer   *int // realp param - RealPlayer support
	ConfigSilverlight  *int // ag param - Silverlight support
	ConfigWindowsMedia *int // wma param - Windows Media support

	// Visitor local time (from h/m/s params)
	VisitorLocaltime string // HH:MM:SS format

	// GeoIP results (populated by enrichment)
	LocationCountry   string  // ISO 3166-1 alpha-2 (e.g., "us", "cn")
	LocationRegion    string  // Region/State code
	LocationCity      string  // City name
	LocationLatitude  float64 // Latitude
	LocationLongitude float64 // Longitude

	// Referrer classification (populated by enrichment)
	RefererType int // Referrer type (1=direct, 2=search, 3=website, 6=campaign, 7=social)

	// Custom
	// CustomVars stores custom variables as index -> [name, value]
	// PHP: Custom variables are stored as {"1":["name","value"],"2":["name2","value2"]}
	CustomVars       map[int][2]string
	CustomDimensions map[int]string

	// Timestamps
	EventTime        time.Time
	ReceivedAt       time.Time
	ClockDeltaOffset *int64 // cdo parameter: clock delta offset in seconds
	HasCustomTime    bool   // True if cdt was provided (requires auth for backtrack)

	// Control flags
	IsAuthenticated     bool
	TokenAuth           string
	IsBulk              bool
	ForceNewVisit       bool
	IsPing              bool
	PageviewID          string
	HasClientIPOverride bool // True if cip parameter was explicitly provided (requires auth)
	CustomTime          *time.Time
}

// RequestParser parses and validates tracking parameters.
type RequestParser interface {
	// Parse converts RequestMeta to ParsedRequest.
	Parse(ctx context.Context, meta *RequestMeta) (*ParsedRequest, error)
}

// VisitManager handles visit session logic.
type VisitManager interface {
	// GetOrCreateVisit retrieves or creates a visit session.
	GetOrCreateVisit(ctx context.Context, req *ParsedRequest) (*domain.Visit, bool, error)

	// UpdateVisit updates visit state after action.
	UpdateVisit(ctx context.Context, visit *domain.Visit, event *domain.Event) error

	// RecordHeuristicAttribution records a visit for future heuristic attribution.
	// This is called after creating a new visit.
	RecordHeuristicAttribution(ctx context.Context, visit *domain.Visit) error
}

// ActionManager 和 ActionSet 已删除
// ================================================
// 原因: Tracker 层的 ActionManager 与 Sink 层的批处理 pipeline 职责重叠
//
// 问题:
//   - Tracker.ActionManager 创建 actions 到 Redis，但不写数据库
//   - Sink.collectAllActionsBatch 检查 Redis 发现已存在，跳过数据库插入
//   - 结果: Redis 有数据，Database 为空
//
// 新设计:
//   - Tracker: 只负责请求解析和验证，不创建 actions
//   - Sink: 统一负责 action 创建、去重、持久化 (MultiTableSink.collectAllActionsBatch)
//
// PHP Matomo 对齐:
//   - PHP: core/Tracker/Action.php 和 core/Tracker/Request.php 配合处理 actions
//   - Go:  MultiTableSink.collectAllActionsBatch 实现了完整的 action 管理逻辑
//          - URL/Title 截断 (4096/1024)
//          - URL prefix 提取
//          - Hash 计算 (FNV-1a)
//          - 批量去重 (Pipeline: N*M → 3 次 Redis 调用)
//          - 数据库持久化
//
// 参考: internal/starrocks/multitable.go:collectAllActionsBatch
// ================================================

// SiteCache provides cached site configuration.
type SiteCache interface {
	// GetSite returns nil, nil when the site is known not to exist. Errors mean
	// the backing fact source is unavailable or unreadable.
	GetSite(ctx context.Context, siteID int64) (*Site, error)

	// GetGoals returns goals for a site.
	GetGoals(ctx context.Context, siteID int64) ([]*Goal, error)

	// GetCustomDimensions returns custom dimension definitions.
	GetCustomDimensions(ctx context.Context, siteID int64) ([]*CustomDimension, error)
}

// Site represents cached site configuration.
type Site struct {
	IDSite            int64
	Name              string
	MainURL           string
	Timezone          string
	ExcludedIPs       []string
	ExcludedUAs       []string
	ExcludedParams    []string
	SiteSearchEnabled bool
	SiteSearchKeyword string
}

// Goal represents a conversion goal.
type Goal struct {
	IDGoal              int
	IDSite              int64
	Name                string
	Description         string
	MatchType           string // url, title, event, external_website, file, manually
	PatternType         string // contains, exact, regex
	Pattern             string
	CaseSensitive       bool
	Revenue             float64
	EventValueAsRevenue bool   // Matomo goal.event_value_as_revenue
	AllowMultiple       bool   // Allow multiple conversions per visit
	EventCategory       string // For event goals
	EventAction         string // For event goals
	EventName           string // For event goals (optional)
	Deleted             bool
}

// CustomDimension represents a custom dimension definition.
type CustomDimension struct {
	IDDimension int
	Name        string
	Scope       string // visit, action
	Active      bool
}

// ExclusionChecker determines if a request should be excluded.
type ExclusionChecker interface {
	// ShouldExclude returns true if the request should not be tracked.
	ShouldExclude(ctx context.Context, req *ParsedRequest, site *Site) (bool, string)
}

// Authenticator validates token_auth.
type Authenticator interface {
	// Authenticate validates token and returns permission level.
	Authenticate(ctx context.Context, token string, siteID int64) (*AuthResult, error)
}

// AuthResult contains authentication result.
type AuthResult struct {
	IsValid        bool
	IsSuperUser    bool
	HasAdminAccess bool
	HasWriteAccess bool
	CanSetIPTime   bool // Can override IP/time/visitorID
}

// Sink is the storage backend interface.
type Sink interface {
	// Insert writes events to storage.
	Insert(ctx context.Context, events []*domain.Event) error
}

// ResponseBuilder constructs HTTP responses.
type ResponseBuilder interface {
	// BuildSuccess builds successful tracking response.
	BuildSuccess(sendImage bool, isCORS bool) *Response

	// BuildError builds error response.
	BuildError(err error, statusCode int, requestID string) *Response

	// BuildCORSPreflight builds CORS preflight response.
	BuildCORSPreflight() *Response
}
