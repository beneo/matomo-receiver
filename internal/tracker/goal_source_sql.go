package tracker

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

// SQLGoalFactSource reads Matomo goal definitions through the StarRocks MySQL
// endpoint.
type SQLGoalFactSource struct {
	db    *sql.DB
	table string
}

// NewSQLGoalFactSource creates a batched, read-only goal fact source.
func NewSQLGoalFactSource(db *sql.DB, table string) (*SQLGoalFactSource, error) {
	if db == nil {
		return nil, fmt.Errorf("goal fact source database is required")
	}
	quotedTable, err := quoteSQLIdentifier(table)
	if err != nil {
		return nil, err
	}
	return &SQLGoalFactSource{db: db, table: quotedTable}, nil
}

// FindGoals returns all goal rows, including deleted rows, for the requested
// sites. SiteCache applies active-goal filtering after caching the facts.
func (s *SQLGoalFactSource) FindGoals(ctx context.Context, siteIDs []int64) (map[int64][]*Goal, error) {
	unique := make(map[int64]struct{}, len(siteIDs))
	for _, siteID := range siteIDs {
		if siteID > 0 {
			unique[siteID] = struct{}{}
		}
	}
	ids := make([]int64, 0, len(unique))
	for siteID := range unique {
		ids = append(ids, siteID)
	}
	if len(ids) == 0 {
		return map[int64][]*Goal{}, nil
	}
	slices.Sort(ids)
	args := make([]any, len(ids))
	for i, siteID := range ids {
		args[i] = siteID
	}

	query := "SELECT idsite, idgoal, name, description, match_attribute, " +
		"pattern_type, pattern, case_sensitive, allow_multiple, revenue, event_value_as_revenue, deleted " +
		"FROM " + s.table + " WHERE idsite IN (" + sqlPlaceholders(len(ids)) + ") " +
		"ORDER BY idsite, idgoal"
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query goal facts: %w", err)
	}
	defer rows.Close()

	goals := make(map[int64][]*Goal, len(ids))
	for rows.Next() {
		var (
			goal                Goal
			caseSensitive       int
			allowMultiple       int
			eventValueAsRevenue int
			deleted             int
		)
		if err := rows.Scan(
			&goal.IDSite,
			&goal.IDGoal,
			&goal.Name,
			&goal.Description,
			&goal.MatchType,
			&goal.PatternType,
			&goal.Pattern,
			&caseSensitive,
			&allowMultiple,
			&goal.Revenue,
			&eventValueAsRevenue,
			&deleted,
		); err != nil {
			return nil, fmt.Errorf("scan goal fact: %w", err)
		}
		goal.CaseSensitive = caseSensitive != 0
		goal.AllowMultiple = allowMultiple != 0
		goal.EventValueAsRevenue = eventValueAsRevenue != 0
		goal.Deleted = deleted != 0
		goals[goal.IDSite] = append(goals[goal.IDSite], &goal)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate goal facts: %w", err)
	}
	return goals, nil
}
