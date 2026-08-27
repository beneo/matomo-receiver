package starrocks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/beneo/matomo-receiver/internal/tracker"
)

var errStorageUnavailable = errors.New("storage unavailable")

type exactActionFactSource struct {
	expected []cache.ActionFactKey
	found    map[cache.ActionFactKey]*cache.ActionEntry
	used     bool
}

type staticGoalProvider map[int64][]*tracker.Goal

type staticEcommerceCartFactSource struct {
	wantKeys []EcommerceCartFactKey
	facts    map[int64]*cache.EcommerceCartState
	calls    int
}

type sequentialOrderFacts struct {
	results []bool
	calls   int
}

func (s *sequentialOrderFacts) FindExistingOrders(
	_ context.Context,
	keys []tracker.OrderKey,
) (map[tracker.OrderKey]bool, error) {
	if len(keys) != 1 || s.calls >= len(s.results) {
		return nil, errors.New("unexpected order fact lookup")
	}
	exists := s.results[s.calls]
	s.calls++
	return map[tracker.OrderKey]bool{keys[0]: exists}, nil
}

func (p staticGoalProvider) GetGoals(_ context.Context, siteID int64) ([]*tracker.Goal, error) {
	return p[siteID], nil
}

func (s *staticEcommerceCartFactSource) FindCarts(
	_ context.Context,
	keys []EcommerceCartFactKey,
) (map[int64]*cache.EcommerceCartState, error) {
	s.calls++
	if s.calls != 1 || !slices.Equal(keys, s.wantKeys) {
		return nil, errors.New("ecommerce cart facts were not requested as one exact batch")
	}
	return s.facts, nil
}

func (s *exactActionFactSource) FindActions(
	_ context.Context,
	keys []cache.ActionFactKey,
) (map[cache.ActionFactKey]*cache.ActionEntry, error) {
	if s.used || !slices.Equal(keys, s.expected) {
		return nil, errors.New("action facts were not requested as one exact batch")
	}
	s.used = true
	return s.found, nil
}

type failingExecConnector struct{}

func (failingExecConnector) Connect(context.Context) (driver.Conn, error) {
	return failingExecConn{}, nil
}

func (failingExecConnector) Driver() driver.Driver { return failingExecDriver{} }

type failingExecDriver struct{}

func (failingExecDriver) Open(string) (driver.Conn, error) { return failingExecConn{}, nil }

type failingExecConn struct{}

func (failingExecConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (failingExecConn) Close() error                        { return nil }
func (failingExecConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (failingExecConn) ExecContext(
	context.Context,
	string,
	[]driver.NamedValue,
) (driver.Result, error) {
	return nil, errStorageUnavailable
}

type failLinkOnceConnector struct {
	recorder *execRecorder
	state    *failLinkOnceState
}

type failLinkOnceState struct {
	mu     sync.Mutex
	failed bool
}

func (c failLinkOnceConnector) Connect(context.Context) (driver.Conn, error) {
	return failLinkOnceConn{recorder: c.recorder, state: c.state}, nil
}

func (c failLinkOnceConnector) Driver() driver.Driver {
	return failLinkOnceDriver{recorder: c.recorder, state: c.state}
}

type failLinkOnceDriver struct {
	recorder *execRecorder
	state    *failLinkOnceState
}

func (d failLinkOnceDriver) Open(string) (driver.Conn, error) {
	return failLinkOnceConn{recorder: d.recorder, state: d.state}, nil
}

type failLinkOnceConn struct {
	recorder *execRecorder
	state    *failLinkOnceState
}

type observeSiblingCancellationConnector struct {
	state *observeSiblingCancellationState
}

type observeSiblingCancellationState struct {
	mu        sync.Mutex
	completed int
	cancelled int
}

func (c observeSiblingCancellationConnector) Connect(context.Context) (driver.Conn, error) {
	return observeSiblingCancellationConn{state: c.state}, nil
}

func (c observeSiblingCancellationConnector) Driver() driver.Driver {
	return observeSiblingCancellationDriver{state: c.state}
}

type observeSiblingCancellationDriver struct {
	state *observeSiblingCancellationState
}

func (d observeSiblingCancellationDriver) Open(string) (driver.Conn, error) {
	return observeSiblingCancellationConn{state: d.state}, nil
}

type observeSiblingCancellationConn struct {
	state *observeSiblingCancellationState
}

func (c observeSiblingCancellationConn) Prepare(string) (driver.Stmt, error) {
	return nil, driver.ErrSkip
}
func (c observeSiblingCancellationConn) Close() error              { return nil }
func (c observeSiblingCancellationConn) Begin() (driver.Tx, error) { return nil, driver.ErrSkip }
func (c observeSiblingCancellationConn) ExecContext(
	ctx context.Context,
	query string,
	_ []driver.NamedValue,
) (driver.Result, error) {
	if strings.Contains(query, "INSERT INTO matomo_log_link_visit_action") {
		return nil, errStorageUnavailable
	}
	select {
	case <-ctx.Done():
		c.state.mu.Lock()
		c.state.cancelled++
		c.state.mu.Unlock()
		return nil, ctx.Err()
	case <-time.After(20 * time.Millisecond):
		c.state.mu.Lock()
		c.state.completed++
		c.state.mu.Unlock()
		return driver.RowsAffected(1), nil
	}
}

func (c failLinkOnceConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c failLinkOnceConn) Close() error                        { return nil }
func (c failLinkOnceConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (c failLinkOnceConn) ExecContext(
	_ context.Context,
	query string,
	args []driver.NamedValue,
) (driver.Result, error) {
	c.recorder.add(query, args)
	if strings.Contains(query, "INSERT INTO matomo_log_link_visit_action") {
		c.state.mu.Lock()
		defer c.state.mu.Unlock()
		if !c.state.failed {
			c.state.failed = true
			return nil, errStorageUnavailable
		}
	}
	return driver.RowsAffected(1), nil
}

func TestMultiTableSinkDoesNotPublishRedisStateWhenStorageFails(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)

	db := sql.OpenDB(failingExecConnector{})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	err := sink.Insert(t.Context(), []model.Event{{
		EventID:    "storage-failure",
		SiteID:     1,
		VisitorID:  "1111111111111111",
		EventType:  "pageview",
		ActionName: "First page",
		URL:        "https://example.test/first",
		EventTime:  eventTime,
	}})
	if !errors.Is(err, errStorageUnavailable) {
		t.Fatalf("Insert error = %v, want %v", err, errStorageUnavailable)
	}
	if keys := mr.Keys(); len(keys) != 0 {
		t.Fatalf("Redis state became visible before storage success: keys=%v", keys)
	}
}

func TestPreparedMultiTableBatchReplaysFixedLinkPayload(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(failLinkOnceConnector{
		recorder: recorder,
		state:    &failLinkOnceState{},
	})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)
	eventTime := time.Date(2026, 8, 27, 8, 4, 0, 0, time.UTC)
	prepared, err := sink.Prepare(t.Context(), []model.Event{{
		EventID:    "fixed-link-payload",
		SiteID:     1,
		VisitorID:  "1111111111111111",
		EventType:  "pageview",
		ActionName: "Fixed",
		URL:        "https://example.test/fixed",
		EventTime:  eventTime,
	}})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := prepared.Write(t.Context()); !errors.Is(err, errStorageUnavailable) {
		t.Fatalf("first Write error = %v, want %v", err, errStorageUnavailable)
	}
	if keys := mr.Keys(); len(keys) != 0 {
		t.Fatalf("first failed Write published Redis state: %v", keys)
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("second Write: %v", err)
	}

	linkWrites := recorder.find("INSERT INTO matomo_log_link_visit_action")
	if len(linkWrites) != 2 {
		t.Fatalf("link write count = %d, want two fixed attempts", len(linkWrites))
	}
	if linkWrites[0].query != linkWrites[1].query || !reflect.DeepEqual(linkWrites[0].args, linkWrites[1].args) {
		t.Fatalf("link payload changed across retry:\nfirst=%+v\nsecond=%+v", linkWrites[0], linkWrites[1])
	}
	if _, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime); err != nil {
		t.Fatalf("successful retry did not publish visit state: %v", err)
	}
}

