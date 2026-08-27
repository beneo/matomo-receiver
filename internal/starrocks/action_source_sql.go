package starrocks

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"

	"github.com/beneo/matomo-receiver/internal/cache"
)

var sqlIdentifierPart = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// SQLActionFactSource resolves exact action identities from StarRocks.
type SQLActionFactSource struct {
	db    *sql.DB
	table string
}

// NewSQLActionFactSource validates and creates a durable action fact source.
func NewSQLActionFactSource(db *sql.DB, table string) (*SQLActionFactSource, error) {
	if db == nil {
		return nil, fmt.Errorf("action fact database is required")
	}
	quoted, err := quoteActionIdentifier(table)
	if err != nil {
		return nil, err
	}
	return &SQLActionFactSource{db: db, table: quoted}, nil
}

// FindActions performs one batched hash/type query and then verifies complete
// name/type identity in memory. If durable duplicates exist, the smallest ID
// is authoritative, matching the confirmed migration contract.
func (s *SQLActionFactSource) FindActions(
	ctx context.Context,
	keys []cache.ActionFactKey,
) (map[cache.ActionFactKey]*cache.ActionEntry, error) {
	result := make(map[cache.ActionFactKey]*cache.ActionEntry)
	if len(keys) == 0 {
		return result, nil
	}

	requested := make(map[cache.ActionFactKey]struct{}, len(keys))
	for _, key := range keys {
		requested[key] = struct{}{}
	}

	query, args := buildActionFactQuery(s.table, keys)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query action facts: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			entry      cache.ActionEntry
			storedHash int64
			urlPrefix  sql.NullInt64
		)
		if err := rows.Scan(&entry.ID, &entry.Name, &storedHash, &entry.Type, &urlPrefix); err != nil {
			return nil, fmt.Errorf("scan action fact: %w", err)
		}
		key := cache.ActionFactKey{Name: entry.Name, Type: entry.Type}
		if _, wanted := requested[key]; !wanted {
			continue
		}
		// Existing production rows may contain the pre-migration signed INT
		// representation. Callers always receive Matomo's unsigned CRC32.
		entry.Hash = cache.ActionHash(entry.Name)
		if urlPrefix.Valid {
			prefix := int(urlPrefix.Int64)
			entry.URLPrefix = &prefix
		}
		entry.IsNew = false
		if existing := result[key]; existing == nil || entry.ID < existing.ID {
			copy := entry
			result[key] = &copy
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate action facts: %w", err)
	}
	return result, nil
}

func buildActionFactQuery(table string, keys []cache.ActionFactKey) (string, []any) {
	hashes := make([]int64, 0, len(keys)*2)
	types := make([]int, 0, len(keys))
	seenHashes := make(map[int64]struct{}, len(keys))
	seenTypes := make(map[int]struct{}, len(keys))
	for _, key := range keys {
		hash := cache.ActionHash(key.Name)
		candidates := []int64{hash}
		if hash > 1<<31-1 {
			// Before the unsigned CRC32 correction, the production INT column
			// stored the same 32 bits as a negative signed value. Keep that
			// candidate during the BIGINT compatibility migration.
			candidates = append(candidates, hash-(1<<32))
		}
		for _, candidate := range candidates {
			if _, exists := seenHashes[candidate]; exists {
				continue
			}
			seenHashes[candidate] = struct{}{}
			hashes = append(hashes, candidate)
		}
		if _, exists := seenTypes[key.Type]; !exists {
			seenTypes[key.Type] = struct{}{}
			types = append(types, key.Type)
		}
	}
	args := make([]any, 0, len(hashes)+len(types))
	for _, hash := range hashes {
		args = append(args, hash)
	}
	for _, actionType := range types {
		args = append(args, actionType)
	}
	query := fmt.Sprintf(
		"SELECT idaction, name, hash, type, url_prefix FROM %s WHERE hash IN (%s) AND type IN (%s) ORDER BY idaction ASC",
		table,
		strings.TrimSuffix(strings.Repeat("?, ", len(hashes)), ", "),
		strings.TrimSuffix(strings.Repeat("?, ", len(types)), ", "),
	)
	return query, args
}

func quoteActionIdentifier(identifier string) (string, error) {
	parts := strings.Split(identifier, ".")
	if len(parts) == 0 || len(parts) > 2 {
		return "", fmt.Errorf("invalid action table %q", identifier)
	}
	quoted := make([]string, 0, len(parts))
	for _, part := range parts {
		if !sqlIdentifierPart.MatchString(part) {
			return "", fmt.Errorf("invalid action table %q", identifier)
		}
		quoted = append(quoted, "`"+part+"`")
	}
	return strings.Join(quoted, "."), nil
}
