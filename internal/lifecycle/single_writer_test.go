package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/obs"
)

func TestSingleWriterLeaseMetricsFollowOwnership(t *testing.T) {
	obs.InitMetrics()
	acquiredBefore := lifecycleCounterValue(t,
		"matomo_receiver_single_writer_lease_events_total",
		map[string]string{"event": "acquired"},
	)
	releasedBefore := lifecycleCounterValue(t,
		"matomo_receiver_single_writer_lease_events_total",
		map[string]string{"event": "released"},
	)
	renewedBefore := lifecycleCounterValue(t,
		"matomo_receiver_single_writer_lease_events_total",
		map[string]string{"event": "renewed"},
	)

	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	lease, err := NewSingleWriterLease(client, "receiver:observed-lease", "observed-instance", time.Second)
	if err != nil {
		t.Fatalf("NewSingleWriterLease: %v", err)
	}
	acquired, err := lease.Acquire(t.Context())
	if err != nil || !acquired {
		t.Fatalf("Acquire = %v, %v", acquired, err)
	}
	if got := lifecycleGaugeValue(t, "matomo_receiver_single_writer_lease_held"); got != 1 {
		t.Fatalf("lease held gauge after acquire = %v, want 1", got)
	}
	if renewed, err := lease.Renew(t.Context()); err != nil || !renewed {
		t.Fatalf("Renew = %v, %v", renewed, err)
	}
	if err := lease.Release(t.Context()); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if got := lifecycleGaugeValue(t, "matomo_receiver_single_writer_lease_held"); got != 0 {
		t.Fatalf("lease held gauge after release = %v, want 0", got)
	}
	if got := lifecycleCounterValue(t,
		"matomo_receiver_single_writer_lease_events_total",
		map[string]string{"event": "acquired"},
	) - acquiredBefore; got != 1 {
		t.Fatalf("acquired event delta = %v, want 1", got)
	}
	if got := lifecycleCounterValue(t,
		"matomo_receiver_single_writer_lease_events_total",
		map[string]string{"event": "released"},
	) - releasedBefore; got != 1 {
		t.Fatalf("released event delta = %v, want 1", got)
	}
	if got := lifecycleCounterValue(t,
		"matomo_receiver_single_writer_lease_events_total",
		map[string]string{"event": "renewed"},
	) - renewedBefore; got != 1 {
		t.Fatalf("renewed event delta = %v, want 1", got)
	}
}

func TestSingleWriterLeaseAllowsOneOwnerAndProtectsNewOwnerFromLateRelease(t *testing.T) {
	mr := miniredis.RunT(t)
	clientA := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	clientB := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = clientA.Close() })
	t.Cleanup(func() { _ = clientB.Close() })

	leaseA, err := NewSingleWriterLease(clientA, "receiver:lease", "instance-a", time.Second)
	if err != nil {
		t.Fatalf("lease A: %v", err)
	}
	leaseB, err := NewSingleWriterLease(clientB, "receiver:lease", "instance-b", time.Second)
	if err != nil {
		t.Fatalf("lease B: %v", err)
	}

	acquired, err := leaseA.Acquire(t.Context())
	if err != nil || !acquired {
		t.Fatalf("A Acquire = %v, %v; want true, nil", acquired, err)
	}
	acquired, err = leaseB.Acquire(t.Context())
	if err != nil || acquired {
		t.Fatalf("B Acquire while A holds = %v, %v; want false, nil", acquired, err)
	}
	renewed, err := leaseA.Renew(t.Context())
	if err != nil || !renewed {
		t.Fatalf("A Renew = %v, %v; want true, nil", renewed, err)
	}

	if err := clientA.Set(t.Context(), "receiver:lease", "replacement-owner", time.Second).Err(); err != nil {
		t.Fatalf("replace owner: %v", err)
	}
	renewed, err = leaseA.Renew(t.Context())
	if err != nil || renewed || leaseA.Held() {
		t.Fatalf("A Renew after replacement = %v, %v held=%v; want false, nil, false", renewed, err, leaseA.Held())
	}

	if err := clientA.Del(t.Context(), "receiver:lease").Err(); err != nil {
		t.Fatalf("remove replacement: %v", err)
	}
	acquired, err = leaseB.Acquire(t.Context())
	if err != nil || !acquired {
		t.Fatalf("B Acquire after release = %v, %v; want true, nil", acquired, err)
	}
	if err := leaseA.Release(t.Context()); err != nil {
		t.Fatalf("late A Release: %v", err)
	}
	owner, err := clientB.Get(t.Context(), "receiver:lease").Result()
	if err != nil || owner != leaseB.OwnerToken() {
		t.Fatalf("owner after late A release = %q, %v; want B", owner, err)
	}
	if err := leaseB.Release(t.Context()); err != nil {
		t.Fatalf("B Release: %v", err)
	}
	if _, err := clientB.Get(t.Context(), "receiver:lease").Result(); !errors.Is(err, redis.Nil) {
		t.Fatalf("lease key remains after B release: %v", err)
	}
}

func TestSingleWriterLeaseMaintenanceReportsOwnershipLoss(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	lease, err := NewSingleWriterLease(client, "receiver:lease", "instance-a", 30*time.Millisecond)
	if err != nil {
		t.Fatalf("lease: %v", err)
	}
	acquired, err := lease.Acquire(t.Context())
	if err != nil || !acquired {
		t.Fatalf("Acquire = %v, %v", acquired, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lost := lease.Maintain(ctx)
	if err := client.Set(t.Context(), "receiver:lease", "replacement-owner", time.Second).Err(); err != nil {
		t.Fatalf("replace owner: %v", err)
	}
	select {
	case err := <-lost:
		if !errors.Is(err, ErrLeaseLost) || lease.Held() {
			t.Fatalf("maintenance error=%v held=%v, want ErrLeaseLost and false", err, lease.Held())
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("lease maintenance did not report ownership loss")
	}
}
