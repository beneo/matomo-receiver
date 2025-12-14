// Package starrocks provides StarRocks database integration.
package starrocks

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/tracker/domain"
	"github.com/beneo/matomo-receiver/internal/tracker/fingerprint"
)

// SinkAdapter implements tracker.Sink interface using StarRocks multi-table writer.
// This bridges the new tracker package domain models to the existing StarRocks writer.
type SinkAdapter struct {
	db                  *Client
	logVisitTable       string
	logActionTable      string
	logLinkTable        string
	conversionTable     string
	conversionItemTable string
	visitStore          *cache.VisitStateStore
	actionCache         *cache.ActionCache
	matomoSalt          string // Global salt for config_id generation
}

// SinkConfig holds configuration for the SinkAdapter.
type SinkConfig struct {
	Client                 *Client
	LogVisitTable          string
	LogActionTable         string
	LogLinkTable           string
	LogConversionTable     string
	LogConversionItemTable string
	VisitStore             *cache.VisitStateStore
	ActionCache            *cache.ActionCache
	MatomoSalt             string // Global salt for config_id generation
}

// NewSinkAdapter creates a new SinkAdapter.
func NewSinkAdapter(cfg SinkConfig) *SinkAdapter {
	return &SinkAdapter{
		db:                  cfg.Client,
		logVisitTable:       cfg.LogVisitTable,
		logActionTable:      cfg.LogActionTable,
		logLinkTable:        cfg.LogLinkTable,
		conversionTable:     cfg.LogConversionTable,
		conversionItemTable: cfg.LogConversionItemTable,
		visitStore:          cfg.VisitStore,
		actionCache:         cfg.ActionCache,
		matomoSalt:          cfg.MatomoSalt,
	}
}

