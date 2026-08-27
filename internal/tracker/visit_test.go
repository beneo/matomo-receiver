package tracker

import (
	"context"
	"testing"
	"time"

	"github.com/beneo/matomo-receiver/internal/tracker/domain"
)

func TestNoopVisitManager_GetOrCreateVisit(t *testing.T) {
	vm := NewNoopVisitManager()
	ctx := context.Background()

	now := time.Now()
	req := &ParsedRequest{
		SiteID:     1,
		VisitorID:  "abc123def456789a",
		UserID:     "user123",
		EventTime:  now,
		ReceivedAt: now,
	}

	visit, isNew, err := vm.GetOrCreateVisit(ctx, req)

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if !isNew {
		t.Error("expected isNew=true for noop manager")
	}

	if visit == nil {
		t.Fatal("expected non-nil visit")
	}

	if visit.SiteID != 1 {
		t.Errorf("expected SiteID=1, got %d", visit.SiteID)
	}

	if visit.VisitorID != "abc123def456789a" {
		t.Errorf("expected VisitorID=abc123def456789a, got %s", visit.VisitorID)
	}

	if visit.UserID != "user123" {
		t.Errorf("expected UserID=user123, got %s", visit.UserID)
	}

	if visit.VisitorReturning != 0 {
		t.Errorf("expected VisitorReturning=0, got %d", visit.VisitorReturning)
	}

	if visit.VisitorCountVisits != 1 {
		t.Errorf("expected VisitorCountVisits=1, got %d", visit.VisitorCountVisits)
	}
}

