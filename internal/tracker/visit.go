package tracker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/tracker/domain"
	"github.com/beneo/matomo-receiver/internal/tracker/fingerprint"
)

// VisitConfig holds configuration for the visit manager.
type VisitConfig struct {
	VisitStateStore       *cache.VisitStateStore
	VisitorCountStore     *cache.VisitorCountStore // For visitor_count_visits tracking
	HeuristicAttrStore    *cache.HeuristicAttributionStore
	VisitTimeout          time.Duration            // Session timeout (default 30 min)
	AttributionWindow     time.Duration            // Campaign attribution window (default 6 months)
	TrustProvidedConfig   bool                     // Trust config_id from request (requires auth)
	EnableHeuristicAttr   bool                     // Enable heuristic visitor attribution (default false)
	MatomoSalt            string                   // Global salt for config_id generation
}

// visitManager implements the VisitManager interface.
type visitManager struct {
	visitStateStore      *cache.VisitStateStore
	visitorCountStore    *cache.VisitorCountStore
	heuristicAttrStore   *cache.HeuristicAttributionStore
	visitTimeout         time.Duration
	attributionWindow    time.Duration
	trustConfig          bool
	enableHeuristicAttr  bool
	matomoSalt           string
}

// NewVisitManager creates a new VisitManager instance.
func NewVisitManager(cfg VisitConfig) VisitManager {
	timeout := cfg.VisitTimeout
	if timeout == 0 {
		timeout = 30 * time.Minute
	}

	attributionWindow := cfg.AttributionWindow
	if attributionWindow == 0 {
		attributionWindow = 6 * 30 * 24 * time.Hour // ~6 months
	}

	return &visitManager{
		visitStateStore:      cfg.VisitStateStore,
		visitorCountStore:    cfg.VisitorCountStore,
		heuristicAttrStore:   cfg.HeuristicAttrStore,
		visitTimeout:         timeout,
		attributionWindow:    attributionWindow,
		trustConfig:          cfg.TrustProvidedConfig,
		enableHeuristicAttr:  cfg.EnableHeuristicAttr,
		matomoSalt:           cfg.MatomoSalt,
	}
}

