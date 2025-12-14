package tracker

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/tracker/domain"
)

// GoalManager handles goal matching and conversion tracking.
type GoalManager interface {
	// ProcessGoals checks for goal conversions and returns any matches.
	// ActionSet 参数已移除: Goal 匹配基于 URL/Title 字符串，不需要提前知道 action IDs
	ProcessGoals(ctx context.Context, req *ParsedRequest, visit *domain.Visit) (*domain.GoalConversionResult, error)
}

// GoalManagerConfig holds configuration for the goal manager.
type GoalManagerConfig struct {
	SiteCache             SiteCache
	AllowMultiplePerVisit bool // Allow multiple conversions of same goal per visit
}

// goalManager implements the GoalManager interface.
type goalManager struct {
	siteCache      SiteCache
	allowMultiple  bool
	convertedGoals map[string]bool // visitID:goalID -> converted
}

// NewGoalManager creates a new GoalManager instance.
func NewGoalManager(cfg GoalManagerConfig) GoalManager {
	return &goalManager{
		siteCache:      cfg.SiteCache,
		allowMultiple:  cfg.AllowMultiplePerVisit,
		convertedGoals: make(map[string]bool),
	}
}

// ProcessGoals checks for goal conversions.
// PHP: core/Tracker/GoalManager.php
func (m *goalManager) ProcessGoals(ctx context.Context, req *ParsedRequest, visit *domain.Visit) (*domain.GoalConversionResult, error) {
	result := &domain.GoalConversionResult{}

	// 1. Check for explicit goal (idgoal parameter)
	if req.GoalID != nil {
		conversion := m.createConversion(req, visit, *req.GoalID)
		if req.Revenue != nil {
			conversion.Revenue = req.Revenue
		}
		result.Conversions = append(result.Conversions, conversion)
	}

	// 2. Check for ecommerce conversion
	if req.EcommerceID != "" {
		ecomResult, err := m.processEcommerce(ctx, req, visit)
		if err != nil {
			return nil, err
		}
		if ecomResult != nil {
			result.Conversions = append(result.Conversions, ecomResult.Conversions...)
			result.Items = append(result.Items, ecomResult.Items...)
		}
	}

	// 3. Auto-match goals based on URL/Title/Event
	if m.siteCache != nil {
		autoConversions, err := m.autoMatchGoals(ctx, req, visit)
		if err != nil {
			// Non-fatal, log and continue
			// obs.Log("auto goal match failed", err)
		} else {
			result.Conversions = append(result.Conversions, autoConversions...)
		}
	}

	return result, nil
}

// autoMatchGoals checks all site goals for automatic matches.
func (m *goalManager) autoMatchGoals(ctx context.Context, req *ParsedRequest, visit *domain.Visit) ([]*domain.Conversion, error) {
	if m.siteCache == nil {
		return nil, nil
	}

	goals, err := m.siteCache.GetGoals(ctx, req.SiteID)
	if err != nil {
		return nil, err
	}

	var conversions []*domain.Conversion

	for _, goal := range goals {
		if goal.Deleted {
			continue
		}

		// Skip manual goals (they require explicit idgoal)
		if goal.MatchType == domain.GoalMatchTypeManual {
			continue
		}

		// Check if already converted (unless AllowMultiple)
		if !m.allowMultiple && !goal.AllowMultiple {
			key := m.conversionKey(visit.IDVisit, goal.IDGoal)
			if m.convertedGoals[key] {
				continue
			}
		}

		matched := false
		switch goal.MatchType {
		case domain.GoalMatchTypeURL:
			matched = m.matchURL(req.URL, goal)
		case domain.GoalMatchTypeTitle:
			matched = m.matchTitle(req.ActionName, goal)
		case domain.GoalMatchTypeEvent:
			matched = m.matchEvent(req, goal)
		case domain.GoalMatchTypeExternalWebsite:
			matched = m.matchExternalWebsite(req.LinkURL, goal)
		case domain.GoalMatchTypeFile:
			matched = m.matchFile(req.DownloadURL, goal)
		}

		if matched {
			conversion := m.createConversion(req, visit, goal.IDGoal)
			if goal.Revenue > 0 && conversion.Revenue == nil {
				rev := goal.Revenue
				conversion.Revenue = &rev
			}
			conversions = append(conversions, conversion)

			// Mark as converted
			key := m.conversionKey(visit.IDVisit, goal.IDGoal)
			m.convertedGoals[key] = true
		}
	}

	return conversions, nil
}