func TestPreparedMultiTableBatchDoesNotCancelSiblingWrites(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	state := &observeSiblingCancellationState{}
	db := sql.OpenDB(observeSiblingCancellationConnector{state: state})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)
	prepared, err := sink.Prepare(t.Context(), []model.Event{{
		EventID:    "independent-writes",
		SiteID:     1,
		VisitorID:  "1111111111111111",
		EventType:  "pageview",
		ActionName: "Independent",
		URL:        "https://example.test/independent",
		EventTime:  time.Date(2026, 8, 27, 8, 5, 0, 0, time.UTC),
	}})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := prepared.Write(t.Context()); !errors.Is(err, errStorageUnavailable) {
		t.Fatalf("Write error = %v, want %v", err, errStorageUnavailable)
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.cancelled != 0 || state.completed != 2 {
		t.Fatalf("sibling writes completed/cancelled = %d/%d, want 2/0", state.completed, state.cancelled)
	}
}

func TestMultiTableSinkDoesNotPublishEcommerceActionsWhenStorageFails(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)

	db := sql.OpenDB(failingExecConnector{})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	err := sink.Insert(t.Context(), []model.Event{{
		EventID:        "ecommerce-storage-failure",
		SiteID:         1,
		VisitorID:      "1111111111111111",
		EventType:      "pageview",
		URL:            "https://example.test/checkout",
		EcommerceID:    "ORDER-FAIL",
		EcommerceItems: `[["SKU-FAIL","Product fail",["Category 1","Category 2"],12.5,2]]`,
		EventTime:      eventTime,
	}})
	if !errors.Is(err, errStorageUnavailable) {
		t.Fatalf("Insert error = %v, want %v", err, errStorageUnavailable)
	}
	if keys := mr.Keys(); len(keys) != 0 {
		t.Fatalf("ecommerce action state became visible before storage success: keys=%v", keys)
	}
}

func TestMultiTableSinkTranslatesOrderedPageviewsIntoOneVisit(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)

	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)

	firstTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	events := []model.Event{
		{
			EventID:    "ordered-first",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "First page",
			URL:        "https://example.test/first",
			EventTime:  firstTime,
		},
		{
			EventID:    "ordered-second",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Second page",
			URL:        "https://example.test/second",
			EventTime:  firstTime.Add(15 * time.Second),
		},
	}
	if err := sink.Insert(t.Context(), events); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	linkWrites := recorder.find("INSERT INTO matomo_log_link_visit_action")
	if len(linkWrites) != 1 {
		t.Fatalf("link write count = %d, want 1", len(linkWrites))
	}
	args := linkWrites[0].args
	if len(args)%2 != 0 {
		t.Fatalf("link args cannot contain two equal-width rows: %d", len(args))
	}
	rowWidth := len(args) / 2
	firstVisitID, ok := args[3].Value.(int64)
	if !ok {
		t.Fatalf("first link visit ID type = %T, want int64", args[3].Value)
	}
	secondVisitID, ok := args[rowWidth+3].Value.(int64)
	if !ok || secondVisitID != firstVisitID {
		t.Fatalf("link visit IDs = (%v, %v), want one visit", args[3].Value, args[rowWidth+3].Value)
	}
	firstActionURL, ok := args[11].Value.(int64)
	if !ok {
		t.Fatalf("first action URL type = %T, want int64", args[11].Value)
	}
	secondURLRef, ok := args[rowWidth+4].Value.(int64)
	if !ok || secondURLRef != firstActionURL {
		t.Fatalf("second URL ref = %v, want first action URL %d", args[rowWidth+4].Value, firstActionURL)
	}

	visitWrites := recorder.find("INSERT INTO matomo_log_visit")
	if len(visitWrites) != 1 || len(visitWrites[0].args) == 0 || visitWrites[0].args[0].Value != firstVisitID {
		t.Fatalf("visit writes do not contain exactly the shared visit: %+v", visitWrites)
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", firstTime)
	if err != nil {
		t.Fatalf("published visit state: %v", err)
	}
	if state.IDVisit != firstVisitID || state.TotalActions != 2 {
		t.Fatalf("published visit = %+v, want id=%d actions=2", state, firstVisitID)
	}
}

