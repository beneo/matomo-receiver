package cache

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/redis/go-redis/v9"
)

const (
	// VisitKeyPrefix is the Redis key prefix for visit states.
	VisitKeyPrefix = "visit"
	// DefaultVisitTimeout is the default visit session timeout (30 minutes).
	DefaultVisitTimeout = 30 * time.Minute
	// VisitIDCounterKey is the Redis key for visit ID generation.
	VisitIDCounterKey = "visit:id_counter"
)

// VisitState represents the current state of a visit session.
type VisitState struct {
	IDVisit           int64     `json:"idvisit"`
	SiteID            int64     `json:"site_id"`
	VisitorID         string    `json:"visitor_id"`
	UserID            string    `json:"user_id,omitempty"`
	FirstActionTime   time.Time `json:"first_action_time"`
	LastActionTime    time.Time `json:"last_action_time"`
	TotalActions      int       `json:"total_actions"`
	TotalEvents       int       `json:"total_events"`
	TotalTime         int       `json:"total_time"` // seconds
	PageviewPosition  int       `json:"pageview_position"`
	LastActionURLRef  *int64    `json:"last_action_url_ref,omitempty"`
	LastActionNameRef *int64    `json:"last_action_name_ref,omitempty"`
	Version           int64     `json:"version"` // 乐观锁版本号，用于并发控制

	// Entry/Exit action tracking (for reports)
	EntryActionURL  *int64 `json:"entry_action_url,omitempty"`
	EntryActionName *int64 `json:"entry_action_name,omitempty"`
	ExitActionURL   *int64 `json:"exit_action_url,omitempty"`
	ExitActionName  *int64 `json:"exit_action_name,omitempty"`

	// UTM fields (captured on first action)
	UTMSource   string `json:"utm_source,omitempty"`
	UTMMedium   string `json:"utm_medium,omitempty"`
	UTMCampaign string `json:"utm_campaign,omitempty"`
	UTMContent  string `json:"utm_content,omitempty"`
	UTMTerm     string `json:"utm_term,omitempty"`

	// Referer (captured on first action)
	RefererType    int    `json:"referer_type,omitempty"`
	RefererName    string `json:"referer_name,omitempty"`
	RefererURL     string `json:"referer_url,omitempty"`
	RefererKeyword string `json:"referer_keyword,omitempty"`

	// Device info (captured on first action)
	Resolution  string `json:"resolution,omitempty"`
	ClientIP    string `json:"client_ip,omitempty"`
	BrowserLang string `json:"browser_lang,omitempty"`
	UserAgent   string `json:"user_agent,omitempty"`
	ConfigID    string `json:"config_id,omitempty"` // browser fingerprint

	// Device detection (enriched on first action)
	ConfigBrowserName    string `json:"config_browser_name,omitempty"`    // Browser short name
	ConfigBrowserVersion string `json:"config_browser_version,omitempty"` // Browser version
	ConfigOS             string `json:"config_os,omitempty"`              // OS short name
	ConfigOSVersion      string `json:"config_os_version,omitempty"`      // OS version
	ConfigDeviceType     int    `json:"config_device_type,omitempty"`     // Device type
	ConfigDeviceBrand    string `json:"config_device_brand,omitempty"`    // Device brand (e.g., "Apple", "Samsung")
	ConfigDeviceModel    string `json:"config_device_model,omitempty"`    // Device model (e.g., "iPhone", "Galaxy S21")
	ConfigBrowserEngine  string `json:"config_browser_engine,omitempty"`  // Browser engine (e.g., "Blink", "Gecko")
	ConfigClientType     int    `json:"config_client_type,omitempty"`     // Client type (0=browser, 1=bot, 2=mobile app)

	// Plugin detection (from request params)
	ConfigCookie       *int `json:"config_cookie,omitempty"`       // Cookie support
	ConfigFlash        *int `json:"config_flash,omitempty"`        // Flash support
	ConfigJava         *int `json:"config_java,omitempty"`         // Java support
	ConfigPDF          *int `json:"config_pdf,omitempty"`          // PDF support
	ConfigQuickTime    *int `json:"config_quicktime,omitempty"`    // QuickTime support
	ConfigRealPlayer   *int `json:"config_realplayer,omitempty"`   // RealPlayer support
	ConfigSilverlight  *int `json:"config_silverlight,omitempty"`  // Silverlight support
	ConfigWindowsMedia *int `json:"config_windowsmedia,omitempty"` // Windows Media support

	// GeoIP (enriched on first action)
	LocationCountry   string  `json:"location_country,omitempty"`   // Country code
	LocationRegion    string  `json:"location_region,omitempty"`    // Region code
	LocationCity      string  `json:"location_city,omitempty"`      // City name
	LocationLatitude  float64 `json:"location_latitude,omitempty"`  // Latitude
	LocationLongitude float64 `json:"location_longitude,omitempty"` // Longitude

	// Visitor recognition
	VisitorReturning   int `json:"visitor_returning,omitempty"` // 0=new, 1=returning
	VisitorCountVisits int `json:"visitor_count_visits,omitempty"`

	// Goal tracking
	GoalConverted bool `json:"goal_converted,omitempty"`
	GoalBuyer     int  `json:"goal_buyer,omitempty"` // 0=no, 1=ordered during this visit
	// ConvertedGoals records the published conversion count per goal. It is
	// advanced in the Worker candidate and published only after storage success.
	ConvertedGoals map[int]int `json:"converted_goals,omitempty"`

	// EcommerceCart is the last published active cart for this visit. The
	// Worker advances it privately and publishes the absolute replacement only
	// after all required storage writes succeed.
	EcommerceCart *EcommerceCartState `json:"ecommerce_cart,omitempty"`
	// EcommerceCartKnown distinguishes a known empty cart from a cache record
	// created before cart state was source-backed.
	EcommerceCartKnown bool `json:"ecommerce_cart_known,omitempty"`

	// Visitor history (for calculating seconds_since_* fields)
	FirstVisitTime    *time.Time `json:"first_visit_time,omitempty"`    // First visit time ever (for visitor_seconds_since_first)
	PreviousVisitTime *time.Time `json:"previous_visit_time,omitempty"` // Last visit before this one (for visitor_seconds_since_last)
	LastOrderTime     *time.Time `json:"last_order_time,omitempty"`     // Last order time (for visitor_seconds_since_order)

	// Additional counters
	TotalInteractions int `json:"total_interactions,omitempty"` // visit_total_interactions
	TotalSearches     int `json:"total_searches,omitempty"`     // visit_total_searches

	// Custom dimensions (visit scope)
	CustomDimension1 string `json:"custom_dimension_1,omitempty"`
	CustomDimension2 string `json:"custom_dimension_2,omitempty"`
	CustomDimension3 string `json:"custom_dimension_3,omitempty"`
	CustomDimension4 string `json:"custom_dimension_4,omitempty"`
	CustomDimension5 string `json:"custom_dimension_5,omitempty"`

	// Visitor local time (from h/m/s params)
	VisitorLocaltime string `json:"visitor_localtime,omitempty"` // HH:MM:SS format

	// AI agent
	AIAgentName string `json:"ai_agent_name,omitempty"` // AI agent name if detected

	// Last action link ID (for last_idlink_va in log_visit)
	LastIDLinkVA *int64 `json:"last_idlink_va,omitempty"`

	// InitialFieldsSet 标记 SetInitialFields 是否已对本 visit 执行过。
	// 归因字段（UTM / referer / user_id）遵循「首次触点」语义，必须只写一次；
	// 用本标志位锁存，而不是靠 LocationCountry 之类的富化结果是否为空来判断——
	// GeoIP 查不到（内网 IP、库无该网段）会让那种条件永远成立，
	// 导致每个 hit 都重跑 SetInitialFields，把首次归因覆盖成末次归因。
	InitialFieldsSet bool `json:"initial_fields_set,omitempty"`
}

