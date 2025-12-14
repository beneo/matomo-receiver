package starrocks

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/tracker/fingerprint"
)

// StreamLoadMultiTableSink 使用 Stream Load HTTP API 写入多表
// 相比 INSERT 模式，吞吐量可提升 10-100x
type StreamLoadMultiTableSink struct {
	streamClient   *StreamLoadClient
	logVisitTable  string
	logActionTable string
	logLinkTable   string
	visitStore     *cache.VisitStateStore
	actionCache    *cache.ActionCache
	matomoSalt     string // Global salt for config_id generation
}

// NewStreamLoadMultiTableSink 创建使用 Stream Load 的多表 Sink
func NewStreamLoadMultiTableSink(
	streamClient *StreamLoadClient,
	visitTable, actionTable, linkTable string,
	visitStore *cache.VisitStateStore,
	actionCache *cache.ActionCache,
	matomoSalt string,
) *StreamLoadMultiTableSink {
	return &StreamLoadMultiTableSink{
		streamClient:   streamClient,
		logVisitTable:  visitTable,
		logActionTable: actionTable,
		logLinkTable:   linkTable,
		visitStore:     visitStore,
		actionCache:    actionCache,
		matomoSalt:     matomoSalt,
	}
}

// streamLoadActionRow Stream Load 格式的 action 行
type streamLoadActionRow struct {
	IDAction  int64  `json:"idaction"`
	Name      string `json:"name"`
	Hash      int64  `json:"hash"`
	Type      int    `json:"type"`
	URLPrefix *int   `json:"url_prefix,omitempty"`
}

// streamLoadVisitRow Stream Load 格式的 visit 行
type streamLoadVisitRow struct {
	IDVisit             int64   `json:"idvisit"`
	IDSite              int64   `json:"idsite"`
	VisitorID           string  `json:"visitor_id"`
	UserID              string  `json:"user_id,omitempty"`
	VisitFirstActionTime string `json:"visit_first_action_time"`
	VisitLastActionTime  string `json:"visit_last_action_time"`
	VisitTotalTime      int     `json:"visit_total_time"`
	VisitTotalActions   int     `json:"visit_total_actions"`
	VisitTotalEvents    int     `json:"visit_total_events,omitempty"`
	// UTM
	RefererName    string `json:"referer_name,omitempty"`
	RefererKeyword string `json:"referer_keyword,omitempty"`
	RefererType    int    `json:"referer_type,omitempty"`
	// Device
	ConfigBrowserName    string `json:"config_browser_name,omitempty"`
	ConfigBrowserVersion string `json:"config_browser_version,omitempty"`
	ConfigOS             string `json:"config_os,omitempty"`
	ConfigOSVersion      string `json:"config_os_version,omitempty"`
	ConfigDeviceType     int    `json:"config_device_type,omitempty"`
	ConfigResolution     string `json:"config_resolution,omitempty"`
	// Location
	LocationCountry   string  `json:"location_country,omitempty"`
	LocationRegion    string  `json:"location_region,omitempty"`
	LocationCity      string  `json:"location_city,omitempty"`
	LocationLatitude  float64 `json:"location_latitude,omitempty"`
	LocationLongitude float64 `json:"location_longitude,omitempty"`
	// Entry/Exit
	VisitEntryIDActionURL  *int64 `json:"visit_entry_idaction_url,omitempty"`
	VisitEntryIDActionName *int64 `json:"visit_entry_idaction_name,omitempty"`
	VisitExitIDActionURL   *int64 `json:"visit_exit_idaction_url,omitempty"`
	VisitExitIDActionName  *int64 `json:"visit_exit_idaction_name,omitempty"`
}

