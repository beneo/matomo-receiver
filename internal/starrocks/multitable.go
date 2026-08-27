package starrocks

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/common/hlog"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sync/errgroup"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/beneo/matomo-receiver/internal/tracker"
	"github.com/beneo/matomo-receiver/internal/tracker/fingerprint"
)

// MultiTableSink writes events into Matomo-compatible log_* tables in StarRocks.
// It uses Redis for visit state management and action ID caching.
type MultiTableSink struct {
	db                  *Client
	logVisitTable       string
	logActionTable      string
	logLinkTable        string
	visitStore          *cache.VisitStateStore
	actionCache         *cache.ActionCache
	conversionWriter    *ConversionWriter
	streamClient        *StreamLoadClient
	recoveryStore       *BatchRecoveryStore
	goalProvider        GoalProvider
	ecommerceCartSource EcommerceCartFactSource
	orderGuard          *tracker.OrderGuard
	matomoSalt          string // Global salt for config_id generation
}

type preparedMultiTableBatch struct {
	sink                   *MultiTableSink
	actionRows             []actionRow
	actionRowEventIDs      [][]string
	visitRows              []visitRow
	visitRowEventIDs       [][]string
	linkRows               []linkRow
	linkRowEventIDs        [][]string
	conversionRows         []ConversionRow
	conversionRowEventIDs  [][]string
	conversionItemRows     []ConversionItemRow
	conversionItemEventIDs [][]string
	publishActionEntries   []*cache.ActionEntry
	visitBatch             *cache.VisitBatch
	useStreamLoad          bool
	streamWrites           []*fixedStreamWrite
	batchID                string
	eventIDs               []string
	hitCount               int
	statePublication       cache.StatePublication
	recoveryRecord         *batchRecoveryRecord
	recoverySaved          atomic.Bool
	orderKeys              []tracker.OrderKey
}

// NewMultiTableSink constructs a multi-table sink using an existing StarRocks client.
func NewMultiTableSink(
	client *Client,
	visitTable, actionTable, linkTable string,
	visitStore *cache.VisitStateStore,
	actionCache *cache.ActionCache,
) *MultiTableSink {
	return &MultiTableSink{
		db:             client,
		logVisitTable:  visitTable,
		logActionTable: actionTable,
		logLinkTable:   linkTable,
		visitStore:     visitStore,
		actionCache:    actionCache,
	}
}

// NewMultiTableSinkWithConversions constructs a multi-table sink with conversion support.
func NewMultiTableSinkWithConversions(
	client *Client,
	visitTable, actionTable, linkTable, conversionTable, conversionOrderTable, conversionItemTable string,
	visitStore *cache.VisitStateStore,
	actionCache *cache.ActionCache,
	visitorProfileStore *cache.VisitorProfileStore,
) *MultiTableSink {
	sink := NewMultiTableSink(client, visitTable, actionTable, linkTable, visitStore, actionCache)
	if conversionTable != "" && conversionOrderTable != "" && conversionItemTable != "" {
		sink.conversionWriter = NewConversionWriter(client.db, conversionTable, conversionOrderTable, conversionItemTable, actionCache, visitorProfileStore)
	}
	return sink
}

// SetMatomoSalt sets the global salt for config_id generation.
func (m *MultiTableSink) SetMatomoSalt(salt string) {
	m.matomoSalt = salt
}

// SetGoalProvider installs the cached, source-backed goal configuration used
// during asynchronous batch translation.
func (m *MultiTableSink) SetGoalProvider(provider GoalProvider) {
	m.goalProvider = provider
}

// SetEcommerceCartFactSource installs the durable cart/item source used when
// a published visit cache does not contain a known cart snapshot.
func (m *MultiTableSink) SetEcommerceCartFactSource(source EcommerceCartFactSource) {
	m.ecommerceCartSource = source
}

// SetOrderGuard installs the intake reservation lifecycle. Reservations stay
// held across retries and are committed only after all writes and Redis state
// publication reach terminal success.
func (m *MultiTableSink) SetOrderGuard(guard *tracker.OrderGuard) {
	m.orderGuard = guard
}

// SetStreamLoadClient selects ordinary synchronous Stream Load for prepared
// batch writes. A nil client keeps the SQL INSERT rollback path.
func (m *MultiTableSink) SetStreamLoadClient(client *StreamLoadClient) {
	m.streamClient = client
}

// Insert maps events into log_action/log_visit/log_link_visit_action and executes batch inserts.
func (m *MultiTableSink) Insert(ctx context.Context, events []model.Event) error {
	prepared, err := m.Prepare(ctx, events)
	if err != nil {
		return err
	}
	return prepared.Write(ctx)
}