func TestMultiTableSinkStartsNewVisitWhenUserIDChanges(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)

	firstTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	if err := sink.Insert(t.Context(), []model.Event{
		{
			EventID:    "user-a",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			UserID:     "user-a",
			EventType:  "pageview",
			ActionName: "User A",
			URL:        "https://example.test/a",
			EventTime:  firstTime,
		},
		{
			EventID:    "user-b",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			UserID:     "user-b",
			EventType:  "pageview",
			ActionName: "User B",
			URL:        "https://example.test/b",
			EventTime:  firstTime.Add(15 * time.Second),
		},
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	linkWrites := recorder.find("INSERT INTO matomo_log_link_visit_action")
	if len(linkWrites) != 1 || len(linkWrites[0].args)%2 != 0 {
		t.Fatalf("link writes do not contain two rows: %+v", linkWrites)
	}
	rowWidth := len(linkWrites[0].args) / 2
	firstVisitID, firstOK := linkWrites[0].args[3].Value.(int64)
	secondVisitID, secondOK := linkWrites[0].args[rowWidth+3].Value.(int64)
	if !firstOK || !secondOK || firstVisitID == secondVisitID {
		t.Fatalf("user_id change kept one visit: first=%v second=%v", linkWrites[0].args[3].Value, linkWrites[0].args[rowWidth+3].Value)
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", firstTime)
	if err != nil {
		t.Fatalf("published current visit: %v", err)
	}
	if state.IDVisit != secondVisitID || state.UserID != "user-b" || state.TotalActions != 1 {
		t.Fatalf("current visit after user_id change = %+v, want second isolated visit", state)
	}
}

func TestMultiTableSinkKeepsFirstHitEmptyUserID(t *testing.T) {
	_ = idgen.Initialize(73)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)

	firstTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	if err := sink.Insert(t.Context(), []model.Event{
		{
			EventID: "first-hit-without-user", SiteID: 1, VisitorID: "1111111111111111",
			EventType: "pageview", ActionName: "First", URL: "https://example.test/first", EventTime: firstTime,
		},
		{
			EventID: "later-hit-with-user", SiteID: 1, VisitorID: "1111111111111111", UserID: "later-user",
			EventType: "pageview", ActionName: "Second", URL: "https://example.test/second", EventTime: firstTime.Add(15 * time.Second),
		},
	}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", firstTime)
	if err != nil {
		t.Fatalf("published visit state: %v", err)
	}
	if state.UserID != "" || state.TotalActions != 2 {
		t.Fatalf("later hit changed first-touch user_id: %+v", state)
	}
}

func TestMultiTableSinkCommitsOrderReservationOnlyAfterTerminalWrite(t *testing.T) {
	_ = idgen.Initialize(73)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db}, "matomo_log_visit", "matomo_log_action", "matomo_log_link_visit_action",
		"matomo_log_conversion", "matomo_log_conversion_unique", "matomo_log_conversion_item",
		visitStore, actionCache, nil,
	)
	orderKey := tracker.OrderKey{SiteID: 1, OrderID: "ORDER-TERMINAL"}
	source := &sequentialOrderFacts{results: []bool{false, true}}
	guard := tracker.NewOrderGuard(source)
	if err := guard.Reserve(t.Context(), orderKey); err != nil {
		t.Fatalf("reserve intake order: %v", err)
	}
	sink.SetOrderGuard(guard)
	goalID := 0
	revenue := 12.5
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID: "terminal-order", SiteID: orderKey.SiteID, VisitorID: "1111111111111111",
		EventType: "pageview", GoalID: &goalID, EcommerceID: orderKey.OrderID,
		Revenue: &revenue, EventTime: time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC),
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	if err := guard.Reserve(t.Context(), orderKey); !errors.Is(err, tracker.ErrDuplicateOrder) {
		t.Fatalf("Reserve after terminal write = %v, want durable duplicate", err)
	}
	if source.calls != 2 {
		t.Fatalf("order fact calls = %d, want refresh after terminal write", source.calls)
	}
}

func TestMultiTableSinkPingUpdatesOnlyExistingVisitTotalTime(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)

	firstTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	const visitID int64 = 987654
	if err := visitStore.Save(t.Context(), &cache.VisitState{
		IDVisit:            visitID,
		SiteID:             1,
		VisitorID:          "1111111111111111",
		FirstActionTime:    firstTime,
		LastActionTime:     firstTime,
		TotalActions:       1,
		TotalInteractions:  1,
		PageviewPosition:   1,
		VisitorCountVisits: 1,
		InitialFieldsSet:   true,
	}); err != nil {
		t.Fatalf("seed visit: %v", err)
	}

	pingTime := firstTime.Add(30 * time.Second)
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID:    "heartbeat-ping",
		SiteID:     1,
		VisitorID:  "1111111111111111",
		EventType:  "pageview",
		ActionName: "Must not become an action",
		URL:        "https://example.test/ping",
		EventTime:  pingTime,
		IsPing:     true,
	}}); err != nil {
		t.Fatalf("Insert ping: %v", err)
	}

	if writes := recorder.find("INSERT INTO matomo_log_action"); len(writes) != 0 {
		t.Fatalf("ping created action writes: %d", len(writes))
	}
	if writes := recorder.find("INSERT INTO matomo_log_link_visit_action"); len(writes) != 0 {
		t.Fatalf("ping created link writes: %d", len(writes))
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", pingTime)
	if err != nil {
		t.Fatalf("published ping state: %v", err)
	}
	if state.IDVisit != visitID || state.TotalTime != 31 || state.TotalActions != 1 || state.TotalInteractions != 1 {
		t.Fatalf("ping visit counters = %+v, want id=%d total_time=31 and unchanged counters", state, visitID)
	}
	if !state.LastActionTime.Equal(firstTime) {
		t.Fatalf("ping changed visit_last_action_time to %v, want %v", state.LastActionTime, firstTime)
	}
}

func TestMultiTableSinkDoesNotCreateVisitForOrphanOrExpiredPing(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)

	pingTime := time.Date(2026, 8, 26, 12, 40, 0, 0, time.UTC)
	expiredLastAction := pingTime.Add(-31 * time.Minute)
	if err := visitStore.Save(t.Context(), &cache.VisitState{
		IDVisit:            987654,
		SiteID:             1,
		VisitorID:          "1111111111111111",
		FirstActionTime:    pingTime.Add(-40 * time.Minute),
		LastActionTime:     expiredLastAction,
		TotalActions:       1,
		VisitorCountVisits: 1,
		InitialFieldsSet:   true,
	}); err != nil {
		t.Fatalf("seed expired visit: %v", err)
	}

	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID:   "expired-ping",
			SiteID:    1,
			VisitorID: "1111111111111111",
			EventType: "pageview",
			EventTime: pingTime,
			IsPing:    true,
		},
		{
			EventID:   "orphan-ping",
			SiteID:    1,
			VisitorID: "2222222222222222",
			EventType: "pageview",
			EventTime: pingTime,
			IsPing:    true,
		},
	})
	if err != nil {
		t.Fatalf("Prepare pings: %v", err)
	}
	reporter, ok := prepared.(ingest.StorageWriteReporter)
	if !ok || reporter.HasStorageWrites() {
		t.Fatalf("orphan/expired ping prepared storage writes: %T", prepared)
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("Write pings: %v", err)
	}
	if writes := recorder.find(""); len(writes) != 0 {
		t.Fatalf("orphan/expired ping executed storage writes: %+v", writes)
	}
	expired, err := visitStore.Get(t.Context(), 1, "1111111111111111", pingTime)
	if err != nil {
		t.Fatalf("read expired visit: %v", err)
	}
	if !expired.LastActionTime.Equal(expiredLastAction) || expired.TotalTime != 0 {
		t.Fatalf("expired ping changed old visit: %+v", expired)
	}
}