func TestNoopVisitManager_UpdateVisit(t *testing.T) {
	vm := NewNoopVisitManager()
	ctx := context.Background()

	// Should not error
	err := vm.UpdateVisit(ctx, nil, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func TestVisitManager_GenerateConfigID(t *testing.T) {
	vm := &visitManager{
		matomoSalt: "test_salt",
	}

	// Create pointer to int for plugin values
	ptrInt := func(v int) *int { return &v }

	tests := []struct {
		name string
		req  *ParsedRequest
	}{
		{
			name: "basic request - Windows Chrome",
			req: &ParsedRequest{
				SiteID:               1,
				ConfigOS:             "WIN",
				ConfigBrowserName:    "CH",
				ConfigBrowserVersion: "120",
				ClientIP:             "192.168.1.1",
				AcceptLang:           "en-US",
				ScreenRes:            "1920x1080",
				ConfigFlash:          ptrInt(0),
				ConfigJava:           ptrInt(0),
				ConfigQuickTime:      ptrInt(0),
				ConfigRealPlayer:     ptrInt(0),
				ConfigPDF:            ptrInt(1),
				ConfigWindowsMedia:   ptrInt(0),
				ConfigSilverlight:    ptrInt(0),
				ConfigCookie:         ptrInt(1),
			},
		},
		{
			name: "different OS - Mac Chrome",
			req: &ParsedRequest{
				SiteID:               1,
				ConfigOS:             "MAC",
				ConfigBrowserName:    "CH",
				ConfigBrowserVersion: "120",
				ClientIP:             "192.168.1.1",
				AcceptLang:           "en-US",
				ScreenRes:            "1920x1080",
				ConfigFlash:          ptrInt(0),
				ConfigJava:           ptrInt(0),
				ConfigQuickTime:      ptrInt(0),
				ConfigRealPlayer:     ptrInt(0),
				ConfigPDF:            ptrInt(1),
				ConfigWindowsMedia:   ptrInt(0),
				ConfigSilverlight:    ptrInt(0),
				ConfigCookie:         ptrInt(1),
			},
		},
		{
			name: "different browser - Windows Firefox",
			req: &ParsedRequest{
				SiteID:               1,
				ConfigOS:             "WIN",
				ConfigBrowserName:    "FF",
				ConfigBrowserVersion: "115",
				ClientIP:             "192.168.1.1",
				AcceptLang:           "en-US",
				ScreenRes:            "1920x1080",
				ConfigFlash:          ptrInt(0),
				ConfigJava:           ptrInt(0),
				ConfigQuickTime:      ptrInt(0),
				ConfigRealPlayer:     ptrInt(0),
				ConfigPDF:            ptrInt(1),
				ConfigWindowsMedia:   ptrInt(0),
				ConfigSilverlight:    ptrInt(0),
				ConfigCookie:         ptrInt(1),
			},
		},
		{
			name: "different IP",
			req: &ParsedRequest{
				SiteID:               1,
				ConfigOS:             "WIN",
				ConfigBrowserName:    "CH",
				ConfigBrowserVersion: "120",
				ClientIP:             "10.0.0.100",
				AcceptLang:           "en-US",
				ScreenRes:            "1920x1080",
				ConfigFlash:          ptrInt(0),
				ConfigJava:           ptrInt(0),
				ConfigQuickTime:      ptrInt(0),
				ConfigRealPlayer:     ptrInt(0),
				ConfigPDF:            ptrInt(1),
				ConfigWindowsMedia:   ptrInt(0),
				ConfigSilverlight:    ptrInt(0),
				ConfigCookie:         ptrInt(1),
			},
		},
		{
			name: "different site",
			req: &ParsedRequest{
				SiteID:               2,
				ConfigOS:             "WIN",
				ConfigBrowserName:    "CH",
				ConfigBrowserVersion: "120",
				ClientIP:             "192.168.1.1",
				AcceptLang:           "en-US",
				ScreenRes:            "1920x1080",
				ConfigFlash:          ptrInt(0),
				ConfigJava:           ptrInt(0),
				ConfigQuickTime:      ptrInt(0),
				ConfigRealPlayer:     ptrInt(0),
				ConfigPDF:            ptrInt(1),
				ConfigWindowsMedia:   ptrInt(0),
				ConfigSilverlight:    ptrInt(0),
				ConfigCookie:         ptrInt(1),
			},
		},
	}

	configIDs := make(map[string]bool)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configID := vm.generateConfigID(tt.req)

			// Should be 16 hex chars (8 bytes)
			if len(configID) != 16 {
				t.Errorf("expected 16 char configID, got %d: %s", len(configID), configID)
			}

			// Check for collisions
			if configIDs[configID] {
				t.Errorf("duplicate configID: %s", configID)
			}
			configIDs[configID] = true
		})
	}
}

func TestVisitManager_CreateNewVisit(t *testing.T) {
	vm := &visitManager{
		visitTimeout:      30 * time.Minute,
		attributionWindow: 6 * 30 * 24 * time.Hour,
	}

	now := time.Now()
	req := &ParsedRequest{
		SiteID:      1,
		VisitorID:   "abc123def456789a",
		UserID:      "user123",
		EventTime:   now,
		ReceivedAt:  now,
		ScreenRes:   "1920x1080",
		ClientIP:    "192.168.1.1",
		AcceptLang:  "en-US",
		UserAgent:   "Mozilla/5.0",
		Referer:     "https://google.com",
		UTMSource:   "google",
		UTMMedium:   "cpc",
		UTMCampaign: "spring_sale",
	}

	visit := vm.createNewVisit(req)

	if visit.SiteID != 1 {
		t.Errorf("expected SiteID=1, got %d", visit.SiteID)
	}

	if visit.VisitorID != "abc123def456789a" {
		t.Errorf("expected VisitorID=abc123def456789a, got %s", visit.VisitorID)
	}

	if visit.UserID != "user123" {
		t.Errorf("expected UserID=user123, got %s", visit.UserID)
	}

	if visit.FirstActionTime != now {
		t.Errorf("expected FirstActionTime=%v, got %v", now, visit.FirstActionTime)
	}

	if visit.Resolution != "1920x1080" {
		t.Errorf("expected Resolution=1920x1080, got %s", visit.Resolution)
	}

	if visit.UTMSource != "google" {
		t.Errorf("expected UTMSource=google, got %s", visit.UTMSource)
	}

	if visit.RefererURL != "https://google.com" {
		t.Errorf("expected RefererURL=https://google.com, got %s", visit.RefererURL)
	}

	if visit.VisitorReturning != 0 {
		t.Errorf("expected VisitorReturning=0 (new), got %d", visit.VisitorReturning)
	}

	if visit.VisitorCountVisits != 1 {
		t.Errorf("expected VisitorCountVisits=1, got %d", visit.VisitorCountVisits)
	}

	if visit.ConfigID == "" {
		t.Error("expected non-empty ConfigID")
	}
}