// GetOrCreateVisit retrieves or creates a visit session.
// Returns (visit, isNewVisit, error).
// Matches PHP core/Tracker/Visit.php::handle()
//
// Heuristic Attribution: When visitor cookie is lost, attempt to match visitor
// based on config_id + IP + time window (default 30 minutes).
// PHP: core/Tracker/Visit.php::recognizeTheVisitor() - findRecentVisit() logic
func (m *visitManager) GetOrCreateVisit(ctx context.Context, req *ParsedRequest) (*domain.Visit, bool, error) {
	if m.visitStateStore == nil {
		// Fallback: create a new visit without persistence
		visit := m.createNewVisit(req)
		return visit, true, nil
	}

	eventTime := req.EventTime
	if eventTime.IsZero() {
		eventTime = req.ReceivedAt
	}

	isEvent := req.EventType == "event"

	// Heuristic Attribution: Try to match visitor when cookie is lost
	// Only attempt if enabled and we don't have a valid visitor ID
	if m.enableHeuristicAttr && m.heuristicAttrStore != nil && req.VisitorID == "" {
		if matched, err := m.findMatchingVisitor(ctx, req); err == nil && matched != nil {
			// Found a matching visitor, use their ID
			req.VisitorID = matched.VisitorID
		}
	}

	// If still no visitor ID (no cookie, no heuristic match), generate a random one
	if req.VisitorID == "" {
		generatedID, err := fingerprint.GenerateVisitorID()
		if err != nil {
			return nil, false, fmt.Errorf("failed to generate visitor ID: %w", err)
		}
		req.VisitorID = generatedID
	}

	// Get or create visit state from Redis
	state, isNewVisit, err := m.visitStateStore.GetOrCreate(
		ctx,
		req.SiteID,
		req.VisitorID,
		eventTime,
		isEvent,
		req.ForceNewVisit,
	)
	if err != nil {
		return nil, false, fmt.Errorf("visit state lookup failed: %w", err)
	}

	// Generate ConfigID for new visits
	if isNewVisit && state.ConfigID == "" {
		// Build plugins map from request
		plugins := make(map[string]bool)
		plugins["fla"] = req.ConfigFlash != nil && *req.ConfigFlash == 1
		plugins["java"] = req.ConfigJava != nil && *req.ConfigJava == 1
		plugins["qt"] = req.ConfigQuickTime != nil && *req.ConfigQuickTime == 1
		plugins["realp"] = req.ConfigRealPlayer != nil && *req.ConfigRealPlayer == 1
		plugins["pdf"] = req.ConfigPDF != nil && *req.ConfigPDF == 1
		plugins["wma"] = req.ConfigWindowsMedia != nil && *req.ConfigWindowsMedia == 1
		plugins["ag"] = req.ConfigSilverlight != nil && *req.ConfigSilverlight == 1
		plugins["cookie"] = req.ConfigCookie != nil && *req.ConfigCookie == 1

		// Generate config_id using PHP Matomo's algorithm
		state.ConfigID = fingerprint.GenerateConfigID(
			req.ConfigOS,
			req.ConfigBrowserName,
			req.ConfigBrowserVersion,
			plugins,
			req.ClientIP,
			req.AcceptLang,
			m.matomoSalt,
			req.ScreenRes, // fingerprintHash (screen resolution)
			req.SiteID,    // idSite for per-site fingerprinting
		)

		// Save updated state back to Redis
		if err := m.visitStateStore.Save(ctx, state); err != nil {
			// Non-fatal, log and continue
			// obs.Log("failed to save config_id", err)
		}
	}

	// Convert state to domain.Visit
	visit := m.stateToVisit(state, req, isNewVisit)

	// Handle visitor recognition
	if err := m.handleVisitorRecognition(ctx, visit, req, isNewVisit); err != nil {
		// Non-fatal, log and continue
		// obs.Log("visitor recognition failed", err)
	}

	return visit, isNewVisit, nil
}

// UpdateVisit updates visit state after processing an action.
// Matches PHP core/Tracker/Visit.php::handleNewVisit() and handleExistingVisit()
func (m *visitManager) UpdateVisit(ctx context.Context, visit *domain.Visit, event *domain.Event) error {
	if m.visitStateStore == nil {
		// No persistence, just update in-memory
		m.updateVisitInMemory(visit, event)
		return nil
	}

	isPing := event.IsPing
	isEvent := event.Type == "event"
	isPageview := event.Type == "pageview"
	isSearch := event.Type == "search"

	// Get current state
	state, _, err := m.visitStateStore.GetOrCreate(
		ctx,
		visit.SiteID,
		visit.VisitorID,
		event.Timestamp,
		isEvent,
		false,
	)
	if err != nil {
		return fmt.Errorf("visit state retrieval failed: %w", err)
	}

	// Update based on action type
	if isPing {
		// Ping only updates last action time, not counters
		// PHP: Request.php:766-792
		state.LastActionTime = event.Timestamp
		if err := m.visitStateStore.Save(ctx, state); err != nil {
			return fmt.Errorf("ping update failed: %w", err)
		}
		return nil
	}

	// Normal action - update counters and time
	var actionURLID, actionNameID *int64
	if event.ActionURLID > 0 {
		id := event.ActionURLID
		actionURLID = &id
	}
	if event.ActionNameID > 0 {
		id := event.ActionNameID
		actionNameID = &id
	}

	timeSpent, err := m.visitStateStore.Update(
		ctx,
		state,
		event.Timestamp,
		isEvent,
		isPageview,
		isSearch,
		actionURLID,
		actionNameID,
	)
	if err != nil {
		return fmt.Errorf("visit update failed: %w", err)
	}

	// Update visit object with calculated values
	visit.TotalTime = state.TotalTime
	visit.TotalActions = state.TotalActions
	visit.TotalEvents = state.TotalEvents
	visit.PageviewPosition = state.PageviewPosition
	visit.LastActionTime = event.Timestamp

	// Store time_spent_ref_action on event for DB storage
	event.TimeSpentRefAction = timeSpent

	return nil
}

