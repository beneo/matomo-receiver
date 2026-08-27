package starrocks

import (
	"errors"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/obs"
)

func TestBatchRecoveryStorePendingDistinguishesEmptyAndExistingRecord(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := newTestBatchRecoveryStore(t, rdb, "receiver:recovery")

	pending, err := store.Pending(t.Context())
	if err != nil || pending {
		t.Fatalf("empty Pending() = %v, %v; want false, nil", pending, err)
	}
	if err := rdb.HSet(t.Context(), "receiver:recovery", recoveryFieldBatchID, "batch-1").Err(); err != nil {
		t.Fatalf("seed recovery record: %v", err)
	}
	pending, err = store.Pending(t.Context())
	if err != nil || !pending {
		t.Fatalf("existing Pending() = %v, %v; want true, nil", pending, err)
	}
}

func TestBatchRecoveryPublicationRequiresCurrentLeaseOwner(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	const (
		recoveryKey = "receiver:fenced-recovery"
		leaseKey    = "receiver:fenced-lease"
		ownerA      = "instance-a:token"
		ownerB      = "instance-b:token"
	)
	if err := rdb.Set(t.Context(), leaseKey, ownerA, 0).Err(); err != nil {
		t.Fatalf("seed lease owner A: %v", err)
	}
	storeA, err := NewBatchRecoveryStore(rdb, recoveryKey, leaseKey, ownerA)
	if err != nil {
		t.Fatalf("store A: %v", err)
	}
	record := validRecoveryRecordForTest()
	if err := storeA.save(t.Context(), record); err != nil {
		t.Fatalf("save as owner A: %v", err)
	}

	if err := rdb.Set(t.Context(), leaseKey, ownerB, 0).Err(); err != nil {
		t.Fatalf("replace lease owner: %v", err)
	}
	if err := storeA.save(t.Context(), record); !errors.Is(err, ErrRecoveryFenceLost) {
		t.Fatalf("old owner recovery save = %v, want ErrRecoveryFenceLost", err)
	}
	if err := storeA.markDone(t.Context(), record.BatchID, "action"); !errors.Is(err, ErrRecoveryFenceLost) {
		t.Fatalf("old owner mark done = %v, want ErrRecoveryFenceLost", err)
	}
	if done, err := rdb.HExists(t.Context(), recoveryKey, recoveryDonePrefix+"action").Result(); err != nil || done {
		t.Fatalf("old owner marked a write done: done=%v err=%v", done, err)
	}
	if err := storeA.publishAndDelete(t.Context(), record); !errors.Is(err, ErrRecoveryFenceLost) {
		t.Fatalf("old owner publication = %v, want ErrRecoveryFenceLost", err)
	}
	if exists, err := rdb.Exists(t.Context(), recoveryKey).Result(); err != nil || exists != 1 {
		t.Fatalf("old owner changed recovery record: exists=%d err=%v", exists, err)
	}
	if exists, err := rdb.Exists(t.Context(), record.Publication.Strings[0].Key).Result(); err != nil || exists != 0 {
		t.Fatalf("old owner published business state: exists=%d err=%v", exists, err)
	}

	storeB, err := NewBatchRecoveryStore(rdb, recoveryKey, leaseKey, ownerB)
	if err != nil {
		t.Fatalf("store B: %v", err)
	}
	if err := storeB.publishAndDelete(t.Context(), record); err != nil {
		t.Fatalf("current owner publication: %v", err)
	}
	if exists, err := rdb.Exists(t.Context(), recoveryKey).Result(); err != nil || exists != 0 {
		t.Fatalf("current owner left recovery record: exists=%d err=%v", exists, err)
	}
}

func TestBatchRecoveryMetricsFollowTheDurableRecordLifecycle(t *testing.T) {
	obs.InitMetrics()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := newTestBatchRecoveryStore(t, rdb, "receiver:observed-recovery")
	record := validRecoveryRecordForTest()

	operations := []string{"save", "load", "mark_done", "publish"}
	before := make(map[string]float64, len(operations))
	for _, operation := range operations {
		before[operation] = gatheredCounterValue(t,
			"matomo_receiver_recovery_operations_total",
			map[string]string{"operation": operation, "result": "success"},
		)
	}

	if err := store.save(t.Context(), record); err != nil {
		t.Fatalf("save: %v", err)
	}
	if got := recoveryGaugeValue(t, "matomo_receiver_recovery_record_present"); got != 1 {
		t.Fatalf("recovery present after save = %v, want 1", got)
	}
	if got := recoveryGaugeValue(t, "matomo_receiver_recovery_record_hits"); got != float64(record.HitCount) {
		t.Fatalf("recovery hits = %v, want %d", got, record.HitCount)
	}
	if raw := recoveryGaugeValue(t, "matomo_receiver_recovery_record_raw_bytes"); raw <= 0 {
		t.Fatalf("recovery raw bytes = %v, want positive", raw)
	}
	if stored := recoveryGaugeValue(t, "matomo_receiver_recovery_record_stored_bytes"); stored <= 0 {
		t.Fatalf("recovery stored bytes = %v, want positive", stored)
	}

	loaded, _, found, err := store.load(t.Context())
	if err != nil || !found || loaded.BatchID != record.BatchID {
		t.Fatalf("load found=%v record=%+v err=%v", found, loaded, err)
	}
	if err := store.markDone(t.Context(), record.BatchID, "action"); err != nil {
		t.Fatalf("markDone: %v", err)
	}
	if err := store.publishAndDelete(t.Context(), record); err != nil {
		t.Fatalf("publishAndDelete: %v", err)
	}
	if got := recoveryGaugeValue(t, "matomo_receiver_recovery_record_present"); got != 0 {
		t.Fatalf("recovery present after publication = %v, want 0", got)
	}

	for _, operation := range operations {
		got := gatheredCounterValue(t,
			"matomo_receiver_recovery_operations_total",
			map[string]string{"operation": operation, "result": "success"},
		) - before[operation]
		if got != 1 {
			t.Fatalf("%s success operation delta = %v, want 1", operation, got)
		}
	}
}

func recoveryGaugeValue(t *testing.T, name string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != name || len(family.Metric) == 0 || family.Metric[0].Gauge == nil {
			continue
		}
		return family.Metric[0].Gauge.GetValue()
	}
	return 0
}

func newTestBatchRecoveryStore(t *testing.T, rdb *redis.Client, key string) *BatchRecoveryStore {
	t.Helper()
	leaseKey := key + ":lease"
	ownerToken := "test-owner-token"
	if err := rdb.Set(t.Context(), leaseKey, ownerToken, 0).Err(); err != nil {
		t.Fatalf("seed test recovery lease: %v", err)
	}
	store, err := NewBatchRecoveryStore(rdb, key, leaseKey, ownerToken)
	if err != nil {
		t.Fatalf("NewBatchRecoveryStore: %v", err)
	}
	return store
}