func TestVisitManager_ZeroEventTime(t *testing.T) {
	vm := &visitManager{}

	now := time.Now()
	req := &ParsedRequest{
		SiteID:     1,
		VisitorID:  "abc123def456789a",
		ReceivedAt: now,
		// EventTime is zero
	}

	visit := vm.createNewVisit(req)

	// Should use ReceivedAt when EventTime is zero
	if visit.FirstActionTime != now {
		t.Errorf("expected FirstActionTime=%v, got %v", now, visit.FirstActionTime)
	}
}

func TestVisitManager_VisitDate(t *testing.T) {
	vm := &visitManager{}

	// Test that VisitDate is set to start of day
	eventTime := time.Date(2024, 6, 15, 14, 30, 45, 0, time.Local)
	req := &ParsedRequest{
		SiteID:    1,
		VisitorID: "abc123def456789a",
		EventTime: eventTime,
	}

	visit := vm.createNewVisit(req)

	expectedDate := time.Date(2024, 6, 15, 0, 0, 0, 0, time.Local)
	if visit.VisitDate != expectedDate {
		t.Errorf("expected VisitDate=%v, got %v", expectedDate, visit.VisitDate)
	}
}

func TestVisitManager_UpdateVisitInMemory_Normal(t *testing.T) {
	vm := &visitManager{
		visitTimeout: 30 * time.Minute,
	}

	now := time.Now()
	visit := &domain.Visit{
		SiteID:          1,
		VisitorID:       "abc123def456789a",
		FirstActionTime: now,
		LastActionTime:  now,
		TotalActions:    1,
		TotalEvents:     0,
		TotalTime:       0,
	}

	// Second action 30 seconds later
	event := &domain.Event{
		Type:         "pageview",
		Timestamp:    now.Add(30 * time.Second),
		ActionURLID:  100,
		ActionNameID: 200,
	}

	vm.updateVisitInMemory(visit, event)

	if visit.TotalActions != 2 {
		t.Errorf("expected TotalActions=2, got %d", visit.TotalActions)
	}

	if visit.TotalTime != 30 {
		t.Errorf("expected TotalTime=30, got %d", visit.TotalTime)
	}

	if visit.ExitActionURL == nil || *visit.ExitActionURL != 100 {
		t.Error("expected ExitActionURL=100")
	}

	if visit.ExitActionName == nil || *visit.ExitActionName != 200 {
		t.Error("expected ExitActionName=200")
	}

	if event.TimeSpentRefAction != 30 {
		t.Errorf("expected TimeSpentRefAction=30, got %d", event.TimeSpentRefAction)
	}
}

func TestVisitManager_UpdateVisitInMemory_Ping(t *testing.T) {
	vm := &visitManager{
		visitTimeout: 30 * time.Minute,
	}

	now := time.Now()
	visit := &domain.Visit{
		SiteID:          1,
		VisitorID:       "abc123def456789a",
		FirstActionTime: now,
		LastActionTime:  now,
		TotalActions:    1,
		TotalEvents:     0,
		TotalTime:       0,
	}

	// Ping request 30 seconds later
	pingTime := now.Add(30 * time.Second)
	event := &domain.Event{
		Type:      "pageview",
		Timestamp: pingTime,
		IsPing:    true,
	}

	vm.updateVisitInMemory(visit, event)

	// Ping should NOT increment action counter
	if visit.TotalActions != 1 {
		t.Errorf("expected TotalActions=1 (unchanged), got %d", visit.TotalActions)
	}

	// Ping should update last action time
	if visit.LastActionTime != pingTime {
		t.Errorf("expected LastActionTime=%v, got %v", pingTime, visit.LastActionTime)
	}

	// TotalTime should not change for ping
	if visit.TotalTime != 0 {
		t.Errorf("expected TotalTime=0 (unchanged for ping), got %d", visit.TotalTime)
	}
}