// streamLoadLinkRow Stream Load 格式的 link 行
type streamLoadLinkRow struct {
	IDLinkVA           int64   `json:"idlink_va"`
	IDSite             int64   `json:"idsite"`
	IDVisit            int64   `json:"idvisit"`
	IDActionURL        *int64  `json:"idaction_url,omitempty"`
	IDActionName       *int64  `json:"idaction_name,omitempty"`
	IDActionURLRef     *int64  `json:"idaction_url_ref,omitempty"`
	IDActionNameRef    *int64  `json:"idaction_name_ref,omitempty"`
	IDActionEventCat   *int64  `json:"idaction_event_category,omitempty"`
	IDActionEventAct   *int64  `json:"idaction_event_action,omitempty"`
	TimeSpentRefAction *int    `json:"time_spent_ref_action,omitempty"`
	ServerTime         string  `json:"server_time"`
	PageviewPosition   *int    `json:"pageview_position,omitempty"`
	IDPageview         *string `json:"idpageview,omitempty"`
}

// Insert 使用 Stream Load 批量写入事件到多表
func (m *StreamLoadMultiTableSink) Insert(ctx context.Context, events []model.Event) error {
	if len(events) == 0 {
		return nil
	}

	// 使用 Pipeline 批量获取所有 action IDs
	actionMap, newActionEntries, err := m.collectAllActionsBatch(ctx, events)
	if err != nil {
		return fmt.Errorf("collect actions batch error: %w", err)
	}

	// 转换为 Stream Load 格式
	var actionRows []streamLoadActionRow
	for _, entry := range newActionEntries {
		actionRows = append(actionRows, streamLoadActionRow{
			IDAction:  entry.ID,
			Name:      entry.Name,
			Hash:      entry.Hash,
			Type:      entry.Type,
			URLPrefix: entry.URLPrefix,
		})
	}

	visitRows := make(map[int64]streamLoadVisitRow)
	var linkRows []streamLoadLinkRow
	var linkIDCounter int64

	for _, evt := range events {
		evt.EnsureTimestamps(time.Now())

		isEvent := evt.EventType == "event"
		isPageview := evt.EventType == "pageview"
		isSearch := evt.EventType == "search"

		// Get visit state - prefer using IDVisit from tracker to avoid race condition
		var state *cache.VisitState
		var isNewVisit bool
		var err error

		if evt.IDVisit > 0 {
			// Tracker already created/retrieved visit, just get the state
			state, err = m.visitStore.Get(ctx, evt.SiteID, evt.VisitorID, evt.EventTime)
			if err != nil {
				// Redis state expired or not found - fallback to GetOrCreate
				state, isNewVisit, err = m.visitStore.GetOrCreate(
					ctx, evt.SiteID, evt.VisitorID, evt.EventTime, isEvent, false,
				)
			}
		} else {
			// Legacy path: no IDVisit from tracker
			state, isNewVisit, err = m.visitStore.GetOrCreate(
				ctx, evt.SiteID, evt.VisitorID, evt.EventTime, isEvent, evt.NewVisit,
			)
		}
		if err != nil {
			return fmt.Errorf("visit state error: %w", err)
		}

		// Lookup action refs
		refs := m.lookupActionRefs(evt, actionMap)

		// Set initial fields on new visit OR if device fields are not yet set
		// (tracker may create visit without setting device fields)
		shouldSetInitialFields := isNewVisit || state.ConfigBrowserName == ""
		if shouldSetInitialFields {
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
				m.matomoSalt,
				"",         // fingerprintHash not implemented yet
				evt.SiteID, // idSite for per-site fingerprinting
			)
			state.ConfigID = configID

			enriched := &cache.EnrichedFields{
				ConfigBrowserName:    evt.ConfigBrowserName,
				ConfigBrowserVersion: evt.ConfigBrowserVersion,
				ConfigOS:             evt.ConfigOS,
				ConfigOSVersion:      evt.ConfigOSVersion,
				ConfigDeviceType:     evt.ConfigDeviceType,
				ConfigDeviceBrand:    evt.ConfigDeviceBrand,
				ConfigDeviceModel:    evt.ConfigDeviceModel,
				ConfigBrowserEngine:  evt.ConfigBrowserEngine,
				ConfigClientType:     evt.ConfigClientType,
				LocationCountry:      evt.LocationCountry,
				LocationRegion:       evt.LocationRegion,
				LocationCity:         evt.LocationCity,
				LocationLatitude:     evt.LocationLatitude,
				LocationLongitude:    evt.LocationLongitude,
				RefererType:          evt.RefererType,
				RefererName:          evt.RefererName,
				RefererKeyword:       evt.RefererKeyword,
			}
			m.visitStore.SetInitialFields(
				state, evt.UserID,
				evt.UTMSource, evt.UTMMedium, evt.UTMCampaign, evt.UTMContent, evt.UTMTerm,
				evt.Referer, evt.ScreenRes, evt.ClientIP, evt.AcceptLang, enriched,
			)
		}

		// Update UserID if not set initially but provided in subsequent request
		if state.UserID == "" && evt.UserID != "" {
			state.UserID = evt.UserID
		}

		// Capture previous action refs BEFORE Update changes them
		// These will be used for idaction_url_ref and idaction_name_ref in link_visit_action
		prevURLRef := state.LastActionURLRef
		prevNameRef := state.LastActionNameRef

		// Update visit state
		var timeSpent int
		if !isNewVisit {
			timeSpent, err = m.visitStore.Update(ctx, state, evt.EventTime, isEvent, isPageview, isSearch, refs.urlID, refs.nameID)
			if err != nil {
				return fmt.Errorf("visit update error: %w", err)
			}
		} else {
			if isPageview {
				state.PageviewPosition = 1
			}
			if isSearch {
				state.TotalSearches = 1
			}
			state.EntryActionURL = refs.urlID
			state.EntryActionName = refs.nameID
			state.ExitActionURL = refs.urlID
			state.ExitActionName = refs.nameID
			// Set LastActionURLRef/NameRef for next action's referrer
			state.LastActionURLRef = refs.urlID
			state.LastActionNameRef = refs.nameID
			if err := m.visitStore.Save(ctx, state); err != nil {
				return fmt.Errorf("visit save error: %w", err)
			}
		}

		// Build visit row
		visitRows[state.IDVisit] = streamLoadVisitRow{
			IDVisit:              state.IDVisit,
			IDSite:               state.SiteID,
			VisitorID:            state.VisitorID,
			UserID:               state.UserID,
			VisitFirstActionTime: state.FirstActionTime.Format("2006-01-02 15:04:05"),
			VisitLastActionTime:  state.LastActionTime.Format("2006-01-02 15:04:05"),
			VisitTotalTime:       state.TotalTime,
			VisitTotalActions:    state.TotalActions,
			VisitTotalEvents:     state.TotalEvents,
			RefererName:          state.RefererName,
			RefererKeyword:       state.RefererKeyword,
			RefererType:          state.RefererType,
			ConfigBrowserName:    state.ConfigBrowserName,
			ConfigBrowserVersion: state.ConfigBrowserVersion,
			ConfigOS:             state.ConfigOS,
			ConfigOSVersion:      state.ConfigOSVersion,
			ConfigDeviceType:     state.ConfigDeviceType,
			ConfigResolution:     state.Resolution,
			LocationCountry:      state.LocationCountry,
			LocationRegion:       state.LocationRegion,
			LocationCity:         state.LocationCity,
			LocationLatitude:     state.LocationLatitude,
			LocationLongitude:    state.LocationLongitude,
			VisitEntryIDActionURL:  state.EntryActionURL,
			VisitEntryIDActionName: state.EntryActionName,
			VisitExitIDActionURL:   state.ExitActionURL,
			VisitExitIDActionName:  state.ExitActionName,
		}

		// Build link row
		linkIDCounter++
		var pageviewPos *int
		if isPageview {
			pos := state.PageviewPosition
			pageviewPos = &pos
		}
		// Extract first 6 characters from pv_id parameter
		var idpageview *string
		if evt.PageviewID != "" {
			truncated := truncateString(evt.PageviewID, 6)
			idpageview = &truncated
		}
		linkRows = append(linkRows, streamLoadLinkRow{
			IDLinkVA:           linkIDCounter,
			IDSite:             evt.SiteID,
			IDVisit:            state.IDVisit,
			IDActionURL:        refs.urlID,
			IDActionName:       refs.nameID,
			IDActionURLRef:     prevURLRef,
			IDActionNameRef:    prevNameRef,
			IDActionEventCat:   refs.catID,
			IDActionEventAct:   refs.actID,
			TimeSpentRefAction: intPtr(timeSpent),
			ServerTime:         evt.EventTime.Format("2006-01-02 15:04:05"),
			PageviewPosition:   pageviewPos,
			IDPageview:         idpageview,
		})
	}

	// 并行 Stream Load 写入
	g, gCtx := errgroup.WithContext(ctx)

	if len(actionRows) > 0 {
		rows := actionRows
		g.Go(func() error {
			_, err := m.streamClient.LoadJSON(gCtx, m.logActionTable, rows)
			return err
		})
	}

	if len(visitRows) > 0 {
		// 转换 map 为 slice
		var rows []streamLoadVisitRow
		for _, r := range visitRows {
			rows = append(rows, r)
		}
		g.Go(func() error {
			_, err := m.streamClient.LoadJSON(gCtx, m.logVisitTable, rows)
			return err
		})
	}

	if len(linkRows) > 0 {
		rows := linkRows
		g.Go(func() error {
			_, err := m.streamClient.LoadJSON(gCtx, m.logLinkTable, rows)
			return err
		})
	}

	return g.Wait()
}

