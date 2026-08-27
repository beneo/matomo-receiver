package tracker

import (
	"context"
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// SQLAuthFactSource resolves Matomo token and site permissions through the
// StarRocks MySQL endpoint.
type SQLAuthFactSource struct {
	db          *sql.DB
	tokenTable  string
	userTable   string
	accessTable string
	salt        string
}

// NewSQLAuthFactSource creates a read-only authentication fact source.
func NewSQLAuthFactSource(
	db *sql.DB,
	salt string,
	tokenTable string,
	userTable string,
	accessTable string,
) (*SQLAuthFactSource, error) {
	if db == nil {
		return nil, fmt.Errorf("auth fact source database is required")
	}
	if salt == "" {
		return nil, fmt.Errorf("MATOMO_SALT is required when authentication is enabled")
	}
	quotedTokenTable, err := quoteSQLIdentifier(tokenTable)
	if err != nil {
		return nil, err
	}
	quotedUserTable, err := quoteSQLIdentifier(userTable)
	if err != nil {
		return nil, err
	}
	quotedAccessTable, err := quoteSQLIdentifier(accessTable)
	if err != nil {
		return nil, err
	}
	return &SQLAuthFactSource{
		db:          db,
		tokenTable:  quotedTokenTable,
		userTable:   quotedUserTable,
		accessTable: quotedAccessTable,
		salt:        salt,
	}, nil
}

// FindAuthResults returns only tokens that exist, are unexpired, belong to an
// existing user, and are not secure-only. Missing queries remain invalid.
func (s *SQLAuthFactSource) FindAuthResults(
	ctx context.Context,
	queries []AuthFactQuery,
) (map[AuthFactQuery]AuthResult, error) {
	if len(queries) == 0 {
		return map[AuthFactQuery]AuthResult{}, nil
	}

	hashToTokens := make(map[string][]string, len(queries))
	positiveSites := make(map[int64]struct{}, len(queries))
	for _, query := range queries {
		if !isValidTokenFormat(query.Token) || query.SiteID < 0 {
			continue
		}
		hash := hashMatomoToken(query.Token, s.salt)
		if !slices.Contains(hashToTokens[hash], query.Token) {
			hashToTokens[hash] = append(hashToTokens[hash], query.Token)
		}
		if query.SiteID > 0 {
			positiveSites[query.SiteID] = struct{}{}
		}
	}
	if len(hashToTokens) == 0 {
		return map[AuthFactQuery]AuthResult{}, nil
	}

	hashes := make([]string, 0, len(hashToTokens))
	for hash := range hashToTokens {
		hashes = append(hashes, hash)
	}
	slices.Sort(hashes)
	siteIDs := make([]int64, 0, len(positiveSites))
	for siteID := range positiveSites {
		siteIDs = append(siteIDs, siteID)
	}
	slices.Sort(siteIDs)

	args := make([]any, 0, len(siteIDs)+len(hashes))
	accessJoin := " AND 1=0"
	if len(siteIDs) > 0 {
		accessJoin = " AND a.idsite IN (" + sqlPlaceholders(len(siteIDs)) + ")"
		for _, siteID := range siteIDs {
			args = append(args, siteID)
		}
	}
	for _, hash := range hashes {
		args = append(args, hash)
	}

	query := "SELECT t.password, u.superuser_access, a.idsite, a.access FROM " +
		s.tokenTable + " AS t JOIN " + s.userTable + " AS u ON u.login=t.login " +
		"LEFT JOIN " + s.accessTable + " AS a ON a.login=t.login" + accessJoin +
		" WHERE t.password IN (" + sqlPlaceholders(len(hashes)) + ")" +
		" AND (t.date_expired IS NULL OR t.date_expired > CURRENT_TIMESTAMP())" +
		" AND t.secure_only=0"
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query auth facts: %w", err)
	}
	defer rows.Close()

	tokenExists := make(map[string]bool, len(queries))
	superUsers := make(map[string]bool, len(queries))
	accessByToken := make(map[string]map[int64]string, len(queries))
	for rows.Next() {
		var (
			password  string
			superUser int
			siteID    sql.NullInt64
			access    sql.NullString
		)
		if err := rows.Scan(&password, &superUser, &siteID, &access); err != nil {
			return nil, fmt.Errorf("scan auth fact: %w", err)
		}
		for _, token := range hashToTokens[password] {
			tokenExists[token] = true
			superUsers[token] = superUser != 0
			if siteID.Valid && access.Valid {
				if accessByToken[token] == nil {
					accessByToken[token] = make(map[int64]string)
				}
				current := accessByToken[token][siteID.Int64]
				if authAccessRank(access.String) > authAccessRank(current) {
					accessByToken[token][siteID.Int64] = access.String
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate auth facts: %w", err)
	}

	results := make(map[AuthFactQuery]AuthResult, len(queries))
	for _, factQuery := range queries {
		if !tokenExists[factQuery.Token] {
			continue
		}
		result := AuthResult{IsValid: true}
		if superUsers[factQuery.Token] {
			result.IsSuperUser = true
			result.HasAdminAccess = true
			result.HasWriteAccess = true
			result.CanSetIPTime = true
		} else {
			switch accessByToken[factQuery.Token][factQuery.SiteID] {
			case "admin":
				result.HasAdminAccess = true
				result.HasWriteAccess = true
				result.CanSetIPTime = true
			case "write":
				result.HasWriteAccess = true
				result.CanSetIPTime = true
			}
		}
		results[factQuery] = result
	}
	return results, nil
}

func hashMatomoToken(token, salt string) string {
	hash := sha512.Sum512([]byte(token + salt))
	return hex.EncodeToString(hash[:])
}

func sqlPlaceholders(count int) string {
	if count <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", count), ",")
}

func authAccessRank(access string) int {
	switch access {
	case "admin":
		return 2
	case "write":
		return 1
	default:
		return 0
	}
}
