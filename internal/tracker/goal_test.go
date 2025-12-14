package tracker

import (
	"context"
	"testing"
	"time"

	"github.com/beneo/matomo-receiver/internal/tracker/domain"
)

func TestNoopGoalManager_ProcessGoals(t *testing.T) {
	gm := NewNoopGoalManager()
	ctx := context.Background()

	req := &ParsedRequest{
		SiteID: 1,
		URL:    "https://example.com/thank-you",
		GoalID: intPtr(1),
	}
	visit := &domain.Visit{
		IDVisit: 100,
		SiteID:  1,
	}

	result, err := gm.ProcessGoals(ctx, req, visit)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result == nil {
		t.Fatal("expected non-nil result")
	}

	// Noop should return empty result
	if result.HasConversions() {
		t.Error("noop should not have conversions")
	}
}

func TestGoalManager_ExplicitGoal(t *testing.T) {
	gm := NewGoalManager(GoalManagerConfig{})
	ctx := context.Background()

	goalID := 5
	revenue := 99.99
	req := &ParsedRequest{
		SiteID:    1,
		URL:       "https://example.com/thank-you",
		GoalID:    &goalID,
		Revenue:   &revenue,
		VisitorID: "abc123def456789a",
		EventTime: time.Now(),
	}
	visit := &domain.Visit{
		IDVisit:   100,
		SiteID:    1,
		VisitorID: "abc123def456789a",
	}

	result, err := gm.ProcessGoals(ctx, req, visit)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.HasConversions() {
		t.Fatal("expected conversion")
	}

	if len(result.Conversions) != 1 {
		t.Fatalf("expected 1 conversion, got %d", len(result.Conversions))
	}

	conv := result.Conversions[0]
	if conv.IDGoal != 5 {
		t.Errorf("expected goal ID 5, got %d", conv.IDGoal)
	}

	if conv.Revenue == nil || *conv.Revenue != 99.99 {
		t.Error("expected revenue 99.99")
	}

	if conv.IDVisit != 100 {
		t.Errorf("expected visit ID 100, got %d", conv.IDVisit)
	}
}

func TestGoalManager_MatchPattern(t *testing.T) {
	gm := &goalManager{}

	tests := []struct {
		name          string
		value         string
		pattern       string
		patternType   string
		caseSensitive bool
		expected      bool
	}{
		{
			name:        "contains match",
			value:       "https://example.com/thank-you",
			pattern:     "thank-you",
			patternType: domain.GoalPatternContains,
			expected:    true,
		},
		{
			name:        "contains no match",
			value:       "https://example.com/contact",
			pattern:     "thank-you",
			patternType: domain.GoalPatternContains,
			expected:    false,
		},
		{
			name:        "exact match",
			value:       "Thank You",
			pattern:     "Thank You",
			patternType: domain.GoalPatternExact,
			expected:    true,
		},
		{
			name:        "exact no match",
			value:       "Thank You Page",
			pattern:     "Thank You",
			patternType: domain.GoalPatternExact,
			expected:    false,
		},
		{
			name:        "regex match",
			value:       "https://example.com/order/12345",
			pattern:     "/order/\\d+",
			patternType: domain.GoalPatternRegex,
			expected:    true,
		},
		{
			name:        "regex no match",
			value:       "https://example.com/order/abc",
			pattern:     "/order/\\d+$",
			patternType: domain.GoalPatternRegex,
			expected:    false,
		},
		{
			name:          "case insensitive",
			value:         "THANK YOU",
			pattern:       "thank you",
			patternType:   domain.GoalPatternContains,
			caseSensitive: false,
			expected:      true,
		},
		{
			name:          "case sensitive",
			value:         "THANK YOU",
			pattern:       "thank you",
			patternType:   domain.GoalPatternContains,
			caseSensitive: true,
			expected:      false,
		},
		{
			name:        "empty value",
			value:       "",
			pattern:     "test",
			patternType: domain.GoalPatternContains,
			expected:    false,
		},
		{
			name:        "empty pattern",
			value:       "test",
			pattern:     "",
			patternType: domain.GoalPatternContains,
			expected:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := gm.matchPattern(tt.value, tt.pattern, tt.patternType, tt.caseSensitive)
			if result != tt.expected {
				t.Errorf("expected %v, got %v", tt.expected, result)
			}
		})
	}
}

