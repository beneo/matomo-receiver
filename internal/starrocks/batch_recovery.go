package starrocks

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/obs"
)

const (
	batchRecoveryVersion          = 2
	defaultRecoveryMaxRawBytes    = 64 << 20
	defaultRecoveryMaxStoredBytes = 16 << 20
	recoveryFieldBatchID          = "batch_id"
	recoveryFieldRecord           = "record"
	recoveryFieldRawSize          = "raw_size"
	recoveryFieldStoredSize       = "stored_size"
	recoveryDonePrefix            = "done:"
)

var (
	ErrRecoveryFenceLost           = errors.New("batch recovery lease fence lost")
	ErrRecoveryRawLimitExceeded    = errors.New("batch recovery raw safety limit exceeded")
	ErrRecoveryStoredLimitExceeded = errors.New("batch recovery stored safety limit exceeded")
)

var markRecoveryDoneScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) ~= ARGV[1] then
    return -1
end
if redis.call("HGET", KEYS[2], "batch_id") ~= ARGV[2] then
    return -2
end
redis.call("HSET", KEYS[2], "done:" .. ARGV[3], "1")
return 1
`)

// BatchRecoveryStore owns the single translated batch that can survive a
// process restart. A single active Receiver is a required system invariant.
type BatchRecoveryStore struct {
	redis          *redis.Client
	key            string
	leaseKey       string
	ownerToken     string
	maxRawBytes    int
	maxStoredBytes int
}

type batchRecoveryRecord struct {
	Version     int                    `json:"version"`
	BatchID     string                 `json:"batch_id"`
	CreatedAt   time.Time              `json:"created_at"`
	HitCount    int                    `json:"hit_count"`
	EventIDs    []string               `json:"event_ids"`
	Writes      []recoveryStreamWrite  `json:"writes"`
	Publication cache.StatePublication `json:"publication"`
}

type recoveryStreamWrite struct {
	WriteType   string     `json:"write_type"`
	Table       string     `json:"table"`
	Label       string     `json:"label"`
	Body        []byte     `json:"body,omitempty"`
	RowCount    int        `json:"row_count"`
	RowEventIDs [][]string `json:"row_event_ids,omitempty"`
	Empty       bool       `json:"empty"`
}

// NewBatchRecoveryStore creates the Redis-backed current-batch store fenced by
// the active Receiver's lease owner token.
func NewBatchRecoveryStore(
	client *redis.Client,
	key string,
	leaseKey string,
	ownerToken string,
) (*BatchRecoveryStore, error) {
	if client == nil {
		return nil, fmt.Errorf("batch recovery Redis client is required")
	}
	if strings.TrimSpace(key) == "" {
		return nil, fmt.Errorf("batch recovery key is required")
	}
	if strings.TrimSpace(leaseKey) == "" {
		return nil, fmt.Errorf("batch recovery lease key is required")
	}
	if key == leaseKey {
		return nil, fmt.Errorf("batch recovery and lease keys must differ")
	}
	if strings.TrimSpace(ownerToken) == "" {
		return nil, fmt.Errorf("batch recovery lease owner token is required")
	}
	return &BatchRecoveryStore{
		redis:          client,
		key:            key,
		leaseKey:       leaseKey,
		ownerToken:     ownerToken,
		maxRawBytes:    defaultRecoveryMaxRawBytes,
		maxStoredBytes: defaultRecoveryMaxStoredBytes,
	}, nil
}

// Pending reports whether any current-batch recovery state exists. Rollback
// write modes use this to refuse startup instead of silently bypassing state
// that must be completed by the fixed Stream Load path.
func (s *BatchRecoveryStore) Pending(ctx context.Context) (bool, error) {
	if s == nil || s.redis == nil || s.key == "" {
		return false, fmt.Errorf("batch recovery store is not configured")
	}
	exists, err := s.redis.Exists(ctx, s.key).Result()
	if err != nil {
		return false, fmt.Errorf("check batch recovery record: %w", err)
	}
	return exists > 0, nil
}

func (s *BatchRecoveryStore) save(ctx context.Context, record *batchRecoveryRecord) (err error) {
	started := time.Now()
	defer func() { observeRecoveryOperation("save", err, started) }()
	if s == nil || s.redis == nil || s.key == "" {
		return fmt.Errorf("batch recovery store is not configured")
	}
	if record == nil || record.BatchID == "" {
		return fmt.Errorf("batch recovery record has no batch ID")
	}
	raw, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("marshal batch recovery record: %w", err)
	}
	maxRawBytes, maxStoredBytes := s.safetyLimits()
	if len(raw) > maxRawBytes {
		obs.ObserveRecoverySafetyLimitExceeded("raw")
		return fmt.Errorf("%w: %d > %d bytes", ErrRecoveryRawLimitExceeded, len(raw), maxRawBytes)
	}
	stored, err := compressRecoveryRecord(raw)
	if err != nil {
		return fmt.Errorf("compress batch recovery record: %w", err)
	}
	if len(stored) > maxStoredBytes {
		obs.ObserveRecoverySafetyLimitExceeded("stored")
		return fmt.Errorf("%w: %d > %d bytes", ErrRecoveryStoredLimitExceeded, len(stored), maxStoredBytes)
	}

	err = s.redis.Watch(ctx, func(tx *redis.Tx) error {
		if fenceErr := s.requireFence(ctx, tx); fenceErr != nil {
			return fenceErr
		}
		existingID, getErr := tx.HGet(ctx, s.key, recoveryFieldBatchID).Result()
		switch {
		case getErr == nil:
			if existingID != record.BatchID {
				return fmt.Errorf("another batch recovery record is active: %s", existingID)
			}
			existing, recordErr := tx.HGet(ctx, s.key, recoveryFieldRecord).Bytes()
			if recordErr != nil {
				return fmt.Errorf("read existing batch recovery record: %w", recordErr)
			}
			if !bytes.Equal(existing, stored) {
				return fmt.Errorf("batch recovery payload changed for batch %s", record.BatchID)
			}
			return nil
		case !errors.Is(getErr, redis.Nil):
			return fmt.Errorf("read active batch recovery ID: %w", getErr)
		}

		_, txErr := tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			pipe.HSet(ctx, s.key, map[string]any{
				recoveryFieldBatchID:    record.BatchID,
				recoveryFieldRecord:     stored,
				recoveryFieldRawSize:    len(raw),
				recoveryFieldStoredSize: len(stored),
			})
			for _, write := range record.Writes {
				if write.Empty {
					pipe.HSet(ctx, s.key, recoveryDonePrefix+write.WriteType, "1")
				}
			}
			return nil
		})
		return txErr
	}, s.leaseKey, s.key)
	if err != nil {
		return fmt.Errorf("save batch recovery record: %w", err)
	}
	obs.SetRecoveryRecord(true, record.HitCount, len(raw), len(stored), time.Since(record.CreatedAt))
	return nil
}

func (s *BatchRecoveryStore) markDone(ctx context.Context, batchID, writeType string) (err error) {
	started := time.Now()
	defer func() { observeRecoveryOperation("mark_done", err, started) }()
	if s == nil || s.redis == nil || s.key == "" {
		return fmt.Errorf("batch recovery store is not configured")
	}
	if batchID == "" || writeType == "" || strings.Contains(writeType, ":") {
		return fmt.Errorf("invalid batch completion identity")
	}
	result, err := markRecoveryDoneScript.Run(
		ctx,
		s.redis,
		[]string{s.leaseKey, s.key},
		s.ownerToken,
		batchID,
		writeType,
	).Int64()
	if err != nil {
		return fmt.Errorf("mark %s complete: %w", writeType, err)
	}
	switch result {
	case -1:
		return fmt.Errorf("mark %s complete: %w", writeType, ErrRecoveryFenceLost)
	case -2:
		return fmt.Errorf("batch recovery ID changed before completing %s", writeType)
	case 1:
		return nil
	default:
		return fmt.Errorf("mark %s complete returned unexpected result %d", writeType, result)
	}
}

func (s *BatchRecoveryStore) load(ctx context.Context) (
	loaded *batchRecoveryRecord,
	doneWrites map[string]bool,
	found bool,
	err error,
) {
	started := time.Now()
	defer func() { observeRecoveryOperation("load", err, started) }()
	if s == nil || s.redis == nil || s.key == "" {
		return nil, nil, false, fmt.Errorf("batch recovery store is not configured")
	}
	if fenceErr := s.requireFence(ctx, s.redis); fenceErr != nil {
		return nil, nil, false, fenceErr
	}
	values, err := s.redis.HGetAll(ctx, s.key).Result()
	if err != nil {
		return nil, nil, false, fmt.Errorf("read batch recovery record: %w", err)
	}
	if len(values) == 0 {
		obs.SetRecoveryRecord(false, 0, 0, 0, 0)
		return nil, nil, false, nil
	}
	stored, exists := values[recoveryFieldRecord]
	if !exists || stored == "" {
		return nil, nil, false, fmt.Errorf("batch recovery record has no payload")
	}
	maxRawBytes, maxStoredBytes := s.safetyLimits()
	declaredRawSize, declaredStoredSize := recoveryRecordSizes(values)
	if len(stored) > maxStoredBytes || declaredStoredSize > maxStoredBytes {
		obs.ObserveRecoverySafetyLimitExceeded("stored")
		return nil, nil, false, ErrRecoveryStoredLimitExceeded
	}
	if declaredRawSize > maxRawBytes {
		obs.ObserveRecoverySafetyLimitExceeded("raw")
		return nil, nil, false, ErrRecoveryRawLimitExceeded
	}
	raw, err := decompressRecoveryRecord([]byte(stored), maxRawBytes)
	if err != nil {
		if errors.Is(err, ErrRecoveryRawLimitExceeded) {
			obs.ObserveRecoverySafetyLimitExceeded("raw")
		}
		return nil, nil, false, fmt.Errorf("decompress batch recovery record: %w", err)
	}
	var record batchRecoveryRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		return nil, nil, false, fmt.Errorf("unmarshal batch recovery record: %w", err)
	}
	if record.Version != batchRecoveryVersion || record.BatchID == "" || values[recoveryFieldBatchID] != record.BatchID {
		return nil, nil, false, fmt.Errorf("invalid batch recovery identity or version")
	}
	done := make(map[string]bool, len(record.Writes))
	for field, value := range values {
		if strings.HasPrefix(field, recoveryDonePrefix) && value == "1" {
			done[strings.TrimPrefix(field, recoveryDonePrefix)] = true
		}
	}
	rawSize, storedSize := recoveryRecordSizes(values)
	if rawSize <= 0 {
		rawSize = len(raw)
	}
	if storedSize <= 0 {
		storedSize = len(stored)
	}
	obs.SetRecoveryRecord(true, record.HitCount, rawSize, storedSize, time.Since(record.CreatedAt))
	return &record, done, true, nil
}

func (s *BatchRecoveryStore) publishAndDelete(ctx context.Context, record *batchRecoveryRecord) (err error) {
	started := time.Now()
	defer func() { observeRecoveryOperation("publish", err, started) }()
	if s == nil || s.redis == nil || s.key == "" {
		return fmt.Errorf("batch recovery store is not configured")
	}
	if record == nil || record.BatchID == "" {
		return fmt.Errorf("batch recovery record has no batch ID")
	}
	err = s.redis.Watch(ctx, func(tx *redis.Tx) error {
		if fenceErr := s.requireFence(ctx, tx); fenceErr != nil {
			return fenceErr
		}
		existingID, getErr := tx.HGet(ctx, s.key, recoveryFieldBatchID).Result()
		if errors.Is(getErr, redis.Nil) {
			// A previous EXEC may have succeeded while its response was lost, but
			// Redis data loss or external deletion has the same surface symptom.
			// Only the exact absolute publication can distinguish the two safely.
			matches, matchErr := record.Publication.Matches(ctx, s.redis)
			if matchErr != nil {
				return matchErr
			}
			if !matches {
				return fmt.Errorf("batch recovery record disappeared before state publication")
			}
			return nil
		}
		if getErr != nil {
			return fmt.Errorf("read recovery ID before publication: %w", getErr)
		}
		if existingID != record.BatchID {
			return fmt.Errorf("refuse to publish batch %s over active batch %s", record.BatchID, existingID)
		}
		_, txErr := tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			record.Publication.Queue(ctx, pipe)
			pipe.Del(ctx, s.key)
			return nil
		})
		return txErr
	}, s.leaseKey, s.key)
	if err != nil {
		return fmt.Errorf("publish recovered state: %w", err)
	}
	obs.SetRecoveryRecord(false, 0, 0, 0, 0)
	return nil
}

// SetBatchRecoveryStore installs the required current-batch recovery store.
func (m *MultiTableSink) SetBatchRecoveryStore(store *BatchRecoveryStore) {
	m.recoveryStore = store
}

// RecoverPreparedBatch rebuilds a fixed prepared write directly from the
// recovery record. It never reparses or retranslates the original hits.
func (m *MultiTableSink) RecoverPreparedBatch(ctx context.Context) (ingest.PreparedBatch, bool, error) {
	if m == nil || m.recoveryStore == nil {
		return nil, false, nil
	}
	if m.streamClient == nil {
		return nil, false, fmt.Errorf("cannot recover batch without Stream Load client")
	}
	record, done, found, err := m.recoveryStore.load(ctx)
	if err != nil || !found {
		return nil, found, err
	}
	if err := m.validateRecoveryRecord(record, done); err != nil {
		return nil, true, err
	}
	prepared := &preparedMultiTableBatch{
		sink:             m,
		useStreamLoad:    true,
		batchID:          record.BatchID,
		statePublication: record.Publication,
		recoveryRecord:   record,
		eventIDs:         append([]string(nil), record.EventIDs...),
		hitCount:         record.HitCount,
	}
	prepared.recoverySaved.Store(true)
	for _, recovered := range record.Writes {
		if recovered.Empty {
			continue
		}
		write := &fixedStreamWrite{
			writeType:   recovered.WriteType,
			table:       recovered.Table,
			label:       recovered.Label,
			body:        append([]byte(nil), recovered.Body...),
			rowCount:    recovered.RowCount,
			rowEventIDs: cloneRowEventIDs(recovered.RowEventIDs),
		}
		write.done.Store(done[recovered.WriteType])
		if !done[recovered.WriteType] {
			// The durable record proves at least one prior process owned this
			// write. The first HTTP request after restart is therefore a retry.
			write.attempts.Store(1)
		}
		prepared.streamWrites = append(prepared.streamWrites, write)
	}
	return prepared, true, nil
}

func (m *MultiTableSink) validateRecoveryRecord(record *batchRecoveryRecord, done map[string]bool) error {
	if record == nil || record.Version != batchRecoveryVersion || record.BatchID == "" || record.CreatedAt.IsZero() {
		return fmt.Errorf("invalid batch recovery identity, version, or creation time")
	}
	if record.HitCount <= 0 || record.HitCount != len(record.EventIDs) {
		return fmt.Errorf("batch recovery hit count does not match event IDs")
	}
	for _, eventID := range record.EventIDs {
		if eventID == "" {
			return fmt.Errorf("batch recovery contains an empty event ID")
		}
	}
	if m == nil || m.conversionWriter == nil {
		return fmt.Errorf("six-table recovery requires conversion support")
	}
	expectedTables := map[string]string{
		"action":            m.logActionTable,
		"visit":             m.logVisitTable,
		"link":              m.logLinkTable,
		"conversion":        m.conversionWriter.logConversionTable,
		"conversion_unique": m.conversionWriter.logConversionOrderTable,
		"conversion_item":   m.conversionWriter.logConversionItemTable,
	}
	if len(record.Writes) != len(expectedTables) {
		return fmt.Errorf("batch recovery has %d write types, want six", len(record.Writes))
	}
	seenWrites := make(map[string]struct{}, len(record.Writes))
	for _, write := range record.Writes {
		expectedTable, exists := expectedTables[write.WriteType]
		if !exists {
			return fmt.Errorf("unsupported recovery write type %q", write.WriteType)
		}
		if _, duplicate := seenWrites[write.WriteType]; duplicate {
			return fmt.Errorf("duplicate recovery write type %q", write.WriteType)
		}
		seenWrites[write.WriteType] = struct{}{}
		if write.Table == "" || write.Table != expectedTable {
			return fmt.Errorf("recovery table mismatch for %s: got %q want %q", write.WriteType, write.Table, expectedTable)
		}
		if write.Empty {
			if write.Label != "" || len(write.Body) != 0 || write.RowCount != 0 || len(write.RowEventIDs) != 0 {
				return fmt.Errorf("empty recovery write %s contains payload data", write.WriteType)
			}
			continue
		}
		wantLabel := fmt.Sprintf("matomo_receiver_%s_%s", record.BatchID, write.WriteType)
		if write.Label != wantLabel || len(write.Body) == 0 || write.RowCount <= 0 {
			return fmt.Errorf("invalid fixed label or payload metadata for %s", write.WriteType)
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(write.Body, &rows); err != nil || len(rows) != write.RowCount {
			return fmt.Errorf("recovery payload row count mismatch for %s", write.WriteType)
		}
		if err := validateRowEventIDs(write.WriteType, write.RowCount, write.RowEventIDs, record.EventIDs); err != nil {
			return fmt.Errorf("invalid recovery row attribution: %w", err)
		}
	}
	for writeType := range done {
		if _, exists := expectedTables[writeType]; !exists {
			return fmt.Errorf("unknown completed recovery write type %q", writeType)
		}
	}
	if err := record.Publication.Validate(); err != nil {
		return fmt.Errorf("invalid Redis state publication: %w", err)
	}
	return nil
}

func compressRecoveryRecord(raw []byte) ([]byte, error) {
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	writer.Header.ModTime = time.Unix(0, 0)
	writer.Header.OS = 255
	if _, err := writer.Write(raw); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func decompressRecoveryRecord(stored []byte, maxRawBytes int) ([]byte, error) {
	if maxRawBytes <= 0 {
		return nil, fmt.Errorf("batch recovery raw safety limit must be positive")
	}
	reader, err := gzip.NewReader(bytes.NewReader(stored))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, int64(maxRawBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxRawBytes {
		return nil, fmt.Errorf("%w: %d > %d bytes", ErrRecoveryRawLimitExceeded, len(raw), maxRawBytes)
	}
	return raw, nil
}

func (s *BatchRecoveryStore) safetyLimits() (int, int) {
	raw := s.maxRawBytes
	if raw <= 0 {
		raw = defaultRecoveryMaxRawBytes
	}
	stored := s.maxStoredBytes
	if stored <= 0 {
		stored = defaultRecoveryMaxStoredBytes
	}
	return raw, stored
}

func recoveryRecordSizes(values map[string]string) (int, int) {
	rawSize, _ := strconv.Atoi(values[recoveryFieldRawSize])
	storedSize, _ := strconv.Atoi(values[recoveryFieldStoredSize])
	return rawSize, storedSize
}

func observeRecoveryOperation(operation string, err error, started time.Time) {
	result := "success"
	if err != nil {
		result = "error"
	}
	obs.ObserveRecovery(operation, result, time.Since(started))
}

type recoveryFenceReader interface {
	Get(context.Context, string) *redis.StringCmd
}

func (s *BatchRecoveryStore) requireFence(ctx context.Context, reader recoveryFenceReader) error {
	owner, err := reader.Get(ctx, s.leaseKey).Result()
	if errors.Is(err, redis.Nil) || (err == nil && owner != s.ownerToken) {
		return ErrRecoveryFenceLost
	}
	if err != nil {
		return fmt.Errorf("read batch recovery lease fence: %w", err)
	}
	return nil
}
