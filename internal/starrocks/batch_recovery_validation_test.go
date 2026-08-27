package starrocks

import (
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/cache"
)

func TestRecoverPreparedBatchRejectsInvalidRecoveryContracts(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*batchRecoveryRecord)
	}{
		{
			name: "missing write type",
			mutate: func(record *batchRecoveryRecord) {
				record.Writes = record.Writes[:5]
			},
		},
		{
			name: "changed target table",
			mutate: func(record *batchRecoveryRecord) {
				record.Writes[0].Table = "matomo_log_action_shadow"
			},
		},
		{
			name: "changed stable label",
			mutate: func(record *batchRecoveryRecord) {
				record.Writes[0].Label = "different-label"
			},
		},
		{
			name: "body row count mismatch",
			mutate: func(record *batchRecoveryRecord) {
				record.Writes[0].RowCount = 2
			},
		},
		{
			name: "missing row event attribution",
			mutate: func(record *batchRecoveryRecord) {
				record.Writes[0].RowEventIDs = nil
			},
		},
		{
			name: "unsafe Redis publication key",
			mutate: func(record *batchRecoveryRecord) {
				record.Publication.Strings[0].Key = "unrelated:configuration"
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			t.Cleanup(func() { _ = rdb.Close() })

			record := validRecoveryRecordForTest()
			test.mutate(record)
			store := newTestBatchRecoveryStore(t, rdb, "test:recovery:"+strings.ReplaceAll(test.name, " ", "-"))
			if err := store.save(t.Context(), record); err != nil {
				t.Fatalf("save test recovery record: %v", err)
			}
			sink := recoveryValidationSink(store)
			if _, found, err := sink.RecoverPreparedBatch(t.Context()); err == nil || !found {
				t.Fatalf("RecoverPreparedBatch found=%v err=%v, want found record rejected", found, err)
			}
		})
	}
}

func TestBatchRecoveryStoreRejectsRecordAboveRawSafetyLimit(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := newTestBatchRecoveryStore(t, rdb, "test:recovery:oversized-raw")
	store.maxRawBytes = 128
	store.maxStoredBytes = 1024
	record := validRecoveryRecordForTest()
	record.Writes[0].Body = []byte(`[{"idaction":1,"name":"` + strings.Repeat("x", 512) + `","hash":1,"type":4,"url_prefix":null}]`)

	err := store.save(t.Context(), record)
	if err == nil || !strings.Contains(err.Error(), "raw safety limit") {
		t.Fatalf("save oversized recovery record = %v, want raw safety limit", err)
	}
	if exists, redisErr := rdb.Exists(t.Context(), store.key).Result(); redisErr != nil || exists != 0 {
		t.Fatalf("oversized record persisted: exists=%d err=%v", exists, redisErr)
	}
}

func TestDecompressRecoveryRecordRejectsExpansionAboveLimit(t *testing.T) {
	stored, err := compressRecoveryRecord([]byte(strings.Repeat("x", 1024)))
	if err != nil {
		t.Fatalf("compress fixture: %v", err)
	}
	if _, err := decompressRecoveryRecord(stored, 128); err == nil || !strings.Contains(err.Error(), "raw safety limit") {
		t.Fatalf("bounded decompress = %v, want raw safety limit", err)
	}
}

func validRecoveryRecordForTest() *batchRecoveryRecord {
	batchID := "validation-batch"
	writes := []recoveryStreamWrite{
		{
			WriteType:   "action",
			Table:       "matomo_log_action",
			Label:       "matomo_receiver_" + batchID + "_action",
			Body:        []byte(`[{"idaction":1,"name":"x","hash":1,"type":4,"url_prefix":null}]`),
			RowCount:    1,
			RowEventIDs: [][]string{{"validation-event"}},
		},
		{WriteType: "visit", Table: "matomo_log_visit", Empty: true},
		{WriteType: "link", Table: "matomo_log_link_visit_action", Empty: true},
		{WriteType: "conversion", Table: "matomo_log_conversion", Empty: true},
		{WriteType: "conversion_unique", Table: "matomo_log_conversion_unique", Empty: true},
		{WriteType: "conversion_item", Table: "matomo_log_conversion_item", Empty: true},
	}
	return &batchRecoveryRecord{
		Version:   batchRecoveryVersion,
		BatchID:   batchID,
		CreatedAt: time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC),
		HitCount:  1,
		EventIDs:  []string{"validation-event"},
		Writes:    writes,
		Publication: cache.StatePublication{Strings: []cache.AbsoluteStringState{{
			Key:       "visit:1:1111111111111111:2026-08-27",
			Value:     []byte(`{"idvisit":1,"site_id":1,"visitor_id":"1111111111111111","first_action_time":"2026-08-27T10:00:00Z"}`),
			TTLMillis: time.Hour.Milliseconds(),
		}}},
	}
}

func recoveryValidationSink(store *BatchRecoveryStore) *MultiTableSink {
	return &MultiTableSink{
		logActionTable: "matomo_log_action",
		logVisitTable:  "matomo_log_visit",
		logLinkTable:   "matomo_log_link_visit_action",
		conversionWriter: &ConversionWriter{
			logConversionTable:      "matomo_log_conversion",
			logConversionOrderTable: "matomo_log_conversion_unique",
			logConversionItemTable:  "matomo_log_conversion_item",
		},
		streamClient:  &StreamLoadClient{},
		recoveryStore: store,
	}
}