// collectAllActionsBatch 批量收集 actions（复用 MultiTableSink 的逻辑）
func (m *StreamLoadMultiTableSink) collectAllActionsBatch(ctx context.Context, events []model.Event) (map[string]*cache.ActionEntry, []*cache.ActionEntry, error) {
	var allActions []cache.ActionRequest
	for _, evt := range events {
		if evt.URL != "" {
			allActions = append(allActions, cache.ActionRequest{Name: evt.URL, Type: cache.ActionTypeURL})
		}
		if evt.ActionName != "" {
			allActions = append(allActions, cache.ActionRequest{Name: evt.ActionName, Type: cache.ActionTypePageTitle})
		}
		if evt.EventCategory != "" {
			allActions = append(allActions, cache.ActionRequest{Name: evt.EventCategory, Type: cache.ActionTypeEventCategory})
		}
		if evt.EventAction != "" {
			allActions = append(allActions, cache.ActionRequest{Name: evt.EventAction, Type: cache.ActionTypeEventAction})
		}
		if evt.LinkURL != "" {
			allActions = append(allActions, cache.ActionRequest{Name: evt.LinkURL, Type: cache.ActionTypeOutlink})
		}
		if evt.DownloadURL != "" {
			allActions = append(allActions, cache.ActionRequest{Name: evt.DownloadURL, Type: cache.ActionTypeDownload})
		}
		if evt.SearchKeyword != "" {
			allActions = append(allActions, cache.ActionRequest{Name: evt.SearchKeyword, Type: cache.ActionTypeSiteSearch})
		}
	}

	return m.actionCache.GetOrCreateBatchPipelined(ctx, allActions)
}

// lookupActionRefs 从 map 中查找 action refs
func (m *StreamLoadMultiTableSink) lookupActionRefs(evt model.Event, actionMap map[string]*cache.ActionEntry) actionRefs {
	refs := actionRefs{}
	lookup := func(name string, actionType int) *int64 {
		if name == "" {
			return nil
		}
		key := fmt.Sprintf("%s:%d", name, actionType)
		if entry, ok := actionMap[key]; ok {
			return &entry.ID
		}
		return nil
	}

	refs.urlID = lookup(evt.URL, cache.ActionTypeURL)
	refs.nameID = lookup(evt.ActionName, cache.ActionTypePageTitle)
	refs.catID = lookup(evt.EventCategory, cache.ActionTypeEventCategory)
	refs.actID = lookup(evt.EventAction, cache.ActionTypeEventAction)
	refs.outlinkID = lookup(evt.LinkURL, cache.ActionTypeOutlink)
	refs.downloadID = lookup(evt.DownloadURL, cache.ActionTypeDownload)
	refs.searchID = lookup(evt.SearchKeyword, cache.ActionTypeSiteSearch)

	return refs
}

// 注意：intPtr 辅助函数已在 conversion.go 中定义
