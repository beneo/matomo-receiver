package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/test/assert"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/lifecycle"
)

func TestOnlyLeaseHolderIsReadyAndAcceptsTrackingHTTP(t *testing.T) {
	mr := miniredis.RunT(t)
	clientA := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	clientB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = clientA.Close() })
	t.Cleanup(func() { _ = clientB.Close() })
	leaseA, err := lifecycle.NewSingleWriterLease(clientA, "receiver:lease", "instance-a", time.Second)
	if err != nil {
		t.Fatalf("lease A: %v", err)
	}
	leaseB, err := lifecycle.NewSingleWriterLease(clientB, "receiver:lease", "instance-b", time.Second)
	if err != nil {
		t.Fatalf("lease B: %v", err)
	}
	acquiredA, err := leaseA.Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire A: %v", err)
	}
	acquiredB, err := leaseB.Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire B: %v", err)
	}

	stateA := lifecycle.NewReadiness("lease_not_held")
	stateB := lifecycle.NewReadiness("lease_not_held")
	if acquiredA {
		stateA.SetReady()
	}
	if acquiredB {
		stateB.SetReady()
	}
	var acceptedA, acceptedB atomic.Int64
	serverA := lifecycleTestServer(stateA, &acceptedA)
	serverB := lifecycleTestServer(stateB, &acceptedB)

	assert.DeepEqual(t, true, acquiredA)
	assert.DeepEqual(t, false, acquiredB)
	assert.DeepEqual(t, 200, performLifecycleRequest(serverA, "/ready"))
	assert.DeepEqual(t, 503, performLifecycleRequest(serverB, "/ready"))
	assert.DeepEqual(t, 204, performLifecycleRequest(serverA, "/matomo.php"))
	assert.DeepEqual(t, 503, performLifecycleRequest(serverB, "/matomo.php"))
	assert.DeepEqual(t, int64(1), acceptedA.Load())
	assert.DeepEqual(t, int64(0), acceptedB.Load())
	assert.DeepEqual(t, 200, performLifecycleRequest(serverB, "/health"))

	if err := clientA.Set(t.Context(), "receiver:lease", "replacement-owner", time.Second).Err(); err != nil {
		t.Fatalf("replace owner: %v", err)
	}
	renewed, err := leaseA.Renew(t.Context())
	if err != nil {
		t.Fatalf("renew A after replacement: %v", err)
	}
	if !renewed {
		stateA.SetNotReady("lease_lost")
	}
	assert.DeepEqual(t, 503, performLifecycleRequest(serverA, "/ready"))
	assert.DeepEqual(t, 503, performLifecycleRequest(serverA, "/matomo.php"))
	assert.DeepEqual(t, int64(1), acceptedA.Load())
}

func lifecycleTestServer(state *lifecycle.Readiness, accepted *atomic.Int64) *server.Hertz {
	h := server.New()
	switcher := newTrackingSwitch(state)
	switcher.SetTarget(func(_ context.Context, c *app.RequestContext) {
		accepted.Add(1)
		c.SetStatusCode(204)
	})
	h.GET("/health", healthHandler())
	h.GET("/ready", readinessHandler(state))
	h.GET("/matomo.php", switcher.Handle)
	return h
}

func performLifecycleRequest(h *server.Hertz, path string) int {
	return ut.PerformRequest(h.Engine, "GET", path, nil).Result().StatusCode()
}
