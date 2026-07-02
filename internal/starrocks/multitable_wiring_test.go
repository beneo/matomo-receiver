package starrocks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/beneo/matomo-receiver/internal/model"
)

// ---- recording SQL driver：记录所有 Exec 的 SQL 与参数（errgroup 并发安全） ----

type execRecord struct {
	query string
	args  []driver.NamedValue
}

type execRecorder struct {
	mu   sync.Mutex
	recs []execRecord
}

func (r *execRecorder) add(q string, args []driver.NamedValue) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make([]driver.NamedValue, len(args))
	copy(cp, args)
	r.recs = append(r.recs, execRecord{query: q, args: cp})
}

func (r *execRecorder) find(substr string) []execRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []execRecord
	for _, rec := range r.recs {
		if strings.Contains(rec.query, substr) {
			out = append(out, rec)
		}
	}
	return out
}

type recConn struct{ rec *execRecorder }

func (c recConn) Prepare(q string) (driver.Stmt, error) { return recStmt{rec: c.rec, q: q}, nil }
func (c recConn) Close() error                          { return nil }
func (c recConn) Begin() (driver.Tx, error)             { return nil, driver.ErrSkip }
func (c recConn) ExecContext(_ context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.rec.add(q, args)
	return driver.RowsAffected(1), nil
}

type recStmt struct {
	rec *execRecorder
	q   string
}

func (s recStmt) Close() error  { return nil }
func (s recStmt) NumInput() int { return -1 }
func (s recStmt) Exec(args []driver.Value) (driver.Result, error) {
	nv := make([]driver.NamedValue, len(args))
	for i, a := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: a}
	}
	s.rec.add(s.q, nv)
	return driver.RowsAffected(1), nil
}
func (s recStmt) Query(args []driver.Value) (driver.Rows, error) { return nil, driver.ErrSkip }

type recConnector struct{ rec *execRecorder }

func (c recConnector) Connect(context.Context) (driver.Conn, error) { return recConn{rec: c.rec}, nil }
func (c recConnector) Driver() driver.Driver                        { return recDriver{rec: c.rec} }

type recDriver struct{ rec *execRecorder }

func (d recDriver) Open(string) (driver.Conn, error) { return recConn{rec: d.rec}, nil }

// TestBackfillCarriesStoredLinkServerTime_Wiring pins the load-bearing lockstep wiring
// through the REAL MultiTableSink.Insert loop（幻影行修复的接线测试）:
//
//	event1 → link row written with server_time=T1, state.LastLinkServerTime=T1 → Redis Save
//	(heartbeat ping advances LastActionTime by +3.8ms — the production drift source)
//	event2 → backfill of event1's link MUST carry exactly T1, not the drifted LastActionTime.
//
// Mutation coverage: deleting `state.LastLinkServerTime = lr.ServerTime` in the Insert
// loop makes prevLinkServerTime zero → fallback to the drifted LastActionTime → this
// test fails. That is exactly the pre-fix phantom-row (idvisit=0) mechanism.
func TestBackfillCarriesStoredLinkServerTime_Wiring(t *testing.T) {
	_ = idgen.Initialize(1) // 可能已由其他测试初始化，忽略错误

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)

	rec := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: rec})
	defer db.Close()
	sink := NewMultiTableSink(&Client{db: db},
		"matomo_log_visit", "matomo_log_action", "matomo_log_link_visit_action",
		visitStore, actionCache)

	ctx := context.Background()
	visitorID := "1122334455667788"
	t1 := time.Date(2026, 7, 2, 2, 1, 8, 568468000, time.UTC) // 微秒精度，模拟真实 server_time

	evt1 := model.Event{
		EventID: "wire-evt-1", SiteID: 1, EventType: "pageview",
		ActionName: "P1", URL: "https://wiring.local/p1",
		VisitorID: visitorID, EventTime: t1,
	}
	if err := sink.Insert(ctx, []model.Event{evt1}); err != nil {
		t.Fatalf("insert event1: %v", err)
	}

	// 模拟生产漂移源：心跳 ping 把 LastActionTime 推后 3.8ms（link 行存储的 server_time 不变）
	st, err := visitStore.Get(ctx, 1, visitorID, t1)
	if err != nil {
		t.Fatalf("get state: %v", err)
	}
	if err := visitStore.UpdatePing(ctx, st, t1.Add(3800*time.Microsecond)); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if err := visitStore.Save(ctx, st); err != nil {
		t.Fatalf("save after ping: %v", err)
	}

	t2 := t1.Add(90 * time.Second)
	evt2 := model.Event{
		EventID: "wire-evt-2", SiteID: 1, EventType: "pageview",
		ActionName: "P2", URL: "https://wiring.local/p2",
		VisitorID: visitorID, EventTime: t2,
	}
	if err := sink.Insert(ctx, []model.Event{evt2}); err != nil {
		t.Fatalf("insert event2: %v", err)
	}

	backfills := rec.find("(idlink_va,server_time,time_spent)")
	if len(backfills) != 1 {
		t.Fatalf("expected exactly 1 time_spent backfill exec, got %d", len(backfills))
	}
	args := backfills[0].args
	if len(args) != 3 {
		t.Fatalf("backfill should bind 3 args, got %d: %v", len(args), args)
	}
	got, ok := args[1].Value.(time.Time)
	if !ok {
		t.Fatalf("backfill server_time arg is not time.Time: %T", args[1].Value)
	}
	if !got.Equal(t1) {
		t.Fatalf("backfill server_time must equal the STORED link server_time %v; got %v (drifted LastActionTime=%v) — phantom-row regression",
			t1, got, t1.Add(3800*time.Microsecond))
	}
}
