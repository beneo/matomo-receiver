package starrocks

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/tracker"
)

// GoalProvider exposes source-backed, cached goal definitions to the
// asynchronous translation Worker.
type GoalProvider interface {
	GetGoals(ctx context.Context, siteID int64) ([]*tracker.Goal, error)
}

// EcommerceCartFactKey is the batch lookup identity available before the
// Worker resolves the current visit ID.
type EcommerceCartFactKey struct {
	SiteID    int64
	VisitorID string
}

// EcommerceCartFactSource returns existing cart/item state keyed by idvisit.
// Missing visits are known to have no durable cart.
type EcommerceCartFactSource interface {
	FindCarts(ctx context.Context, keys []EcommerceCartFactKey) (map[int64]*cache.EcommerceCartState, error)
}

type conversionCandidate struct {
	rows     []ConversionRow
	items    []ConversionItemRow
	hasOrder bool
}

func (m *MultiTableSink) loadBatchEcommerceCartFacts(
	ctx context.Context,
	events []model.Event,
) (map[int64]*cache.EcommerceCartState, bool, error) {
	unique := make(map[EcommerceCartFactKey]struct{})
	for _, event := range events {
		if event.IsPing || !isEcommerceGoalEvent(event) {
			continue
		}
		key := EcommerceCartFactKey{SiteID: event.SiteID, VisitorID: event.VisitorID}
		if key.SiteID > 0 && key.VisitorID != "" {
			unique[key] = struct{}{}
		}
	}
	if len(unique) == 0 {
		return map[int64]*cache.EcommerceCartState{}, false, nil
	}
	if m.ecommerceCartSource == nil {
		return map[int64]*cache.EcommerceCartState{}, false, nil
	}
	keys := make([]EcommerceCartFactKey, 0, len(unique))
	for key := range unique {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(left, right EcommerceCartFactKey) int {
		if left.SiteID < right.SiteID {
			return -1
		}
		if left.SiteID > right.SiteID {
			return 1
		}
		return strings.Compare(left.VisitorID, right.VisitorID)
	})
	facts, err := m.ecommerceCartSource.FindCarts(ctx, keys)
	if err != nil {
		return nil, false, err
	}
	result := make(map[int64]*cache.EcommerceCartState, len(facts))
	for visitID, cart := range facts {
		if visitID <= 0 || cart == nil {
			return nil, false, fmt.Errorf("invalid ecommerce cart fact for visit %d", visitID)
		}
		for skuID, item := range cart.Items {
			if skuID <= 0 || item.IDActionSKU != skuID || item.Quantity < 0 {
				return nil, false, fmt.Errorf("invalid ecommerce item fact for visit %d SKU %d", visitID, skuID)
			}
		}
		result[visitID] = cloneEcommerceCartState(cart)
	}
	return result, true, nil
}

func cloneEcommerceCartState(cart *cache.EcommerceCartState) *cache.EcommerceCartState {
	if cart == nil {
		return nil
	}
	cloned := &cache.EcommerceCartState{Items: make(map[int64]cache.EcommerceCartItemState, len(cart.Items))}
	for skuID, item := range cart.Items {
		cloned.Items[skuID] = item
	}
	return cloned
}

func isEcommerceGoalEvent(event model.Event) bool {
	return event.GoalID != nil && *event.GoalID == GoalIDOrder
}

func (m *MultiTableSink) loadBatchGoals(
	ctx context.Context,
	events []model.Event,
) (map[int64][]*tracker.Goal, error) {
	goalsBySite := make(map[int64][]*tracker.Goal)
	if m.conversionWriter == nil || m.goalProvider == nil {
		return goalsBySite, nil
	}
	siteSet := make(map[int64]struct{}, len(events))
	for _, event := range events {
		if event.IsPing {
			continue
		}
		siteSet[event.SiteID] = struct{}{}
	}
	siteIDs := make([]int64, 0, len(siteSet))
	for siteID := range siteSet {
		siteIDs = append(siteIDs, siteID)
	}
	slices.Sort(siteIDs)
	if prefetcher, ok := m.goalProvider.(tracker.GoalPrefetcher); ok {
		if err := prefetcher.PrefetchGoals(ctx, siteIDs); err != nil {
			return nil, fmt.Errorf("prefetch goals: %w", err)
		}
	}
	for _, siteID := range siteIDs {
		goals, err := m.goalProvider.GetGoals(ctx, siteID)
		if err != nil {
			return nil, fmt.Errorf("get goals for site %d: %w", siteID, err)
		}
		slices.SortFunc(goals, func(a, b *tracker.Goal) int {
			if a == nil {
				return 1
			}
			if b == nil {
				return -1
			}
			return a.IDGoal - b.IDGoal
		})
		goalsBySite[siteID] = goals
	}
	return goalsBySite, nil
}

