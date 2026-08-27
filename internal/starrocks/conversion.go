package starrocks

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/model"
)

const (
	// GoalIDCart represents the ecommerce cart goal ID (abandoned cart).
	GoalIDCart = -1
	// GoalIDOrder represents the ecommerce order goal ID.
	GoalIDOrder = 0

	mutationUpsert rowMutation = 0
	mutationDelete rowMutation = 1
)

type rowMutation uint8

// ConversionWriter handles writing conversion data to log_conversion, log_conversion_unique, and log_conversion_item tables.
type ConversionWriter struct {
	db                      *sql.DB
	logConversionTable      string
	logConversionOrderTable string
	logConversionItemTable  string
	actionCache             *cache.ActionCache
	visitorProfileStore     *cache.VisitorProfileStore
}

// NewConversionWriter creates a new conversion writer.
func NewConversionWriter(db *sql.DB, conversionTable, conversionOrderTable, conversionItemTable string, actionCache *cache.ActionCache, visitorProfileStore *cache.VisitorProfileStore) *ConversionWriter {
	return &ConversionWriter{
		db:                      db,
		logConversionTable:      conversionTable,
		logConversionOrderTable: conversionOrderTable,
		logConversionItemTable:  conversionItemTable,
		actionCache:             actionCache,
		visitorProfileStore:     visitorProfileStore,
	}
}

// ConversionRow represents a row in log_conversion table.
// PHP Matomo log_conversion 表结构
type ConversionRow struct {
	Mutation        rowMutation
	IDSite          int64
	IDVisit         int64
	IDVisitor       string
	IDGoal          int
	Buster          int64
	ServerTime      time.Time
	URL             string
	Revenue         *float64
	IDOrder         string
	Items           *int
	RevenueSubtotal *float64
	RevenueTax      *float64
	RevenueShipping *float64
	RevenueDiscount *float64
	PageviewsBefore *int

	// Action reference fields
	IDActionURL *int64
	IDLinkVA    *int64

	// Visitor history fields
	VisitorReturning    int
	VisitorSecondsFirst *int
	VisitorSecondsOrder *int
	VisitorCountVisits  int

	// Referer fields
	RefererKeyword string
	RefererName    string
	RefererType    int

	// Device/Browser fields (from visitState)
	ConfigBrowserName string
	ConfigClientType  int
	ConfigDeviceBrand string
	ConfigDeviceModel string
	ConfigDeviceType  int

	// GeoIP fields (from visitState)
	LocationCity      string
	LocationCountry   string
	LocationLatitude  *float64
	LocationLongitude *float64
	LocationRegion    string

	// Custom dimensions (5 fields)
	CustomDimension1 string
	CustomDimension2 string
	CustomDimension3 string
	CustomDimension4 string
	CustomDimension5 string
}

// ConversionItemRow represents a row in log_conversion_item table.
// PHP Matomo log_conversion_item 表结构
type ConversionItemRow struct {
	Mutation          rowMutation
	IDSite            int64
	IDVisit           int64
	IDVisitor         string
	IDOrder           string
	ServerTime        time.Time
	IDActionSKU       int64
	IDActionName      *int64
	IDActionCategory  *int64
	IDActionCategory2 *int64
	IDActionCategory3 *int64
	IDActionCategory4 *int64
	IDActionCategory5 *int64
	Price             float64
	Quantity          int
	Deleted           int
}

// EcommerceItem represents a parsed ecommerce item from ec_items JSON.
type EcommerceItem struct {
	SKU        string
	Name       string
	Categories []string // Up to 5 category levels
	Price      float64
	Quantity   int
}