// Insert writes domain events to StarRocks tables.
func (s *SinkAdapter) Insert(ctx context.Context, events []*domain.Event) error {
	if len(events) == 0 {
		return nil
	}

	visitRows := make(map[int64]domainVisitRow)
	var linkRows []domainLinkRow
	var actionRows []domainActionRow

	for _, evt := range events {
		evt.EnsureTimestamps(time.Now())

		// Get visit state - prefer using IDVisit from tracker to avoid race condition
		var state *cache.VisitState
		var isNewVisit bool
		var err error

		if evt.IDVisit > 0 {
			// Tracker already created/retrieved visit, just get the state
			state, err = s.visitStore.Get(ctx, evt.SiteID, evt.VisitorID, evt.EventTime)
			if err != nil {
				// Redis state expired or not found - fallback to GetOrCreate
				state, isNewVisit, err = s.visitStore.GetOrCreate(
					ctx, evt.SiteID, evt.VisitorID, evt.EventTime, evt.IsEvent(), false,
				)
			}
		} else {
			// Legacy path: no IDVisit from tracker
			state, isNewVisit, err = s.visitStore.GetOrCreate(
				ctx, evt.SiteID, evt.VisitorID, evt.EventTime, evt.IsEvent(), evt.ForceNewVisit,
			)
		}
		if err != nil {
			return fmt.Errorf("visit state error: %w", err)
		}

		// Set initial fields on new visit
		if isNewVisit {
			// Generate config_id (browser fingerprint) using PHP Matomo's algorithm
			plugins := map[string]bool{
				"fla":    evt.ConfigFlash != nil && *evt.ConfigFlash == 1,
				"java":   evt.ConfigJava != nil && *evt.ConfigJava == 1,
				"qt":     evt.ConfigQuickTime != nil && *evt.ConfigQuickTime == 1,
				"realp":  evt.ConfigRealPlayer != nil && *evt.ConfigRealPlayer == 1,
				"pdf":    evt.ConfigPDF != nil && *evt.ConfigPDF == 1,
				"wma":    evt.ConfigWindowsMedia != nil && *evt.ConfigWindowsMedia == 1,
				"ag":     evt.ConfigSilverlight != nil && *evt.ConfigSilverlight == 1,
				"cookie": evt.ConfigCookie != nil && *evt.ConfigCookie == 1,
			}

			configID := fingerprint.GenerateConfigID(
				evt.ConfigOS,
				evt.ConfigBrowserName,
				evt.ConfigBrowserVersion,
				plugins,
				evt.ClientIP,
				evt.AcceptLang,
				s.matomoSalt,
				"",         // fingerprintHash not implemented yet
				evt.SiteID, // idSite for per-site fingerprinting
			)
			state.ConfigID = configID

			enriched := &cache.EnrichedFields{
				// Device detection
				ConfigBrowserName:    evt.ConfigBrowserName,
				ConfigBrowserVersion: evt.ConfigBrowserVersion,
				ConfigBrowserEngine:  evt.ConfigBrowserEngine,
				ConfigOS:             evt.ConfigOS,
				ConfigOSVersion:      evt.ConfigOSVersion,
				ConfigDeviceType:     evt.ConfigDeviceType,
				ConfigDeviceBrand:    evt.ConfigDeviceBrand,
				ConfigDeviceModel:    evt.ConfigDeviceModel,
				ConfigClientType:     evt.ConfigClientType,
				// Plugin detection
				ConfigCookie:       evt.ConfigCookie,
				ConfigFlash:        evt.ConfigFlash,
				ConfigJava:         evt.ConfigJava,
				ConfigPDF:          evt.ConfigPDF,
				ConfigQuickTime:    evt.ConfigQuickTime,
				ConfigRealPlayer:   evt.ConfigRealPlayer,
				ConfigSilverlight:  evt.ConfigSilverlight,
				ConfigWindowsMedia: evt.ConfigWindowsMedia,
				// GeoIP
				LocationCountry:   evt.LocationCountry,
				LocationRegion:    evt.LocationRegion,
				LocationCity:      evt.LocationCity,
				LocationLatitude:  evt.LocationLatitude,
				LocationLongitude: evt.LocationLongitude,
				// Referrer
				RefererType:    evt.RefererType,
				RefererName:    evt.RefererName,
				RefererKeyword: evt.RefererKeyword,
				// Visitor local time
				VisitorLocaltime: evt.VisitorLocaltime,
			}
			// Extract custom dimensions from map if available
			if evt.CustomDimensions != nil {
				if v, ok := evt.CustomDimensions[1]; ok {
					enriched.CustomDimension1 = v
				}
				if v, ok := evt.CustomDimensions[2]; ok {
					enriched.CustomDimension2 = v
				}
				if v, ok := evt.CustomDimensions[3]; ok {
					enriched.CustomDimension3 = v
				}
				if v, ok := evt.CustomDimensions[4]; ok {
					enriched.CustomDimension4 = v
				}
				if v, ok := evt.CustomDimensions[5]; ok {
					enriched.CustomDimension5 = v
				}
			}
			s.visitStore.SetInitialFields(
				state,
				evt.UserID,
				evt.UTMSource,
				evt.UTMMedium,
				evt.UTMCampaign,
				evt.UTMContent,
				evt.UTMTerm,
				evt.Referer,
				evt.ScreenRes,
				evt.ClientIP,
				evt.AcceptLang,
				enriched,
			)
		}

		// Calculate time spent
		var timeSpent int
		if !isNewVisit && !evt.IsPing {
			urlID := int64PtrOrNil(evt.ActionURLID)
			nameID := int64PtrOrNil(evt.ActionNameID)
			isSearch := evt.EventType == "search"
			timeSpent, err = s.visitStore.Update(
				ctx, state, evt.EventTime,
				evt.IsEvent(), evt.IsPageview(), isSearch,
				urlID, nameID,
			)
			if err != nil {
				return fmt.Errorf("visit update error: %w", err)
			}
		} else if evt.IsPing {
			if err := s.visitStore.UpdatePing(ctx, state, evt.EventTime); err != nil {
				return fmt.Errorf("visit ping error: %w", err)
			}
			continue // Ping doesn't generate link row
		} else {
			// New visit - save initial state
			if evt.IsPageview() {
				state.PageviewPosition = 1
			}
			if evt.EventType == "search" {
				state.TotalSearches = 1
			}
			if evt.ActionURLID > 0 {
				state.LastActionURLRef = &evt.ActionURLID
				state.EntryActionURL = &evt.ActionURLID
				state.ExitActionURL = &evt.ActionURLID
			}
			if evt.ActionNameID > 0 {
				state.LastActionNameRef = &evt.ActionNameID
				state.EntryActionName = &evt.ActionNameID
				state.ExitActionName = &evt.ActionNameID
			}
			if err := s.visitStore.Save(ctx, state); err != nil {
				return fmt.Errorf("visit save error: %w", err)
			}
		}

		// Build visit row
		vr := buildDomainVisitRow(evt, state)
		visitRows[state.IDVisit] = vr

		// Build link row (also resolves idaction IDs via ActionCache)
		lr, newActions, err := s.buildDomainLinkRow(ctx, evt, state, timeSpent)
		if err != nil {
			return fmt.Errorf("build link row error: %w", err)
		}
		linkRows = append(linkRows, lr)
		actionRows = append(actionRows, newActions...)
	}

	// Insert visits
	if err := s.insertDomainVisits(ctx, visitRows); err != nil {
		return err
	}

	// Insert actions
	if len(actionRows) > 0 {
		if err := s.insertDomainActions(ctx, actionRows); err != nil {
			return err
		}
	}

	// Insert links
	if err := s.insertDomainLinks(ctx, linkRows); err != nil {
		return err
	}

	return nil
}