// EcommerceCartState contains the active, non-deleted item set for one visit.
type EcommerceCartState struct {
	Items map[int64]EcommerceCartItemState `json:"items"`
}

// EcommerceCartItemState stores the full action identity and values needed to
// emit a later deleted row even when the SKU is absent from the next request.
type EcommerceCartItemState struct {
	IDActionSKU        int64    `json:"idaction_sku"`
	IDActionName       int64    `json:"idaction_name"`
	IDActionCategories [5]int64 `json:"idaction_categories"`
	Price              float64  `json:"price"`
	Quantity           int      `json:"quantity"`
}

// VisitStateStore manages visit states in Redis.
type VisitStateStore struct {
	redis               *redis.Client
	visitTimeout        time.Duration
	visitorProfileStore *VisitorProfileStore
}

// NewVisitStateStore creates a new visit state store.
func NewVisitStateStore(redisClient *RedisClient, timeout time.Duration, visitorProfileStore *VisitorProfileStore) *VisitStateStore {
	if timeout == 0 {
		timeout = DefaultVisitTimeout
	}
	return &VisitStateStore{
		redis:               redisClient.Client(),
		visitTimeout:        timeout,
		visitorProfileStore: visitorProfileStore,
	}
}

// NewVisitStateStoreWithClient creates a visit state store with a raw redis client (for testing).
// 与 NewActionCacheWithClient 对称，供测试注入 miniredis/redismock。
func NewVisitStateStoreWithClient(client *redis.Client, timeout time.Duration, visitorProfileStore *VisitorProfileStore) *VisitStateStore {
	if timeout == 0 {
		timeout = DefaultVisitTimeout
	}
	return &VisitStateStore{
		redis:               client,
		visitTimeout:        timeout,
		visitorProfileStore: visitorProfileStore,
	}
}