// ProcessConversions checks if the event contains conversion data and writes it.
// Returns true if a conversion was recorded.
func (w *ConversionWriter) ProcessConversions(ctx context.Context, evt model.Event, visitState *cache.VisitState) (bool, error) {
	var conversions []ConversionRow
	var items []ConversionItemRow
	hasEcommerceOrder := false

	// Check for explicit goal conversion (idgoal parameter)
	if evt.GoalID != nil {
		conv := w.buildGoalConversion(evt, visitState, *evt.GoalID)
		conversions = append(conversions, conv)
	}

	// Check for ecommerce conversion (ec_id parameter)
	if evt.HasEcommerceOrder() {
		conv, convItems, err := w.buildEcommerceConversion(ctx, evt, visitState)
		if err != nil {
			return false, fmt.Errorf("build ecommerce conversion: %w", err)
		}
		conversions = append(conversions, conv)
		items = append(items, convItems...)
		hasEcommerceOrder = true
	}

	if len(conversions) == 0 {
		return false, nil
	}

	// Write conversions
	if err := w.insertConversions(ctx, conversions); err != nil {
		return false, fmt.Errorf("insert conversions: %w", err)
	}

	// Write conversion orders (for order uniqueness enforcement)
	if err := w.insertConversionOrders(ctx, conversions); err != nil {
		return false, fmt.Errorf("insert conversion orders: %w", err)
	}

	// Write conversion items
	if len(items) > 0 {
		if err := w.insertConversionItems(ctx, items); err != nil {
			return false, fmt.Errorf("insert conversion items: %w", err)
		}
	}

	// Update visitor profile with last order time for e-commerce orders
	if hasEcommerceOrder && w.visitorProfileStore != nil {
		if err := w.visitorProfileStore.UpdateOnEcommerceOrder(ctx, evt.SiteID, evt.VisitorID, evt.EventTime); err != nil {
			// Log error but don't fail the request (visitor profile is not critical)
			// In production, you might want to use a logger here
		}
	}

	// Mark visit as buyer (for visit_goal_buyer field)
	if hasEcommerceOrder {
		visitState.GoalBuyer = 1
	}

	return true, nil
}

// buildGoalConversion builds a conversion row for a standard goal.
func (w *ConversionWriter) buildGoalConversion(evt model.Event, visitState *cache.VisitState, goalID int) ConversionRow {
	// Convert lat/lng to pointers if non-zero
	var lat, lng *float64
	if visitState.LocationLatitude != 0 {
		lat = &visitState.LocationLatitude
	}
	if visitState.LocationLongitude != 0 {
		lng = &visitState.LocationLongitude
	}

	// Calculate visitor history fields
	var secondsFirst, secondsOrder *int
	if visitState.FirstVisitTime != nil && !visitState.FirstVisitTime.IsZero() {
		seconds := int(evt.EventTime.Sub(*visitState.FirstVisitTime).Seconds())
		secondsFirst = &seconds
	}
	if visitState.LastOrderTime != nil && !visitState.LastOrderTime.IsZero() {
		seconds := int(evt.EventTime.Sub(*visitState.LastOrderTime).Seconds())
		secondsOrder = &seconds
	}

	return ConversionRow{
		IDSite:          evt.SiteID,
		IDVisit:         visitState.IDVisit,
		IDVisitor:       evt.VisitorID,
		IDGoal:          goalID,
		Buster:          0, // Standard goals: only one conversion per visit per goal
		ServerTime:      evt.EventTime,
		URL:             evt.URL,
		Revenue:         evt.Revenue,
		PageviewsBefore: intPtr(visitState.PageviewPosition),

		// Action reference fields
		IDActionURL: visitState.LastActionURLRef,
		IDLinkVA:    visitState.LastIDLinkVA,

		// Visitor history fields
		VisitorReturning:    visitState.VisitorReturning,
		VisitorSecondsFirst: secondsFirst,
		VisitorSecondsOrder: secondsOrder,
		VisitorCountVisits:  visitState.VisitorCountVisits,

		// Referer fields
		RefererKeyword: visitState.RefererKeyword,
		RefererName:    visitState.RefererName,
		RefererType:    visitState.RefererType,

		// Device/Browser fields
		ConfigBrowserName: visitState.ConfigBrowserName,
		ConfigClientType:  visitState.ConfigClientType,
		ConfigDeviceBrand: visitState.ConfigDeviceBrand,
		ConfigDeviceModel: visitState.ConfigDeviceModel,
		ConfigDeviceType:  visitState.ConfigDeviceType,

		// GeoIP fields
		LocationCity:      visitState.LocationCity,
		LocationCountry:   visitState.LocationCountry,
		LocationLatitude:  lat,
		LocationLongitude: lng,
		LocationRegion:    visitState.LocationRegion,

		// Custom dimensions
		CustomDimension1: visitState.CustomDimension1,
		CustomDimension2: visitState.CustomDimension2,
		CustomDimension3: visitState.CustomDimension3,
		CustomDimension4: visitState.CustomDimension4,
		CustomDimension5: visitState.CustomDimension5,
	}
}

