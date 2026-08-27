package starrocks

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/beneo/matomo-receiver/internal/model"
)

var errDirectVisitRead = errors.New("direct visit/profile Redis read")

type rejectDirectVisitReadsHook struct {
	mu        sync.Mutex
	pipelines [][]string
}

func (h *rejectDirectVisitReadsHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h *rejectDirectVisitReadsHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "get" || cmd.Name() == "hgetall" {
			return errDirectVisitRead
		}
		return next(ctx, cmd)
	}
}

func (h *rejectDirectVisitReadsHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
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

func (h *rejectDirectVisitReadsHook) sawVisitProfilePipeline() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, pipeline := range h.pipelines {
		hasVisit := false
		hasProfile := false
		for _, command := range pipeline {
			hasVisit = hasVisit || command == "get"
			hasProfile = hasProfile || command == "hgetall"
		}
		if hasVisit && hasProfile {
			return true
		}
	}
	return false
}

func TestPreparePrefetchesVisitAndProfileReadsBeforeOrderedTranslation(t *testing.T) {
	_ = idgen.Initialize(73)
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	if err := rdb.Ping(t.Context()).Err(); err != nil {
		t.Fatalf("warm Redis connection: %v", err)
	}
	hook := &rejectDirectVisitReadsHook{}
	rdb.AddHook(hook)

	profileStore := cache.NewVisitorProfileStoreWithClient(rdb)
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, profileStore)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	sink := NewMultiTableSink(
		&Client{},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		visitStore,
		actionCache,
	)

	_, err := sink.Prepare(t.Context(), []model.Event{{
		EventID:    "prefetched-visit",
		SiteID:     1,
		VisitorID:  "aaaaaaaaaaaaaaaa",
		EventType:  "pageview",
		ActionName: "Prefetched visit",
		URL:        "https://example.test/prefetched",
		EventTime:  time.Date(2026, 8, 27, 12, 0, 0, 0, time.UTC),
	}})
	if err != nil {
		t.Fatalf("Prepare used a direct visit/profile read: %v", err)
	}
	if !hook.sawVisitProfilePipeline() {
		t.Fatal("Prepare did not issue one combined visit/profile prefetch pipeline")
	}
}