// Prepare performs the PHP-to-Go translation exactly once and freezes every
// row and absolute state update before any storage retry starts.
func (m *MultiTableSink) Prepare(ctx context.Context, events []model.Event) (ingest.PreparedBatch, error) {
	if len(events) == 0 {
		return &preparedMultiTableBatch{sink: m}, nil
	}
	now := time.Now()
	validEvents := make([]model.Event, 0, len(events))
	for i := range events {
		event := events[i]
		event.EnsureTimestamps(now)
		if err := validateEventAgainstSupportedSchema(event); err != nil {
			m.releaseOrderReservation(event)
			obs.ObserveBadHits("schema_contract", 1)
			hlog.CtxWarnf(ctx, "isolated invalid hit before batch freeze: event_id=%s reason=%v", event.EventID, err)
			continue
		}
		validEvents = append(validEvents, event)
	}
	if len(validEvents) == 0 {
		return &preparedMultiTableBatch{sink: m}, nil
	}
	events = validEvents
	goalsBySite, err := m.loadBatchGoals(ctx, events)
	if err != nil {
		return nil, fmt.Errorf("load batch goals: %w", err)
	}
	knownGoalEvents := make([]model.Event, 0, len(events))
	for _, event := range events {
		if event.GoalID != nil && *event.GoalID > 0 && findGoal(goalsBySite[event.SiteID], *event.GoalID) == nil {
			m.releaseOrderReservation(event)
			obs.ObserveBadHits("unknown_goal", 1)
			hlog.CtxWarnf(
				ctx,
				"isolated unknown explicit goal before batch freeze: event_id=%s site_id=%d goal_id=%d",
				event.EventID,
				event.SiteID,
				*event.GoalID,
			)
			continue
		}
		knownGoalEvents = append(knownGoalEvents, event)
	}
	if len(knownGoalEvents) == 0 {
		return &preparedMultiTableBatch{sink: m}, nil
	}
	goalRevenueEvents := make([]model.Event, 0, len(knownGoalEvents))
	for _, event := range knownGoalEvents {
		violation, validationErr := validateEventGoalRevenue(event, goalsBySite[event.SiteID])
		if validationErr != nil {
			return nil, fmt.Errorf("validate goal revenue configuration: %w", validationErr)
		}
		if violation != nil {
			m.releaseOrderReservation(event)
			obs.ObserveBadHits("schema_contract", 1)
			hlog.CtxWarnf(ctx, "isolated invalid goal revenue before batch freeze: event_id=%s reason=%v", event.EventID, violation)
			continue
		}
		goalRevenueEvents = append(goalRevenueEvents, event)
	}
	if len(goalRevenueEvents) == 0 {
		return &preparedMultiTableBatch{sink: m}, nil
	}
	events = goalRevenueEvents
	cartFacts, cartFactsLoaded, err := m.loadBatchEcommerceCartFacts(ctx, events)
	if err != nil {
		return nil, fmt.Errorf("load batch ecommerce carts: %w", err)
	}

	// 创建数据库写入 span
	ctx, span := obs.StartSpan(ctx, "starrocks.insert",
		attribute.Int("event_count", len(events)),
	)
	defer span.End()

	// 性能优化：使用 Pipeline 批量获取所有 action IDs
	// 将 N*M 次 Redis 调用减少到 3 次
	actionMap, newActionRows, err := m.collectAllActionsBatch(ctx, events)
	if err != nil {
		return nil, fmt.Errorf("collect all actions batch error: %w", err)
	}
	actionRowEventIDs, err := m.mapActionRowsToEvents(events, actionMap, newActionRows)
	if err != nil {
		return nil, fmt.Errorf("map action rows to source events: %w", err)
	}
	visitBatch := m.visitStore.BeginBatch()
	visitRequests := make([]cache.VisitRequest, 0, len(events))
	for _, event := range events {
		visitRequests = append(visitRequests, cache.VisitRequest{
			SiteID:    event.SiteID,
			VisitorID: event.VisitorID,
			EventTime: event.EventTime,
		})
	}
	if err := visitBatch.Prefetch(ctx, visitRequests); err != nil {
		return nil, fmt.Errorf("prefetch visit batch: %w", err)
	}

	visitRows := make(map[int64]visitRow) // key: idvisit
	visitEventIDs := make(map[int64][]string)
	var linkRows []linkRow
	var linkRowEventIDs [][]string
	var conversionRows []ConversionRow
	var conversionRowEventIDs [][]string
	var conversionItemRows []ConversionItemRow
	var conversionItemEventIDs [][]string

	for _, evt := range events {
		evt.EnsureTimestamps(time.Now())
		if evt.IsPing {
			state, found, err := visitBatch.GetExisting(ctx, evt.SiteID, evt.VisitorID, evt.EventTime)
			if err != nil {
				return nil, fmt.Errorf("ping visit state error: %w", err)
			}
			if !found {
				continue
			}
			totalTime := 1 + int(evt.EventTime.Sub(state.FirstActionTime).Seconds())
			if totalTime < 0 {
				totalTime = 0
			}
			state.TotalTime = totalTime
			visitRows[state.IDVisit] = buildVisitRowFromState(state)
			visitEventIDs[state.IDVisit] = appendUniqueEventID(visitEventIDs[state.IDVisit], evt.EventID)
			continue
		}
		recordsAction := !isActionlessConversionEvent(evt)

		// Determine action type
		isEvent := evt.EventType == "event" && recordsAction
		isPageview := evt.EventType == "pageview" && recordsAction
		isSearch := evt.EventType == "search" && recordsAction
		// Note: outlink, download types are handled via action refs
		_ = evt.EventType == "outlink"  // isOutlink - tracked via refs.outlinkID
		_ = evt.EventType == "download" // isDownload - tracked via refs.downloadID

		state, isNewVisit, err := visitBatch.GetOrCreate(
			ctx,
			evt.SiteID,
			evt.VisitorID,
			evt.UserID,
			evt.EventTime,
			isEvent,
			evt.NewVisit,
			recordsAction,
		)
		if err != nil {
			return nil, fmt.Errorf("visit state error: %w", err)
		}
		if isEcommerceGoalEvent(evt) && !state.EcommerceCartKnown {
			if state.EcommerceCart != nil {
				state.EcommerceCartKnown = true
			} else {
				if !cartFactsLoaded {
					return nil, fmt.Errorf("ecommerce cart fact source is required for uncached visit %d", state.IDVisit)
				}
				state.EcommerceCart = cloneEcommerceCartState(cartFacts[state.IDVisit])
				state.EcommerceCartKnown = true
			}
		}

		// 从预获取的 actionMap 中查找 action refs（无 Redis 调用）
		refs := m.lookupActionRefs(evt, actionMap)

		// 新 visit，或 Redis 里的旧 visit 尚未锁存过初始字段时，执行一次富化写入。
		// 用 InitialFieldsSet 锁存而非判断某个富化结果是否为空：后者在 GeoIP/UA 解析
		// 失败时永远成立，会让每个 hit 都重跑 SetInitialFields，把首次归因覆盖成末次归因。
		shouldSetInitialFields := isNewVisit || !state.InitialFieldsSet
		if shouldSetInitialFields {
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

			// Extract custom dimensions from map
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
			state.ConfigID = fingerprint.GenerateConfigID(
				evt.ConfigOS,
				evt.ConfigBrowserName,
				evt.ConfigBrowserVersion,
				plugins,
				evt.ClientIP,
				evt.AcceptLang,
				m.matomoSalt,
				evt.ScreenRes, // fingerprintHash
				evt.SiteID,    // idSite for per-site fingerprinting
			)

			m.visitStore.SetInitialFields(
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

		// Capture previous action refs BEFORE updating state
		// PHP Matomo: idReferrerActionUrl = visit_exit_idaction_url (from previous action)
		// For first action in visit, refs should be nil (no previous action)
		prevURLRef := state.LastActionURLRef
		prevNameRef := state.LastActionNameRef

		// Calculate time spent on previous action (before updating state)
		var timeSpent int
		if !isNewVisit {
			timeSpent = m.visitStore.UpdateCandidate(
				state,
				evt.EventTime,
				recordsAction,
				isEvent,
				isPageview,
				isSearch,
				refs.urlID,
				refs.nameID,
			)
		} else {
			// For new visits, just save the initial state
			if isPageview {
				state.PageviewPosition = 1
			}
			if isSearch {
				state.TotalSearches = 1
			}
			if recordsAction {
				state.LastActionURLRef = refs.urlID
				state.LastActionNameRef = refs.nameID
				// Set entry and exit actions for first action of new visit (only if IDs are valid)
				if refs.urlID != nil {
					state.EntryActionURL = refs.urlID
					state.ExitActionURL = refs.urlID
				}
				if refs.nameID != nil {
					state.EntryActionName = refs.nameID
					state.ExitActionName = refs.nameID
				}
			}
		}

		// Build visit row from state
		vr := buildVisitRowFromState(state)
		visitRows[state.IDVisit] = vr
		visitEventIDs[state.IDVisit] = appendUniqueEventID(visitEventIDs[state.IDVisit], evt.EventID)

		// Build link row with proper references
		// Pass captured prevURLRef/prevNameRef instead of current state values
		if recordsAction {
			lr := buildLinkRowWithState(evt, refs, state, timeSpent, isPageview, prevURLRef, prevNameRef)
			linkRows = append(linkRows, lr)
			linkRowEventIDs = append(linkRowEventIDs, []string{evt.EventID})

			// Keep the latest link identity in the absolute visit state.
			state.LastIDLinkVA = &lr.LinkID
		}

		// Build conversion candidates without writing. Automatic Goal matching is
		// skipped when this hit is already an explicit/ecommerce conversion.
		if m.conversionWriter != nil {
			candidate, err := m.buildEventConversions(ctx, evt, state, goalsBySite[evt.SiteID], actionMap)
			if err != nil {
				return nil, fmt.Errorf("build conversion candidate: %w", err)
			}
			conversionRows = append(conversionRows, candidate.rows...)
			for range candidate.rows {
				conversionRowEventIDs = append(conversionRowEventIDs, []string{evt.EventID})
			}
			conversionItemRows = append(conversionItemRows, candidate.items...)
			for range candidate.items {
				conversionItemEventIDs = append(conversionItemEventIDs, []string{evt.EventID})
			}
			if len(candidate.rows) > 0 {
				state.GoalConverted = true
				// Update visit goal_converted flag
				vr.GoalConverted = 1
				visitRows[state.IDVisit] = vr
			}
			if candidate.hasOrder {
				if err := visitBatch.RecordOrder(ctx, state, evt.EventTime); err != nil {
					return nil, fmt.Errorf("stage ecommerce order state: %w", err)
				}
				state.GoalBuyer = 1
				vr.GoalBuyer = 1
				visitRows[state.IDVisit] = vr
			}
		}

	}

	publishActionEntries := make([]*cache.ActionEntry, 0, len(actionMap))
	publishKeys := make(map[cache.ActionFactKey]struct{}, len(actionMap))
	for _, entry := range actionMap {
		if entry == nil || !entry.NeedsPublish {
			continue
		}
		key := cache.ActionFactKey{Name: entry.Name, Type: entry.Type}
		if _, exists := publishKeys[key]; exists {
			continue
		}
		publishKeys[key] = struct{}{}
		publishActionEntries = append(publishActionEntries, entry)
	}
	sort.Slice(publishActionEntries, func(left, right int) bool {
		if publishActionEntries[left].Type != publishActionEntries[right].Type {
			return publishActionEntries[left].Type < publishActionEntries[right].Type
		}
		return publishActionEntries[left].Name < publishActionEntries[right].Name
	})
	frozenVisitRows := make([]visitRow, 0, len(visitRows))
	for _, row := range visitRows {
		frozenVisitRows = append(frozenVisitRows, row)
	}
	sort.Slice(frozenVisitRows, func(left, right int) bool {
		return frozenVisitRows[left].VisitID < frozenVisitRows[right].VisitID
	})
	frozenVisitEventIDs := make([][]string, 0, len(frozenVisitRows))
	for _, row := range frozenVisitRows {
		frozenVisitEventIDs = append(frozenVisitEventIDs, append([]string(nil), visitEventIDs[row.VisitID]...))
	}
	prepared := &preparedMultiTableBatch{
		sink:                   m,
		actionRows:             newActionRows,
		actionRowEventIDs:      actionRowEventIDs,
		visitRows:              frozenVisitRows,
		visitRowEventIDs:       frozenVisitEventIDs,
		linkRows:               linkRows,
		linkRowEventIDs:        linkRowEventIDs,
		conversionRows:         conversionRows,
		conversionRowEventIDs:  conversionRowEventIDs,
		conversionItemRows:     conversionItemRows,
		conversionItemEventIDs: conversionItemEventIDs,
		publishActionEntries:   publishActionEntries,
		visitBatch:             visitBatch,
		hitCount:               len(events),
		orderKeys:              orderKeysForEvents(events),
	}
	prepared.eventIDs = make([]string, 0, len(events))
	for _, event := range events {
		prepared.eventIDs = append(prepared.eventIDs, event.EventID)
	}
	if err := prepared.freezeStreamLoads(); err != nil {
		return nil, err
	}
	return prepared, nil
}

func (p *preparedMultiTableBatch) Write(ctx context.Context) error {
	if p == nil || p.sink == nil {
		return nil
	}
	if p.hitCount == 0 && !p.HasStorageWrites() {
		return nil
	}
	m := p.sink
	if m.recoveryStore != nil {
		if p.recoveryRecord == nil {
			return fmt.Errorf("Stream Load recovery record was not frozen")
		}
		if !p.recoverySaved.Load() {
			if err := m.recoveryStore.save(ctx, p.recoveryRecord); err != nil {
				return err
			}
			p.recoverySaved.Store(true)
		}
	}
	if p.useStreamLoad {
		if err := p.writeStreamLoads(ctx); err != nil {
			return err
		}
	} else {
		var g errgroup.Group
		if len(p.actionRows) > 0 {
			g.Go(func() error { return m.insertActions(ctx, p.actionRows) })
		}
		if len(p.visitRows) > 0 {
			g.Go(func() error { return m.insertVisits(ctx, p.visitRows) })
		}
		if len(p.linkRows) > 0 {
			g.Go(func() error { return m.insertLinks(ctx, p.linkRows) })
		}
		if m.conversionWriter != nil && len(p.conversionRows) > 0 {
			g.Go(func() error { return m.conversionWriter.insertConversions(ctx, p.conversionRows) })
			g.Go(func() error { return m.conversionWriter.insertConversionOrders(ctx, p.conversionRows) })
		}
		if m.conversionWriter != nil && len(p.conversionItemRows) > 0 {
			g.Go(func() error { return m.conversionWriter.insertConversionItems(ctx, p.conversionItemRows) })
		}
		if err := g.Wait(); err != nil {
			return err
		}
	}
	if m.recoveryStore != nil {
		if err := m.recoveryStore.publishAndDelete(ctx, p.recoveryRecord); err != nil {
			return err
		}
		p.commitOrderReservations()
		return nil
	}
	if err := m.actionCache.PublishBatch(ctx, p.publishActionEntries); err != nil {
		return fmt.Errorf("publish action state: %w", err)
	}
	if p.visitBatch != nil {
		if err := p.visitBatch.Publish(ctx); err != nil {
			return fmt.Errorf("publish visit state: %w", err)
		}
	}
	p.commitOrderReservations()
	return nil
}

func (m *MultiTableSink) releaseOrderReservation(event model.Event) {
	if m == nil || m.orderGuard == nil {
		return
	}
	if key, ok := orderKeyForEvent(event); ok {
		m.orderGuard.Release(key)
	}
}

func (p *preparedMultiTableBatch) commitOrderReservations() {
	if p == nil || p.sink == nil || p.sink.orderGuard == nil {
		return
	}
	for _, key := range p.orderKeys {
		p.sink.orderGuard.Commit(key)
	}
}

func orderKeysForEvents(events []model.Event) []tracker.OrderKey {
	unique := make(map[tracker.OrderKey]struct{})
	for _, event := range events {
		if key, ok := orderKeyForEvent(event); ok {
			unique[key] = struct{}{}
		}
	}
	keys := make([]tracker.OrderKey, 0, len(unique))
	for key := range unique {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(left, right int) bool {
		if keys[left].SiteID != keys[right].SiteID {
			return keys[left].SiteID < keys[right].SiteID
		}
		return keys[left].OrderID < keys[right].OrderID
	})
	return keys
}

func orderKeyForEvent(event model.Event) (tracker.OrderKey, bool) {
	if event.GoalID == nil || *event.GoalID != 0 || !event.HasEcommerceOrder() {
		return tracker.OrderKey{}, false
	}
	return tracker.OrderKey{SiteID: event.SiteID, OrderID: event.EcommerceID}, true
}

func (p *preparedMultiTableBatch) HasStorageWrites() bool {
	if p == nil {
		return false
	}
	if p.useStreamLoad {
		return len(p.streamWrites) > 0
	}
	return len(p.actionRows) > 0 || len(p.visitRows) > 0 || len(p.linkRows) > 0 ||
		len(p.conversionRows) > 0 || len(p.conversionItemRows) > 0
}

func (p *preparedMultiTableBatch) RetainedHitCount() int {
	if p == nil {
		return 0
	}
	return p.hitCount
}

type actionRow struct {
	ID        int64
	Name      string
	Hash      int64
	Type      int
	URLPrefix *int
}

type visitRow struct {
	VisitID             int64
	SiteID              int64
	VisitorID           string
	ConfigID            string // Browser fingerprint (MD5-based)
	UserID              string
	FirstActionTime     time.Time
	LastActionTime      time.Time
	VisitDate           string // YYYY-MM-DD format for partitioning
	TotalTime           int
	TotalActions        int
	TotalEvents         int
	GoalConverted       int
	RefererType         *int
	RefererName         string
	RefererURL          string
	RefererKeyword      string
	Resolution          string
	LocationIP          string
	LocationBrowserLang string
	VisitorReturning    int
	VisitorCountVisits  int

	// Plugin detection (8 fields)
	ConfigCookie       *int
	ConfigFlash        *int
	ConfigJava         *int
	ConfigPDF          *int
	ConfigQuickTime    *int
	ConfigRealPlayer   *int
	ConfigSilverlight  *int
	ConfigWindowsMedia *int

	// Device detection enhanced
	ConfigBrowserName    string
	ConfigBrowserVersion string
	ConfigBrowserEngine  string
	ConfigClientType     int
	ConfigDeviceBrand    string
	ConfigDeviceModel    string
	ConfigDeviceType     int
	ConfigOS             string
	ConfigOSVersion      string

	// Entry/Exit actions
	EntryActionURL  *int64
	EntryActionName *int64
	ExitActionURL   *int64
	ExitActionName  *int64

	// GeoIP (5 fields)
	LocationCity      string
	LocationCountry   string
	LocationLatitude  *float64
	LocationLongitude *float64
	LocationRegion    string

	// Visitor local time
	VisitorLocaltime string

	// Custom dimensions (5 fields)
	CustomDimension1 string
	CustomDimension2 string
	CustomDimension3 string
	CustomDimension4 string
	CustomDimension5 string

	// Visitor history (for future implementation)
	VisitorSecondsFirst *int
	VisitorSecondsOrder *int
	VisitorSecondsLast  *int

	// Other counters
	TotalInteractions *int
	TotalSearches     *int

	// Buyer flag
	GoalBuyer int

	// Last action link
	LastIDLinkVA *int64

	// AI agent
	AIAgentName string
}

type linkRow struct {
	LinkID             int64
	SiteID             int64
	VisitID            int64
	VisitorID          string
	ServerTime         time.Time
	ActionDate         string // "2006-01-02" 格式，用于 PRIMARY KEY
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
	PageviewPos        *int
	PageviewID         string // pv_id parameter - first 6 chars

	// Performance timing (6 fields)
	TimeNetwork       *int
	TimeServer        *int
	TimeTransfer      *int
	TimeDOMProcessing *int
	TimeDOMCompletion *int
	TimeOnLoad        *int

	// Custom dimensions (5 fields)
	CustomDimension1 string
	CustomDimension2 string
	CustomDimension3 string
	CustomDimension4 string
	CustomDimension5 string

	// Product tracking (8 fields)
	ProductSKU   *int64
	ProductName  *int64
	ProductCat   *int64
	ProductCat2  *int64
	ProductCat3  *int64
	ProductCat4  *int64
	ProductCat5  *int64
	ProductPrice *float64

	// Content tracking (4 fields)
	ContentInteraction *int64
	ContentName        *int64
	ContentPiece       *int64
	ContentTarget      *int64
}

type actionRefs struct {
	urlID      *int64
	nameID     *int64
	catID      *int64
	actID      *int64
	outlinkID  *int64
	downloadID *int64
	searchID   *int64

	// Product tracking IDs
	productSKU  *int64
	productName *int64
	productCat  *int64
	productCat2 *int64
	productCat3 *int64
	productCat4 *int64
	productCat5 *int64

	// Content tracking IDs
	contentInteraction *int64
	contentName        *int64
	contentPiece       *int64
	contentTarget      *int64
}

// collectActionsWithCache collects action IDs using Redis cache.
// Returns action references and any new actions that need to be inserted.
// 注意：此方法为向后兼容保留，新代码应使用 collectAllActionsBatch + lookupActionRefs
func (m *MultiTableSink) collectActionsWithCache(ctx context.Context, evt model.Event) (actionRefs, []actionRow, error) {
	refs := actionRefs{}
	var newRows []actionRow

	// URL action
	if evt.URL != "" {
		entry, err := m.actionCache.GetOrCreate(ctx, evt.URL, cache.ActionTypeURL, nil)
		if err != nil {
			return refs, nil, err
		}
		if entry != nil {
			refs.urlID = &entry.ID
			if entry.IsNew {
				newRows = append(newRows, actionRow{
					ID:        entry.ID,
					Name:      entry.Name,
					Hash:      entry.Hash,
					Type:      entry.Type,
					URLPrefix: entry.URLPrefix,
				})
			}
		}
	}

	// Page title action
	if evt.ActionName != "" {
		entry, err := m.actionCache.GetOrCreate(ctx, evt.ActionName, cache.ActionTypePageTitle, nil)
		if err != nil {
			return refs, nil, err
		}
		if entry != nil {
			refs.nameID = &entry.ID
			if entry.IsNew {
				newRows = append(newRows, actionRow{
					ID:        entry.ID,
					Name:      entry.Name,
					Hash:      entry.Hash,
					Type:      entry.Type,
					URLPrefix: entry.URLPrefix,
				})
			}
		}
	}

	// Event category action
	if evt.EventCategory != "" {
		entry, err := m.actionCache.GetOrCreate(ctx, evt.EventCategory, cache.ActionTypeEventCategory, nil)
		if err != nil {
			return refs, nil, err
		}
		if entry != nil {
			refs.catID = &entry.ID
			if entry.IsNew {
				newRows = append(newRows, actionRow{
					ID:        entry.ID,
					Name:      entry.Name,
					Hash:      entry.Hash,
					Type:      entry.Type,
					URLPrefix: entry.URLPrefix,
				})
			}
		}
	}

	// Event action action
	if evt.EventAction != "" {
		entry, err := m.actionCache.GetOrCreate(ctx, evt.EventAction, cache.ActionTypeEventAction, nil)
		if err != nil {
			return refs, nil, err
		}
		if entry != nil {
			refs.actID = &entry.ID
			if entry.IsNew {
				newRows = append(newRows, actionRow{
					ID:        entry.ID,
					Name:      entry.Name,
					Hash:      entry.Hash,
					Type:      entry.Type,
					URLPrefix: entry.URLPrefix,
				})
			}
		}
	}

	// Outlink action
	if evt.LinkURL != "" {
		entry, err := m.actionCache.GetOrCreate(ctx, evt.LinkURL, cache.ActionTypeOutlink, nil)
		if err != nil {
			return refs, nil, err
		}
		if entry != nil {
			refs.outlinkID = &entry.ID
			if entry.IsNew {
				newRows = append(newRows, actionRow{
					ID:        entry.ID,
					Name:      entry.Name,
					Hash:      entry.Hash,
					Type:      entry.Type,
					URLPrefix: entry.URLPrefix,
				})
			}
		}
	}

	// Download action
	if evt.DownloadURL != "" {
		entry, err := m.actionCache.GetOrCreate(ctx, evt.DownloadURL, cache.ActionTypeDownload, nil)
		if err != nil {
			return refs, nil, err
		}
		if entry != nil {
			refs.downloadID = &entry.ID
			if entry.IsNew {
				newRows = append(newRows, actionRow{
					ID:        entry.ID,
					Name:      entry.Name,
					Hash:      entry.Hash,
					Type:      entry.Type,
					URLPrefix: entry.URLPrefix,
				})
			}
		}
	}

	// Site search action
	if evt.SearchKeyword != "" {
		entry, err := m.actionCache.GetOrCreate(ctx, evt.SearchKeyword, cache.ActionTypeSiteSearch, nil)
		if err != nil {
			return refs, nil, err
		}
		if entry != nil {
			refs.searchID = &entry.ID
			if entry.IsNew {
				newRows = append(newRows, actionRow{
					ID:        entry.ID,
					Name:      entry.Name,
					Hash:      entry.Hash,
					Type:      entry.Type,
					URLPrefix: entry.URLPrefix,
				})
			}
		}
	}

	return refs, newRows, nil
}

// collectAllActionsBatch 使用 Pipeline 批量收集所有事件的 actions
// 性能优化：将 N*M 次 Redis 调用减少到 3 次（GET Pipeline + INCRBY + SET Pipeline）
func (m *MultiTableSink) collectAllActionsBatch(ctx context.Context, events []model.Event) (map[string]*cache.ActionEntry, []actionRow, error) {
	// 收集所有事件的所有 actions
	var allActions []cache.ActionRequest
	for _, evt := range events {
		requests, err := m.actionRequestsForEvent(evt)
		if err != nil {
			return nil, nil, err
		}
		allActions = append(allActions, requests...)
	}

	// 一次 Pipeline 调用获取所有 action IDs
	actionMap, newEntries, err := m.actionCache.ResolveBatchPipelined(ctx, allActions)
	if err != nil {
		return nil, nil, fmt.Errorf("action batch pipeline failed: %w", err)
	}

	// 转换新条目为 actionRow
	var newRows []actionRow
	for _, entry := range newEntries {
		newRows = append(newRows, actionRow{
			ID:        entry.ID,
			Name:      entry.Name,
			Hash:      entry.Hash,
			Type:      entry.Type,
			URLPrefix: entry.URLPrefix,
		})
	}

	return actionMap, newRows, nil
}

func (m *MultiTableSink) actionRequestsForEvent(evt model.Event) ([]cache.ActionRequest, error) {
	if evt.IsPing {
		return nil, nil
	}
	requests := make([]cache.ActionRequest, 0, 16)
	add := func(name string, actionType int) {
		if name != "" {
			requests = append(requests, cache.ActionRequest{Name: name, Type: actionType})
		}
	}
	if !isActionlessConversionEvent(evt) {
		add(evt.URL, cache.ActionTypeURL)
		add(evt.ActionName, cache.ActionTypePageTitle)
		add(evt.EventCategory, cache.ActionTypeEventCategory)
		add(evt.EventAction, cache.ActionTypeEventAction)
		add(evt.LinkURL, cache.ActionTypeOutlink)
		add(evt.DownloadURL, cache.ActionTypeDownload)
		add(evt.SearchKeyword, cache.ActionTypeSiteSearch)
		add(evt.ProductSKU, cache.ActionTypeEcommerceSKU)
		add(evt.ProductName, cache.ActionTypeEcommerceName)
		if evt.ProductCategory != "" {
			for index, category := range strings.Split(evt.ProductCategory, ",") {
				if index >= 5 {
					break
				}
				add(strings.TrimSpace(category), cache.ActionTypeEcommerceCat)
			}
		}
		add(evt.ContentInteraction, cache.ActionTypeContentInteraction)
		add(evt.ContentName, cache.ActionTypeContentName)
		add(evt.ContentPiece, cache.ActionTypeContentPiece)
		add(evt.ContentTarget, cache.ActionTypeContentTarget)
	}
	if m.conversionWriter != nil && evt.EcommerceItems != "" {
		items, err := parseEcommerceItems(evt.EcommerceItems)
		if err != nil {
			return nil, fmt.Errorf("parse ecommerce items: %w", err)
		}
		for _, item := range items {
			add(item.SKU, cache.ActionTypeEcommerceSKU)
			add(item.Name, cache.ActionTypeEcommerceName)
			for index, category := range item.Categories {
				if index >= 5 {
					break
				}
				add(category, cache.ActionTypeEcommerceCat)
			}
		}
	}
	return requests, nil
}

func (m *MultiTableSink) mapActionRowsToEvents(
	events []model.Event,
	actionMap map[string]*cache.ActionEntry,
	rows []actionRow,
) ([][]string, error) {
	eventsByActionID := make(map[int64][]string, len(rows))
	for _, event := range events {
		requests, err := m.actionRequestsForEvent(event)
		if err != nil {
			return nil, err
		}
		for _, request := range requests {
			entry := actionMap[fmt.Sprintf("%s:%d", request.Name, request.Type)]
			if entry == nil {
				return nil, fmt.Errorf("resolved action %q type %d is missing", request.Name, request.Type)
			}
			eventsByActionID[entry.ID] = appendUniqueEventID(eventsByActionID[entry.ID], event.EventID)
		}
	}
	result := make([][]string, 0, len(rows))
	for _, row := range rows {
		result = append(result, append([]string(nil), eventsByActionID[row.ID]...))
	}
	return result, nil
}

func appendUniqueEventID(eventIDs []string, eventID string) []string {
	for _, existing := range eventIDs {
		if existing == eventID {
			return eventIDs
		}
	}
	return append(eventIDs, eventID)
}

// lookupActionRefs 从预获取的 actionMap 中查找单个事件的 action refs
func (m *MultiTableSink) lookupActionRefs(evt model.Event, actionMap map[string]*cache.ActionEntry) actionRefs {
	refs := actionRefs{}

	// 辅助函数：查找并设置 ID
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

	// Product tracking
	refs.productSKU = lookup(evt.ProductSKU, cache.ActionTypeEcommerceSKU)
	refs.productName = lookup(evt.ProductName, cache.ActionTypeEcommerceName)
	if evt.ProductCategory != "" {
		categories := strings.Split(evt.ProductCategory, ",")
		for i, cat := range categories {
			if i >= 5 {
				break
			}
			cat = strings.TrimSpace(cat)
			if cat == "" {
				continue
			}
			catID := lookup(cat, cache.ActionTypeEcommerceCat)
			switch i {
			case 0:
				refs.productCat = catID
			case 1:
				refs.productCat2 = catID
			case 2:
				refs.productCat3 = catID
			case 3:
				refs.productCat4 = catID
			case 4:
				refs.productCat5 = catID
			}
		}
	}

	// Content tracking
	refs.contentInteraction = lookup(evt.ContentInteraction, cache.ActionTypeContentInteraction)
	refs.contentName = lookup(evt.ContentName, cache.ActionTypeContentName)
	refs.contentPiece = lookup(evt.ContentPiece, cache.ActionTypeContentPiece)
	refs.contentTarget = lookup(evt.ContentTarget, cache.ActionTypeContentTarget)

	return refs
}

// buildVisitRowFromState builds a visit row from Redis visit state.
func buildVisitRowFromState(state *cache.VisitState) visitRow {
	// Convert referer type to pointer
	var refererType *int
	if state.RefererType != 0 {
		refererType = &state.RefererType
	}

	// Convert lat/lng to pointers if non-zero
	var lat, lng *float64
	if state.LocationLatitude != 0 {
		lat = &state.LocationLatitude
	}
	if state.LocationLongitude != 0 {
		lng = &state.LocationLongitude
	}

	// Calculate visitor history fields if available
	var secondsFirst, secondsOrder, secondsLast *int
	if state.FirstVisitTime != nil && !state.FirstVisitTime.IsZero() {
		seconds := int(state.LastActionTime.Sub(*state.FirstVisitTime).Seconds())
		secondsFirst = &seconds
	}
	if state.LastOrderTime != nil && !state.LastOrderTime.IsZero() {
		seconds := int(state.LastActionTime.Sub(*state.LastOrderTime).Seconds())
		secondsOrder = &seconds
	}
	if state.PreviousVisitTime != nil && !state.PreviousVisitTime.IsZero() {
		seconds := int(state.FirstActionTime.Sub(*state.PreviousVisitTime).Seconds())
		secondsLast = &seconds
	}

	// Convert counters to pointers if non-zero
	var totalInteractions, totalSearches *int
	if state.TotalInteractions > 0 {
		totalInteractions = &state.TotalInteractions
	}
	if state.TotalSearches > 0 {
		totalSearches = &state.TotalSearches
	}

	goalConverted := 0
	if state.GoalConverted {
		goalConverted = 1
	}

	return visitRow{
		VisitID:             state.IDVisit,
		SiteID:              state.SiteID,
		VisitorID:           state.VisitorID,
		ConfigID:            state.ConfigID,
		UserID:              state.UserID,
		FirstActionTime:     state.FirstActionTime,
		LastActionTime:      state.LastActionTime,
		VisitDate:           state.FirstActionTime.Format("2006-01-02"),
		TotalTime:           state.TotalTime,
		TotalActions:        state.TotalActions,
		TotalEvents:         state.TotalEvents,
		GoalConverted:       goalConverted,
		RefererType:         refererType,
		RefererName:         state.RefererName,
		RefererURL:          state.RefererURL,
		RefererKeyword:      state.RefererKeyword,
		Resolution:          state.Resolution,
		LocationIP:          defaultIP(state.ClientIP),
		LocationBrowserLang: state.BrowserLang,
		VisitorReturning:    state.VisitorReturning,
		VisitorCountVisits:  state.VisitorCountVisits,

		// Plugin detection
		ConfigCookie:       state.ConfigCookie,
		ConfigFlash:        state.ConfigFlash,
		ConfigJava:         state.ConfigJava,
		ConfigPDF:          state.ConfigPDF,
		ConfigQuickTime:    state.ConfigQuickTime,
		ConfigRealPlayer:   state.ConfigRealPlayer,
		ConfigSilverlight:  state.ConfigSilverlight,
		ConfigWindowsMedia: state.ConfigWindowsMedia,

		// Device detection enhanced
		ConfigBrowserName:    state.ConfigBrowserName,
		ConfigBrowserVersion: state.ConfigBrowserVersion,
		ConfigBrowserEngine:  state.ConfigBrowserEngine,
		ConfigClientType:     state.ConfigClientType,
		ConfigDeviceBrand:    state.ConfigDeviceBrand,
		ConfigDeviceModel:    state.ConfigDeviceModel,
		ConfigDeviceType:     state.ConfigDeviceType,
		ConfigOS:             state.ConfigOS,
		ConfigOSVersion:      state.ConfigOSVersion,

		// Entry/Exit actions
		EntryActionURL:  state.EntryActionURL,
		EntryActionName: state.EntryActionName,
		ExitActionURL:   state.ExitActionURL,
		ExitActionName:  state.ExitActionName,

		// GeoIP
		LocationCity:      state.LocationCity,
		LocationCountry:   state.LocationCountry,
		LocationLatitude:  lat,
		LocationLongitude: lng,
		LocationRegion:    state.LocationRegion,

		// Visitor local time
		VisitorLocaltime: state.VisitorLocaltime,

		// Custom dimensions
		CustomDimension1: state.CustomDimension1,
		CustomDimension2: state.CustomDimension2,
		CustomDimension3: state.CustomDimension3,
		CustomDimension4: state.CustomDimension4,
		CustomDimension5: state.CustomDimension5,

		// Visitor history
		VisitorSecondsFirst: secondsFirst,
		VisitorSecondsOrder: secondsOrder,
		VisitorSecondsLast:  secondsLast,

		// Other counters
		TotalInteractions: totalInteractions,
		TotalSearches:     totalSearches,

		// Buyer flag
		GoalBuyer: state.GoalBuyer,

		// Last action link
		LastIDLinkVA: state.LastIDLinkVA,

		// AI agent
		AIAgentName: state.AIAgentName,
	}
}

// buildLinkRowWithState builds a link row with visit state information.
// prevURLRef and prevNameRef are the referrer action IDs captured BEFORE updating state.
// For the first action in a visit, these should be nil.
func buildLinkRowWithState(evt model.Event, refs actionRefs, state *cache.VisitState, timeSpent int, isPageview bool, prevURLRef, prevNameRef *int64) linkRow {
	lr := linkRow{
		LinkID:     generateLinkID(evt.EventID),
		SiteID:     evt.SiteID,
		VisitID:    state.IDVisit,
		VisitorID:  evt.VisitorID,
		ServerTime: evt.EventTime,
		ActionDate: evt.EventTime.Format("2006-01-02"), // PRIMARY KEY 需要
		ActionURL:  refs.urlID,
		ActionName: refs.nameID,
		EventCat:   refs.catID,
		EventAct:   refs.actID,
	}

	// Set referrer action IDs from previous action
	// Note: For the first action in a visit, these will be nil (no previous action)
	lr.ActionURLRef = prevURLRef
	lr.ActionNameRef = prevNameRef

	// Set time spent on previous action
	if timeSpent > 0 {
		lr.TimeSpentRefAction = &timeSpent
	}

	// Set pageview position (only for pageviews)
	if isPageview && state.PageviewPosition > 0 {
		lr.PageviewPos = &state.PageviewPosition
	}

	// Set pageview ID (extract first 6 characters from pv_id parameter)
	if evt.PageviewID != "" {
		lr.PageviewID = truncateString(evt.PageviewID, 6)
	}

	// Set event value
	if evt.EventValue != nil {
		lr.CustomFloat = evt.EventValue
	}

	// Set site search fields
	if evt.SearchCategory != "" {
		lr.SearchCat = evt.SearchCategory
	}
	if evt.SearchCount != nil {
		lr.SearchCount = evt.SearchCount
	}

	// Set performance timing fields
	lr.TimeNetwork = evt.TimeNetwork
	lr.TimeServer = evt.TimeServer
	lr.TimeTransfer = evt.TimeTransfer
	lr.TimeDOMProcessing = evt.TimeDOMProcessing
	lr.TimeDOMCompletion = evt.TimeDOMCompletion
	lr.TimeOnLoad = evt.TimeOnLoad

	// Action-scope Custom Dimensions are outside the supported contract until
	// the site-scoped dimension configuration and PHP scope rules are loaded.

	// Set product tracking fields
	lr.ProductSKU = refs.productSKU
	lr.ProductName = refs.productName
	lr.ProductCat = refs.productCat
	lr.ProductCat2 = refs.productCat2
	lr.ProductCat3 = refs.productCat3
	lr.ProductCat4 = refs.productCat4
	lr.ProductCat5 = refs.productCat5
	lr.ProductPrice = evt.ProductPrice

	// Set content tracking fields
	lr.ContentInteraction = refs.contentInteraction
	lr.ContentName = refs.contentName
	lr.ContentPiece = refs.contentPiece
	lr.ContentTarget = refs.contentTarget

	return lr
}

// generateLinkID generates a unique link ID using Redis.
// For now, we use a simple hash of event ID.
func generateLinkID(eventID string) int64 {
	// Use FNV hash for deterministic ID generation
	h := fnv64a(eventID)
	return int64(h & 0x7FFFFFFFFFFFFFFF)
}

func fnv64a(s string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	hash := uint64(offset64)
	for i := 0; i < len(s); i++ {
		hash ^= uint64(s[i])
		hash *= prime64
	}
	return hash
}

func (m *MultiTableSink) insertActions(ctx context.Context, rows []actionRow) error {
	if len(rows) == 0 {
		return nil
	}
	cols := []string{"idaction", "name", "hash", "type", "url_prefix"}
	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []any
	for _, r := range rows {
		placeholders = append(placeholders, valuePlaceholder)
		args = append(args, r.ID, r.Name, r.Hash, r.Type, r.URLPrefix)
	}
	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s", m.logActionTable, strings.Join(cols, ","), strings.Join(placeholders, ","))
	_, err := m.db.db.ExecContext(ctx, stmt, args...)
	return err
}

func (m *MultiTableSink) insertVisits(ctx context.Context, rows []visitRow) error {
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
	// Build placeholder - all VARCHAR columns now, no UNHEX needed
	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []any
	for _, r := range rows {
		placeholders = append(placeholders, valuePlaceholder)
		// For VARCHAR columns, store hex strings directly (not binary)
		visitorHex := VisitorIDOrNil(r.VisitorID)   // 16-char hex string
		configHex := ConfigIDOrNil(r.ConfigID)      // Browser fingerprint (MD5-based)
		locationIP := IPToStringOrNil(r.LocationIP) // IP as string

		// profilable: 1 if visitor has cookie, 0 otherwise
		profilable := 0
		if r.VisitorID != "" {
			profilable = 1
		}

		// Convert entry/exit action pointers to values or nil
		// MySQL driver may have issues with *int64 pointers
		var entryName, entryURL, exitName, exitURL any
		if r.EntryActionName != nil {
			entryName = *r.EntryActionName
		}
		if r.EntryActionURL != nil {
			entryURL = *r.EntryActionURL
		}
		if r.ExitActionName != nil {
			exitName = *r.ExitActionName
		}
		if r.ExitActionURL != nil {
			exitURL = *r.ExitActionURL
		}

		args = append(args,
			r.VisitID, r.SiteID, visitorHex, r.LastActionTime, configHex, locationIP,
			// 访客标识
			profilable, nilIfEmpty(r.UserID), r.FirstActionTime,
			// 目标/购买
			r.GoalBuyer, r.GoalConverted, // visit_goal_buyer, visit_goal_converted
			// 访客历史
			r.VisitorReturning, r.VisitorSecondsFirst, r.VisitorSecondsOrder, r.VisitorCountVisits,
			// Entry/Exit actions
			entryName, entryURL, exitName, exitURL,
			// 访问统计
			r.TotalActions, r.TotalInteractions, r.TotalSearches,
			// 来源 (Referer)
			nilIfEmpty(r.RefererKeyword), nilIfEmpty(r.RefererName), r.RefererType, nilIfEmpty(r.RefererURL),
			// 浏览器/语言
			nilIfEmpty(r.LocationBrowserLang), nilIfEmpty(r.ConfigBrowserEngine), nilIfEmpty(r.ConfigBrowserName), nilIfEmpty(r.ConfigBrowserVersion),
			// 客户端类型
			r.ConfigClientType,
			// 设备信息
			nilIfEmpty(r.ConfigDeviceBrand), nilIfEmpty(r.ConfigDeviceModel), r.ConfigDeviceType,
			// 操作系统
			nilIfEmpty(r.ConfigOS), nilIfEmpty(r.ConfigOSVersion),
			// 事件/时间
			r.TotalEvents, nilIfEmpty(r.VisitorLocaltime), r.VisitorSecondsLast,
			// 分辨率/插件
			nilIfEmpty(r.Resolution), r.ConfigCookie, r.ConfigFlash, r.ConfigJava, r.ConfigPDF,
			r.ConfigQuickTime, r.ConfigRealPlayer, r.ConfigSilverlight, r.ConfigWindowsMedia,
			// 访问时长
			r.TotalTime,
			// 地理位置
			nilIfEmpty(r.LocationCity), nilIfEmpty(r.LocationCountry), r.LocationLatitude, r.LocationLongitude, nilIfEmpty(r.LocationRegion),
			// 最后动作
			r.LastIDLinkVA, // last_idlink_va
			// AI 代理
			nilIfEmpty(r.AIAgentName), // ai_agent_name
			// 自定义维度
			nilIfEmpty(r.CustomDimension1), nilIfEmpty(r.CustomDimension2), nilIfEmpty(r.CustomDimension3), nilIfEmpty(r.CustomDimension4), nilIfEmpty(r.CustomDimension5),
		)
	}
	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s", m.logVisitTable, strings.Join(cols, ","), strings.Join(placeholders, ","))
	hlog.CtxDebugf(ctx, "SQL: %s (args count: %d)", stmt, len(args))
	_, err := m.db.db.ExecContext(ctx, stmt, args...)
	return err
}

// insertLinks inserts link rows into log_link_visit_action table.
// PHP Matomo log_link_visit_action 字段 - 完全对齐 PHP 表结构
func (m *MultiTableSink) insertLinks(ctx context.Context, rows []linkRow) error {
	if len(rows) == 0 {
		return nil
	}
	cols := []string{
		// PRIMARY KEY 字段
		"idlink_va", "idsite",
		"idvisitor", "idvisit",
		"idaction_url_ref", "idaction_name_ref",
		"custom_float",
		"pageview_position",
		"server_time",
		"idpageview",
		"idaction_name", "idaction_url",
		"search_cat", "search_count",
		"time_spent_ref_action",
		// 产品追踪
		"idaction_product_cat", "idaction_product_cat2", "idaction_product_cat3",
		"idaction_product_cat4", "idaction_product_cat5",
		"idaction_product_name", "product_price", "idaction_product_sku",
		// 事件追踪
		"idaction_event_action", "idaction_event_category",
		// 内容追踪
		"idaction_content_interaction", "idaction_content_name",
		"idaction_content_piece", "idaction_content_target",
		// 性能计时
		"time_dom_completion", "time_dom_processing", "time_network",
		"time_on_load", "time_server", "time_transfer",
		// 停留时间 (初始为 NULL，由下一次动作通过 Partial Update 回填)
		"time_spent",
		// 自定义维度
		"custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4", "custom_dimension_5",
	}
	// Build placeholder - VARCHAR columns, no UNHEX needed
	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []any
	for _, r := range rows {
		placeholders = append(placeholders, valuePlaceholder)
		// For VARCHAR columns, store hex strings directly
		visitorHex := VisitorIDOrNil(r.VisitorID) // 16-char hex string

		// idaction_url_ref defaults to 0 if nil (NOT NULL DEFAULT 0 in PHP)
		urlRef := int64(0)
		if r.ActionURLRef != nil {
			urlRef = *r.ActionURLRef
		}

		args = append(args,
			// PRIMARY KEY 字段
			r.LinkID, r.SiteID,
			visitorHex, r.VisitID,
			urlRef, r.ActionNameRef,
			r.CustomFloat,
			r.PageviewPos,
			r.ServerTime,
			nilIfEmpty(r.PageviewID), // idpageview - first 6 chars of pv_id
			r.ActionName, r.ActionURL,
			r.SearchCat, r.SearchCount,
			r.TimeSpentRefAction,
			// 产品追踪
			r.ProductCat, r.ProductCat2, r.ProductCat3, r.ProductCat4, r.ProductCat5,
			r.ProductName, r.ProductPrice, r.ProductSKU,
			// 事件追踪
			r.EventAct, r.EventCat,
			// 内容追踪
			r.ContentInteraction, r.ContentName, r.ContentPiece, r.ContentTarget,
			// 性能计时
			r.TimeDOMCompletion, r.TimeDOMProcessing, r.TimeNetwork,
			r.TimeOnLoad, r.TimeServer, r.TimeTransfer,
			// 停留时间 (初始为 NULL)
			nil,
			// 自定义维度
			nilIfEmpty(r.CustomDimension1), nilIfEmpty(r.CustomDimension2), nilIfEmpty(r.CustomDimension3), nilIfEmpty(r.CustomDimension4), nilIfEmpty(r.CustomDimension5),
		)
	}
	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s", m.logLinkTable, strings.Join(cols, ","), strings.Join(placeholders, ","))
	_, err := m.db.db.ExecContext(ctx, stmt, args...)
	return err
}

// defaultIP returns "0.0.0.0" if ip is empty, matching PHP Matomo behavior.
// This ensures location_ip is never NULL in StarRocks (NOT NULL constraint).
func defaultIP(ip string) string {
	if ip == "" {
		return "0.0.0.0"
	}
	return ip
}