// buildEcommerceConversion builds a conversion row and items for ecommerce.
func (w *ConversionWriter) buildEcommerceConversion(ctx context.Context, evt model.Event, visitState *cache.VisitState) (ConversionRow, []ConversionItemRow, error) {
	// Parse items from ec_items JSON
	parsedItems, err := parseEcommerceItems(evt.EcommerceItems)
	if err != nil {
		return ConversionRow{}, nil, err
	}
	conv := w.buildEcommerceConversionRow(evt, visitState, ecommerceItemQuantity(parsedItems))

	// Build item rows
	var itemRows []ConversionItemRow
	for _, item := range parsedItems {
		itemRow, err := w.buildConversionItemRow(ctx, evt, visitState, item)
		if err != nil {
			return ConversionRow{}, nil, err
		}
		itemRows = append(itemRows, itemRow)
	}

	return conv, itemRows, nil
}

// buildEcommerceConversionFromActions builds the same ecommerce payload as
// buildEcommerceConversion, but resolves item identities from the batch's
// private action candidates. It performs no Redis writes.
func (w *ConversionWriter) buildEcommerceConversionFromActions(
	evt model.Event,
	visitState *cache.VisitState,
	actionMap map[string]*cache.ActionEntry,
) (ConversionRow, []ConversionItemRow, error) {
	parsedItems, err := parseEcommerceItems(evt.EcommerceItems)
	if err != nil {
		return ConversionRow{}, nil, err
	}
	conv := w.buildEcommerceConversionRow(evt, visitState, ecommerceItemQuantity(parsedItems))

	itemRows := make([]ConversionItemRow, 0, len(parsedItems))
	for _, item := range parsedItems {
		row, err := buildConversionItemRowFromActions(evt, visitState, item, actionMap)
		if err != nil {
			return ConversionRow{}, nil, err
		}
		itemRows = append(itemRows, row)
	}
	return conv, itemRows, nil
}