// visitKey generates the Redis key for a visit.
func visitKey(siteID int64, visitorID string, date time.Time) string {
	return fmt.Sprintf("%s:%d:%s:%s", VisitKeyPrefix, siteID, visitorID, date.Format("2006-01-02"))
}

// GetOrCreate retrieves an existing visit state or creates a new one.
// Returns the visit state and a boolean indicating if this is a new visit.
func (s *VisitStateStore) GetOrCreate(ctx context.Context, siteID int64, visitorID string, eventTime time.Time, isEvent bool, forceNewVisit bool) (*VisitState, bool, error) {
	key := visitKey(siteID, visitorID, eventTime)

	// Try to get existing state
	data, err := s.redis.Get(ctx, key).Bytes()
	if err != nil && err != redis.Nil {
		return nil, false, fmt.Errorf("redis get failed: %w", err)
	}

	var state *VisitState
	isNewVisit := false

	if err == redis.Nil || forceNewVisit {
		// No existing visit or forced new visit
		isNewVisit = true
		state, err = s.createNewVisit(ctx, siteID, visitorID, eventTime, isEvent)
		if err != nil {
			return nil, false, err
		}
	} else {
		// Parse existing state
		state = &VisitState{}
		if err := json.Unmarshal(data, state); err != nil {
			return nil, false, fmt.Errorf("json unmarshal failed: %w", err)
		}

		// Check if visit has timed out
		if eventTime.Sub(state.LastActionTime) > s.visitTimeout {
			// Visit timed out, create new one
			isNewVisit = true
			state, err = s.createNewVisit(ctx, siteID, visitorID, eventTime, isEvent)
			if err != nil {
				return nil, false, err
			}
		}
	}

	return state, isNewVisit, nil
}

// Get retrieves an existing visit state without creating a new one.
// Returns redis.Nil error if not found.
func (s *VisitStateStore) Get(ctx context.Context, siteID int64, visitorID string, eventTime time.Time) (*VisitState, error) {
	key := visitKey(siteID, visitorID, eventTime)
	data, err := s.redis.Get(ctx, key).Bytes()
	if err != nil {
		return nil, err
	}
	var state VisitState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("json unmarshal failed: %w", err)
	}
	return &state, nil
}

// createNewVisit creates a new visit state.
func (s *VisitStateStore) createNewVisit(ctx context.Context, siteID int64, visitorID string, eventTime time.Time, isEvent bool) (*VisitState, error) {
	// Generate new visit ID using Snowflake
	idVisit, err := idgen.NextVisitID()
	if err != nil {
		return nil, fmt.Errorf("生成 visit ID 失败: %w", err)
	}

	totalEvents := 0
	if isEvent {
		totalEvents = 1
	}

	// Get or create visitor profile for historical tracking
	var profile *VisitorProfile
	var visitorReturning int
	if s.visitorProfileStore != nil {
		profile, err = s.visitorProfileStore.UpdateOnVisitStart(ctx, siteID, visitorID, eventTime)
		if err != nil {
			// Log error but continue (visitor history is not critical for basic tracking)
			// In production, you might want to use a logger here
			profile = nil
		}

		// Determine if visitor is returning (has previous visits)
		if profile != nil && profile.TotalVisits > 1 {
			visitorReturning = 1
		}
	}

	state := &VisitState{
		IDVisit:            idVisit,
		SiteID:             siteID,
		VisitorID:          visitorID,
		FirstActionTime:    eventTime,
		LastActionTime:     eventTime,
		TotalActions:       1,
		TotalEvents:        totalEvents,
		TotalTime:          0,
		PageviewPosition:   0,
		VisitorReturning:   visitorReturning,
		TotalInteractions:  1, // First action is almost always an interaction
		EcommerceCartKnown: true,
	}

	// Populate visitor history fields from profile
	if profile != nil {
		// Set first visit time (for visitor_seconds_since_first calculation)
		if !profile.FirstVisitTime.IsZero() {
			state.FirstVisitTime = &profile.FirstVisitTime
		}

		// Set previous visit time (for visitor_seconds_since_last calculation)
		// Only set if this is not the first visit
		if profile.TotalVisits > 1 && !profile.LastVisitTime.IsZero() {
			state.PreviousVisitTime = &profile.LastVisitTime
		}

		// Set last order time (for visitor_seconds_since_order calculation)
		if profile.LastOrderTime != nil && !profile.LastOrderTime.IsZero() {
			state.LastOrderTime = profile.LastOrderTime
		}

		// Set total visit count
		state.VisitorCountVisits = profile.TotalVisits
	} else {
		// First-time visitor (profile was just created)
		state.VisitorCountVisits = 1
		state.VisitorReturning = 0
	}

	return state, nil
}

