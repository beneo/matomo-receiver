//go:build integration

package starrocks

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/beneo/matomo-receiver/internal/cache"
)

func TestSQLActionFactSourceAgainstStarRocks(t *testing.T) {
	dsn := os.Getenv("STARROCKS_TEST_DSN")
	if dsn == "" {
		t.Skip("STARROCKS_TEST_DSN is not set")
	}
	parsedDSN, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse STARROCKS_TEST_DSN: %v", err)
	}
	if !strings.HasPrefix(parsedDSN.DBName, "matomo_receiver_test_") {
		t.Fatalf("refusing integration writes outside isolated database: %q", parsedDSN.DBName)
	}
	parsedDSN.InterpolateParams = true
	db, err := sql.Open("mysql", parsedDSN.FormatDSN())
	if err != nil {
		t.Fatalf("open StarRocks: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("ping StarRocks: %v", err)
	}

	table := fmt.Sprintf("matomo_action_fact_source_test_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table); err != nil {
			t.Errorf("drop isolated action table: %v", err)
		}
	})
	create := fmt.Sprintf(`CREATE TABLE %s (
idaction BIGINT NOT NULL,
name VARCHAR(4096),
hash BIGINT NOT NULL,
type TINYINT,
url_prefix TINYINT
)
PRIMARY KEY(idaction)
DISTRIBUTED BY HASH(idaction) BUCKETS 1
PROPERTIES ("replication_num"="1")`, table)
	if _, err := db.ExecContext(t.Context(), create); err != nil {
		t.Fatalf("create isolated action table: %v", err)
	}

	const name = "7Weg4rTyFHpb0I"
	const collisionName = "P5rP2Uln84hker"
	hash := cache.ActionHash(name)
	if hash != cache.ActionHash(collisionName) {
		t.Fatal("test fixture no longer forms a CRC32 collision")
	}
	if _, err := db.ExecContext(
		t.Context(),
		"INSERT INTO "+table+" (idaction,name,hash,type,url_prefix) VALUES (?,?,?,?,?),(?,?,?,?,?),(?,?,?,?,?),(?,?,?,?,?)",
		43, name, hash, cache.ActionTypeURL, 2,
		42, name, hash, cache.ActionTypeURL, 2,
		41, collisionName, hash, cache.ActionTypeURL, 2,
		40, "test", int64(-662733300), cache.ActionTypePageTitle, nil,
	); err != nil {
		t.Fatalf("insert isolated action facts: %v", err)
	}

	source, err := NewSQLActionFactSource(db, table)
	if err != nil {
		t.Fatalf("create SQL action source: %v", err)
	}
	existingKey := cache.ActionFactKey{Name: name, Type: cache.ActionTypeURL}
	legacyKey := cache.ActionFactKey{Name: "test", Type: cache.ActionTypePageTitle}
	missingKey := cache.ActionFactKey{Name: "missing", Type: cache.ActionTypePageTitle}
	facts, err := source.FindActions(t.Context(), []cache.ActionFactKey{existingKey, legacyKey, missingKey})
	if err != nil {
		t.Fatalf("find action facts: %v", err)
	}
	if len(facts) != 2 || facts[missingKey] != nil {
		t.Fatalf("resolved actions = %#v, want current and legacy existing actions", facts)
	}
	if got := facts[existingKey]; got == nil || got.ID != 42 || got.Name != name || got.Type != cache.ActionTypeURL {
		t.Fatalf("existing action = %#v, want smallest id 42", got)
	}
	if got := facts[legacyKey]; got == nil || got.ID != 40 || got.Hash != cache.ActionHash("test") {
		t.Fatalf("legacy signed action = %#v, want id 40 with unsigned CRC32", got)
	}
}