func (w *ConversionWriter) buildEcommerceConversionRow(
	evt model.Event,
	visitState *cache.VisitState,
	itemCount int,
) ConversionRow {

	// Calculate total revenue if not provided
	var totalRevenue *float64
	if evt.Revenue != nil {
		totalRevenue = evt.Revenue
	} else if evt.EcommerceSubtotal != nil {
		// Calculate from subtotal + tax + shipping - discount
		total := *evt.EcommerceSubtotal
		if evt.EcommerceTax != nil {
			total += *evt.EcommerceTax
		}
		if evt.EcommerceShipping != nil {
			total += *evt.EcommerceShipping
		}
		if evt.EcommerceDiscount != nil {
			total -= *evt.EcommerceDiscount
		}
		totalRevenue = &total
	}

	// Convert lat/lng to pointers if non-zero
	var lat, lng *float64
	if visitState.LocationLatitude != 0 {
		lat = &visitState.LocationLatitude
	}
	if visitState.LocationLongitude != 0 {
		lng = &visitState.LocationLongitude
	}

	// Calculate visitor history fields
	var secondsFirst, secondsOrder *int
	if visitState.FirstVisitTime != nil && !visitState.FirstVisitTime.IsZero() {
		seconds := int(evt.EventTime.Sub(*visitState.FirstVisitTime).Seconds())
		secondsFirst = &seconds
	}
	if visitState.LastOrderTime != nil && !visitState.LastOrderTime.IsZero() {
		seconds := int(evt.EventTime.Sub(*visitState.LastOrderTime).Seconds())
		secondsOrder = &seconds
	}

	return ConversionRow{
		IDSite:          evt.SiteID,
		IDVisit:         visitState.IDVisit,
		IDVisitor:       evt.VisitorID,
		IDGoal:          GoalIDOrder, // 0 for order
		Buster:          w.generateBuster(evt.EcommerceID),
		ServerTime:      evt.EventTime,
		URL:             evt.URL,
		Revenue:         totalRevenue,
		IDOrder:         evt.EcommerceID,
		Items:           &itemCount,
		RevenueSubtotal: evt.EcommerceSubtotal,
		RevenueTax:      evt.EcommerceTax,
		RevenueShipping: evt.EcommerceShipping,
		RevenueDiscount: evt.EcommerceDiscount,
		PageviewsBefore: intPtr(visitState.PageviewPosition),

		// Matomo's EcommerceRequestProcessor clears Actions.action before the
		// conversion is recorded. Ecommerce rows therefore do not inherit the
		// previous page's action URL or link ID.
		IDActionURL: nil,
		IDLinkVA:    nil,

		// Visitor history fields
		VisitorReturning:    visitState.VisitorReturning,
		VisitorSecondsFirst: secondsFirst,
		VisitorSecondsOrder: secondsOrder,
		VisitorCountVisits:  visitState.VisitorCountVisits,

		// Referer fields
		RefererKeyword: visitState.RefererKeyword,
		RefererName:    visitState.RefererName,
		RefererType:    visitState.RefererType,

		// Device/Browser fields
		ConfigBrowserName: visitState.ConfigBrowserName,
		ConfigClientType:  visitState.ConfigClientType,
		ConfigDeviceBrand: visitState.ConfigDeviceBrand,
		ConfigDeviceModel: visitState.ConfigDeviceModel,
		ConfigDeviceType:  visitState.ConfigDeviceType,

		// GeoIP fields
		LocationCity:      visitState.LocationCity,
		LocationCountry:   visitState.LocationCountry,
		LocationLatitude:  lat,
		LocationLongitude: lng,
		LocationRegion:    visitState.LocationRegion,

		// Custom dimensions
		CustomDimension1: visitState.CustomDimension1,
		CustomDimension2: visitState.CustomDimension2,
		CustomDimension3: visitState.CustomDimension3,
		CustomDimension4: visitState.CustomDimension4,
		CustomDimension5: visitState.CustomDimension5,
	}
}

func ecommerceItemQuantity(items []EcommerceItem) int {
	total := 0
	for _, item := range items {
		total += item.Quantity
	}
	return total
}

// buildConversionItemRow builds a conversion item row.
func (w *ConversionWriter) buildConversionItemRow(ctx context.Context, evt model.Event, visitState *cache.VisitState, item EcommerceItem) (ConversionItemRow, error) {
	// Get action ID for SKU
	skuEntry, err := w.actionCache.GetOrCreate(ctx, item.SKU, cache.ActionTypeEcommerceSKU, nil)
	if err != nil {
		return ConversionItemRow{}, err
	}

	row := ConversionItemRow{
		IDSite:      evt.SiteID,
		IDVisit:     visitState.IDVisit,
		IDVisitor:   evt.VisitorID,
		IDOrder:     evt.EcommerceID,
		ServerTime:  evt.EventTime,
		IDActionSKU: skuEntry.ID,
		Price:       item.Price,
		Quantity:    item.Quantity,
		Deleted:     0,
	}

	// Get action ID for name if present
	if item.Name != "" {
		nameEntry, err := w.actionCache.GetOrCreate(ctx, item.Name, cache.ActionTypeEcommerceName, nil)
		if err != nil {
			return ConversionItemRow{}, err
		}
		row.IDActionName = &nameEntry.ID
	}

	// Get action IDs for categories (up to 5 levels)
	for i, cat := range item.Categories {
		if i >= 5 || cat == "" {
			break
		}
		catEntry, err := w.actionCache.GetOrCreate(ctx, cat, cache.ActionTypeEcommerceCat, nil)
		if err != nil {
			return ConversionItemRow{}, err
		}
		catID := catEntry.ID
		switch i {
		case 0:
			row.IDActionCategory = &catID
		case 1:
			row.IDActionCategory2 = &catID
		case 2:
			row.IDActionCategory3 = &catID
		case 3:
			row.IDActionCategory4 = &catID
		case 4:
			row.IDActionCategory5 = &catID
		}
	}

	return row, nil
}

