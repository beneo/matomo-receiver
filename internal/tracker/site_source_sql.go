package tracker

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

// SQLSiteFactSource reads confirmed Matomo site configuration through the
// StarRocks MySQL endpoint.
type SQLSiteFactSource struct {
	db    *sql.DB
	table string
}

// NewSQLSiteFactSource creates a batched, read-only site fact source.
func NewSQLSiteFactSource(db *sql.DB, table string) (*SQLSiteFactSource, error) {
	if db == nil {
		return nil, fmt.Errorf("site fact source database is required")
	}
	quotedTable, err := quoteSQLIdentifier(table)
	if err != nil {
		return nil, err
	}
	return &SQLSiteFactSource{db: db, table: quotedTable}, nil
}

// FindSites returns every requested site that exists; absent IDs are omitted.
func (s *SQLSiteFactSource) FindSites(ctx context.Context, siteIDs []int64) (map[int64]*Site, error) {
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
		return map[int64]*Site{}, nil
	}
	slices.Sort(ids)

	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, siteID := range ids {
		placeholders[i] = "?"
		args[i] = siteID
	}
	query := "SELECT idsite, name, main_url, timezone, excluded_ips, " +
		"excluded_user_agents, excluded_parameters, sitesearch, " +
		"sitesearch_keyword_parameters FROM " + s.table +
		" WHERE idsite IN (" + strings.Join(placeholders, ",") + ")"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query site facts: %w", err)
	}
	defer rows.Close()

	sites := make(map[int64]*Site, len(ids))
	for rows.Next() {
		var (
			site              Site
			excludedIPs       string
			excludedUAs       string
			excludedParams    string
			siteSearchEnabled int
		)
		if err := rows.Scan(
			&site.IDSite,
			&site.Name,
			&site.MainURL,
			&site.Timezone,
			&excludedIPs,
			&excludedUAs,
			&excludedParams,
			&siteSearchEnabled,
			&site.SiteSearchKeyword,
		); err != nil {
			return nil, fmt.Errorf("scan site fact: %w", err)
		}
		site.ExcludedIPs = splitSiteList(excludedIPs)
		site.ExcludedUAs = splitSiteList(excludedUAs)
		site.ExcludedParams = splitSiteList(excludedParams)
		site.SiteSearchEnabled = siteSearchEnabled != 0
		sites[site.IDSite] = &site
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate site facts: %w", err)
	}
	return sites, nil
}

func quoteSQLIdentifier(identifier string) (string, error) {
	parts := strings.Split(identifier, ".")
	if len(parts) == 0 {
		return "", fmt.Errorf("site table is required")
	}
	for i, part := range parts {
		if part == "" {
			return "", fmt.Errorf("invalid site table %q", identifier)
		}
		for j, r := range part {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (j > 0 && r >= '0' && r <= '9')) {
				return "", fmt.Errorf("invalid site table %q", identifier)
			}
		}
		parts[i] = "`" + part + "`"
	}
	return strings.Join(parts, "."), nil
}

func splitSiteList(raw string) []string {
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			result = append(result, value)
		}
	}
	return result
}