type domainVisitRow struct {
	IDVisit             int64
	SiteID              int64
	VisitorID           string
	UserID              string
	FirstActionTime     time.Time
	LastActionTime      time.Time
	TotalTime           int
	VisitDate           time.Time
	TotalActions        int
	TotalEvents         int
	TotalInteractions   int
	TotalSearches       int
	GoalConverted       int
	GoalBuyer           int
	RefererType         *int
	RefererName         string
	RefererURL          string
	RefererKeyword      string
	UTMSource           string
	UTMMedium           string
	UTMCampaign         string
	UTMContent          string
	UTMTerm             string
	Resolution          string
	LocationIP          string
	LocationBrowserLang string
	VisitorReturning    int
	VisitorCountVisits  int
	EntryActionURL      *int64
	EntryActionName     *int64
	ExitActionURL       *int64
	ExitActionName      *int64
	ConfigID            string
	// Device detection
	ConfigBrowserName    string
	ConfigBrowserVersion string
	ConfigBrowserEngine  string
	ConfigOS             string
	ConfigOSVersion      string
	ConfigDeviceType     int
	ConfigDeviceBrand    string
	ConfigDeviceModel    string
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
	// Visitor history
	VisitorSecondsSinceFirst *int
	VisitorSecondsSinceLast  *int
	VisitorSecondsSinceOrder *int
	// Visitor local time
	VisitorLocaltime string
	// AI agent
	AIAgentName string
	// Last action link ID
	LastIDLinkVA *int64
	// Custom dimensions
	CustomDimension1 string
	CustomDimension2 string
	CustomDimension3 string
	CustomDimension4 string
	CustomDimension5 string
}

type domainLinkRow struct {
	LinkID             int64
	SiteID             int64
	VisitID            int64
	VisitorID          string
	ServerTime         time.Time
	ActionDate         time.Time
	ActionURL          *int64
	ActionName         *int64
	ActionURLRef       *int64
	ActionNameRef      *int64
	EventCat           *int64
	EventAct           *int64
	CustomFloat        *float64
	SearchCat          string
	SearchCount        *int
	TimeSpentRefAction *int
	TimeSpent          *int
	PageviewPos        *int
	PageviewID         string
	// Performance timing (from pf_* params)
	TimeNetwork       *int
	TimeServer        *int
	TimeTransfer      *int
	TimeDOMProcessing *int
	TimeDOMCompletion *int
	TimeOnLoad        *int
	// Content tracking (idaction IDs from ActionCache)
	IDActionContentName        *int64
	IDActionContentPiece       *int64
	IDActionContentTarget      *int64
	IDActionContentInteraction *int64
	// Product tracking (idaction IDs from ActionCache)
	IDActionProductSKU  *int64
	IDActionProductName *int64
	IDActionProductCat  *int64
	IDActionProductCat2 *int64
	IDActionProductCat3 *int64
	IDActionProductCat4 *int64
	IDActionProductCat5 *int64
	ProductPrice        *float64
	// Custom dimensions
	CustomDimension1 string
	CustomDimension2 string
	CustomDimension3 string
	CustomDimension4 string
	CustomDimension5 string
}

type domainActionRow struct {
	ID        int64
	Name      string
	Hash      int64
	Type      int
	URLPrefix *int
}