// createNewVisit creates a new visit without persistence.
func (m *visitManager) createNewVisit(req *ParsedRequest) *domain.Visit {
	eventTime := req.EventTime
	if eventTime.IsZero() {
		eventTime = req.ReceivedAt
	}

	visit := &domain.Visit{
		SiteID:          req.SiteID,
		VisitorID:       req.VisitorID,
		UserID:          req.UserID,
		FirstActionTime: eventTime,
		LastActionTime:  eventTime,
		VisitDate:       time.Date(eventTime.Year(), eventTime.Month(), eventTime.Day(), 0, 0, 0, 0, eventTime.Location()),
		TotalActions:    0,
		TotalEvents:     0,
		TotalTime:       0,

		// Device info
		Resolution:  req.ScreenRes,
		ClientIP:    req.ClientIP,
		BrowserLang: req.AcceptLang,
		UserAgent:   req.UserAgent,
		ConfigID:    m.generateConfigID(req),

		// Referer (captured on first action)
		RefererURL: req.Referer,

		// Campaign
		UTMSource:   req.UTMSource,
		UTMMedium:   req.UTMMedium,
		UTMCampaign: req.UTMCampaign,
		UTMContent:  req.UTMContent,
		UTMTerm:     req.UTMTerm,

		// Default to new visitor
		VisitorReturning:   0,
		VisitorCountVisits: 1,
	}

	return visit
}

// stateToVisit converts cache.VisitState to domain.Visit.
func (m *visitManager) stateToVisit(state *cache.VisitState, req *ParsedRequest, isNewVisit bool) *domain.Visit {
	visit := &domain.Visit{
		IDVisit:          state.IDVisit,
		SiteID:           state.SiteID,
		VisitorID:        state.VisitorID,
		UserID:           state.UserID,
		FirstActionTime:  state.FirstActionTime,
		LastActionTime:   state.LastActionTime,
		VisitDate:        time.Date(state.FirstActionTime.Year(), state.FirstActionTime.Month(), state.FirstActionTime.Day(), 0, 0, 0, 0, state.FirstActionTime.Location()),
		TotalActions:     state.TotalActions,
		TotalEvents:      state.TotalEvents,
		TotalTime:        state.TotalTime,
		PageviewPosition: state.PageviewPosition,

		// Action refs
		LastActionURLRef:  state.LastActionURLRef,
		LastActionNameRef: state.LastActionNameRef,

		// Campaign
		UTMSource:   state.UTMSource,
		UTMMedium:   state.UTMMedium,
		UTMCampaign: state.UTMCampaign,
		UTMContent:  state.UTMContent,
		UTMTerm:     state.UTMTerm,

		// Device
		Resolution:  state.Resolution,
		ClientIP:    state.ClientIP,
		BrowserLang: state.BrowserLang,
		RefererURL:  state.RefererURL,
	}

	// Set initial fields from request if new visit
	if isNewVisit {
		visit.UserAgent = req.UserAgent
		visit.ConfigID = m.generateConfigID(req)

		if visit.UTMSource == "" {
			visit.UTMSource = req.UTMSource
		}
		if visit.UTMMedium == "" {
			visit.UTMMedium = req.UTMMedium
		}
		if visit.UTMCampaign == "" {
			visit.UTMCampaign = req.UTMCampaign
		}
		if visit.UTMContent == "" {
			visit.UTMContent = req.UTMContent
		}
		if visit.UTMTerm == "" {
			visit.UTMTerm = req.UTMTerm
		}
		if visit.RefererURL == "" {
			visit.RefererURL = req.Referer
		}
		if visit.Resolution == "" {
			visit.Resolution = req.ScreenRes
		}
		if visit.ClientIP == "" {
			visit.ClientIP = req.ClientIP
		}
		if visit.BrowserLang == "" {
			// Extract primary language from Accept-Language header (e.g., "en-US" from "en-US,en;q=0.9,...")
			// Truncate to 20 chars to match database schema (VARCHAR(20))
			lang := req.AcceptLang
			// Find first comma to get primary language only
			if idx := strings.IndexAny(lang, ",;"); idx > 0 {
				lang = lang[:idx]
			}
			// Truncate to 20 chars max
			if len(lang) > 20 {
				lang = lang[:20]
			}
			visit.BrowserLang = lang
		}
	}

	return visit
}