func TestMultiTableSinkIsolatesWholeHitBeforeAdvancingVisit(t *testing.T) {
	_ = idgen.Initialize(73)
	obs.InitMetrics()
	badHitsBefore := gatheredCounterValue(t,
		"matomo_receiver_bad_hits_total",
		map[string]string{"reason": "schema_contract"},
	)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)

	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	events := []model.Event{
		{
			EventID:    "invalid-derived-action",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: strings.Repeat("x", 4097),
			URL:        "https://example.test/invalid",
			EventTime:  eventTime,
		},
		{
			EventID:    "valid-after-invalid",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Valid page",
			URL:        "https://example.test/valid",
			EventTime:  eventTime.Add(15 * time.Second),
		},
	}
	if err := sink.Insert(t.Context(), events); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	linkWrites := recorder.find("INSERT INTO matomo_log_link_visit_action (idlink_va,idsite")
	if len(linkWrites) != 1 {
		t.Fatalf("complete link write count = %d, want 1", len(linkWrites))
	}
	const linkColumnCount = 41
	if len(linkWrites[0].args) != linkColumnCount {
		t.Fatalf("link row count = %d, want 1; args=%d", len(linkWrites[0].args)/linkColumnCount, len(linkWrites[0].args))
	}
	if got := linkWrites[0].args[4].Value; got != int64(0) {
		t.Fatalf("valid hit inherited invalid hit action ref: %v", got)
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime)
	if err != nil {
		t.Fatalf("published visit state: %v", err)
	}
	if state.TotalActions != 1 || state.PageviewPosition != 1 {
		t.Fatalf("invalid hit advanced visit state: %+v", state)
	}
	if got := gatheredCounterValue(t,
		"matomo_receiver_bad_hits_total",
		map[string]string{"reason": "schema_contract"},
	) - badHitsBefore; got != 1 {
		t.Fatalf("isolated bad hit metric delta = %v, want 1", got)
	}
}

func TestMultiTableSinkIsolatesMalformedEcommerceItemsBeforeBatchFreeze(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID:        "malformed-ecommerce-items",
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			ActionName:     "Must be wholly isolated",
			URL:            "https://example.test/malformed",
			EcommerceItems: `not-json`,
			EventTime:      eventTime,
		},
		{
			EventID:    "valid-after-malformed-ecommerce-items",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Valid page",
			URL:        "https://example.test/valid",
			EventTime:  eventTime.Add(15 * time.Second),
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	reporter, ok := prepared.(ingest.RetainedHitReporter)
	if !ok || reporter.RetainedHitCount() != 1 {
		t.Fatalf("retained hit count = %v, want only the valid hit", reporter)
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("Write: %v", err)
	}

	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime)
	if err != nil {
		t.Fatalf("published visit state: %v", err)
	}
	if state.TotalActions != 1 || state.PageviewPosition != 1 {
		t.Fatalf("malformed hit advanced visit state: %+v", state)
	}
}

func TestMultiTableSinkIsolatesOversizedEcommerceItemActionBeforeBatchFreeze(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID:        "oversized-ecommerce-sku",
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			URL:            "https://example.test/oversized-item",
			EcommerceItems: `[["` + strings.Repeat("x", actionNameMaxBytes+1) + `","Product",[],1,1]]`,
			EventTime:      eventTime,
		},
		{
			EventID:    "valid-after-oversized-ecommerce-item",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Valid page",
			URL:        "https://example.test/valid",
			EventTime:  eventTime.Add(15 * time.Second),
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	reporter, ok := prepared.(ingest.RetainedHitReporter)
	if !ok {
		t.Fatalf("prepared batch does not report retained hits: %T", prepared)
	}
	if got := reporter.RetainedHitCount(); got != 1 {
		t.Fatalf("retained hit count = %d, want only the valid hit", got)
	}
}

func TestMultiTableSinkIsolatesNonFiniteEcommerceItemPriceBeforeBatchFreeze(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID:        "non-finite-ecommerce-price",
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			URL:            "https://example.test/non-finite-item",
			EcommerceItems: `[["SKU","Product",[],"NaN",1]]`,
			EventTime:      eventTime,
		},
		{
			EventID:    "valid-after-non-finite-ecommerce-price",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Valid page",
			URL:        "https://example.test/valid",
			EventTime:  eventTime.Add(15 * time.Second),
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	reporter, ok := prepared.(ingest.RetainedHitReporter)
	if !ok {
		t.Fatalf("prepared batch does not report retained hits: %T", prepared)
	}
	if got := reporter.RetainedHitCount(); got != 1 {
		t.Fatalf("retained hit count = %d, want only the valid hit", got)
	}
}

func TestMultiTableSinkIsolatesRevenueOutsideStarRocksFloatBeforeAdvancingVisit(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)
	sink.SetGoalProvider(staticGoalProvider{
		1: {{IDGoal: 7, IDSite: 1, MatchType: "manually"}},
	})

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	goalID := 7
	revenue := 1e100
	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID:   "starrocks-float-overflow",
			SiteID:    1,
			VisitorID: "1111111111111111",
			EventType: "pageview",
			GoalID:    &goalID,
			Revenue:   &revenue,
			EventTime: eventTime,
		},
		{
			EventID:    "valid-after-starrocks-float-overflow",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Valid page",
			URL:        "https://example.test/valid",
			EventTime:  eventTime.Add(15 * time.Second),
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	reporter, ok := prepared.(ingest.RetainedHitReporter)
	if !ok || reporter.RetainedHitCount() != 1 {
		t.Fatalf("retained hit count = %v, want only the valid hit", reporter)
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("Write: %v", err)
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime.Add(15*time.Second))
	if err != nil {
		t.Fatalf("published visit state: %v", err)
	}
	if !state.FirstActionTime.Equal(eventTime.Add(15*time.Second)) || state.TotalActions != 1 {
		t.Fatalf("invalid revenue advanced visit state: %+v", state)
	}
}

func TestMultiTableSinkIsolatesEcommerceItemQuantityOutsideStarRocksIntBeforeBatchFreeze(t *testing.T) {
	prepared := prepareEcommerceValidationBatch(
		t,
		"overflowing-ecommerce-quantity",
		`[["SKU","Product",[],1,2147483648]]`,
	)
	reporter, ok := prepared.(ingest.RetainedHitReporter)
	if !ok {
		t.Fatalf("prepared batch does not report retained hits: %T", prepared)
	}
	if got := reporter.RetainedHitCount(); got != 1 {
		t.Fatalf("retained hit count = %d, want only the valid hit", got)
	}
}

func prepareEcommerceValidationBatch(t *testing.T, eventID, ecommerceItems string) ingest.PreparedBatch {
	t.Helper()
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID:        eventID,
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			URL:            "https://example.test/invalid-ecommerce-item",
			EcommerceItems: ecommerceItems,
			EventTime:      eventTime,
		},
		{
			EventID:    "valid-after-" + eventID,
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Valid page",
			URL:        "https://example.test/valid",
			EventTime:  eventTime.Add(15 * time.Second),
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return prepared
}