func buildDomainVisitRow(evt *domain.Event, state *cache.VisitState) domainVisitRow {
	var refType *int
	if state.RefererType > 0 {
		refType = &state.RefererType
	}

	// Calculate visitor_seconds_since_* if we have history data
	var secsSinceFirst, secsSinceLast, secsSinceOrder *int
	now := state.LastActionTime
	if state.FirstVisitTime != nil {
		secs := int(now.Sub(*state.FirstVisitTime).Seconds())
		secsSinceFirst = &secs
	}
	if state.PreviousVisitTime != nil {
		secs := int(now.Sub(*state.PreviousVisitTime).Seconds())
		secsSinceLast = &secs
	}
	if state.LastOrderTime != nil {
		secs := int(now.Sub(*state.LastOrderTime).Seconds())
		secsSinceOrder = &secs
	}

	return domainVisitRow{
		IDVisit:             state.IDVisit,
		SiteID:              state.SiteID,
		VisitorID:           state.VisitorID,
		UserID:              state.UserID,
		FirstActionTime:     state.FirstActionTime,
		LastActionTime:      state.LastActionTime,
		TotalTime:           state.TotalTime,
		VisitDate:           state.FirstActionTime,
		TotalActions:        state.TotalActions,
		TotalEvents:         state.TotalEvents,
		TotalInteractions:   state.TotalInteractions,
		TotalSearches:       state.TotalSearches,
		GoalConverted:       boolToInt(state.GoalConverted),
		GoalBuyer:           state.GoalBuyer,
		RefererType:         refType,
		RefererName:         state.RefererName,
		RefererURL:          state.RefererURL,
		RefererKeyword:      state.RefererKeyword,
		UTMSource:           state.UTMSource,
		UTMMedium:           state.UTMMedium,
		UTMCampaign:         state.UTMCampaign,
		UTMContent:          state.UTMContent,
		UTMTerm:             state.UTMTerm,
		Resolution:          state.Resolution,
		LocationIP:          defaultIP(state.ClientIP),
		LocationBrowserLang: state.BrowserLang,
		VisitorReturning:    state.VisitorReturning,
		VisitorCountVisits:  state.VisitorCountVisits,
		EntryActionURL:      state.EntryActionURL,
		EntryActionName:     state.EntryActionName,
		ExitActionURL:       state.ExitActionURL,
		ExitActionName:      state.ExitActionName,
		ConfigID:            state.ConfigID,
		// Device detection
		ConfigBrowserName:    state.ConfigBrowserName,
		ConfigBrowserVersion: state.ConfigBrowserVersion,
		ConfigBrowserEngine:  state.ConfigBrowserEngine,
		ConfigOS:             state.ConfigOS,
		ConfigOSVersion:      state.ConfigOSVersion,
		ConfigDeviceType:     state.ConfigDeviceType,
		ConfigDeviceBrand:    state.ConfigDeviceBrand,
		ConfigDeviceModel:    state.ConfigDeviceModel,
		ConfigClientType:     state.ConfigClientType,
		// Plugin detection
		ConfigCookie:       state.ConfigCookie,
		ConfigFlash:        state.ConfigFlash,
		ConfigJava:         state.ConfigJava,
		ConfigPDF:          state.ConfigPDF,
		ConfigQuickTime:    state.ConfigQuickTime,
		ConfigRealPlayer:   state.ConfigRealPlayer,
		ConfigSilverlight:  state.ConfigSilverlight,
		ConfigWindowsMedia: state.ConfigWindowsMedia,
		// GeoIP
		LocationCountry:   state.LocationCountry,
		LocationRegion:    state.LocationRegion,
		LocationCity:      state.LocationCity,
		LocationLatitude:  state.LocationLatitude,
		LocationLongitude: state.LocationLongitude,
		// Visitor history
		VisitorSecondsSinceFirst: secsSinceFirst,
		VisitorSecondsSinceLast:  secsSinceLast,
		VisitorSecondsSinceOrder: secsSinceOrder,
		// Visitor local time
		VisitorLocaltime: state.VisitorLocaltime,
		// AI agent
		AIAgentName: state.AIAgentName,
		// Last action link ID
		LastIDLinkVA: state.LastIDLinkVA,
		// Custom dimensions
		CustomDimension1: state.CustomDimension1,
		CustomDimension2: state.CustomDimension2,
		CustomDimension3: state.CustomDimension3,
		CustomDimension4: state.CustomDimension4,
		CustomDimension5: state.CustomDimension5,
	}
}

