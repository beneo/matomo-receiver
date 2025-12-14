// +build integration

package starrocks

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

// TestTimeSpentPartialUpdate tests the PRIMARY KEY table partial update for time_spent
// Run with: go test -tags=integration -run TestTimeSpentPartialUpdate ./internal/starrocks/
func TestTimeSpentPartialUpdate(t *testing.T) {
	// Connect to StarRocks with interpolateParams=true to avoid prepared statement issues
	dsn := "root:@tcp(127.0.0.1:9030)/matomo?interpolateParams=true"
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("Failed to connect to StarRocks: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Verify connection
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("Failed to ping StarRocks: %v", err)
	}

	// Test data
	idsite := int64(1)
	idlinkVA := int64(1234567890)
	idvisit := int64(100)
	// Use hex string for binary data with X'' syntax
	visitorIDHex := "X'abcd1234abcd1234'"
	serverTime := time.Now().Format("2006-01-02 15:04:05")

	// Clean up any existing test data
	_, _ = db.ExecContext(ctx, "DELETE FROM matomo_log_link_visit_action WHERE idlink_va = ?", idlinkVA)

	// Step 1: Insert initial row with time_spent = NULL
	t.Log("Step 1: Insert initial row with time_spent = NULL")
	// Use fmt.Sprintf for binary data since StarRocks interpolateParams doesn't handle []byte well
	insertSQL := fmt.Sprintf(`INSERT INTO matomo_log_link_visit_action
		(idlink_va, idsite, idvisitor, idvisit, server_time, time_spent)
		VALUES (%d, %d, %s, %d, '%s', NULL)`,
		idlinkVA, idsite, visitorIDHex, idvisit, serverTime)

	_, err = db.ExecContext(ctx, insertSQL)
	if err != nil {
		t.Fatalf("Failed to insert initial row: %v", err)
	}

	// Verify initial insert
	var timeSpentBefore sql.NullInt64
	err = db.QueryRowContext(ctx,
		"SELECT time_spent FROM matomo_log_link_visit_action WHERE idlink_va = ?",
		idlinkVA).Scan(&timeSpentBefore)
	if err != nil {
		t.Fatalf("Failed to query initial row: %v", err)
	}
	if timeSpentBefore.Valid {
		t.Fatalf("Expected time_spent to be NULL, got %d", timeSpentBefore.Int64)
	}
	t.Log("Initial row inserted with time_spent = NULL")

	// Step 2: Partial Update - update only time_spent using PRIMARY KEY
	t.Log("Step 2: Partial Update - update time_spent to 30 seconds")
	timeSpentValue := 30

	// In StarRocks PRIMARY KEY tables, INSERT with partial columns performs an upsert
	partialUpdateSQL := `INSERT INTO matomo_log_link_visit_action
		(idlink_va, time_spent)
		VALUES (?, ?)`

	_, err = db.ExecContext(ctx, partialUpdateSQL, idlinkVA, timeSpentValue)
	if err != nil {
		t.Fatalf("Failed to perform partial update: %v", err)
	}

	// Step 3: Verify partial update worked
	t.Log("Step 3: Verify partial update")
	var timeSpentAfter sql.NullInt64
	var idvisitAfter int64
	var serverTimeAfter string

	err = db.QueryRowContext(ctx,
		"SELECT time_spent, idvisit, server_time FROM matomo_log_link_visit_action WHERE idlink_va = ?",
		idlinkVA).Scan(&timeSpentAfter, &idvisitAfter, &serverTimeAfter)
	if err != nil {
		t.Fatalf("Failed to query updated row: %v", err)
	}

	// Verify time_spent was updated
	if !timeSpentAfter.Valid {
		t.Fatal("Expected time_spent to be non-NULL after partial update")
	}
	if timeSpentAfter.Int64 != int64(timeSpentValue) {
		t.Fatalf("Expected time_spent = %d, got %d", timeSpentValue, timeSpentAfter.Int64)
	}

	// Verify other columns were preserved (not overwritten with NULL)
	if idvisitAfter != idvisit {
		t.Fatalf("Expected idvisit = %d to be preserved, got %d", idvisit, idvisitAfter)
	}

	t.Logf("SUCCESS: Partial Update worked!")
	t.Logf("  - time_spent: NULL -> %d", timeSpentAfter.Int64)
	t.Logf("  - idvisit preserved: %d", idvisitAfter)
	t.Logf("  - server_time preserved: %s", serverTimeAfter)

	// Cleanup
	_, _ = db.ExecContext(ctx, "DELETE FROM matomo_log_link_visit_action WHERE idlink_va = ?", idlinkVA)
}