func TestAllInvalidBatchIsANoOpEvenWhenRecoveryIsRequired(t *testing.T) {
	sink := &MultiTableSink{recoveryStore: &BatchRecoveryStore{}}
	prepared, err := sink.Prepare(t.Context(), []model.Event{{
		EventID:   "invalid-only",
		SiteID:    1,
		VisitorID: "1111111111111111",
		EventType: "unsupported",
		EventTime: time.Now(),
	}})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	reporter, ok := prepared.(ingest.StorageWriteReporter)
	if !ok || reporter.HasStorageWrites() {
		t.Fatalf("invalid-only prepared batch reports storage writes: type=%T", prepared)
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("invalid-only Write blocked on a recovery record: %v", err)
	}
}

func TestMultiTableSinkReusesSourceBackedActionOnRedisMiss(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	key := cache.ActionFactKey{Name: "example.test/existing", Type: cache.ActionTypeURL}
	actionCache.SetFactSource(&exactActionFactSource{
		expected: []cache.ActionFactKey{key},
		found: map[cache.ActionFactKey]*cache.ActionEntry{
			key: {
				ID:    42,
				Name:  key.Name,
				Type:  key.Type,
				IsNew: false,
			},
		},
	})

	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSink(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)
	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID:   "source-backed-action",
		SiteID:    1,
		VisitorID: "1111111111111111",
		EventType: "pageview",
		URL:       "https://example.test/existing",
		EventTime: eventTime,
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if writes := recorder.find("INSERT INTO matomo_log_action"); len(writes) != 0 {
		t.Fatalf("source-backed action was inserted again: %d writes", len(writes))
	}
	links := recorder.find("INSERT INTO matomo_log_link_visit_action (idlink_va,idsite")
	if len(links) != 1 || len(links[0].args) <= 11 || links[0].args[11].Value != int64(42) {
		t.Fatalf("link did not reuse source-backed action 42: %+v", links)
	}
}

func TestMultiTableSinkCreatesAutomaticURLGoalConversion(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)
	sink.SetGoalProvider(staticGoalProvider{
		1: {{
			IDGoal:        7,
			IDSite:        1,
			MatchType:     "url",
			PatternType:   "contains",
			Pattern:       "/thank-you",
			Revenue:       10,
			AllowMultiple: false,
		}},
	})

	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID:    "automatic-url-goal",
		SiteID:     1,
		VisitorID:  "1111111111111111",
		EventType:  "pageview",
		ActionName: "Thanks",
		URL:        "https://example.test/thank-you",
		EventTime:  eventTime,
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	conversionWrites := recorder.find("INSERT INTO matomo_log_conversion (")
	if len(conversionWrites) != 1 || len(conversionWrites[0].args) < 12 {
		t.Fatalf("automatic conversion writes = %+v, want one", conversionWrites)
	}
	args := conversionWrites[0].args
	if got := args[1].Value; got != int64(7) {
		t.Fatalf("conversion idgoal = %v, want 7", got)
	}
	if got := args[2].Value; got != int64(0) {
		t.Fatalf("conversion buster = %v, want 0", got)
	}
	if got := args[11].Value; got != float64(10) {
		t.Fatalf("conversion revenue = %v, want 10", got)
	}
	if orderWrites := recorder.find("INSERT INTO matomo_log_conversion_unique"); len(orderWrites) != 0 {
		t.Fatalf("ordinary goal wrote order uniqueness rows: %d", len(orderWrites))
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime)
	if err != nil {
		t.Fatalf("published visit state: %v", err)
	}
	if !state.GoalConverted {
		t.Fatalf("published visit did not record goal conversion: %+v", state)
	}
}

func TestMultiTableSinkUsesEventValueAsAutomaticGoalRevenue(t *testing.T) {
	_ = idgen.Initialize(73)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)
	sink.SetGoalProvider(staticGoalProvider{
		1: {{
			IDGoal: 9, IDSite: 1, MatchType: "event_action", PatternType: "exact", Pattern: "purchase",
			Revenue: 10, EventValueAsRevenue: true,
		}},
	})
	eventValue := 42.5
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID: "event-value-goal", SiteID: 1, VisitorID: "1111111111111111",
		EventType: "event", EventCategory: "checkout", EventAction: "purchase",
		EventValue: &eventValue, EventTime: time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC),
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}
	writes := recorder.find("INSERT INTO matomo_log_conversion (")
	if len(writes) != 1 || len(writes[0].args) < 12 {
		t.Fatalf("conversion writes = %+v, want one", writes)
	}
	if got := writes[0].args[11].Value; got != eventValue {
		t.Fatalf("conversion revenue = %v, want event value %v", got, eventValue)
	}
}

func TestMultiTableSinkIsolatesEventValueGoalRevenueOutsideStarRocksFloat(t *testing.T) {
	_ = idgen.Initialize(73)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db}, "matomo_log_visit", "matomo_log_action", "matomo_log_link_visit_action",
		"matomo_log_conversion", "matomo_log_conversion_unique", "matomo_log_conversion_item",
		visitStore, actionCache, nil,
	)
	sink.SetGoalProvider(staticGoalProvider{
		1: {{
			IDGoal: 9, IDSite: 1, MatchType: "event_action", PatternType: "exact", Pattern: "purchase",
			EventValueAsRevenue: true,
		}},
	})
	eventTime := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	overflow := 1e100
	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID: "overflowing-event-value-goal", SiteID: 1, VisitorID: "1111111111111111",
			EventType: "event", EventCategory: "checkout", EventAction: "purchase",
			EventValue: &overflow, EventTime: eventTime,
		},
		{
			EventID: "valid-after-overflowing-event-value-goal", SiteID: 1, VisitorID: "1111111111111111",
			EventType: "pageview", ActionName: "Valid", URL: "https://example.test/valid",
			EventTime: eventTime.Add(time.Second),
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	reporter, ok := prepared.(ingest.RetainedHitReporter)
	if !ok || reporter.RetainedHitCount() != 1 {
		t.Fatalf("retained hit count = %v, want only the valid hit", reporter)
	}
}