func (s *SinkAdapter) buildDomainLinkRow(ctx context.Context, evt *domain.Event, state *cache.VisitState, timeSpent int) (domainLinkRow, []domainActionRow, error) {
	lr := domainLinkRow{
		LinkID:     generateDomainLinkID(evt.EventID),
		SiteID:     evt.SiteID,
		VisitID:    state.IDVisit,
		VisitorID:  evt.VisitorID,
		ServerTime: evt.EventTime,
		ActionDate: evt.EventDate,
		PageviewID: evt.PageviewID,
		// Performance timing (from pf_* params)
		TimeNetwork:       evt.TimeNetwork,
		TimeServer:        evt.TimeServer,
		TimeTransfer:      evt.TimeTransfer,
		TimeDOMProcessing: evt.TimeDOMProcessing,
		TimeDOMCompletion: evt.TimeDOMCompletion,
		TimeOnLoad:        evt.TimeOnLoad,
	}

	// Product price (direct value, not an idaction)
	lr.ProductPrice = evt.ProductPrice

	// Collect all action requests for batch processing (reduces Redis calls from ~13 to 3)
	var actionRequests []cache.ActionRequest

	// Content tracking
	if evt.ContentName != "" {
		actionRequests = append(actionRequests, cache.ActionRequest{Name: evt.ContentName, Type: cache.ActionTypeContentName})
	}
	if evt.ContentPiece != "" {
		actionRequests = append(actionRequests, cache.ActionRequest{Name: evt.ContentPiece, Type: cache.ActionTypeContentPiece})
	}
	if evt.ContentTarget != "" {
		actionRequests = append(actionRequests, cache.ActionRequest{Name: evt.ContentTarget, Type: cache.ActionTypeContentTarget})
	}
	if evt.ContentInteraction != "" {
		actionRequests = append(actionRequests, cache.ActionRequest{Name: evt.ContentInteraction, Type: cache.ActionTypeContentInteraction})
	}

	// Product tracking
	if evt.ProductSKU != "" {
		actionRequests = append(actionRequests, cache.ActionRequest{Name: evt.ProductSKU, Type: cache.ActionTypeEcommerceSKU})
	}
	if evt.ProductName != "" {
		actionRequests = append(actionRequests, cache.ActionRequest{Name: evt.ProductName, Type: cache.ActionTypeEcommerceName})
	}
	// Product categories (up to 5)
	for i, cat := range evt.ProductCategories {
		if cat == "" || i >= 5 {
			continue
		}
		actionRequests = append(actionRequests, cache.ActionRequest{Name: cat, Type: cache.ActionTypeEcommerceCat})
	}

	// Event tracking
	if evt.EventCategory != "" {
		actionRequests = append(actionRequests, cache.ActionRequest{Name: evt.EventCategory, Type: cache.ActionTypeEventCategory})
	}
	if evt.EventAction != "" {
		actionRequests = append(actionRequests, cache.ActionRequest{Name: evt.EventAction, Type: cache.ActionTypeEventAction})
	}

	// Batch resolve all actions in one call (3 Redis round-trips max instead of 13)
	var newActions []domainActionRow
	if len(actionRequests) > 0 {
		resultMap, newEntries, err := s.actionCache.GetOrCreateBatchPipelined(ctx, actionRequests)
		if err != nil {
			return lr, nil, fmt.Errorf("batch action cache error: %w", err)
		}

		// Helper to get entry by name:type key
		getEntry := func(name string, actionType int) *cache.ActionEntry {
			key := fmt.Sprintf("%s:%d", name, actionType)
			return resultMap[key]
		}

		// Map results back to link row fields
		// Content tracking
		if entry := getEntry(evt.ContentName, cache.ActionTypeContentName); entry != nil {
			lr.IDActionContentName = &entry.ID
		}
		if entry := getEntry(evt.ContentPiece, cache.ActionTypeContentPiece); entry != nil {
			lr.IDActionContentPiece = &entry.ID
		}
		if entry := getEntry(evt.ContentTarget, cache.ActionTypeContentTarget); entry != nil {
			lr.IDActionContentTarget = &entry.ID
		}
		if entry := getEntry(evt.ContentInteraction, cache.ActionTypeContentInteraction); entry != nil {
			lr.IDActionContentInteraction = &entry.ID
		}

		// Product tracking
		if entry := getEntry(evt.ProductSKU, cache.ActionTypeEcommerceSKU); entry != nil {
			lr.IDActionProductSKU = &entry.ID
		}
		if entry := getEntry(evt.ProductName, cache.ActionTypeEcommerceName); entry != nil {
			lr.IDActionProductName = &entry.ID
		}
		// Product categories - need to track which categories map to which cat field
		catFieldIdx := 0
		for i, cat := range evt.ProductCategories {
			if cat == "" || i >= 5 {
				continue
			}
			if entry := getEntry(cat, cache.ActionTypeEcommerceCat); entry != nil {
				switch catFieldIdx {
				case 0:
					lr.IDActionProductCat = &entry.ID
				case 1:
					lr.IDActionProductCat2 = &entry.ID
				case 2:
					lr.IDActionProductCat3 = &entry.ID
				case 3:
					lr.IDActionProductCat4 = &entry.ID
				case 4:
					lr.IDActionProductCat5 = &entry.ID
				}
				catFieldIdx++
			}
		}

		// Event tracking
		if entry := getEntry(evt.EventCategory, cache.ActionTypeEventCategory); entry != nil {
			lr.EventCat = &entry.ID
		}
		if entry := getEntry(evt.EventAction, cache.ActionTypeEventAction); entry != nil {
			lr.EventAct = &entry.ID
		}

		// Collect new actions for log_action table insertion
		for _, entry := range newEntries {
			newActions = append(newActions, domainActionRow{
				ID: entry.ID, Name: entry.Name, Hash: entry.Hash, Type: entry.Type, URLPrefix: entry.URLPrefix,
			})
		}
	}

	// Custom dimensions - extract from map
	if evt.CustomDimensions != nil {
		if v, ok := evt.CustomDimensions[1]; ok {
			lr.CustomDimension1 = v
		}
		if v, ok := evt.CustomDimensions[2]; ok {
			lr.CustomDimension2 = v
		}
		if v, ok := evt.CustomDimensions[3]; ok {
			lr.CustomDimension3 = v
		}
		if v, ok := evt.CustomDimensions[4]; ok {
			lr.CustomDimension4 = v
		}
		if v, ok := evt.CustomDimensions[5]; ok {
			lr.CustomDimension5 = v
		}
	}

	if evt.ActionURLID > 0 {
		lr.ActionURL = &evt.ActionURLID
	}
	if evt.ActionNameID > 0 {
		lr.ActionName = &evt.ActionNameID
	}

	// Set referrer action IDs from previous action
	lr.ActionURLRef = state.LastActionURLRef
	lr.ActionNameRef = state.LastActionNameRef

	if timeSpent > 0 {
		lr.TimeSpentRefAction = &timeSpent
		lr.TimeSpent = &timeSpent
	}

	if evt.IsPageview() && state.PageviewPosition > 0 {
		lr.PageviewPos = &state.PageviewPosition
	}

	if evt.EventValue != nil {
		lr.CustomFloat = evt.EventValue
	}

	if evt.SearchCategory != "" {
		lr.SearchCat = evt.SearchCategory
	}
	if evt.SearchCount != nil {
		lr.SearchCount = evt.SearchCount
	}

	return lr, newActions, nil
}

