//go:build integration

package starrocks

import (
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestVerifyReceiverSchemaAgainstStarRocks(t *testing.T) {
	dsn := testDSN(t)
	config, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse STARROCKS_TEST_DSN: %v", err)
	}
	db := openTestDB(t)
	t.Cleanup(func() { _ = db.Close() })

	if err := VerifyReceiverSchema(t.Context(), db, config.DBName, testReceiverTables()); err != nil {
		t.Fatalf("VerifyReceiverSchema against StarRocks: %v", err)
	}
}
