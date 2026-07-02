//go:build integration
// +build integration

package starrocks

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// testDSN returns STARROCKS_DSN if set, else the local docker default.
func testDSN() string {
	if dsn := os.Getenv("STARROCKS_DSN"); dsn != "" {
		return dsn
	}
	return "root:@tcp(127.0.0.1:9030)/matomo?interpolateParams=true"
}

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("mysql", testDSN())
	if err != nil {
		t.Fatalf("Failed to connect to StarRocks: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		t.Fatalf("Failed to ping StarRocks: %v", err)
	}
	return db
}

// TestTimeSpentPartialUpdate tests the PRIMARY KEY table partial update for time_spent.
// The partial update now MUST carry server_time (the daily-partition column).
// Run with: go test -tags=integration -run TestTimeSpentPartialUpdate ./internal/starrocks/
func TestTimeSpentPartialUpdate(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	idsite := int64(1)
	idlinkVA := int64(1234567890)
	idvisit := int64(100)
	visitorIDHex := "X'abcd1234abcd1234'"
	serverTimeT := time.Now().Truncate(time.Second)
	serverTime := serverTimeT.Format("2006-01-02 15:04:05")

	_, _ = db.ExecContext(ctx, "DELETE FROM matomo_log_link_visit_action WHERE idlink_va = ?", idlinkVA)

	// Step 1: Insert initial row with time_spent = NULL
	insertSQL := fmt.Sprintf(`INSERT INTO matomo_log_link_visit_action
		(idlink_va, idsite, idvisitor, idvisit, server_time, time_spent)
		VALUES (%d, %d, %s, %d, '%s', NULL)`,
		idlinkVA, idsite, visitorIDHex, idvisit, serverTime)
	if _, err := db.ExecContext(ctx, insertSQL); err != nil {
		t.Fatalf("Failed to insert initial row: %v", err)
	}

	var timeSpentBefore sql.NullInt64
	if err := db.QueryRowContext(ctx,
		"SELECT time_spent FROM matomo_log_link_visit_action WHERE idlink_va = ?",
		idlinkVA).Scan(&timeSpentBefore); err != nil {
		t.Fatalf("Failed to query initial row: %v", err)
	}
	if timeSpentBefore.Valid {
		t.Fatalf("Expected time_spent to be NULL, got %d", timeSpentBefore.Int64)
	}

	// Step 2: Partial Update carrying server_time (new contract) — column list MUST
	// include server_time so the update routes correctly under daily partitioning.
	timeSpentValue := 30
	partialUpdateSQL := `INSERT INTO matomo_log_link_visit_action
		(idlink_va, server_time, time_spent)
		VALUES (?, ?, ?)`
	if _, err := db.ExecContext(ctx, partialUpdateSQL, idlinkVA, serverTimeT, timeSpentValue); err != nil {
		t.Fatalf("Failed to perform partial update: %v", err)
	}

	// Step 3: Verify partial update worked and other columns preserved
	var timeSpentAfter sql.NullInt64
	var idvisitAfter int64
	var serverTimeAfter string
	if err := db.QueryRowContext(ctx,
		"SELECT time_spent, idvisit, server_time FROM matomo_log_link_visit_action WHERE idlink_va = ?",
		idlinkVA).Scan(&timeSpentAfter, &idvisitAfter, &serverTimeAfter); err != nil {
		t.Fatalf("Failed to query updated row: %v", err)
	}
	if !timeSpentAfter.Valid || timeSpentAfter.Int64 != int64(timeSpentValue) {
		t.Fatalf("Expected time_spent = %d, got %v", timeSpentValue, timeSpentAfter)
	}
	if idvisitAfter != idvisit {
		t.Fatalf("Expected idvisit = %d to be preserved, got %d", idvisit, idvisitAfter)
	}

	_, _ = db.ExecContext(ctx, "DELETE FROM matomo_log_link_visit_action WHERE idlink_va = ?", idlinkVA)
}