func generateDomainLinkID(eventID string) int64 {
	h := fnv64a(eventID)
	return int64(h & 0x7FFFFFFFFFFFFFFF)
}

func int64PtrOrNil(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *SinkAdapter) insertDomainVisits(ctx context.Context, rows map[int64]domainVisitRow) error {
	if len(rows) == 0 {
		return nil
	}

	// PHP Matomo log_visit 字段 - 完全对齐 PHP 表结构
	cols := []string{
		"idvisit", "idsite", "idvisitor", "visit_last_action_time", "config_id", "location_ip",
		// 访客标识
		"profilable", "user_id", "visit_first_action_time",
		// 目标/购买
		"visit_goal_buyer", "visit_goal_converted",
		// 访客历史
		"visitor_returning", "visitor_seconds_since_first", "visitor_seconds_since_order", "visitor_count_visits",
		// Entry/Exit actions
		"visit_entry_idaction_name", "visit_entry_idaction_url", "visit_exit_idaction_name", "visit_exit_idaction_url",
		// 访问统计
		"visit_total_actions", "visit_total_interactions", "visit_total_searches",
		// 来源 (Referer)
		"referer_keyword", "referer_name", "referer_type", "referer_url",
		// 浏览器/语言
		"location_browser_lang", "config_browser_engine", "config_browser_name", "config_browser_version",
		// 客户端类型
		"config_client_type",
		// 设备信息
		"config_device_brand", "config_device_model", "config_device_type",
		// 操作系统
		"config_os", "config_os_version",
		// 事件/时间
		"visit_total_events", "visitor_localtime", "visitor_seconds_since_last",
		// 分辨率/插件
		"config_resolution", "config_cookie", "config_flash", "config_java", "config_pdf",
		"config_quicktime", "config_realplayer", "config_silverlight", "config_windowsmedia",
		// 访问时长
		"visit_total_time",
		// 地理位置
		"location_city", "location_country", "location_latitude", "location_longitude", "location_region",
		// 最后动作
		"last_idlink_va",
		// AI 代理
		"ai_agent_name",
		// 自定义维度
		"custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4", "custom_dimension_5",
	}

	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []interface{}

	for _, r := range rows {
		placeholders = append(placeholders, valuePlaceholder)
		// Convert to BINARY types for PHP Matomo compatibility
		visitorBin := HexToBinaryOrNil(r.VisitorID)
		configIDBin := HexToBinaryOrNil(r.ConfigID)
		locationIPBin := IPToBinaryOrNil(r.LocationIP)

		// profilable: 1 if visitor has cookie, 0 otherwise
		profilable := 0
		if r.VisitorID != "" {
			profilable = 1
		}

		args = append(args,
			r.IDVisit, r.SiteID, visitorBin, r.LastActionTime, configIDBin, locationIPBin,
			// 访客标识
			profilable, nilIfEmpty(r.UserID), r.FirstActionTime,
			// 目标/购买
			nilIfZeroInt(r.GoalBuyer), r.GoalConverted, // visit_goal_buyer, visit_goal_converted
			// 访客历史
			r.VisitorReturning, r.VisitorSecondsSinceFirst, r.VisitorSecondsSinceOrder, r.VisitorCountVisits,
			// Entry/Exit actions
			r.EntryActionName, r.EntryActionURL, r.ExitActionName, r.ExitActionURL,
			// 访问统计
			r.TotalActions, r.TotalInteractions, r.TotalSearches,
			// 来源 (Referer)
			nilIfEmpty(r.RefererKeyword), nilIfEmpty(r.RefererName), r.RefererType, nilIfEmpty(r.RefererURL),
			// 浏览器/语言
			nilIfEmpty(r.LocationBrowserLang), nilIfEmpty(r.ConfigBrowserEngine), nilIfEmpty(r.ConfigBrowserName), nilIfEmpty(r.ConfigBrowserVersion),
			// 客户端类型
			nilIfZeroInt(r.ConfigClientType),
			// 设备信息
			nilIfEmpty(r.ConfigDeviceBrand), nilIfEmpty(r.ConfigDeviceModel), nilIfZeroInt(r.ConfigDeviceType),
			// 操作系统
			nilIfEmpty(r.ConfigOS), nilIfEmpty(r.ConfigOSVersion),
			// 事件/时间
			r.TotalEvents, nilIfEmpty(r.VisitorLocaltime), r.VisitorSecondsSinceLast,
			// 分辨率/插件
			nilIfEmpty(r.Resolution), r.ConfigCookie, r.ConfigFlash, r.ConfigJava, r.ConfigPDF,
			r.ConfigQuickTime, r.ConfigRealPlayer, r.ConfigSilverlight, r.ConfigWindowsMedia,
			// 访问时长
			r.TotalTime,
			// 地理位置
			nilIfEmpty(r.LocationCity), nilIfEmpty(r.LocationCountry), nilIfZeroFloat(r.LocationLatitude), nilIfZeroFloat(r.LocationLongitude), nilIfEmpty(r.LocationRegion),
			// 最后动作
			r.LastIDLinkVA,
			// AI 代理
			nilIfEmpty(r.AIAgentName),
			// 自定义维度
			nilIfEmpty(r.CustomDimension1), nilIfEmpty(r.CustomDimension2), nilIfEmpty(r.CustomDimension3), nilIfEmpty(r.CustomDimension4), nilIfEmpty(r.CustomDimension5),
		)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s",
		s.logVisitTable,
		strings.Join(cols, ","),
		strings.Join(placeholders, ","),
	)

	_, err := s.db.db.ExecContext(ctx, stmt, args...)
	return err
}