func buildConversionItemRowFromActions(
	evt model.Event,
	visitState *cache.VisitState,
	item EcommerceItem,
	actionMap map[string]*cache.ActionEntry,
) (ConversionItemRow, error) {
	lookup := func(name string, actionType int) (*cache.ActionEntry, error) {
		entry := actionMap[fmt.Sprintf("%s:%d", name, actionType)]
		if entry == nil {
			return nil, fmt.Errorf("missing ecommerce action candidate for type %d", actionType)
		}
		return entry, nil
	}

	skuEntry, err := lookup(item.SKU, cache.ActionTypeEcommerceSKU)
	if err != nil {
		return ConversionItemRow{}, err
	}
	row := ConversionItemRow{
		IDSite:      evt.SiteID,
		IDVisit:     visitState.IDVisit,
		IDVisitor:   evt.VisitorID,
		IDOrder:     evt.EcommerceID,
		ServerTime:  evt.EventTime,
		IDActionSKU: skuEntry.ID,
		Price:       item.Price,
		Quantity:    item.Quantity,
	}

	if item.Name != "" {
		entry, err := lookup(item.Name, cache.ActionTypeEcommerceName)
		if err != nil {
			return ConversionItemRow{}, err
		}
		row.IDActionName = &entry.ID
	}
	for index, category := range item.Categories {
		if index >= 5 || category == "" {
			break
		}
		entry, err := lookup(category, cache.ActionTypeEcommerceCat)
		if err != nil {
			return ConversionItemRow{}, err
		}
		categoryID := entry.ID
		switch index {
		case 0:
			row.IDActionCategory = &categoryID
		case 1:
			row.IDActionCategory2 = &categoryID
		case 2:
			row.IDActionCategory3 = &categoryID
		case 3:
			row.IDActionCategory4 = &categoryID
		case 4:
			row.IDActionCategory5 = &categoryID
		}
	}
	return row, nil
}

// parseEcommerceItems parses the ec_items JSON parameter.
// Format: [[sku, name, category, price, quantity], ...]
// Category can be a string or an array of strings (up to 5 levels)
func parseEcommerceItems(ecItems string) ([]EcommerceItem, error) {
	if ecItems == "" {
		return nil, nil
	}

	var raw [][]any
	if err := json.Unmarshal([]byte(ecItems), &raw); err != nil {
		return nil, fmt.Errorf("invalid ec_items JSON: %w", err)
	}

	var items []EcommerceItem
	for _, arr := range raw {
		if len(arr) < 1 {
			continue
		}

		item := EcommerceItem{
			SKU:        toString(arr, 0),
			Name:       toString(arr, 1),
			Categories: toCategories(arr, 2),
			Price:      toFloat(arr, 3),
			Quantity:   toInt(arr, 4, 1), // default quantity 1
		}

		if item.SKU != "" {
			items = append(items, item)
		}
	}

	return items, nil
}

// generateBuster generates a buster value for preventing duplicate conversions.
func (w *ConversionWriter) generateBuster(orderID string) int64 {
	// PHP Common::hashStringToInt uses the first eight hexadecimal characters
	// of MD5, interpreted as an unsigned 32-bit integer.
	digest := md5.Sum([]byte(orderID)) //nolint:gosec // Matomo identity compatibility, not cryptography.
	return int64(binary.BigEndian.Uint32(digest[:4]))
}

// insertConversions inserts conversion rows into the database.
// PHP Matomo log_conversion 字段 - 完全对齐 PHP 表结构
// Uses StarRocks PRIMARY KEY auto-UPSERT: duplicate conversions are automatically updated.
func (w *ConversionWriter) insertConversions(ctx context.Context, rows []ConversionRow) error {
	for start := 0; start < len(rows); {
		end := start + 1
		for end < len(rows) && rows[end].Mutation == rows[start].Mutation {
			end++
		}
		var err error
		if rows[start].Mutation == mutationDelete {
			err = w.deleteConversions(ctx, rows[start:end])
		} else {
			err = w.insertConversionUpserts(ctx, rows[start:end])
		}
		if err != nil {
			return err
		}
		start = end
	}
	return nil
}