// Update updates the visit state with new action information.
// It calculates time spent on previous action and increments counters.
// Returns the time spent on the previous action (for time_spent_ref_action).
func (s *VisitStateStore) Update(ctx context.Context, state *VisitState, eventTime time.Time, isEvent bool, isPageview bool, isSearch bool, currentURLID, currentNameID *int64) (timeSpent int, err error) {
	timeSpent = s.UpdateCandidate(state, eventTime, true, isEvent, isPageview, isSearch, currentURLID, currentNameID)

	// Save to Redis
	if err := s.Save(ctx, state); err != nil {
		return 0, err
	}

	return timeSpent, nil
}

// UpdateCandidate advances Worker-owned visit state without publishing it.
// Callers can validate and persist all derived rows before making this state
// visible with VisitBatch.Publish.
func (s *VisitStateStore) UpdateCandidate(state *VisitState, eventTime time.Time, recordsAction bool, isEvent bool, isPageview bool, isSearch bool, currentURLID, currentNameID *int64) (timeSpent int) {
	// Calculate time spent on previous action
	// Conversion-only requests also advance visit_last_action_time even though
	// they do not create log_link_visit_action rows or increment action counters.
	if !state.LastActionTime.IsZero() {
		timeSpent = int(eventTime.Sub(state.LastActionTime).Seconds())
		if timeSpent < 0 {
			timeSpent = 0
		}
		if timeSpent > 1800 { // Cap at 30 minutes
			timeSpent = 1800
		}
	}

	// Update total time
	state.TotalTime += timeSpent

	// Update counters only when Matomo's Actions processor retained an action.
	if recordsAction {
		state.TotalActions++
		if isEvent {
			state.TotalEvents++
		}
		if isPageview {
			state.PageviewPosition++
		}
		if isSearch {
			state.TotalSearches++
		}

		// Increment total interactions (non-ping actions)
		// In Matomo, an interaction is a pageview, event, search, download, or outlink
		// Pings (heartbeat requests) don't count as interactions
		if isPageview || isEvent || isSearch {
			state.TotalInteractions++
		}
	}

	// Update last action time
	state.LastActionTime = eventTime

	if recordsAction {
		// Update last action references (for next action's referrer)
		state.LastActionURLRef = currentURLID
		state.LastActionNameRef = currentNameID

		// Set entry action on first action
		if state.TotalActions == 1 {
			state.EntryActionURL = currentURLID
			state.EntryActionName = currentNameID
		}

		// Always update exit action (points to most recent)
		state.ExitActionURL = currentURLID
		state.ExitActionName = currentNameID
	}

	return timeSpent
}

// UpdatePing updates only the last action time for ping/heartbeat requests.
// Ping requests do not increment counters or change entry/exit actions.
func (s *VisitStateStore) UpdatePing(ctx context.Context, state *VisitState, eventTime time.Time) error {
	// Only update last action time
	state.LastActionTime = eventTime

	// Save to Redis
	return s.Save(ctx, state)
}

// Save persists the visit state to Redis.
func (s *VisitStateStore) Save(ctx context.Context, state *VisitState) error {
	key := visitKey(state.SiteID, state.VisitorID, state.FirstActionTime)

	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("json marshal failed: %w", err)
	}

	// Set with TTL
	if err := s.redis.Set(ctx, key, data, s.visitTimeout).Err(); err != nil {
		return fmt.Errorf("redis set failed: %w", err)
	}

	return nil
}