func TestMultiTableSinkHonorsGoalAllowMultipleWithinBatch(t *testing.T) {
	for _, test := range []struct {
		name             string
		allowMultiple    bool
		wantConversions  int
		wantConvertedNum int
	}{
		{name: "single conversion", allowMultiple: false, wantConversions: 1, wantConvertedNum: 1},
		{name: "multiple conversions", allowMultiple: true, wantConversions: 2, wantConvertedNum: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			_ = idgen.Initialize(73)

			mr := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })
			visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
			actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
			recorder := &execRecorder{}
			db := sql.OpenDB(recConnector{rec: recorder})
			t.Cleanup(func() { _ = db.Close() })
			sink := NewMultiTableSinkWithConversions(
				&Client{db: db},
				"matomo_log_visit",
				"matomo_log_action",
				"matomo_log_link_visit_action",
				"matomo_log_conversion",
				"matomo_log_conversion_unique",
				"matomo_log_conversion_item",
				visitStore,
				actionCache,
				nil,
			)
			sink.SetGoalProvider(staticGoalProvider{
				1: {{
					IDGoal:        7,
					IDSite:        1,
					MatchType:     "url",
					PatternType:   "contains",
					Pattern:       "/goal",
					AllowMultiple: test.allowMultiple,
				}},
			})

			eventTime := time.Date(2026, 8, 27, 8, 5, 0, 0, time.UTC)
			events := []model.Event{
				{
					EventID:   "goal-hit-one",
					SiteID:    1,
					VisitorID: "1111111111111111",
					EventType: "pageview",
					URL:       "https://example.test/goal/one",
					EventTime: eventTime,
				},
				{
					EventID:   "goal-hit-two",
					SiteID:    1,
					VisitorID: "1111111111111111",
					EventType: "pageview",
					URL:       "https://example.test/goal/two",
					EventTime: eventTime.Add(time.Second),
				},
			}
			if err := sink.Insert(t.Context(), events); err != nil {
				t.Fatalf("Insert: %v", err)
			}

			writes := recorder.find("INSERT INTO matomo_log_conversion (")
			if len(writes) != 1 {
				t.Fatalf("conversion write statements = %d, want 1", len(writes))
			}
			const conversionRowWidth = 39
			if got := len(writes[0].args) / conversionRowWidth; got != test.wantConversions {
				t.Fatalf("conversion rows = %d, want %d", got, test.wantConversions)
			}
			firstBuster, _ := writes[0].args[2].Value.(int64)
			if !test.allowMultiple && firstBuster != 0 {
				t.Fatalf("single-conversion buster = %d, want 0", firstBuster)
			}
			if test.allowMultiple {
				secondBuster, _ := writes[0].args[conversionRowWidth+2].Value.(int64)
				if firstBuster <= 0 || secondBuster <= 0 || firstBuster == secondBuster {
					t.Fatalf("multiple-conversion busters = %d, %d; want distinct positive values", firstBuster, secondBuster)
				}
			}
			state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime)
			if err != nil {
				t.Fatalf("published visit state: %v", err)
			}
			if got := state.ConvertedGoals[7]; got != test.wantConvertedNum {
				t.Fatalf("published converted goal count = %d, want %d", got, test.wantConvertedNum)
			}
		})
	}
}

func TestMultiTableSinkManualGoalDoesNotCreateActionOrLink(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)
	sink.SetGoalProvider(staticGoalProvider{
		1: {{IDGoal: 7, IDSite: 1, MatchType: "manually"}},
	})
	goalID := 7
	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID:    "manual-goal",
		SiteID:     1,
		VisitorID:  "1111111111111111",
		EventType:  "pageview",
		ActionName: "Must not become an action",
		URL:        "https://example.test/manual-goal",
		GoalID:     &goalID,
		EventTime:  eventTime,
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if writes := recorder.find("INSERT INTO matomo_log_conversion ("); len(writes) != 1 {
		t.Fatalf("manual conversion write count = %d, want 1", len(writes))
	}
	if writes := recorder.find("INSERT INTO matomo_log_action"); len(writes) != 0 {
		t.Fatalf("manual goal created action rows: %d", len(writes))
	}
	if writes := recorder.find("INSERT INTO matomo_log_link_visit_action"); len(writes) != 0 {
		t.Fatalf("manual goal created link rows: %d", len(writes))
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime)
	if err != nil {
		t.Fatalf("published manual-goal visit state: %v", err)
	}
	if state.TotalActions != 0 || state.TotalInteractions != 0 || state.PageviewPosition != 0 {
		t.Fatalf("manual-only visit counted an action: %+v", state)
	}
}

