package starrocks

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/beneo/matomo-receiver/internal/cache"
)

// SQLEcommerceCartFactSource reads active cart and item state from StarRocks.
type SQLEcommerceCartFactSource struct {
	db              *sql.DB
	conversionTable string
	itemTable       string
}

// NewSQLEcommerceCartFactSource validates and creates a durable cart source.
func NewSQLEcommerceCartFactSource(
	db *sql.DB,
	conversionTable string,
	itemTable string,
) (*SQLEcommerceCartFactSource, error) {
	if db == nil {
		return nil, fmt.Errorf("ecommerce cart fact database is required")
	}
	quotedConversion, err := quoteActionIdentifier(conversionTable)
	if err != nil {
		return nil, err
	}
	quotedItem, err := quoteActionIdentifier(itemTable)
	if err != nil {
		return nil, err
	}
	return &SQLEcommerceCartFactSource{
		db:              db,
		conversionTable: quotedConversion,
		itemTable:       quotedItem,
	}, nil
}

// FindCarts resolves all durable carts for the requested visitor identities
// with one conversion query and one item query.
func (s *SQLEcommerceCartFactSource) FindCarts(
	ctx context.Context,
	keys []EcommerceCartFactKey,
) (map[int64]*cache.EcommerceCartState, error) {
	unique := make(map[EcommerceCartFactKey]struct{}, len(keys))
	for _, key := range keys {
		if key.SiteID <= 0 || key.VisitorID == "" {
			continue
		}
		unique[key] = struct{}{}
	}
	ordered := make([]EcommerceCartFactKey, 0, len(unique))
	for key := range unique {
		ordered = append(ordered, key)
	}
	slices.SortFunc(ordered, func(left, right EcommerceCartFactKey) int {
		if left.SiteID < right.SiteID {
			return -1
		}
		if left.SiteID > right.SiteID {
			return 1
		}
		return strings.Compare(left.VisitorID, right.VisitorID)
	})
	result := make(map[int64]*cache.EcommerceCartState)
	if len(ordered) == 0 {
		return result, nil
	}

	clauses := make([]string, 0, len(ordered))
	args := make([]any, 0, 2+len(ordered)*2)
	args = append(args, GoalIDCart, 0)
	for _, key := range ordered {
		clauses = append(clauses, "(idsite = ? AND idvisitor = ?)")
		args = append(args, key.SiteID, key.VisitorID)
	}
	query := fmt.Sprintf(
		"SELECT idvisit FROM %s WHERE idgoal = ? AND buster = ? AND (%s) ORDER BY idvisit",
		s.conversionTable,
		strings.Join(clauses, " OR "),
	)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query ecommerce cart facts: %w", err)
	}
	for rows.Next() {
		var visitID int64
		if err := rows.Scan(&visitID); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan ecommerce cart fact: %w", err)
		}
		if visitID <= 0 {
			rows.Close()
			return nil, fmt.Errorf("invalid durable cart visit ID %d", visitID)
		}
		if _, exists := result[visitID]; !exists {
			result[visitID] = &cache.EcommerceCartState{Items: make(map[int64]cache.EcommerceCartItemState)}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("iterate ecommerce cart facts: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close ecommerce cart facts: %w", err)
	}
	if len(result) == 0 {
		return result, nil
	}

	visitIDs := make([]int64, 0, len(result))
	for visitID := range result {
		visitIDs = append(visitIDs, visitID)
	}
	slices.Sort(visitIDs)
	placeholders := strings.TrimRight(strings.Repeat("?,", len(visitIDs)), ",")
	itemArgs := make([]any, 0, len(visitIDs)+1)
	itemArgs = append(itemArgs, "0")
	for _, visitID := range visitIDs {
		itemArgs = append(itemArgs, visitID)
	}
	itemQuery := fmt.Sprintf(
		"SELECT idvisit, idaction_sku, idaction_name, idaction_category, idaction_category2, idaction_category3, idaction_category4, idaction_category5, price, quantity, deleted FROM %s WHERE idorder = ? AND idvisit IN (%s) ORDER BY idvisit, idaction_sku",
		s.itemTable,
		placeholders,
	)
	itemRows, err := s.db.QueryContext(ctx, itemQuery, itemArgs...)
	if err != nil {
		return nil, fmt.Errorf("query ecommerce cart item facts: %w", err)
	}
	defer itemRows.Close()
	for itemRows.Next() {
		var (
			visitID    int64
			item       cache.EcommerceCartItemState
			categories [5]int64
			deleted    int
		)
		if err := itemRows.Scan(
			&visitID,
			&item.IDActionSKU,
			&item.IDActionName,
			&categories[0],
			&categories[1],
			&categories[2],
			&categories[3],
			&categories[4],
			&item.Price,
			&item.Quantity,
			&deleted,
		); err != nil {
			return nil, fmt.Errorf("scan ecommerce cart item fact: %w", err)
		}
		if deleted != 0 {
			continue
		}
		cart := result[visitID]
		if cart == nil {
			return nil, fmt.Errorf("item fact references unknown cart visit %d", visitID)
		}
		item.IDActionCategories = categories
		cart.Items[item.IDActionSKU] = item
	}
	if err := itemRows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ecommerce cart item facts: %w", err)
	}
	return result, nil
}