// EnrichedFields contains enriched data from device detection, GeoIP, and referrer parsing.
type EnrichedFields struct {
	// Device detection
	ConfigBrowserName    string
	ConfigBrowserVersion string
	ConfigOS             string
	ConfigOSVersion      string
	ConfigDeviceType     int
	ConfigDeviceBrand    string
	ConfigDeviceModel    string
	ConfigBrowserEngine  string
	ConfigClientType     int

	// Plugin detection
	ConfigCookie       *int
	ConfigFlash        *int
	ConfigJava         *int
	ConfigPDF          *int
	ConfigQuickTime    *int
	ConfigRealPlayer   *int
	ConfigSilverlight  *int
	ConfigWindowsMedia *int

	// GeoIP
	LocationCountry   string
	LocationRegion    string
	LocationCity      string
	LocationLatitude  float64
	LocationLongitude float64

	// Referrer
	RefererType    int
	RefererName    string
	RefererKeyword string

	// Visitor local time
	VisitorLocaltime string

	// Custom dimensions (visit scope)
	CustomDimension1 string
	CustomDimension2 string
	CustomDimension3 string
	CustomDimension4 string
	CustomDimension5 string
}

// SetInitialFields sets fields that should only be captured on the first action.
func (s *VisitStateStore) SetInitialFields(state *VisitState, userID, utmSource, utmMedium, utmCampaign, utmContent, utmTerm, refererURL, resolution, clientIP, browserLang string, enriched *EnrichedFields) {
	// 归因字段用 cmp.Or 取「首个非零值」：新 visit 上 state 侧全为空，行为与直接赋值一致；
	// 对 Redis 中已存在但尚未锁存的旧 visit 做一次性补齐时，则不会用本次 hit 的空值
	// 抹掉已经记录的 user_id / UTM / referer。
	state.UserID = cmp.Or(userID, state.UserID)
	state.UTMSource = cmp.Or(utmSource, state.UTMSource)
	state.UTMMedium = cmp.Or(utmMedium, state.UTMMedium)
	state.UTMCampaign = cmp.Or(utmCampaign, state.UTMCampaign)
	state.UTMContent = cmp.Or(utmContent, state.UTMContent)
	state.UTMTerm = cmp.Or(utmTerm, state.UTMTerm)
	state.RefererURL = cmp.Or(refererURL, state.RefererURL)
	state.Resolution = cmp.Or(resolution, state.Resolution)
	state.ClientIP = cmp.Or(clientIP, state.ClientIP)

	// Truncate browser language to match database schema (VARCHAR(20))
	// Extract primary language from Accept-Language header (e.g., "en-US" from "en-US,en;q=0.9,...")
	if idx := strings.IndexAny(browserLang, ",;"); idx > 0 {
		browserLang = browserLang[:idx]
	}
	if len(browserLang) > 20 {
		browserLang = browserLang[:20]
	}
	state.BrowserLang = browserLang

	// Set enriched fields if provided
	if enriched != nil {
		// Device detection
		state.ConfigBrowserName = enriched.ConfigBrowserName
		state.ConfigBrowserVersion = enriched.ConfigBrowserVersion
		state.ConfigOS = enriched.ConfigOS
		state.ConfigOSVersion = enriched.ConfigOSVersion
		state.ConfigDeviceType = enriched.ConfigDeviceType
		state.ConfigDeviceBrand = enriched.ConfigDeviceBrand
		state.ConfigDeviceModel = enriched.ConfigDeviceModel
		state.ConfigBrowserEngine = enriched.ConfigBrowserEngine
		state.ConfigClientType = enriched.ConfigClientType

		// Plugin detection
		state.ConfigCookie = enriched.ConfigCookie
		state.ConfigFlash = enriched.ConfigFlash
		state.ConfigJava = enriched.ConfigJava
		state.ConfigPDF = enriched.ConfigPDF
		state.ConfigQuickTime = enriched.ConfigQuickTime
		state.ConfigRealPlayer = enriched.ConfigRealPlayer
		state.ConfigSilverlight = enriched.ConfigSilverlight
		state.ConfigWindowsMedia = enriched.ConfigWindowsMedia

		// GeoIP
		state.LocationCountry = enriched.LocationCountry
		state.LocationRegion = enriched.LocationRegion
		state.LocationCity = enriched.LocationCity
		state.LocationLatitude = enriched.LocationLatitude
		state.LocationLongitude = enriched.LocationLongitude

		// Referrer
		state.RefererType = enriched.RefererType
		state.RefererName = enriched.RefererName
		state.RefererKeyword = enriched.RefererKeyword

		// Visitor local time
		state.VisitorLocaltime = enriched.VisitorLocaltime

		// Custom dimensions (visit scope)
		state.CustomDimension1 = enriched.CustomDimension1
		state.CustomDimension2 = enriched.CustomDimension2
		state.CustomDimension3 = enriched.CustomDimension3
		state.CustomDimension4 = enriched.CustomDimension4
		state.CustomDimension5 = enriched.CustomDimension5
	}

	// 锁存：后续 hit 不再重写归因字段。
	state.InitialFieldsSet = true
}