func (m *MultiTableSink) buildEventConversions(
	ctx context.Context,
	event model.Event,
	state *cache.VisitState,
	goals []*tracker.Goal,
	actionMap map[string]*cache.ActionEntry,
) (conversionCandidate, error) {
	var candidate conversionCandidate
	if m.conversionWriter == nil {
		return candidate, nil
	}

	if isEcommerceGoalEvent(event) && !event.HasEcommerceOrder() {
		conversion, items, err := m.conversionWriter.buildEcommerceConversionFromActions(event, state, actionMap)
		if err != nil {
			return candidate, err
		}
		conversion.IDGoal = GoalIDCart
		conversion.Buster = 0
		conversion.IDOrder = ""
		for index := range items {
			items[index].IDOrder = "0"
		}
		items = applyCartUpdate(event, state, items)
		candidate.rows = append(candidate.rows, conversion)
		candidate.items = append(candidate.items, items...)
		markConvertedGoal(state, GoalIDCart)
		return candidate, nil
	}

	if isEcommerceGoalEvent(event) && event.HasEcommerceOrder() {
		conversion, items, err := m.conversionWriter.buildEcommerceConversionFromActions(event, state, actionMap)
		if err != nil {
			return candidate, err
		}
		if event.GoalID != nil && *event.GoalID == GoalIDCart {
			conversion.IDGoal = GoalIDCart
			conversion.Buster = 0
		} else {
			candidate.hasOrder = true
			if state.EcommerceCart != nil {
				cartDelete := conversion
				cartDelete.Mutation = mutationDelete
				cartDelete.IDGoal = GoalIDCart
				cartDelete.Buster = 0
				cartDelete.IDOrder = ""
				candidate.rows = append(candidate.rows, cartDelete)
				items = migrateCartToOrder(event, state, items)
			}
		}
		candidate.rows = append(candidate.rows, conversion)
		candidate.items = append(candidate.items, items...)
		markConvertedGoal(state, conversion.IDGoal)
		return candidate, nil
	}

	if event.GoalID != nil && *event.GoalID > 0 {
		goal := findGoal(goals, *event.GoalID)
		if goal == nil {
			return candidate, fmt.Errorf("explicit goal %d was not validated for site %d", *event.GoalID, event.SiteID)
		}
		row, ok := m.goalConversion(event, state, goal)
		if ok {
			if goal.MatchType == "manually" {
				row.IDActionURL = nil
				row.IDLinkVA = nil
			}
			candidate.rows = append(candidate.rows, row)
		}
		return candidate, nil
	}

	for _, goal := range goals {
		if goal == nil || goal.Deleted || goal.MatchType == "manually" {
			continue
		}
		matched, err := eventMatchesGoal(event, goal)
		if err != nil {
			return candidate, fmt.Errorf("goal %d: %w", goal.IDGoal, err)
		}
		if !matched {
			continue
		}
		row, ok := m.goalConversion(event, state, goal)
		if ok {
			candidate.rows = append(candidate.rows, row)
		}
	}
	return candidate, nil
}

func migrateCartToOrder(
	event model.Event,
	state *cache.VisitState,
	incoming []ConversionItemRow,
) []ConversionItemRow {
	incomingBySKU := make(map[int64]struct{}, len(incoming))
	for _, row := range incoming {
		incomingBySKU[row.IDActionSKU] = struct{}{}
	}

	rows := make([]ConversionItemRow, 0, len(state.EcommerceCart.Items)*2+len(incoming))
	for skuID, previous := range state.EcommerceCart.Items {
		deleteRow := conversionItemFromCartState(event, state, previous, "0", 0)
		deleteRow.Mutation = mutationDelete
		rows = append(rows, deleteRow)
		if _, remains := incomingBySKU[skuID]; !remains {
			rows = append(rows, conversionItemFromCartState(event, state, previous, event.EcommerceID, 1))
		}
	}
	rows = append(rows, incoming...)
	state.EcommerceCart = nil
	state.EcommerceCartKnown = true
	return rows
}