func (s *SinkAdapter) insertDomainActions(ctx context.Context, rows []domainActionRow) error {
	if len(rows) == 0 {
		return nil
	}

	cols := []string{"idaction", "name", "hash", "type", "url_prefix"}
	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []interface{}

	for _, r := range rows {
		placeholders = append(placeholders, valuePlaceholder)
		args = append(args, r.ID, r.Name, r.Hash, r.Type, r.URLPrefix)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s",
		s.logActionTable,
		strings.Join(cols, ","),
		strings.Join(placeholders, ","),
	)

	_, err := s.db.db.ExecContext(ctx, stmt, args...)
	return err
}

func (s *SinkAdapter) insertDomainLinks(ctx context.Context, rows []domainLinkRow) error {
	if len(rows) == 0 {
		return nil
	}

	// PHP Matomo log_link_visit_action 字段 - 完全对齐 PHP 表结构
	cols := []string{
		"idlink_va", "idsite", "idvisitor", "idvisit",
		"idaction_url_ref", "idaction_name_ref", "custom_float",
		"pageview_position", "server_time", "idpageview",
		"idaction_name", "idaction_url", "search_cat", "search_count",
		"time_spent_ref_action",
		// Product tracking
		"idaction_product_cat", "idaction_product_cat2", "idaction_product_cat3",
		"idaction_product_cat4", "idaction_product_cat5",
		"idaction_product_name", "product_price", "idaction_product_sku",
		// Event tracking
		"idaction_event_action", "idaction_event_category",
		// Content tracking
		"idaction_content_interaction", "idaction_content_name",
		"idaction_content_piece", "idaction_content_target",
		// Performance timing
		"time_dom_completion", "time_dom_processing", "time_network",
		"time_on_load", "time_server", "time_transfer",
		// Time spent
		"time_spent",
		// 自定义维度
		"custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4", "custom_dimension_5",
	}

	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []interface{}

	for _, r := range rows {
		placeholders = append(placeholders, valuePlaceholder)
		// Convert to BINARY type for PHP Matomo compatibility
		visitorBin := HexToBinaryOrNil(r.VisitorID)

		args = append(args,
			r.LinkID, r.SiteID, visitorBin, r.VisitID,
			r.ActionURLRef, r.ActionNameRef, r.CustomFloat,
			r.PageviewPos, r.ServerTime, nilIfEmpty(r.PageviewID),
			r.ActionName, r.ActionURL, nilIfEmpty(r.SearchCat), r.SearchCount,
			r.TimeSpentRefAction,
			// Product tracking (idaction IDs resolved via ActionCache)
			r.IDActionProductCat, r.IDActionProductCat2, r.IDActionProductCat3,
			r.IDActionProductCat4, r.IDActionProductCat5,
			r.IDActionProductName, r.ProductPrice, r.IDActionProductSKU,
			// Event tracking (idaction IDs resolved via ActionCache)
			r.EventAct, r.EventCat,
			// Content tracking (idaction IDs resolved via ActionCache)
			r.IDActionContentInteraction, r.IDActionContentName,
			r.IDActionContentPiece, r.IDActionContentTarget,
			// Performance timing (from pf_* params)
			r.TimeDOMCompletion, r.TimeDOMProcessing, r.TimeNetwork,
			r.TimeOnLoad, r.TimeServer, r.TimeTransfer,
			// Time spent
			r.TimeSpent,
			// 自定义维度
			nilIfEmpty(r.CustomDimension1), nilIfEmpty(r.CustomDimension2),
			nilIfEmpty(r.CustomDimension3), nilIfEmpty(r.CustomDimension4), nilIfEmpty(r.CustomDimension5),
		)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s",
		s.logLinkTable,
		strings.Join(cols, ","),
		strings.Join(placeholders, ","),
	)

	_, err := s.db.db.ExecContext(ctx, stmt, args...)
	return err
}