// ErrVersionConflict 版本冲突错误，表示乐观锁检查失败
var ErrVersionConflict = fmt.Errorf("visit state version conflict")

// SaveWithOptimisticLock 使用乐观锁保存 visit state
// 如果版本号不匹配（被其他实例修改），返回 ErrVersionConflict
//
// 使用场景：多实例水平扩展时，同一访客可能被不同实例处理
// 乐观锁确保并发修改时数据一致性
func (s *VisitStateStore) SaveWithOptimisticLock(ctx context.Context, state *VisitState) error {
	key := visitKey(state.SiteID, state.VisitorID, state.FirstActionTime)

	// Lua 脚本：检查版本号后更新
	// KEYS[1] = key
	// ARGV[1] = expected version
	// ARGV[2] = new data
	// ARGV[3] = TTL in seconds
	luaScript := `
		local current = redis.call('GET', KEYS[1])
		if current then
			local state = cjson.decode(current)
			if state.version ~= tonumber(ARGV[1]) then
				return 0  -- 版本冲突
			end
		end
		redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
		return 1  -- 成功
	`

	// 增加版本号
	state.Version++

	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("json marshal failed: %w", err)
	}

	result, err := s.redis.Eval(ctx, luaScript, []string{key},
		state.Version-1, // 期望的旧版本号
		string(data),
		int64(s.visitTimeout.Seconds()),
	).Int64()

	if err != nil {
		return fmt.Errorf("redis eval failed: %w", err)
	}

	if result == 0 {
		return ErrVersionConflict
	}

	return nil
}

// VisitRequest 批量获取请求
type VisitRequest struct {
	SiteID    int64
	VisitorID string
	EventTime time.Time
}

// GetBatch 批量获取 visit states
// 返回 map[key]*VisitState，key 格式为 "siteID:visitorID:date"
func (s *VisitStateStore) GetBatch(ctx context.Context, requests []VisitRequest) (map[string]*VisitState, error) {
	if len(requests) == 0 {
		return nil, nil
	}

	// 去重并收集 keys
	keys := make([]string, 0, len(requests))
	keySet := make(map[string]bool)
	for _, req := range requests {
		key := visitKey(req.SiteID, req.VisitorID, req.EventTime)
		if !keySet[key] {
			keySet[key] = true
			keys = append(keys, key)
		}
	}

	// Pipeline GET
	pipe := s.redis.Pipeline()
	cmds := make([]*redis.StringCmd, len(keys))
	for i, key := range keys {
		cmds[i] = pipe.Get(ctx, key)
	}
	pipe.Exec(ctx)

	// 收集结果
	result := make(map[string]*VisitState)
	for i, cmd := range cmds {
		data, err := cmd.Bytes()
		if err == redis.Nil {
			continue // 不存在
		}
		if err != nil {
			return nil, fmt.Errorf("redis get failed for %s: %w", keys[i], err)
		}

		state := &VisitState{}
		if err := json.Unmarshal(data, state); err != nil {
			return nil, fmt.Errorf("json unmarshal failed for %s: %w", keys[i], err)
		}
		result[keys[i]] = state
	}

	return result, nil
}

// SaveBatch 批量保存 visit states
// 使用 Pipeline 减少网络往返
func (s *VisitStateStore) SaveBatch(ctx context.Context, states []*VisitState) error {
	if len(states) == 0 {
		return nil
	}

	pipe := s.redis.Pipeline()
	for _, state := range states {
		key := visitKey(state.SiteID, state.VisitorID, state.FirstActionTime)
		data, err := json.Marshal(state)
		if err != nil {
			return fmt.Errorf("json marshal failed: %w", err)
		}
		pipe.Set(ctx, key, data, s.visitTimeout)
	}

	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("redis pipeline exec failed: %w", err)
	}

	return nil
}