func (w *ConversionWriter) deleteConversions(ctx context.Context, rows []ConversionRow) error {
	if len(rows) == 0 {
		return nil
	}
	conditions := make([]string, 0, len(rows))
	args := make([]any, 0, len(rows)*3)
	for _, row := range rows {
		conditions = append(conditions, "(idvisit=? AND idgoal=? AND buster=?)")
		args = append(args, row.IDVisit, row.IDGoal, row.Buster)
	}
	stmt := fmt.Sprintf("DELETE FROM %s WHERE %s", w.logConversionTable, strings.Join(conditions, " OR "))
	_, err := w.db.ExecContext(ctx, stmt, args...)
	return err
}

func (w *ConversionWriter) insertConversionUpserts(ctx context.Context, rows []ConversionRow) error {
	if len(rows) == 0 {
		return nil
	}

	// PRIMARY KEY 表自动 UPSERT - 重复请求会自动更新，无需应用层去重

	// idvisitor 是 VARCHAR(16) 十六进制字符串（与 log_visit/log_link 契约一致），直接绑定，不做 UNHEX
	// PRIMARY KEY: (idvisit, idgoal, buster)
	cols := []string{
		"idvisit", "idgoal", "buster",
		"idsite", "idvisitor", "server_time",
		"idaction_url", "idlink_va",
		"idorder", "items", "url", "revenue",
		"revenue_shipping", "revenue_subtotal", "revenue_tax", "revenue_discount",
		"pageviews_before",
		"visitor_returning", "visitor_seconds_since_first", "visitor_seconds_since_order", "visitor_count_visits",
		"referer_keyword", "referer_name", "referer_type",
		"config_browser_name", "config_client_type", "config_device_brand", "config_device_model", "config_device_type",
		"location_city", "location_country", "location_latitude", "location_longitude", "location_region",
		"custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4", "custom_dimension_5",
	}

	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []any

	for _, r := range rows {
		placeholders = append(placeholders, valuePlaceholder)
		// idvisitor: 16 字符 hex 字符串直接入 VARCHAR(16)
		var visitorHex any
		if r.IDVisitor != "" {
			visitorHex = r.IDVisitor // Already a hex string
		}

		args = append(args,
			r.IDVisit, r.IDGoal, r.Buster,
			r.IDSite, visitorHex, r.ServerTime,
			r.IDActionURL, r.IDLinkVA,
			r.IDOrder, r.Items, r.URL, r.Revenue,
			r.RevenueShipping, r.RevenueSubtotal, r.RevenueTax, r.RevenueDiscount,
			r.PageviewsBefore,
			r.VisitorReturning, r.VisitorSecondsFirst, r.VisitorSecondsOrder, r.VisitorCountVisits,
			nilIfEmpty(r.RefererKeyword), nilIfEmpty(r.RefererName), r.RefererType,
			nilIfEmpty(r.ConfigBrowserName), r.ConfigClientType, nilIfEmpty(r.ConfigDeviceBrand), nilIfEmpty(r.ConfigDeviceModel), r.ConfigDeviceType,
			nilIfEmpty(r.LocationCity), nilIfEmpty(r.LocationCountry), r.LocationLatitude, r.LocationLongitude, nilIfEmpty(r.LocationRegion),
			nilIfEmpty(r.CustomDimension1), nilIfEmpty(r.CustomDimension2), nilIfEmpty(r.CustomDimension3), nilIfEmpty(r.CustomDimension4), nilIfEmpty(r.CustomDimension5),
		)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s",
		w.logConversionTable,
		strings.Join(cols, ","),
		strings.Join(placeholders, ","),
	)

	_, err := w.db.ExecContext(ctx, stmt, args...)
	return err
}