// matchURL matches URL against goal pattern.
func (m *goalManager) matchURL(url string, goal *Goal) bool {
	return m.matchPattern(url, goal.Pattern, goal.PatternType, goal.CaseSensitive)
}

// matchTitle matches page title against goal pattern.
func (m *goalManager) matchTitle(title string, goal *Goal) bool {
	return m.matchPattern(title, goal.Pattern, goal.PatternType, goal.CaseSensitive)
}

// matchEvent matches event parameters against goal.
func (m *goalManager) matchEvent(req *ParsedRequest, goal *Goal) bool {
	if req.EventType != "event" {
		return false
	}

	// Match event category (required)
	if goal.EventCategory != "" {
		if !m.matchPattern(req.EventCategory, goal.EventCategory, domain.GoalPatternContains, goal.CaseSensitive) {
			return false
		}
	}

	// Match event action (required)
	if goal.EventAction != "" {
		if !m.matchPattern(req.EventAction, goal.EventAction, domain.GoalPatternContains, goal.CaseSensitive) {
			return false
		}
	}

	// Match event name (optional)
	if goal.EventName != "" {
		if !m.matchPattern(req.EventName, goal.EventName, domain.GoalPatternContains, goal.CaseSensitive) {
			return false
		}
	}

	return true
}

// matchExternalWebsite matches outlink URL against goal pattern.
func (m *goalManager) matchExternalWebsite(linkURL string, goal *Goal) bool {
	if linkURL == "" {
		return false
	}
	return m.matchPattern(linkURL, goal.Pattern, goal.PatternType, goal.CaseSensitive)
}

// matchFile matches download URL against goal pattern.
func (m *goalManager) matchFile(downloadURL string, goal *Goal) bool {
	if downloadURL == "" {
		return false
	}
	return m.matchPattern(downloadURL, goal.Pattern, goal.PatternType, goal.CaseSensitive)
}

// matchPattern matches a value against a pattern.
func (m *goalManager) matchPattern(value, pattern, patternType string, caseSensitive bool) bool {
	if value == "" || pattern == "" {
		return false
	}

	if !caseSensitive {
		value = strings.ToLower(value)
		pattern = strings.ToLower(pattern)
	}

	switch patternType {
	case domain.GoalPatternExact:
		return value == pattern
	case domain.GoalPatternContains:
		return strings.Contains(value, pattern)
	case domain.GoalPatternRegex:
		re, err := regexp.Compile(pattern)
		if err != nil {
			return false
		}
		return re.MatchString(value)
	default:
		// Default to contains
		return strings.Contains(value, pattern)
	}
}

// processEcommerce handles ecommerce conversions (orders and carts).
func (m *goalManager) processEcommerce(ctx context.Context, req *ParsedRequest, visit *domain.Visit) (*domain.GoalConversionResult, error) {
	result := &domain.GoalConversionResult{}

	// Determine if this is an order or cart update
	goalID := domain.GoalIDOrder
	if req.GoalID != nil && *req.GoalID == domain.GoalIDCart {
		goalID = domain.GoalIDCart
	}

	// Create conversion
	conversion := m.createConversion(req, visit, goalID)
	conversion.OrderID = req.EcommerceID

	// Set revenue fields
	conversion.SetRevenue(
		req.Revenue,
		req.EcommerceSubtotal,
		req.EcommerceTax,
		req.EcommerceShipping,
		req.EcommerceDiscount,
	)

	// Parse and add items
	if req.EcommerceItems != "" {
		items, err := m.parseEcommerceItems(req, visit)
		if err != nil {
			// Non-fatal, continue without items
			// obs.Log("failed to parse ecommerce items", err)
		} else {
			result.Items = items
			conversion.Items = len(items)
		}
	}

	result.Conversions = append(result.Conversions, conversion)
	return result, nil
}