func applyCartUpdate(
	event model.Event,
	state *cache.VisitState,
	incoming []ConversionItemRow,
) []ConversionItemRow {
	next := make(map[int64]cache.EcommerceCartItemState, len(incoming))
	for _, row := range incoming {
		next[row.IDActionSKU] = ecommerceCartItemState(row)
	}

	rows := make([]ConversionItemRow, 0, len(incoming))
	rows = append(rows, incoming...)
	if state.EcommerceCart != nil {
		for skuID, previous := range state.EcommerceCart.Items {
			if _, remains := next[skuID]; remains {
				continue
			}
			rows = append(rows, conversionItemFromCartState(event, state, previous, "0", 1))
		}
	}
	state.EcommerceCart = &cache.EcommerceCartState{Items: next}
	state.EcommerceCartKnown = true
	return rows
}

func ecommerceCartItemState(row ConversionItemRow) cache.EcommerceCartItemState {
	return cache.EcommerceCartItemState{
		IDActionSKU:  row.IDActionSKU,
		IDActionName: int64PointerValue(row.IDActionName),
		IDActionCategories: [5]int64{
			int64PointerValue(row.IDActionCategory),
			int64PointerValue(row.IDActionCategory2),
			int64PointerValue(row.IDActionCategory3),
			int64PointerValue(row.IDActionCategory4),
			int64PointerValue(row.IDActionCategory5),
		},
		Price:    row.Price,
		Quantity: row.Quantity,
	}
}

func conversionItemFromCartState(
	event model.Event,
	state *cache.VisitState,
	item cache.EcommerceCartItemState,
	orderID string,
	deleted int,
) ConversionItemRow {
	return ConversionItemRow{
		IDSite:            event.SiteID,
		IDVisit:           state.IDVisit,
		IDVisitor:         event.VisitorID,
		IDOrder:           orderID,
		ServerTime:        event.EventTime,
		IDActionSKU:       item.IDActionSKU,
		IDActionName:      nonZeroInt64Pointer(item.IDActionName),
		IDActionCategory:  nonZeroInt64Pointer(item.IDActionCategories[0]),
		IDActionCategory2: nonZeroInt64Pointer(item.IDActionCategories[1]),
		IDActionCategory3: nonZeroInt64Pointer(item.IDActionCategories[2]),
		IDActionCategory4: nonZeroInt64Pointer(item.IDActionCategories[3]),
		IDActionCategory5: nonZeroInt64Pointer(item.IDActionCategories[4]),
		Price:             item.Price,
		Quantity:          item.Quantity,
		Deleted:           deleted,
	}
}