// insertConversionOrders inserts conversion data into matomo_log_conversion_unique table.
// This table enforces order uniqueness via PRIMARY KEY(idsite, idorder).
// According to user requirement: all conversions are written (including goals and orders),
// but only records with non-empty idorder are meaningful (goal conversions have empty idorder).
func (w *ConversionWriter) insertConversionOrders(ctx context.Context, rows []ConversionRow) error {
	if len(rows) == 0 {
		return nil
	}

	// Filter rows that have idorder (ecommerce orders)
	// Goal conversions have empty idorder and would cause PRIMARY KEY constraint errors
	var orderRows []ConversionRow
	for _, r := range rows {
		if r.Mutation != mutationDelete && r.IDOrder != "" {
			orderRows = append(orderRows, r)
		}
	}

	if len(orderRows) == 0 {
		return nil
	}

	// Column definitions: PRIMARY KEY (idsite, idorder) must be first
	cols := []string{
		"idsite", "idorder",
		"idvisit", "idgoal", "buster",
		"idvisitor", "server_time",
		"idaction_url", "idlink_va",
		"items", "url", "revenue",
		"revenue_shipping", "revenue_subtotal", "revenue_tax", "revenue_discount",
		"pageviews_before",
		"visitor_returning", "visitor_seconds_since_first", "visitor_seconds_since_order", "visitor_count_visits",
		"referer_keyword", "referer_name", "referer_type",
		"config_browser_name", "config_client_type", "config_device_brand", "config_device_model", "config_device_type",
		"location_city", "location_country", "location_latitude", "location_longitude", "location_region",
		"custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4", "custom_dimension_5",
	}

	// idvisitor 为 VARCHAR(16) hex 字符串，直接绑定
	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []any

	for _, r := range orderRows {
		placeholders = append(placeholders, valuePlaceholder)
		var visitorHex any
		if r.IDVisitor != "" {
			visitorHex = r.IDVisitor
		}

		args = append(args,
			r.IDSite, r.IDOrder,
			r.IDVisit, r.IDGoal, r.Buster,
			visitorHex, r.ServerTime,
			r.IDActionURL, r.IDLinkVA,
			r.Items, r.URL, r.Revenue,
			r.RevenueShipping, r.RevenueSubtotal, r.RevenueTax, r.RevenueDiscount,
			r.PageviewsBefore,
			r.VisitorReturning, r.VisitorSecondsFirst, r.VisitorSecondsOrder, r.VisitorCountVisits,
			nilIfEmpty(r.RefererKeyword), nilIfEmpty(r.RefererName), r.RefererType,
			nilIfEmpty(r.ConfigBrowserName), r.ConfigClientType, nilIfEmpty(r.ConfigDeviceBrand), nilIfEmpty(r.ConfigDeviceModel), r.ConfigDeviceType,
			nilIfEmpty(r.LocationCity), nilIfEmpty(r.LocationCountry), r.LocationLatitude, r.LocationLongitude, nilIfEmpty(r.LocationRegion),
			nilIfEmpty(r.CustomDimension1), nilIfEmpty(r.CustomDimension2), nilIfEmpty(r.CustomDimension3), nilIfEmpty(r.CustomDimension4), nilIfEmpty(r.CustomDimension5),
		)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s",
		w.logConversionOrderTable,
		strings.Join(cols, ","),
		strings.Join(placeholders, ","),
	)

	_, err := w.db.ExecContext(ctx, stmt, args...)
	return err
}

// insertConversionItems inserts conversion item rows into the database.
// PHP Matomo log_conversion_item 字段 - 完全对齐 PHP 表结构
// Uses StarRocks PRIMARY KEY auto-UPSERT: price/quantity changes are automatically updated.
// Note: deleted items must still be explicitly marked with deleted=1.
func (w *ConversionWriter) insertConversionItems(ctx context.Context, rows []ConversionItemRow) error {
	for start := 0; start < len(rows); {
		end := start + 1
		for end < len(rows) && rows[end].Mutation == rows[start].Mutation {
			end++
		}
		var err error
		if rows[start].Mutation == mutationDelete {
			err = w.deleteConversionItems(ctx, rows[start:end])
		} else {
			err = w.insertConversionItemUpserts(ctx, rows[start:end])
		}
		if err != nil {
			return err
		}
		start = end
	}
	return nil
}