// parseEcommerceItems parses the ec_items JSON parameter.
// Format: [["sku","name","category",price,quantity], ...]
func (m *goalManager) parseEcommerceItems(req *ParsedRequest, visit *domain.Visit) ([]*domain.ConversionItem, error) {
	var rawItems [][]interface{}
	if err := json.Unmarshal([]byte(req.EcommerceItems), &rawItems); err != nil {
		return nil, err
	}

	var items []*domain.ConversionItem
	for _, raw := range rawItems {
		if len(raw) < 2 {
			continue
		}

		item := &domain.ConversionItem{
			IDVisit:    visit.IDVisit,
			IDSite:     req.SiteID,
			IDOrder:    req.EcommerceID,
			ServerTime: req.EventTime,
			VisitorID:  req.VisitorID,
		}

		// Parse item fields: [sku, name, category, price, quantity]
		if len(raw) > 0 {
			if sku, ok := raw[0].(string); ok {
				item.SKU = sku
			}
		}
		if len(raw) > 1 {
			if name, ok := raw[1].(string); ok {
				item.Name = name
			}
		}
		if len(raw) > 2 {
			// Category can be string or array of strings
			switch cat := raw[2].(type) {
			case string:
				item.Category = cat
			case []interface{}:
				if len(cat) > 0 {
					if c, ok := cat[0].(string); ok {
						item.Category = c
					}
				}
				if len(cat) > 1 {
					if c, ok := cat[1].(string); ok {
						item.Category2 = c
					}
				}
				if len(cat) > 2 {
					if c, ok := cat[2].(string); ok {
						item.Category3 = c
					}
				}
				if len(cat) > 3 {
					if c, ok := cat[3].(string); ok {
						item.Category4 = c
					}
				}
				if len(cat) > 4 {
					if c, ok := cat[4].(string); ok {
						item.Category5 = c
					}
				}
			}
		}
		if len(raw) > 3 {
			if price, ok := raw[3].(float64); ok {
				item.Price = price
			}
		}
		if len(raw) > 4 {
			if qty, ok := raw[4].(float64); ok {
				item.Quantity = int(qty)
			}
		}

		// Default quantity to 1
		if item.Quantity == 0 {
			item.Quantity = 1
		}

		items = append(items, item)
	}

	return items, nil
}

// createConversion creates a new conversion record.
func (m *goalManager) createConversion(req *ParsedRequest, visit *domain.Visit, goalID int) *domain.Conversion {
	eventTime := req.EventTime
	if eventTime.IsZero() {
		eventTime = time.Now()
	}

	conversion := &domain.Conversion{
		IDVisit:    visit.IDVisit,
		IDSite:     req.SiteID,
		IDGoal:     goalID,
		VisitorID:  req.VisitorID,
		ServerTime: eventTime,
		URL:        req.URL,
		PageviewID: req.PageviewID,
	}

	// Action IDs (IDActionURL) 会在 Sink 层创建后自动关联到 conversion 记录
	// 参考: internal/starrocks/conversion.go

	// Set campaign
	conversion.SetCampaign(
		req.UTMSource,
		req.UTMMedium,
		req.UTMCampaign,
		req.UTMContent,
		req.UTMTerm,
	)

	// Set referer from visit
	conversion.SetReferer(
		visit.RefererType,
		visit.RefererName,
		visit.RefererKeyword,
		visit.RefererURL,
	)

	// Set visitor context
	conversion.VisitorReturning = visit.VisitorReturning
	conversion.VisitorCountVisits = visit.VisitorCountVisits
	conversion.ConfigID = visit.ConfigID
	conversion.ClientIP = req.ClientIP

	return conversion
}

// conversionKey generates a unique key for tracking converted goals.
func (m *goalManager) conversionKey(visitID int64, goalID int) string {
	return string(rune(visitID)) + ":" + string(rune(goalID))
}

// NoopGoalManager is a no-op implementation for testing.
type NoopGoalManager struct{}

// NewNoopGoalManager creates a no-op goal manager.
func NewNoopGoalManager() GoalManager {
	return &NoopGoalManager{}
}

// ProcessGoals returns an empty result.
func (m *NoopGoalManager) ProcessGoals(ctx context.Context, req *ParsedRequest, visit *domain.Visit) (*domain.GoalConversionResult, error) {
	return &domain.GoalConversionResult{}, nil
}

// GoalCache provides cached goal definitions.
type GoalCache interface {
	// GetGoals returns all active goals for a site.
	GetGoals(ctx context.Context, siteID int64) ([]*Goal, error)

	// InvalidateGoals clears the goal cache for a site.
	InvalidateGoals(ctx context.Context, siteID int64) error
}