// TestTimeSpentBatchPartialUpdate tests batch partial updates
func TestTimeSpentBatchPartialUpdate(t *testing.T) {
	dsn := "root:@tcp(127.0.0.1:9030)/matomo?interpolateParams=true"
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("Failed to connect: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	idsite := int64(1)
	baseID := int64(9900000000)
	visitorIDHex := "X'abcd1234abcd1234'"
	serverTime := time.Now().Format("2006-01-02 15:04:05")

	// Insert 5 rows
	t.Log("Inserting 5 initial rows...")
	for i := 0; i < 5; i++ {
		idlinkVA := baseID + int64(i)
		insertSQL := fmt.Sprintf(`INSERT INTO matomo_log_link_visit_action
			(idlink_va, idsite, idvisitor, idvisit, server_time, time_spent)
			VALUES (%d, %d, %s, %d, '%s', NULL)`,
			idlinkVA, idsite, visitorIDHex, int64(100+i), serverTime)
		_, err = db.ExecContext(ctx, insertSQL)
		if err != nil {
			t.Fatalf("Failed to insert row %d: %v", i, err)
		}
	}

	// Batch partial update using VALUES clause
	t.Log("Batch partial update for 5 rows...")
	batchSQL := `INSERT INTO matomo_log_link_visit_action (idlink_va, time_spent) VALUES
		(?, ?),
		(?, ?),
		(?, ?),
		(?, ?),
		(?, ?)`

	args := make([]interface{}, 0, 10)
	for i := 0; i < 5; i++ {
		args = append(args, baseID+int64(i), (i+1)*10) // time_spent: 10, 20, 30, 40, 50
	}

	_, err = db.ExecContext(ctx, batchSQL, args...)
	if err != nil {
		t.Fatalf("Batch partial update failed: %v", err)
	}

	// Verify all updates
	t.Log("Verifying batch updates...")
	for i := 0; i < 5; i++ {
		idlinkVA := baseID + int64(i)
		expectedTimeSpent := (i + 1) * 10

		var timeSpent sql.NullInt64
		err = db.QueryRowContext(ctx,
			"SELECT time_spent FROM matomo_log_link_visit_action WHERE idlink_va = ?",
			idlinkVA).Scan(&timeSpent)
		if err != nil {
			t.Fatalf("Failed to query row %d: %v", i, err)
		}
		if !timeSpent.Valid || timeSpent.Int64 != int64(expectedTimeSpent) {
			t.Fatalf("Row %d: expected time_spent = %d, got %v", i, expectedTimeSpent, timeSpent)
		}
		t.Logf("  Row %d: time_spent = %d (correct)", i, timeSpent.Int64)
	}

	t.Log("SUCCESS: Batch partial update worked!")

	// Cleanup
	for i := 0; i < 5; i++ {
		idlinkVA := baseID + int64(i)
		_, _ = db.ExecContext(ctx, "DELETE FROM matomo_log_link_visit_action WHERE idlink_va = ?", idlinkVA)
	}
}

// TestUpdateLinkTimeSpentMethod tests the actual updateLinkTimeSpent method
func TestUpdateLinkTimeSpentMethod(t *testing.T) {
	dsn := "root:@tcp(127.0.0.1:9030)/matomo?interpolateParams=true"
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("Failed to connect: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Create client and sink
	client := &Client{db: db}
	sink := &MultiTableSink{
		db:           client,
		logLinkTable: "matomo_log_link_visit_action",
	}

	idsite := int64(1)
	baseID := int64(8800000000)
	visitorIDHex := "X'abcd1234abcd1234'"
	serverTime := time.Now().Format("2006-01-02 15:04:05")

	// Insert test rows
	t.Log("Inserting test rows...")
	for i := 0; i < 3; i++ {
		insertSQL := fmt.Sprintf(`INSERT INTO matomo_log_link_visit_action
			(idlink_va, idsite, idvisitor, idvisit, server_time, time_spent)
			VALUES (%d, %d, %s, %d, '%s', NULL)`,
			baseID+int64(i), idsite, visitorIDHex, int64(200+i), serverTime)
		_, err = db.ExecContext(ctx, insertSQL)
		if err != nil {
			t.Fatalf("Failed to insert row %d: %v", i, err)
		}
	}

	// Use the actual updateLinkTimeSpent method
	t.Log("Calling updateLinkTimeSpent method...")
	updates := []linkTimeSpentUpdate{
		{IDLinkVA: baseID, TimeSpent: 15},
		{IDLinkVA: baseID + 1, TimeSpent: 25},
		{IDLinkVA: baseID + 2, TimeSpent: 35},
	}

	err = sink.updateLinkTimeSpent(ctx, updates)
	if err != nil {
		t.Fatalf("updateLinkTimeSpent failed: %v", err)
	}

	// Verify
	t.Log("Verifying updates...")
	for i, u := range updates {
		var timeSpent sql.NullInt64
		err = db.QueryRowContext(ctx,
			"SELECT time_spent FROM matomo_log_link_visit_action WHERE idlink_va = ?",
			u.IDLinkVA).Scan(&timeSpent)
		if err != nil {
			t.Fatalf("Failed to query row %d: %v", i, err)
		}
		if !timeSpent.Valid || timeSpent.Int64 != int64(u.TimeSpent) {
			t.Fatalf("Row %d: expected time_spent = %d, got %v", i, u.TimeSpent, timeSpent)
		}
		t.Logf("  Row %d: time_spent = %d (correct)", i, timeSpent.Int64)
	}

	t.Log("SUCCESS: updateLinkTimeSpent method works correctly!")

	// Cleanup
	for i := 0; i < 3; i++ {
		_, _ = db.ExecContext(ctx, "DELETE FROM matomo_log_link_visit_action WHERE idlink_va = ?", baseID+int64(i))
	}
}

// Integration tests for time_spent partial update
// Requires StarRocks: docker run -d --name starrocks -p 9030:9030 starrocks/allin1-ubuntu:3.5-latest
