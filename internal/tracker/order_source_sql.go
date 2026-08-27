package tracker

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// SQLOrderFactSource reads committed ecommerce order identities through the
// StarRocks MySQL endpoint.
type SQLOrderFactSource struct {
	db    *sql.DB
	table string
}

// NewSQLOrderFactSource creates a batched, read-only order fact source.
func NewSQLOrderFactSource(db *sql.DB, table string) (*SQLOrderFactSource, error) {
	if db == nil {
		return nil, fmt.Errorf("order fact source database is required")
	}
	quotedTable, err := quoteSQLIdentifier(table)
	if err != nil {
		return nil, err
	}
	return &SQLOrderFactSource{db: db, table: quotedTable}, nil
}

// FindExistingOrders returns the requested keys currently present in the
// conversion-unique table.
func (s *SQLOrderFactSource) FindExistingOrders(
	ctx context.Context,
	keys []OrderKey,
) (map[OrderKey]bool, error) {
	unique := make(map[OrderKey]struct{}, len(keys))
	for _, key := range keys {
		if key.SiteID > 0 && key.OrderID != "" {
			unique[key] = struct{}{}
		}
	}
	distinct := make([]OrderKey, 0, len(unique))
	for key := range unique {
		distinct = append(distinct, key)
	}
	if len(distinct) == 0 {
		return map[OrderKey]bool{}, nil
	}
	slices.SortFunc(distinct, func(left, right OrderKey) int {
		if left.SiteID < right.SiteID {
			return -1
		}
		if left.SiteID > right.SiteID {
			return 1
		}
		return strings.Compare(left.OrderID, right.OrderID)
	})

	predicates := make([]string, len(distinct))
	args := make([]any, 0, len(distinct)*2)
	for i, key := range distinct {
		predicates[i] = "(idsite=? AND idorder=?)"
		args = append(args, key.SiteID, key.OrderID)
	}
	query := "SELECT idsite, idorder FROM " + s.table + " WHERE " + strings.Join(predicates, " OR ")
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query existing orders: %w", err)
	}
	defer rows.Close()

	existing := make(map[OrderKey]bool, len(distinct))
	for rows.Next() {
		var key OrderKey
		if err := rows.Scan(&key.SiteID, &key.OrderID); err != nil {
			return nil, fmt.Errorf("scan existing order: %w", err)
		}
		existing[key] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate existing orders: %w", err)
	}
	return existing, nil
}