// handleVisitorRecognition handles visitor_returning and visitor_count_visits.
// PHP: core/Tracker/Visit.php::recognizeTheVisitor()
func (m *visitManager) handleVisitorRecognition(ctx context.Context, visit *domain.Visit, req *ParsedRequest, isNewVisit bool) error {
	// Default: new visitor
	visit.VisitorReturning = 0
	visit.VisitorCountVisits = 1

	if m.visitorCountStore == nil {
		return nil
	}

	// Get visitor's historical visit count
	count, err := m.visitorCountStore.GetVisitorCount(ctx, req.SiteID, req.VisitorID)
	if err != nil {
		return err
	}

	if count > 0 {
		// Returning visitor
		visit.VisitorReturning = 1
		if isNewVisit {
			// New visit for returning visitor - increment count
			count++
			if err := m.visitorCountStore.IncrementVisitorCount(ctx, req.SiteID, req.VisitorID); err != nil {
				return err
			}
		}
		visit.VisitorCountVisits = count
	} else if isNewVisit {
		// First ever visit - initialize counter
		if err := m.visitorCountStore.SetVisitorCount(ctx, req.SiteID, req.VisitorID, 1); err != nil {
			return err
		}
	}

	return nil
}

// updateVisitInMemory updates visit object in memory (no persistence).
func (m *visitManager) updateVisitInMemory(visit *domain.Visit, event *domain.Event) {
	isPing := event.IsPing
	isEvent := event.Type == "event"

	if isPing {
		// Ping only updates time
		visit.LastActionTime = event.Timestamp
		return
	}

	// Calculate time spent on previous action
	if !visit.LastActionTime.IsZero() {
		timeSpent := int(event.Timestamp.Sub(visit.LastActionTime).Seconds())
		if timeSpent > 1800 {
			timeSpent = 1800 // Cap at 30 minutes
		}
		if timeSpent > 0 {
			visit.TotalTime += timeSpent
			event.TimeSpentRefAction = timeSpent
		}
	}

	// Update counters
	visit.TotalActions++
	visit.PageviewPosition++
	if isEvent {
		visit.TotalEvents++
	}

	// Update exit action
	if event.ActionURLID > 0 {
		id := event.ActionURLID
		visit.ExitActionURL = &id
		visit.LastActionURLRef = &id
	}
	if event.ActionNameID > 0 {
		id := event.ActionNameID
		visit.ExitActionName = &id
		visit.LastActionNameRef = &id
	}

	// Set entry action on first non-ping action
	if visit.TotalActions == 1 {
		visit.EntryActionURL = visit.ExitActionURL
		visit.EntryActionName = visit.ExitActionName
	}

	visit.LastActionTime = event.Timestamp
}

