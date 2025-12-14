package starrocks

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/beneo/matomo-receiver/internal/tracker/domain"
)

func init() {
	// Initialize Snowflake for tests
	if err := idgen.Initialize(2); err != nil {
		panic("failed to initialize snowflake: " + err.Error())
	}
}

// createTestAdapter creates a SinkAdapter with miniredis for testing
func createTestAdapter(t *testing.T) (*SinkAdapter, func()) {
	t.Helper()

	s, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to create miniredis: %v", err)
	}

	client := redis.NewClient(&redis.Options{
		Addr: s.Addr(),
	})

	actionCache := cache.NewActionCacheWithClient(client, 24*time.Hour)
	adapter := &SinkAdapter{actionCache: actionCache}

	cleanup := func() {
		client.Close()
		s.Close()
	}

	return adapter, cleanup
}

// TestBuildDomainLinkRow_NoActions tests buildDomainLinkRow with no action fields
func TestBuildDomainLinkRow_NoActions(t *testing.T) {
	adapter, cleanup := createTestAdapter(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	evt := &domain.Event{
		EventID:   "test-event-1",
		SiteID:    1,
		VisitorID: "abcd1234abcd1234",
		EventTime: now,
		EventDate: now,
	}

	state := &cache.VisitState{IDVisit: 100}

	lr, newActions, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify basic fields
	if lr.SiteID != 1 {
		t.Errorf("expected SiteID=1, got %d", lr.SiteID)
	}
	if lr.VisitID != 100 {
		t.Errorf("expected VisitID=100, got %d", lr.VisitID)
	}

	// No actions should be created
	if len(newActions) != 0 {
		t.Errorf("expected 0 new actions, got %d", len(newActions))
	}

	// All idaction fields should be nil
	if lr.IDActionContentName != nil {
		t.Error("expected IDActionContentName to be nil")
	}
	if lr.IDActionProductSKU != nil {
		t.Error("expected IDActionProductSKU to be nil")
	}
	if lr.EventCat != nil {
		t.Error("expected EventCat to be nil")
	}
}

// TestBuildDomainLinkRow_ContentTracking tests content tracking fields
func TestBuildDomainLinkRow_ContentTracking(t *testing.T) {
	adapter, cleanup := createTestAdapter(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	evt := &domain.Event{
		EventID:            "test-event-2",
		SiteID:             1,
		VisitorID:          "abcd1234abcd1234",
		EventTime:          now,
		EventDate:          now,
		ContentName:        "banner_homepage",
		ContentPiece:       "image.png",
		ContentTarget:      "https://target.com",
		ContentInteraction: "click",
	}

	state := &cache.VisitState{IDVisit: 100}

	lr, newActions, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have 4 new actions (all content tracking fields)
	if len(newActions) != 4 {
		t.Errorf("expected 4 new actions, got %d", len(newActions))
	}

	// All content tracking fields should be set
	if lr.IDActionContentName == nil {
		t.Error("expected IDActionContentName to be set")
	}
	if lr.IDActionContentPiece == nil {
		t.Error("expected IDActionContentPiece to be set")
	}
	if lr.IDActionContentTarget == nil {
		t.Error("expected IDActionContentTarget to be set")
	}
	if lr.IDActionContentInteraction == nil {
		t.Error("expected IDActionContentInteraction to be set")
	}

	// Verify action types in newActions
	actionTypes := make(map[int]bool)
	for _, a := range newActions {
		actionTypes[a.Type] = true
	}
	if !actionTypes[cache.ActionTypeContentName] {
		t.Error("missing ActionTypeContentName in newActions")
	}
	if !actionTypes[cache.ActionTypeContentPiece] {
		t.Error("missing ActionTypeContentPiece in newActions")
	}
	if !actionTypes[cache.ActionTypeContentTarget] {
		t.Error("missing ActionTypeContentTarget in newActions")
	}
	if !actionTypes[cache.ActionTypeContentInteraction] {
		t.Error("missing ActionTypeContentInteraction in newActions")
	}
}

// TestBuildDomainLinkRow_ProductTracking tests product tracking fields
func TestBuildDomainLinkRow_ProductTracking(t *testing.T) {
	adapter, cleanup := createTestAdapter(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()
	price := 99.99

	evt := &domain.Event{
		EventID:           "test-event-3",
		SiteID:            1,
		VisitorID:         "abcd1234abcd1234",
		EventTime:         now,
		EventDate:         now,
		ProductSKU:        "SKU-12345",
		ProductName:       "Test Product",
		ProductCategories: []string{"Electronics", "Phones", "Smartphones"},
		ProductPrice:      &price,
	}

	state := &cache.VisitState{IDVisit: 100}

	lr, newActions, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have 5 new actions (SKU, Name, 3 categories)
	if len(newActions) != 5 {
		t.Errorf("expected 5 new actions, got %d", len(newActions))
	}

	// Product fields should be set
	if lr.IDActionProductSKU == nil {
		t.Error("expected IDActionProductSKU to be set")
	}
	if lr.IDActionProductName == nil {
		t.Error("expected IDActionProductName to be set")
	}
	if lr.IDActionProductCat == nil {
		t.Error("expected IDActionProductCat to be set")
	}
	if lr.IDActionProductCat2 == nil {
		t.Error("expected IDActionProductCat2 to be set")
	}
	if lr.IDActionProductCat3 == nil {
		t.Error("expected IDActionProductCat3 to be set")
	}
	// Cat4 and Cat5 should be nil (only 3 categories)
	if lr.IDActionProductCat4 != nil {
		t.Error("expected IDActionProductCat4 to be nil")
	}
	if lr.IDActionProductCat5 != nil {
		t.Error("expected IDActionProductCat5 to be nil")
	}

	// Price should be set
	if lr.ProductPrice == nil || *lr.ProductPrice != 99.99 {
		t.Errorf("expected ProductPrice=99.99, got %v", lr.ProductPrice)
	}
}

// TestBuildDomainLinkRow_EventTracking tests event tracking fields
func TestBuildDomainLinkRow_EventTracking(t *testing.T) {
	adapter, cleanup := createTestAdapter(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	evt := &domain.Event{
		EventID:       "test-event-4",
		SiteID:        1,
		VisitorID:     "abcd1234abcd1234",
		EventTime:     now,
		EventDate:     now,
		EventCategory: "Video",
		EventAction:   "Play",
	}

	state := &cache.VisitState{IDVisit: 100}

	lr, newActions, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have 2 new actions
	if len(newActions) != 2 {
		t.Errorf("expected 2 new actions, got %d", len(newActions))
	}

	// Event fields should be set
	if lr.EventCat == nil {
		t.Error("expected EventCat to be set")
	}
	if lr.EventAct == nil {
		t.Error("expected EventAct to be set")
	}
}

// TestBuildDomainLinkRow_AllFields tests all idaction fields together
func TestBuildDomainLinkRow_AllFields(t *testing.T) {
	adapter, cleanup := createTestAdapter(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()
	price := 49.99

	evt := &domain.Event{
		EventID:   "test-event-5",
		SiteID:    1,
		VisitorID: "abcd1234abcd1234",
		EventTime: now,
		EventDate: now,
		// Content tracking (4)
		ContentName:        "promo_banner",
		ContentPiece:       "banner.jpg",
		ContentTarget:      "https://promo.example.com",
		ContentInteraction: "view",
		// Product tracking (7 = SKU + Name + 5 categories)
		ProductSKU:        "PROD-001",
		ProductName:       "Widget",
		ProductCategories: []string{"Cat1", "Cat2", "Cat3", "Cat4", "Cat5"},
		ProductPrice:      &price,
		// Event tracking (2)
		EventCategory: "Ecommerce",
		EventAction:   "AddToCart",
	}

	state := &cache.VisitState{IDVisit: 100}

	lr, newActions, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should have 13 new actions (4 content + 7 product + 2 event)
	if len(newActions) != 13 {
		t.Errorf("expected 13 new actions, got %d", len(newActions))
	}

	// All fields should be set
	if lr.IDActionContentName == nil {
		t.Error("expected IDActionContentName to be set")
	}
	if lr.IDActionProductSKU == nil {
		t.Error("expected IDActionProductSKU to be set")
	}
	if lr.IDActionProductCat5 == nil {
		t.Error("expected IDActionProductCat5 to be set")
	}
	if lr.EventCat == nil {
		t.Error("expected EventCat to be set")
	}
	if lr.EventAct == nil {
		t.Error("expected EventAct to be set")
	}
}

// TestBuildDomainLinkRow_CachedActions tests that cached actions don't create new entries
func TestBuildDomainLinkRow_CachedActions(t *testing.T) {
	adapter, cleanup := createTestAdapter(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	evt := &domain.Event{
		EventID:       "test-event-6",
		SiteID:        1,
		VisitorID:     "abcd1234abcd1234",
		EventTime:     now,
		EventDate:     now,
		EventCategory: "Video",
		EventAction:   "Play",
	}

	state := &cache.VisitState{IDVisit: 100}

	// First call - should create new actions
	lr1, newActions1, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("first call failed: %v", err)
	}
	if len(newActions1) != 2 {
		t.Errorf("first call: expected 2 new actions, got %d", len(newActions1))
	}

	// Second call with same event - should not create new actions (cached)
	evt.EventID = "test-event-7" // Different event ID
	lr2, newActions2, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("second call failed: %v", err)
	}
	if len(newActions2) != 0 {
		t.Errorf("second call: expected 0 new actions (cached), got %d", len(newActions2))
	}

	// Both should have the same action IDs
	if *lr1.EventCat != *lr2.EventCat {
		t.Errorf("EventCat IDs should match: %d vs %d", *lr1.EventCat, *lr2.EventCat)
	}
	if *lr1.EventAct != *lr2.EventAct {
		t.Errorf("EventAct IDs should match: %d vs %d", *lr1.EventAct, *lr2.EventAct)
	}
}

// TestBuildDomainLinkRow_MaxCategories tests that only 5 categories are processed
func TestBuildDomainLinkRow_MaxCategories(t *testing.T) {
	adapter, cleanup := createTestAdapter(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	evt := &domain.Event{
		EventID:   "test-event-8",
		SiteID:    1,
		VisitorID: "abcd1234abcd1234",
		EventTime: now,
		EventDate: now,
		// 7 categories, but only 5 should be processed
		ProductCategories: []string{"Cat1", "Cat2", "Cat3", "Cat4", "Cat5", "Cat6", "Cat7"},
	}

	state := &cache.VisitState{IDVisit: 100}

	lr, newActions, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should only have 5 new actions (max 5 categories)
	if len(newActions) != 5 {
		t.Errorf("expected 5 new actions (max categories), got %d", len(newActions))
	}

	// All 5 category fields should be set
	if lr.IDActionProductCat == nil {
		t.Error("expected IDActionProductCat to be set")
	}
	if lr.IDActionProductCat2 == nil {
		t.Error("expected IDActionProductCat2 to be set")
	}
	if lr.IDActionProductCat3 == nil {
		t.Error("expected IDActionProductCat3 to be set")
	}
	if lr.IDActionProductCat4 == nil {
		t.Error("expected IDActionProductCat4 to be set")
	}
	if lr.IDActionProductCat5 == nil {
		t.Error("expected IDActionProductCat5 to be set")
	}
}

// TestBuildDomainLinkRow_EmptyCategories tests that empty categories are skipped
func TestBuildDomainLinkRow_EmptyCategories(t *testing.T) {
	adapter, cleanup := createTestAdapter(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	evt := &domain.Event{
		EventID:   "test-event-9",
		SiteID:    1,
		VisitorID: "abcd1234abcd1234",
		EventTime: now,
		EventDate: now,
		// Mix of empty and non-empty categories
		ProductCategories: []string{"Cat1", "", "Cat3", "", "Cat5"},
	}

	state := &cache.VisitState{IDVisit: 100}

	lr, newActions, err := adapter.buildDomainLinkRow(ctx, evt, state, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Should only have 3 new actions (empty strings skipped)
	if len(newActions) != 3 {
		t.Errorf("expected 3 new actions, got %d", len(newActions))
	}

	// Only Cat1, Cat3, Cat5 should be set (in order)
	if lr.IDActionProductCat == nil {
		t.Error("expected IDActionProductCat to be set")
	}
	if lr.IDActionProductCat2 == nil {
		t.Error("expected IDActionProductCat2 to be set (Cat3)")
	}
	if lr.IDActionProductCat3 == nil {
		t.Error("expected IDActionProductCat3 to be set (Cat5)")
	}
	// Cat4 and Cat5 should be nil
	if lr.IDActionProductCat4 != nil {
		t.Error("expected IDActionProductCat4 to be nil")
	}
	if lr.IDActionProductCat5 != nil {
		t.Error("expected IDActionProductCat5 to be nil")
	}
}