func (w *ConversionWriter) deleteConversionItems(ctx context.Context, rows []ConversionItemRow) error {
	if len(rows) == 0 {
		return nil
	}
	conditions := make([]string, 0, len(rows))
	args := make([]any, 0, len(rows)*3)
	for _, row := range rows {
		conditions = append(conditions, "(idvisit=? AND idorder=? AND idaction_sku=?)")
		args = append(args, row.IDVisit, row.IDOrder, row.IDActionSKU)
	}
	stmt := fmt.Sprintf("DELETE FROM %s WHERE %s", w.logConversionItemTable, strings.Join(conditions, " OR "))
	_, err := w.db.ExecContext(ctx, stmt, args...)
	return err
}

func (w *ConversionWriter) insertConversionItemUpserts(ctx context.Context, rows []ConversionItemRow) error {
	if len(rows) == 0 {
		return nil
	}

	// TODO: Implement deleted item tracking if needed
	// For now, PRIMARY KEY auto-UPSERT handles price/quantity updates automatically
	// Deleted items would require querying existing items and marking them with deleted=1

	// PHP Matomo log_conversion_item 表结构 - 无分区字段
	cols := []string{
		"idsite", "idvisitor", "server_time", "idvisit", "idorder",
		"idaction_sku", "idaction_name", "idaction_category",
		"idaction_category2", "idaction_category3", "idaction_category4", "idaction_category5",
		"price", "quantity", "deleted",
	}

	// idvisitor 为 VARCHAR(16) hex 字符串，直接绑定
	valuePlaceholder := "(" + strings.TrimRight(strings.Repeat("?,", len(cols)), ",") + ")"
	var placeholders []string
	var args []any

	for _, r := range rows {
		placeholders = append(placeholders, valuePlaceholder)
		// idvisitor: 16 字符 hex 字符串直接入 VARCHAR(16)
		var visitorHex any
		if r.IDVisitor != "" {
			visitorHex = r.IDVisitor // Already a hex string
		}

		// All idaction_* fields are NOT NULL in PHP - use 0 if nil
		args = append(args,
			r.IDSite, visitorHex, r.ServerTime, r.IDVisit, r.IDOrder,
			r.IDActionSKU,
			int64PtrToInt(r.IDActionName),
			int64PtrToInt(r.IDActionCategory),
			int64PtrToInt(r.IDActionCategory2),
			int64PtrToInt(r.IDActionCategory3),
			int64PtrToInt(r.IDActionCategory4),
			int64PtrToInt(r.IDActionCategory5),
			r.Price, r.Quantity, r.Deleted,
		)
	}

	stmt := fmt.Sprintf("INSERT INTO %s (%s) VALUES %s",
		w.logConversionItemTable,
		strings.Join(cols, ","),
		strings.Join(placeholders, ","),
	)

	_, err := w.db.ExecContext(ctx, stmt, args...)
	return err
}

// int64PtrToInt converts *int64 to int, returning 0 if nil.
func int64PtrToInt(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

// Helper functions

func intPtr(v int) *int {
	return &v
}

func toString(arr []any, idx int) string {
	if idx >= len(arr) {
		return ""
	}
	switch v := arr[idx].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprintf("%v", v)
	}
}

func toFloat(arr []any, idx int) float64 {
	if idx >= len(arr) {
		return 0
	}
	switch v := arr[idx].(type) {
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	default:
		return 0
	}
}

func toInt(arr []any, idx int, defaultVal int) int {
	if idx >= len(arr) {
		return defaultVal
	}
	switch v := arr[idx].(type) {
	case float64:
		return int(v)
	case string:
		n, err := strconv.Atoi(v)
		if err != nil {
			return defaultVal
		}
		return n
	default:
		return defaultVal
	}
}

// toCategories extracts categories from ec_items array element.
// Category can be a single string or an array of strings (up to 5 levels).
func toCategories(arr []any, idx int) []string {
	if idx >= len(arr) {
		return nil
	}

	switch v := arr[idx].(type) {
	case string:
		if v != "" {
			return []string{v}
		}
		return nil
	case []any:
		var cats []string
		for i, c := range v {
			if i >= 5 {
				break
			}
			if s, ok := c.(string); ok && s != "" {
				cats = append(cats, s)
			}
		}
		return cats
	default:
		return nil
	}
}