// TestUpdateLinkTimeSpentMethod tests the actual updateLinkTimeSpent method with the
// new contract (linkTimeSpentUpdate now carries ServerTime).
func TestUpdateLinkTimeSpentMethod(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	client := &Client{db: db}
	sink := &MultiTableSink{
		db:           client,
		logLinkTable: "matomo_log_link_visit_action",
	}

	idsite := int64(1)
	baseID := int64(8800000000)
	visitorIDHex := "X'abcd1234abcd1234'"
	serverTimeT := time.Now().Truncate(time.Second)
	serverTime := serverTimeT.Format("2006-01-02 15:04:05")

	for i := 0; i < 3; i++ {
		insertSQL := fmt.Sprintf(`INSERT INTO matomo_log_link_visit_action
			(idlink_va, idsite, idvisitor, idvisit, server_time, time_spent)
			VALUES (%d, %d, %s, %d, '%s', NULL)`,
			baseID+int64(i), idsite, visitorIDHex, int64(200+i), serverTime)
		if _, err := db.ExecContext(ctx, insertSQL); err != nil {
			t.Fatalf("Failed to insert row %d: %v", i, err)
		}
	}

	// ServerTime must be supplied so the partial update carries the partition column.
	updates := []linkTimeSpentUpdate{
		{IDLinkVA: baseID, ServerTime: serverTimeT, TimeSpent: 15},
		{IDLinkVA: baseID + 1, ServerTime: serverTimeT, TimeSpent: 25},
		{IDLinkVA: baseID + 2, ServerTime: serverTimeT, TimeSpent: 35},
	}
	if err := sink.updateLinkTimeSpent(ctx, updates); err != nil {
		t.Fatalf("updateLinkTimeSpent failed: %v", err)
	}

	for i, u := range updates {
		var timeSpent sql.NullInt64
		if err := db.QueryRowContext(ctx,
			"SELECT time_spent FROM matomo_log_link_visit_action WHERE idlink_va = ?",
			u.IDLinkVA).Scan(&timeSpent); err != nil {
			t.Fatalf("Failed to query row %d: %v", i, err)
		}
		if !timeSpent.Valid || timeSpent.Int64 != int64(u.TimeSpent) {
			t.Fatalf("Row %d: expected time_spent = %d, got %v", i, u.TimeSpent, timeSpent)
		}
	}

	for i := 0; i < 3; i++ {
		_, _ = db.ExecContext(ctx, "DELETE FROM matomo_log_link_visit_action WHERE idlink_va = ?", baseID+int64(i))
	}
}

// TestTimeSpentBackfill_RoutesToDailyPartition is the acceptance test for the
// partitioning plan: on a DAILY-PARTITIONED PRIMARY KEY(idlink_va, server_time) table,
// the production updateLinkTimeSpent backfill must update the existing row IN PLACE
// (one row, correct partition) rather than creating a duplicate in another partition.
// This is exactly what would break if server_time were omitted from the partial update.
func TestTimeSpentBackfill_RoutesToDailyPartition(t *testing.T) {
	db := openTestDB(t)
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	table := "test_link_partitioned_backfill"
	_, _ = db.ExecContext(ctx, "DROP TABLE IF EXISTS "+table)
	createSQL := fmt.Sprintf(`CREATE TABLE %s (
		idlink_va BIGINT NOT NULL,
		server_time DATETIME NOT NULL,
		idsite INT NOT NULL,
		idvisit BIGINT NOT NULL,
		time_spent INT NULL
	)
	PRIMARY KEY(idlink_va, server_time)
	PARTITION BY date_trunc('day', server_time)
	DISTRIBUTED BY HASH(idlink_va) BUCKETS 2
	PROPERTIES("replication_num" = "1")`, table)
	if _, err := db.ExecContext(ctx, createSQL); err != nil {
		t.Fatalf("create partitioned table: %v", err)
	}
	defer func() { _, _ = db.ExecContext(context.Background(), "DROP TABLE IF EXISTS "+table) }()

	// Action A near midnight so a wrong server_time would land in a different day partition.
	day1 := time.Date(2026, 6, 30, 23, 59, 30, 0, time.UTC)
	idlink := int64(555001)

	if _, err := db.ExecContext(ctx,
		fmt.Sprintf("INSERT INTO %s (idlink_va, server_time, idsite, idvisit, time_spent) VALUES (?,?,?,?,NULL)", table),
		idlink, day1, int64(1), int64(100)); err != nil {
		t.Fatalf("insert action A: %v", err)
	}

	// Backfill via the production code path, carrying server_time.
	sink := &MultiTableSink{db: &Client{db: db}, logLinkTable: table}
	if err := sink.updateLinkTimeSpent(ctx, []linkTimeSpentUpdate{
		{IDLinkVA: idlink, ServerTime: day1, TimeSpent: 42},
	}); err != nil {
		t.Fatalf("backfill: %v", err)
	}

	// Exactly one row (no duplicate created in a different partition).
	var rows int
	if err := db.QueryRowContext(ctx,
		fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE idlink_va = ?", table), idlink).Scan(&rows); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if rows != 1 {
		t.Fatalf("expected exactly 1 row after backfill (no duplicate across partitions), got %d", rows)
	}

	var ts sql.NullInt64
	if err := db.QueryRowContext(ctx,
		fmt.Sprintf("SELECT time_spent FROM %s WHERE idlink_va = ?", table), idlink).Scan(&ts); err != nil {
		t.Fatalf("select time_spent: %v", err)
	}
	if !ts.Valid || ts.Int64 != 42 {
		t.Fatalf("expected time_spent=42 after backfill, got %v", ts)
	}
}

// Integration tests for time_spent partial update.
// Requires StarRocks 3.x, e.g.:
//   docker run -d --name starrocks -p 9030:9030 starrocks/allin1-ubuntu:3.5-latest
//   STARROCKS_DSN='root:@tcp(127.0.0.1:9030)/matomo?interpolateParams=true' \
//     go test -tags=integration ./internal/starrocks/
