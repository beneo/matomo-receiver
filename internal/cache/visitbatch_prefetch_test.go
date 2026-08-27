package cache

import (
	"context"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type redisCallCounter struct {
	mu        sync.Mutex
	commands  []string
	pipelines [][]string
}

func (h *redisCallCounter) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h *redisCallCounter) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.mu.Lock()
		h.commands = append(h.commands, cmd.Name())
		h.mu.Unlock()
		return next(ctx, cmd)
	}
}

func (h *redisCallCounter) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		names := make([]string, 0, len(cmds))
		for _, cmd := range cmds {
			names = append(names, cmd.Name())
		}
		h.mu.Lock()
		h.pipelines = append(h.pipelines, names)
		h.mu.Unlock()
		return next(ctx, cmds)
	}
}

func (h *redisCallCounter) snapshot() ([]string, [][]string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	commands := append([]string(nil), h.commands...)
	pipelines := make([][]string, len(h.pipelines))
	for i := range h.pipelines {
		pipelines[i] = append([]string(nil), h.pipelines[i]...)
	}
	return commands, pipelines
}

func TestVisitBatchPrefetchesVisitAndProfileCandidatesInOneRedisRoundTrip(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	profileStore := NewVisitorProfileStoreWithClient(rdb)
	visitStore := NewVisitStateStoreWithClient(rdb, 30*time.Minute, profileStore)
	eventTime := time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC)
	existing := VisitState{
		IDVisit:         101,
		SiteID:          1,
		VisitorID:       "existing-visitor",
		FirstActionTime: eventTime.Add(-time.Minute),
		LastActionTime:  eventTime.Add(-time.Minute),
	}
	existingJSON, err := json.Marshal(existing)
	if err != nil {
		t.Fatalf("marshal existing visit: %v", err)
	}
	if err := rdb.Set(t.Context(), visitKey(1, existing.VisitorID, eventTime), existingJSON, time.Hour).Err(); err != nil {
		t.Fatalf("seed existing visit: %v", err)
	}
	for visitorID, totalVisits := range map[string]int{
		existing.VisitorID: 4,
		"new-visitor":      2,
	} {
		if err := rdb.HSet(t.Context(), profileStore.visitorProfileKey(1, visitorID), map[string]any{
			fieldFirstVisitTime: eventTime.Add(-24 * time.Hour).Unix(),
			fieldLastVisitTime:  eventTime.Add(-time.Hour).Unix(),
			fieldTotalVisits:    totalVisits,
		}).Err(); err != nil {
			t.Fatalf("seed profile %s: %v", visitorID, err)
		}
	}

	counter := &redisCallCounter{}
	rdb.AddHook(counter)
	batch := visitStore.BeginBatch()
	requests := []VisitRequest{
		{SiteID: 1, VisitorID: existing.VisitorID, EventTime: eventTime},
		{SiteID: 1, VisitorID: "new-visitor", EventTime: eventTime},
		{SiteID: 1, VisitorID: "new-visitor", EventTime: eventTime},
	}
	if err := batch.Prefetch(t.Context(), requests); err != nil {
		t.Fatalf("prefetch visit batch: %v", err)
	}

	loaded, isNew, err := batch.GetOrCreate(t.Context(), 1, existing.VisitorID, "", eventTime, false, false, true)
	if err != nil {
		t.Fatalf("get existing visit: %v", err)
	}
	if isNew || loaded.IDVisit != existing.IDVisit {
		t.Fatalf("existing visit = (%d, new=%t), want (%d, false)", loaded.IDVisit, isNew, existing.IDVisit)
	}
	created, isNew, err := batch.GetOrCreate(t.Context(), 1, "new-visitor", "", eventTime, false, false, true)
	if err != nil {
		t.Fatalf("create prefetched visit: %v", err)
	}
	if !isNew || created.VisitorCountVisits != 3 || created.VisitorReturning != 1 {
		t.Fatalf("new visit = %+v (new=%t), want third returning visit", created, isNew)
	}

	commands, pipelines := counter.snapshot()
	if len(commands) != 0 {
		t.Fatalf("visit translation issued non-pipelined Redis commands: %v", commands)
	}
	if len(pipelines) != 1 {
		t.Fatalf("Redis pipeline round trips = %d, want 1: %v", len(pipelines), pipelines)
	}
	if got, want := len(pipelines[0]), 4; got != want {
		t.Fatalf("prefetch command count = %d, want %d (2 GET + 2 HGETALL): %v", got, want, pipelines[0])
	}
}