// InsertConversions writes conversion results to StarRocks.
func (s *SinkAdapter) InsertConversions(ctx context.Context, result *domain.GoalConversionResult) error {
	if result == nil || !result.HasConversions() {
		return nil
	}

	// Insert conversions
	if err := s.insertConversions(ctx, result.Conversions); err != nil {
		return fmt.Errorf("insert conversions: %w", err)
	}

	// Insert items
	if result.HasItems() {
		if err := s.insertConversionItems(ctx, result.Items); err != nil {
			return fmt.Errorf("insert conversion items: %w", err)
		}
	}

	return nil
}

func (s *SinkAdapter) insertConversions(ctx context.Context, conversions []*domain.Conversion) error {
	if len(conversions) == 0 || s.conversionTable == "" {
		return nil
	}

	// PHP Matomo log_conversion 字段 - 完全对齐 PHP 表结构
	cols := []string{
		"idvisit", "idsite", "idvisitor", "server_time",
		"idaction_url", "idlink_va", "idgoal", "buster",
		"idorder", "items", "url", "revenue",
		"revenue_shipping", "revenue_subtotal", "revenue_tax", "revenue_discount",
		"pageviews_before",
		// 访客历史
		"visitor_returning", "visitor_seconds_since_first", "visitor_seconds_since_order", "visitor_count_visits",
		// 来源
		"referer_keyword", "referer_name", "referer_type",
		// 设备信息
		"config_browser_name", "config_client_type",
		"config_device_brand", "config_device_model", "config_device_type",
		// 地理位置
		"location_city", "location_country", "location_latitude", "location_longitude", "location_region",
		// 自定义维度
		"custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4", "custom_dimension_5",
	}

	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []interface{}

	for _, c := range conversions {
		placeholders = append(placeholders, valuePlaceholder)
		// Convert to BINARY types for PHP Matomo compatibility
		visitorBin := HexToBinaryOrNil(c.VisitorID)

		args = append(args,
			c.IDVisit, c.IDSite, visitorBin, c.ServerTime,
			c.IDActionURL, nil, c.IDGoal, 0, // idlink_va, buster
			nilIfEmpty(c.OrderID), c.Items, c.URL, c.Revenue,
			c.RevenueShipping, c.RevenueSubtotal, c.RevenueTax, c.RevenueDiscount,
			nil, // pageviews_before
			// 访客历史
			c.VisitorReturning, nil, nil, c.VisitorCountVisits, // visitor_seconds_since_first/order
			// 来源
			nilIfEmpty(c.RefererKeyword), nilIfEmpty(c.RefererName), c.RefererType,
			// 设备信息 - all nil for now
			nil, nil, nil, nil, nil,
			// 地理位置 - all nil for now
			nil, nil, nil, nil, nil,
			// 自定义维度
			nil, nil, nil, nil, nil, // custom_dimension_1-5
		)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s",
		s.conversionTable,
		strings.Join(cols, ","),
		strings.Join(placeholders, ","),
	)

	_, err := s.db.db.ExecContext(ctx, stmt, args...)
	return err
}

func (s *SinkAdapter) insertConversionItems(ctx context.Context, items []*domain.ConversionItem) error {
	if len(items) == 0 || s.conversionItemTable == "" {
		return nil
	}

	// PHP Matomo log_conversion_item 字段 - 完全对齐 PHP 表结构
	cols := []string{
		"idsite", "idvisitor", "server_time", "idvisit", "idorder",
		"idaction_sku", "idaction_name", "idaction_category",
		"idaction_category2", "idaction_category3", "idaction_category4", "idaction_category5",
		"price", "quantity", "deleted",
	}

	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []interface{}

	for _, item := range items {
		placeholders = append(placeholders, valuePlaceholder)
		// Convert to BINARY type for PHP Matomo compatibility
		visitorBin := HexToBinaryOrNil(item.VisitorID)

		// PHP requires all idaction_* fields to be NOT NULL, values default to 0 in Go struct
		args = append(args,
			item.IDSite, visitorBin, item.ServerTime, item.IDVisit, item.IDOrder,
			item.IDActionSKU,
			item.IDActionName, item.IDActionCategory,
			item.IDActionCategory2, item.IDActionCategory3,
			item.IDActionCategory4, item.IDActionCategory5,
			item.Price, item.Quantity, boolToInt(item.Deleted),
		)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s",
		s.conversionItemTable,
		strings.Join(cols, ","),
		strings.Join(placeholders, ","),
	)

	_, err := s.db.db.ExecContext(ctx, stmt, args...)
	return err
}

func nilIfZero(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// truncateString truncates a string to maxLen characters.
// Returns the original string if it's shorter than maxLen.
func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}

func nilIfZeroInt(v int) *int {
	if v == 0 {
		return nil
	}
	return &v
}

func nilIfZeroFloat(v float64) *float64 {
	if v == 0 {
		return nil
	}
	return &v
}

func zeroIfNil(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}