func TestGoalManager_ParseEcommerceItems(t *testing.T) {
	gm := &goalManager{}

	visit := &domain.Visit{
		IDVisit: 100,
		SiteID:  1,
	}

	tests := []struct {
		name        string
		itemsJSON   string
		expectedLen int
		checkFirst  func(*testing.T, *domain.ConversionItem)
	}{
		{
			name:        "single item",
			itemsJSON:   `[["SKU001","Product Name","Category",29.99,2]]`,
			expectedLen: 1,
			checkFirst: func(t *testing.T, item *domain.ConversionItem) {
				if item.SKU != "SKU001" {
					t.Errorf("expected SKU001, got %s", item.SKU)
				}
				if item.Name != "Product Name" {
					t.Errorf("expected Product Name, got %s", item.Name)
				}
				if item.Category != "Category" {
					t.Errorf("expected Category, got %s", item.Category)
				}
				if item.Price != 29.99 {
					t.Errorf("expected 29.99, got %f", item.Price)
				}
				if item.Quantity != 2 {
					t.Errorf("expected 2, got %d", item.Quantity)
				}
			},
		},
		{
			name:        "multiple items",
			itemsJSON:   `[["SKU001","Product 1","Cat1",10.00,1],["SKU002","Product 2","Cat2",20.00,3]]`,
			expectedLen: 2,
		},
		{
			name:        "item with category array",
			itemsJSON:   `[["SKU001","Product",["Cat1","Cat2","Cat3"],15.00,1]]`,
			expectedLen: 1,
			checkFirst: func(t *testing.T, item *domain.ConversionItem) {
				if item.Category != "Cat1" {
					t.Errorf("expected Cat1, got %s", item.Category)
				}
				if item.Category2 != "Cat2" {
					t.Errorf("expected Cat2, got %s", item.Category2)
				}
				if item.Category3 != "Cat3" {
					t.Errorf("expected Cat3, got %s", item.Category3)
				}
			},
		},
		{
			name:        "minimal item",
			itemsJSON:   `[["SKU001","Product"]]`,
			expectedLen: 1,
			checkFirst: func(t *testing.T, item *domain.ConversionItem) {
				if item.SKU != "SKU001" {
					t.Errorf("expected SKU001, got %s", item.SKU)
				}
				if item.Quantity != 1 {
					t.Errorf("expected default quantity 1, got %d", item.Quantity)
				}
			},
		},
		{
			name:        "empty array",
			itemsJSON:   `[]`,
			expectedLen: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := &ParsedRequest{
				SiteID:         1,
				EcommerceID:    "ORDER123",
				EcommerceItems: tt.itemsJSON,
				VisitorID:      "abc123def456789a",
				EventTime:      time.Now(),
			}

			items, err := gm.parseEcommerceItems(req, visit)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if len(items) != tt.expectedLen {
				t.Fatalf("expected %d items, got %d", tt.expectedLen, len(items))
			}

			if tt.checkFirst != nil && len(items) > 0 {
				tt.checkFirst(t, items[0])
			}
		})
	}
}

func TestGoalManager_Ecommerce(t *testing.T) {
	gm := NewGoalManager(GoalManagerConfig{})
	ctx := context.Background()

	subtotal := 100.00
	tax := 8.00
	shipping := 5.00
	discount := 10.00
	revenue := 103.00

	req := &ParsedRequest{
		SiteID:            1,
		EcommerceID:       "ORDER123",
		EcommerceItems:    `[["SKU001","Product",["Cat"],50.00,2]]`,
		EcommerceSubtotal: &subtotal,
		EcommerceTax:      &tax,
		EcommerceShipping: &shipping,
		EcommerceDiscount: &discount,
		Revenue:           &revenue,
		VisitorID:         "abc123def456789a",
		EventTime:         time.Now(),
	}
	visit := &domain.Visit{
		IDVisit:   100,
		SiteID:    1,
		VisitorID: "abc123def456789a",
	}

	result, err := gm.ProcessGoals(ctx, req, visit)

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.HasConversions() {
		t.Fatal("expected conversion")
	}

	conv := result.Conversions[0]
	if conv.IDGoal != domain.GoalIDOrder {
		t.Errorf("expected order goal ID %d, got %d", domain.GoalIDOrder, conv.IDGoal)
	}

	if conv.OrderID != "ORDER123" {
		t.Errorf("expected order ID ORDER123, got %s", conv.OrderID)
	}

	if conv.Revenue == nil || *conv.Revenue != 103.00 {
		t.Error("expected revenue 103.00")
	}

	if !result.HasItems() {
		t.Fatal("expected items")
	}

	if len(result.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(result.Items))
	}
}

func TestConversion_IsOrderCart(t *testing.T) {
	order := &domain.Conversion{IDGoal: domain.GoalIDOrder}
	if !order.IsOrder() {
		t.Error("expected IsOrder true")
	}
	if order.IsCart() {
		t.Error("expected IsCart false")
	}

	cart := &domain.Conversion{IDGoal: domain.GoalIDCart}
	if cart.IsOrder() {
		t.Error("expected IsOrder false")
	}
	if !cart.IsCart() {
		t.Error("expected IsCart true")
	}
}

func TestGoalConversionResult_GetTotalRevenue(t *testing.T) {
	rev1 := 50.0
	rev2 := 30.0

	result := &domain.GoalConversionResult{
		Conversions: []*domain.Conversion{
			{IDGoal: 1, Revenue: &rev1},
			{IDGoal: 2, Revenue: &rev2},
			{IDGoal: 3, Revenue: nil}, // No revenue
		},
	}

	total := result.GetTotalRevenue()
	if total != 80.0 {
		t.Errorf("expected 80.0, got %f", total)
	}
}

func TestGoal_IsEcommerceGoal(t *testing.T) {
	tests := []struct {
		goalID   int
		expected bool
	}{
		{domain.GoalIDOrder, true},
		{domain.GoalIDCart, true},
		{1, false},
		{5, false},
	}

	for _, tt := range tests {
		goal := &domain.Goal{IDGoal: tt.goalID}
		if goal.IsEcommerceGoal() != tt.expected {
			t.Errorf("goal %d: expected %v", tt.goalID, tt.expected)
		}
	}
}

// intPtr helper is in bulk_test.go