func TestMultiTableSinkIsolatesUnknownExplicitGoalBeforeAdvancingVisit(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)
	sink.SetGoalProvider(staticGoalProvider{
		1: {{IDGoal: 7, IDSite: 1, MatchType: "manually"}},
	})
	unknownGoalID := 999
	eventTime := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID:   "unknown-explicit-goal",
			SiteID:    1,
			VisitorID: "1111111111111111",
			EventType: "pageview",
			URL:       "https://example.test/unknown-goal",
			GoalID:    &unknownGoalID,
			EventTime: eventTime,
		},
		{
			EventID:    "valid-after-unknown-goal",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Valid page",
			URL:        "https://example.test/valid",
			EventTime:  eventTime.Add(15 * time.Second),
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	reporter, ok := prepared.(ingest.RetainedHitReporter)
	if !ok {
		t.Fatalf("prepared batch does not report retained hits: %T", prepared)
	}
	if reporter.RetainedHitCount() != 1 {
		t.Fatalf("unknown goal was retained: %T count=%d", prepared, reporter.RetainedHitCount())
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if writes := recorder.find("INSERT INTO matomo_log_conversion ("); len(writes) != 0 {
		t.Fatalf("unknown goal fabricated conversions: %d", len(writes))
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime)
	if err != nil {
		t.Fatalf("published valid visit: %v", err)
	}
	if state.TotalActions != 1 || len(state.ConvertedGoals) != 0 {
		t.Fatalf("unknown goal advanced visit state: %+v", state)
	}
}

func TestMultiTableSinkConversionOnlyHitsPreserveExistingActionState(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)
	sink.SetGoalProvider(staticGoalProvider{
		1: {{IDGoal: 7, IDSite: 1, MatchType: "manually", AllowMultiple: true}},
	})

	goalID := 7
	orderGoalID := 0
	eventTime := time.Date(2026, 8, 27, 8, 0, 0, 0, time.UTC)
	events := []model.Event{
		{
			EventID: "page", SiteID: 1, VisitorID: "1111111111111111",
			EventType: "pageview", URL: "https://example.test/start", ActionName: "Start",
			EventTime: eventTime,
		},
		{
			EventID: "manual", SiteID: 1, VisitorID: "1111111111111111",
			EventType: "pageview", URL: "https://example.test/manual", ActionName: "Manual",
			GoalID: &goalID, EventTime: eventTime.Add(time.Second),
		},
		{
			EventID: "order", SiteID: 1, VisitorID: "1111111111111111",
			EventType: "pageview", URL: "https://example.test/order", ActionName: "Order",
			GoalID: &orderGoalID, EcommerceID: "ORDER-ONE",
			EcommerceItems: `[["SKU-ONE","Product one",["Category one"],10,1]]`,
			EventTime:      eventTime.Add(2 * time.Second),
		},
	}
	prepared, err := sink.Prepare(t.Context(), events)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	frozen, ok := prepared.(*preparedMultiTableBatch)
	if !ok {
		t.Fatalf("prepared type = %T, want *preparedMultiTableBatch", prepared)
	}
	if len(frozen.linkRows) != 1 {
		t.Fatalf("conversion-only hits froze %d link rows, want only the page row", len(frozen.linkRows))
	}
	var order *ConversionRow
	for index := range frozen.conversionRows {
		if frozen.conversionRows[index].IDGoal == GoalIDOrder {
			order = &frozen.conversionRows[index]
			break
		}
	}
	if order == nil {
		t.Fatal("prepared batch has no ecommerce order")
	}
	if order.IDActionURL != nil || order.IDLinkVA != nil {
		t.Fatalf("ecommerce order retained action references: %+v", *order)
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if writes := recorder.find("INSERT INTO matomo_log_link_visit_action"); len(writes) != 1 {
		t.Fatalf("conversion-only hits created link rows: write statements=%d, want 1 page write", len(writes))
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime)
	if err != nil {
		t.Fatalf("published mixed visit state: %v", err)
	}
	if state.TotalActions != 1 || state.TotalInteractions != 1 || state.PageviewPosition != 1 {
		t.Fatalf("conversion-only hits advanced action counters: %+v", state)
	}
	if state.LastActionURLRef == nil || state.LastActionNameRef == nil || state.LastIDLinkVA == nil {
		t.Fatalf("conversion-only hits cleared the last real action: %+v", state)
	}
}

func TestMultiTableSinkCreatesCartUpdateWithQuantityTotal(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	goalID := 0
	eventTime := time.Date(2026, 8, 27, 8, 0, 0, 0, time.UTC)
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID:        "cart-update",
		SiteID:         1,
		VisitorID:      "1111111111111111",
		EventType:      "pageview",
		URL:            "https://example.test/cart",
		GoalID:         &goalID,
		EcommerceItems: `[["SKU-1","First",["A"],10,2],["SKU-2","Second",["B"],3,3]]`,
		EventTime:      eventTime,
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	conversionWrites := recorder.find("INSERT INTO matomo_log_conversion (")
	if len(conversionWrites) != 1 {
		t.Fatalf("cart conversion write count = %d, want 1", len(conversionWrites))
	}
	conversionArgs := conversionWrites[0].args
	if got := conversionArgs[1].Value; got != int64(GoalIDCart) {
		t.Fatalf("cart idgoal = %v, want %d", got, GoalIDCart)
	}
	if got := conversionArgs[2].Value; got != int64(0) {
		t.Fatalf("cart buster = %v, want 0", got)
	}
	if got := conversionArgs[9].Value; got != int64(5) {
		t.Fatalf("cart items = %v, want quantity total 5", got)
	}
	if writes := recorder.find("INSERT INTO matomo_log_conversion_unique"); len(writes) != 0 {
		t.Fatalf("cart wrote order uniqueness rows: %d", len(writes))
	}
	itemWrites := recorder.find("INSERT INTO matomo_log_conversion_item")
	if len(itemWrites) != 1 {
		t.Fatalf("cart item write count = %d, want 1", len(itemWrites))
	}
	const itemRowWidth = 15
	if len(itemWrites[0].args) != 2*itemRowWidth {
		t.Fatalf("cart item args = %d, want two complete rows", len(itemWrites[0].args))
	}
	for row := 0; row < 2; row++ {
		if got := itemWrites[0].args[row*itemRowWidth+4].Value; got != "0" {
			t.Fatalf("cart item %d idorder = %v, want 0", row, got)
		}
	}
	if writes := recorder.find("INSERT INTO matomo_log_link_visit_action"); len(writes) != 0 {
		t.Fatalf("cart-only hit created link rows: %d", len(writes))
	}
	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", eventTime)
	if err != nil {
		t.Fatalf("published cart-only visit state: %v", err)
	}
	if state.TotalActions != 0 || state.TotalInteractions != 0 || state.PageviewPosition != 0 {
		t.Fatalf("cart-only visit counted an action: %+v", state)
	}
}

func TestMultiTableSinkTreatsPHPEmptyZeroOrderIDAsCart(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	goalID := 0
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID:        "php-empty-zero-order",
		SiteID:         1,
		VisitorID:      "1111111111111111",
		EventType:      "pageview",
		URL:            "https://example.test/cart-zero",
		GoalID:         &goalID,
		EcommerceID:    "0",
		EcommerceItems: `[["SKU-ZERO","Zero cart",["Cart"],5,1]]`,
		EventTime:      time.Date(2026, 8, 27, 8, 2, 0, 0, time.UTC),
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	conversions := recorder.find("INSERT INTO matomo_log_conversion (")
	if len(conversions) != 1 {
		t.Fatalf("conversion write count = %d, want one cart", len(conversions))
	}
	if got := conversions[0].args[1].Value; got != int64(GoalIDCart) {
		t.Fatalf("ec_id=0 idgoal = %v, want cart %d", got, GoalIDCart)
	}
	if got := conversions[0].args[8].Value; got != "" {
		t.Fatalf("ec_id=0 conversion idorder = %v, want empty cart order", got)
	}
	if writes := recorder.find("INSERT INTO matomo_log_conversion_unique"); len(writes) != 0 {
		t.Fatalf("ec_id=0 wrote order uniqueness rows: %d", len(writes))
	}
}

func TestMultiTableSinkUsesPHPOrderBuster(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	goalID := 0
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID:        "order-buster",
		SiteID:         1,
		VisitorID:      "1111111111111111",
		EventType:      "pageview",
		URL:            "https://example.test/order",
		GoalID:         &goalID,
		EcommerceID:    "ORDER-123",
		EcommerceItems: `[["SKU-1","First",["A"],10,1]]`,
		EventTime:      time.Date(2026, 8, 27, 8, 1, 0, 0, time.UTC),
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	const wantBuster int64 = 2769165726
	conversionWrites := recorder.find("INSERT INTO matomo_log_conversion (")
	if len(conversionWrites) != 1 {
		t.Fatalf("order conversion write count = %d, want 1", len(conversionWrites))
	}
	if got := conversionWrites[0].args[2].Value; got != wantBuster {
		t.Fatalf("order buster = %v, want PHP hash %d", got, wantBuster)
	}
	uniqueWrites := recorder.find("INSERT INTO matomo_log_conversion_unique")
	if len(uniqueWrites) != 1 {
		t.Fatalf("order uniqueness write count = %d, want 1", len(uniqueWrites))
	}
	if got := uniqueWrites[0].args[4].Value; got != wantBuster {
		t.Fatalf("order uniqueness buster = %v, want PHP hash %d", got, wantBuster)
	}
}

func TestMultiTableSinkMarksRemovedCartItemDeleted(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	goalID := 0
	firstTime := time.Date(2026, 8, 27, 8, 2, 0, 0, time.UTC)
	events := []model.Event{
		{
			EventID:        "cart-with-two-items",
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			GoalID:         &goalID,
			EcommerceItems: `[["SKU-1","First",[],10,1],["SKU-2","Second",[],3,1]]`,
			EventTime:      firstTime,
		},
		{
			EventID:        "cart-removes-second",
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			GoalID:         &goalID,
			EcommerceItems: `[["SKU-1","First",[],10,1]]`,
			EventTime:      firstTime.Add(time.Second),
		},
	}
	if err := sink.Insert(t.Context(), events); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	var removedSKUID int64
	for _, write := range recorder.find("INSERT INTO matomo_log_action") {
		const actionRowWidth = 5
		for offset := 0; offset < len(write.args); offset += actionRowWidth {
			if write.args[offset+1].Value == "SKU-2" {
				removedSKUID, _ = write.args[offset].Value.(int64)
			}
		}
	}
	if removedSKUID == 0 {
		t.Fatal("SKU-2 action row not found")
	}

	foundDeleted := false
	for _, write := range recorder.find("INSERT INTO matomo_log_conversion_item") {
		const itemRowWidth = 15
		for offset := 0; offset < len(write.args); offset += itemRowWidth {
			if write.args[offset+5].Value == removedSKUID && write.args[offset+14].Value == int64(1) {
				foundDeleted = true
			}
		}
	}
	if !foundDeleted {
		t.Fatal("removed SKU-2 did not produce a deleted=1 cart item row")
	}
}

func TestMultiTableSinkMigratesCartPrimaryKeysToOrder(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	goalID := 0
	firstTime := time.Date(2026, 8, 27, 8, 3, 0, 0, time.UTC)
	events := []model.Event{
		{
			EventID:        "cart-before-order",
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			GoalID:         &goalID,
			EcommerceItems: `[["SKU-1","First",[],10,1]]`,
			EventTime:      firstTime,
		},
		{
			EventID:        "order-after-cart",
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			GoalID:         &goalID,
			EcommerceID:    "ORDER-1",
			EcommerceItems: `[["SKU-1","First",[],10,1]]`,
			EventTime:      firstTime.Add(time.Second),
		},
	}
	preparedBatch, err := sink.Prepare(t.Context(), events)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	prepared, ok := preparedBatch.(*preparedMultiTableBatch)
	if !ok {
		t.Fatalf("prepared batch type = %T", preparedBatch)
	}
	var cartDelete *ConversionRow
	for index := range prepared.conversionRows {
		row := &prepared.conversionRows[index]
		if row.Mutation == mutationDelete && row.IDGoal == GoalIDCart {
			cartDelete = row
			break
		}
	}
	if cartDelete == nil {
		t.Fatal("prepared batch did not contain the cart conversion delete")
	}
	if cartDelete.IDSite != 1 || cartDelete.IDVisitor != "1111111111111111" ||
		cartDelete.ServerTime.IsZero() || cartDelete.VisitorCountVisits <= 0 {
		t.Fatalf("cart delete lacks full non-nullable Stream Load fields: %+v", *cartDelete)
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if writes := recorder.find("DELETE FROM matomo_log_conversion WHERE"); len(writes) != 1 {
		t.Fatalf("cart conversion delete count = %d, want 1", len(writes))
	}
	if writes := recorder.find("DELETE FROM matomo_log_conversion_item WHERE"); len(writes) != 1 {
		t.Fatalf("cart item delete count = %d, want 1", len(writes))
	}

	itemWrites := recorder.find("INSERT INTO matomo_log_conversion_item")
	foundOrderItem := false
	for _, write := range itemWrites {
		const itemRowWidth = 15
		for offset := 0; offset < len(write.args); offset += itemRowWidth {
			if write.args[offset+4].Value == "ORDER-1" {
				foundOrderItem = true
			}
		}
	}
	if !foundOrderItem {
		t.Fatal("cart item was not upserted under the order primary key")
	}

	state, err := visitStore.Get(t.Context(), 1, "1111111111111111", firstTime)
	if err != nil {
		t.Fatalf("published visit state: %v", err)
	}
	if state.EcommerceCart != nil {
		t.Fatalf("published cart state survived order migration: %+v", state.EcommerceCart)
	}
	if state.GoalBuyer != 1 {
		t.Fatalf("published visit buyer flag = %d, want 1", state.GoalBuyer)
	}
}

func TestMultiTableSinkLoadsMissingCartStateFromDurableFacts(t *testing.T) {
	_ = idgen.Initialize(73)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	recorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: recorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)

	const visitID int64 = 987654
	const previousSKUID int64 = 777
	visitorID := "1111111111111111"
	firstTime := time.Date(2026, 8, 27, 8, 3, 0, 0, time.UTC)
	if err := visitStore.Save(t.Context(), &cache.VisitState{
		IDVisit:            visitID,
		SiteID:             1,
		VisitorID:          visitorID,
		FirstActionTime:    firstTime,
		LastActionTime:     firstTime,
		TotalActions:       1,
		VisitorCountVisits: 1,
		InitialFieldsSet:   true,
	}); err != nil {
		t.Fatalf("seed visit without cart cache: %v", err)
	}
	source := &staticEcommerceCartFactSource{
		wantKeys: []EcommerceCartFactKey{{SiteID: 1, VisitorID: visitorID}},
		facts: map[int64]*cache.EcommerceCartState{
			visitID: {Items: map[int64]cache.EcommerceCartItemState{
				previousSKUID: {
					IDActionSKU:        previousSKUID,
					IDActionName:       778,
					IDActionCategories: [5]int64{779},
					Price:              8,
					Quantity:           2,
				},
			}},
		},
	}
	sink.SetEcommerceCartFactSource(source)

	goalID := 0
	if err := sink.Insert(t.Context(), []model.Event{{
		EventID:        "order-recovers-durable-cart",
		SiteID:         1,
		VisitorID:      visitorID,
		EventType:      "pageview",
		GoalID:         &goalID,
		EcommerceID:    "ORDER-FROM-DURABLE-CART",
		EcommerceItems: `[]`,
		EventTime:      firstTime.Add(time.Second),
	}}); err != nil {
		t.Fatalf("Insert: %v", err)
	}

	if source.calls != 1 {
		t.Fatalf("cart fact source calls = %d, want 1", source.calls)
	}
	conversionDeletes := recorder.find("DELETE FROM matomo_log_conversion WHERE")
	if len(conversionDeletes) != 1 || len(conversionDeletes[0].args) < 3 || conversionDeletes[0].args[0].Value != visitID {
		t.Fatalf("durable cart conversion was not deleted: %+v", conversionDeletes)
	}
	itemDeletes := recorder.find("DELETE FROM matomo_log_conversion_item WHERE")
	if len(itemDeletes) != 1 || len(itemDeletes[0].args) < 3 || itemDeletes[0].args[2].Value != previousSKUID {
		t.Fatalf("durable cart item was not migrated: %+v", itemDeletes)
	}
}