// generateConfigID generates a browser fingerprint config ID.
// PHP: core/Tracker/Settings.php::getConfigId()
// Creates a hash from browser/device characteristics using the exact PHP algorithm.
func (m *visitManager) generateConfigID(req *ParsedRequest) string {
	// Build plugins map from request
	plugins := make(map[string]bool)
	plugins["fla"] = req.ConfigFlash != nil && *req.ConfigFlash == 1
	plugins["java"] = req.ConfigJava != nil && *req.ConfigJava == 1
	plugins["qt"] = req.ConfigQuickTime != nil && *req.ConfigQuickTime == 1
	plugins["realp"] = req.ConfigRealPlayer != nil && *req.ConfigRealPlayer == 1
	plugins["pdf"] = req.ConfigPDF != nil && *req.ConfigPDF == 1
	plugins["wma"] = req.ConfigWindowsMedia != nil && *req.ConfigWindowsMedia == 1
	plugins["ag"] = req.ConfigSilverlight != nil && *req.ConfigSilverlight == 1
	plugins["cookie"] = req.ConfigCookie != nil && *req.ConfigCookie == 1

	// Use the PHP-compatible algorithm
	return fingerprint.GenerateConfigID(
		req.ConfigOS,
		req.ConfigBrowserName,
		req.ConfigBrowserVersion,
		plugins,
		req.ClientIP,
		req.AcceptLang,
		m.matomoSalt,
		req.ScreenRes, // fingerprintHash (screen resolution)
		req.SiteID,    // idSite for per-site fingerprinting
	)
}

// findMatchingVisitor attempts to find a matching visitor based on config_id and IP.
// Returns the visitor ID if found within the attribution window.
// PHP: core/Tracker/Visit.php::findRecentVisit() - heuristic attribution logic
func (m *visitManager) findMatchingVisitor(ctx context.Context, req *ParsedRequest) (*cache.HeuristicAttributionData, error) {
	// Generate config_id for this request
	configID := m.generateConfigID(req)

	// Try to find a matching visitor
	matched, err := m.heuristicAttrStore.FindMatchingVisitor(ctx, req.SiteID, configID, req.ClientIP)
	if err != nil {
		return nil, fmt.Errorf("heuristic attribution lookup failed: %w", err)
	}

	return matched, nil
}

// RecordHeuristicAttribution records a visit for future heuristic attribution.
// This is called after a successful visit creation.
// PHP: core/Tracker/Visit.php - record visit for future matching
func (m *visitManager) RecordHeuristicAttribution(ctx context.Context, visit *domain.Visit) error {
	if !m.enableHeuristicAttr || m.heuristicAttrStore == nil {
		return nil // Disabled
	}

	configID := visit.ConfigID
	if configID == "" {
		// Can't record without config_id
		return nil
	}

	if err := m.heuristicAttrStore.RecordVisit(ctx, visit.SiteID, visit.VisitorID, configID, visit.ClientIP); err != nil {
		return fmt.Errorf("record heuristic attribution failed: %w", err)
	}

	return nil
}

// NoopVisitManager is a no-op implementation for testing.
type NoopVisitManager struct{}

// NewNoopVisitManager creates a no-op visit manager.
func NewNoopVisitManager() VisitManager {
	return &NoopVisitManager{}
}

// GetOrCreateVisit returns a new visit without persistence.
func (m *NoopVisitManager) GetOrCreateVisit(ctx context.Context, req *ParsedRequest) (*domain.Visit, bool, error) {
	eventTime := req.EventTime
	if eventTime.IsZero() {
		eventTime = req.ReceivedAt
	}
	if eventTime.IsZero() {
		eventTime = time.Now()
	}

	visit := &domain.Visit{
		IDVisit:            0,
		SiteID:             req.SiteID,
		VisitorID:          req.VisitorID,
		UserID:             req.UserID,
		FirstActionTime:    eventTime,
		LastActionTime:     eventTime,
		VisitDate:          time.Date(eventTime.Year(), eventTime.Month(), eventTime.Day(), 0, 0, 0, 0, eventTime.Location()),
		TotalActions:       0,
		TotalEvents:        0,
		TotalTime:          0,
		VisitorReturning:   0,
		VisitorCountVisits: 1,
	}
	return visit, true, nil
}

// UpdateVisit does nothing in noop mode.
func (m *NoopVisitManager) UpdateVisit(ctx context.Context, visit *domain.Visit, event *domain.Event) error {
	return nil
}

// RecordHeuristicAttribution does nothing in noop mode.
func (m *NoopVisitManager) RecordHeuristicAttribution(ctx context.Context, visit *domain.Visit) error {
	return nil
}