func int64PointerValue(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

func nonZeroInt64Pointer(value int64) *int64 {
	if value == 0 {
		return nil
	}
	return &value
}

func isManualGoalEvent(event model.Event) bool {
	return event.GoalID != nil && *event.GoalID > 0 && !event.HasEcommerceOrder()
}

// isActionlessConversionEvent mirrors Matomo's request processors: explicit
// goals and idgoal=0 ecommerce requests still advance the visit, but both
// clear Actions.action and therefore create no page/event action row.
func isActionlessConversionEvent(event model.Event) bool {
	return isManualGoalEvent(event) || isEcommerceGoalEvent(event)
}

func (m *MultiTableSink) goalConversion(
	event model.Event,
	state *cache.VisitState,
	goal *tracker.Goal,
) (ConversionRow, bool) {
	converted := 0
	if state.ConvertedGoals != nil {
		converted = state.ConvertedGoals[goal.IDGoal]
	}
	if !goal.AllowMultiple && converted > 0 {
		return ConversionRow{}, false
	}

	row := m.conversionWriter.buildGoalConversion(event, state, goal.IDGoal)
	if goal.EventValueAsRevenue && event.EventType == "event" && event.EventValue != nil {
		revenue := *event.EventValue
		row.Revenue = &revenue
	} else if row.Revenue == nil && goal.Revenue != 0 {
		revenue := goal.Revenue
		row.Revenue = &revenue
	}
	if goal.AllowMultiple {
		row.Buster = deterministicGoalBuster(event.EventID, goal.IDGoal, converted+1)
	}
	markConvertedGoal(state, goal.IDGoal)
	return row, true
}

func markConvertedGoal(state *cache.VisitState, goalID int) {
	if state.ConvertedGoals == nil {
		state.ConvertedGoals = make(map[int]int)
	}
	state.ConvertedGoals[goalID]++
	state.GoalConverted = true
}

func deterministicGoalBuster(eventID string, goalID, occurrence int) int64 {
	seed := fmt.Sprintf("%s:%d:%d", eventID, goalID, occurrence)
	return int64(fnv64a(seed)%2_000_000_000) + 1
}

func findGoal(goals []*tracker.Goal, goalID int) *tracker.Goal {
	for _, goal := range goals {
		if goal != nil && !goal.Deleted && goal.IDGoal == goalID {
			return goal
		}
	}
	return nil
}

// validateEventGoalRevenue checks every value that can become the FLOAT
// revenue column before this hit is allowed to advance Worker-owned state.
// The first error is a deterministic hit contract violation; the second is a
// goal-configuration error that must block translation rather than drop data.
func validateEventGoalRevenue(event model.Event, goals []*tracker.Goal) (error, error) {
	if event.GoalID != nil && *event.GoalID > 0 {
		goal := findGoal(goals, *event.GoalID)
		if goal != nil && event.Revenue == nil && goal.Revenue != 0 {
			return validateStarRocksFloat("goal revenue", goal.Revenue), nil
		}
		return nil, nil
	}
	if isEcommerceGoalEvent(event) {
		return nil, nil
	}
	for _, goal := range goals {
		if goal == nil || goal.Deleted || goal.MatchType == "manually" {
			continue
		}
		matched, err := eventMatchesGoal(event, goal)
		if err != nil {
			return nil, fmt.Errorf("goal %d: %w", goal.IDGoal, err)
		}
		if !matched || event.Revenue != nil {
			continue
		}
		if goal.EventValueAsRevenue && event.EventType == "event" && event.EventValue != nil {
			if err := validateStarRocksFloat("event value goal revenue", *event.EventValue); err != nil {
				return err, nil
			}
			continue
		}
		if goal.Revenue != 0 {
			if err := validateStarRocksFloat("goal revenue", goal.Revenue); err != nil {
				return err, nil
			}
		}
	}
	return nil, nil
}

func eventMatchesGoal(event model.Event, goal *tracker.Goal) (bool, error) {
	var value string
	switch goal.MatchType {
	case "url":
		if event.EventType != "pageview" {
			return false, nil
		}
		value = event.URL
	case "title":
		if event.EventType != "pageview" {
			return false, nil
		}
		value = event.ActionName
	case "external_website":
		if event.EventType != "outlink" {
			return false, nil
		}
		value = event.LinkURL
	case "file":
		if event.EventType != "download" {
			return false, nil
		}
		value = event.DownloadURL
	case "event_category":
		if event.EventType != "event" {
			return false, nil
		}
		value = event.EventCategory
	case "event_action":
		if event.EventType != "event" {
			return false, nil
		}
		value = event.EventAction
	case "event_name":
		if event.EventType != "event" {
			return false, nil
		}
		value = event.EventName
	case "event":
		if event.EventType != "event" {
			return false, nil
		}
		return eventMatchesLegacyEventGoal(event, goal)
	default:
		return false, nil
	}
	return matchesGoalPattern(value, goal.Pattern, goal.PatternType, goal.CaseSensitive)
}

func eventMatchesLegacyEventGoal(event model.Event, goal *tracker.Goal) (bool, error) {
	for _, pair := range [][2]string{
		{event.EventCategory, goal.EventCategory},
		{event.EventAction, goal.EventAction},
		{event.EventName, goal.EventName},
	} {
		if pair[1] == "" {
			continue
		}
		matched, err := matchesGoalPattern(pair[0], pair[1], "contains", goal.CaseSensitive)
		if err != nil || !matched {
			return matched, err
		}
	}
	return true, nil
}

func matchesGoalPattern(value, pattern, patternType string, caseSensitive bool) (bool, error) {
	if value == "" || pattern == "" {
		return false, nil
	}
	if !caseSensitive {
		value = strings.ToLower(value)
		pattern = strings.ToLower(pattern)
	}
	switch patternType {
	case "exact":
		return value == pattern, nil
	case "contains", "":
		return strings.Contains(value, pattern), nil
	case "regex":
		expression, err := regexp.Compile(pattern)
		if err != nil {
			return false, fmt.Errorf("invalid regex pattern: %w", err)
		}
		return expression.MatchString(value), nil
	default:
		return false, fmt.Errorf("unsupported pattern type %q", patternType)
	}
}
