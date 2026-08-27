//go:build integration

package starrocks

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("STARROCKS_TEST_DSN")
	if dsn == "" {
		t.Skip("STARROCKS_TEST_DSN is required for integration tests")
	}
	config, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse STARROCKS_TEST_DSN: %v", err)
	}
	if !strings.HasPrefix(config.DBName, "matomo_receiver_test_") {
		t.Fatalf("STARROCKS_TEST_DSN database must start with matomo_receiver_test_, got %q", config.DBName)
	}
	return dsn
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("mysql", testDSN(t))
	if err != nil {
		t.Fatalf("open StarRocks: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		t.Fatalf("ping StarRocks: %v", err)
	}
	return db
}
