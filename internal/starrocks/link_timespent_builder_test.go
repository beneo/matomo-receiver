package starrocks

import (
	"strings"
	"testing"
	"time"
)

// TestBuildLinkTimeSpentUpsert_IncludesServerTime pins the contract required for
// daily-partitioning matomo_log_link_visit_action: the time_spent partial-update
// UPSERT MUST carry server_time (the partition column), otherwise StarRocks cannot
// route the partial update to the correct daily partition once server_time is part
// of the PRIMARY KEY.
func TestBuildLinkTimeSpentUpsert_IncludesServerTime(t *testing.T) {
	ts := time.Date(2026, 7, 1, 10, 30, 0, 0, time.UTC)
	updates := []linkTimeSpentUpdate{
		{IDLinkVA: 42, ServerTime: ts, TimeSpent: 30},
	}

	stmt, args := buildLinkTimeSpentUpsert("matomo_log_link_visit_action", updates)

	if !strings.Contains(stmt, "server_time") {
		t.Fatalf("partial-update SQL must include server_time (partition column); got: %s", stmt)
	}
	if want := "(idlink_va,server_time,time_spent)"; !strings.Contains(stmt, want) {
		t.Fatalf("expected columns %q in stmt, got: %s", want, stmt)
	}

	if len(args) != 3 {
		t.Fatalf("expected 3 args (idlink_va, server_time, time_spent), got %d: %v", len(args), args)
	}
	if args[0] != int64(42) {
		t.Fatalf("arg[0] idlink_va: want 42, got %v", args[0])
	}
	if args[1] != ts {
		t.Fatalf("arg[1] server_time: want %v, got %v", ts, args[1])
	}
	if args[2] != 30 {
		t.Fatalf("arg[2] time_spent: want 30, got %v", args[2])
	}
}

// TestBuildLinkTimeSpentUpsert_BatchesRows ensures multiple backfills batch into
// one multi-row VALUES statement with server_time on every row.
func TestBuildLinkTimeSpentUpsert_BatchesRows(t *testing.T) {
	t1 := time.Date(2026, 7, 1, 0, 0, 1, 0, time.UTC)
	t2 := time.Date(2026, 7, 2, 0, 0, 2, 0, time.UTC)
	updates := []linkTimeSpentUpdate{
		{IDLinkVA: 1, ServerTime: t1, TimeSpent: 10},
		{IDLinkVA: 2, ServerTime: t2, TimeSpent: 20},
	}

	stmt, args := buildLinkTimeSpentUpsert("t", updates)

	if got := strings.Count(stmt, "(?,?,?)"); got != 2 {
		t.Fatalf("expected 2 row placeholders, got %d in: %s", got, stmt)
	}
	if len(args) != 6 {
		t.Fatalf("expected 6 args for 2 rows, got %d: %v", len(args), args)
	}
	if args[1] != t1 || args[4] != t2 {
		t.Fatalf("server_time not bound per row: %v", args)
	}
}