func TestVisitManager_UpdateVisitInMemory_Event(t *testing.T) {
	vm := &visitManager{}

	now := time.Now()
	visit := &domain.Visit{
		SiteID:          1,
		VisitorID:       "abc123def456789a",
		FirstActionTime: now,
		LastActionTime:  now,
		TotalActions:    1,
		TotalEvents:     0,
	}

	event := &domain.Event{
		Type:      "event",
		Timestamp: now.Add(10 * time.Second),
	}

	vm.updateVisitInMemory(visit, event)

	if visit.TotalEvents != 1 {
		t.Errorf("expected TotalEvents=1, got %d", visit.TotalEvents)
	}

	if visit.TotalActions != 2 {
		t.Errorf("expected TotalActions=2, got %d", visit.TotalActions)
	}
}

func TestVisitManager_UpdateVisitInMemory_TimeSpentCap(t *testing.T) {
	vm := &visitManager{}

	now := time.Now()
	visit := &domain.Visit{
		SiteID:          1,
		VisitorID:       "abc123def456789a",
		FirstActionTime: now,
		LastActionTime:  now,
		TotalActions:    1,
		TotalTime:       0,
	}

	// Action 2 hours later - should be capped at 30 min
	event := &domain.Event{
		Type:      "pageview",
		Timestamp: now.Add(2 * time.Hour),
	}

	vm.updateVisitInMemory(visit, event)

	// Time spent should be capped at 1800 seconds (30 min)
	if visit.TotalTime != 1800 {
		t.Errorf("expected TotalTime=1800 (capped), got %d", visit.TotalTime)
	}

	if event.TimeSpentRefAction != 1800 {
		t.Errorf("expected TimeSpentRefAction=1800, got %d", event.TimeSpentRefAction)
	}
}

func TestVisitManager_UpdateVisitInMemory_EntryAction(t *testing.T) {
	vm := &visitManager{}

	now := time.Now()
	visit := &domain.Visit{
		SiteID:          1,
		VisitorID:       "abc123def456789a",
		FirstActionTime: now,
		LastActionTime:  now,
		TotalActions:    0, // First action
	}

	event := &domain.Event{
		Type:         "pageview",
		Timestamp:    now,
		ActionURLID:  100,
		ActionNameID: 200,
	}

	vm.updateVisitInMemory(visit, event)

	// First action should set entry action
	if visit.EntryActionURL == nil || *visit.EntryActionURL != 100 {
		t.Error("expected EntryActionURL=100")
	}

	if visit.EntryActionName == nil || *visit.EntryActionName != 200 {
		t.Error("expected EntryActionName=200")
	}

	// Exit should also be set
	if visit.ExitActionURL == nil || *visit.ExitActionURL != 100 {
		t.Error("expected ExitActionURL=100")
	}

	// Second action
	event2 := &domain.Event{
		Type:         "pageview",
		Timestamp:    now.Add(10 * time.Second),
		ActionURLID:  300,
		ActionNameID: 400,
	}

	vm.updateVisitInMemory(visit, event2)

	// Entry should not change
	if *visit.EntryActionURL != 100 {
		t.Error("entry should remain 100")
	}

	// Exit should be updated
	if *visit.ExitActionURL != 300 {
		t.Errorf("expected ExitActionURL=300, got %d", *visit.ExitActionURL)
	}
}
