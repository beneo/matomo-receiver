package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/beneo/matomo-receiver/internal/config"
	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/beneo/matomo-receiver/internal/starrocks"
)

type recoveredBatchSource interface {
	RecoverPreparedBatch(context.Context) (ingest.PreparedBatch, bool, error)
}

func retryStartupDependency[T any](
	ctx context.Context,
	retryInterval time.Duration,
	attempt func(context.Context) (T, error),
	onFailure ...func(int, error),
) (T, error) {
	var zero T
	if attempt == nil {
		return zero, fmt.Errorf("startup dependency attempt is required")
	}
	if retryInterval <= 0 {
		retryInterval = time.Second
	}
	for attemptNumber := 1; ; attemptNumber++ {
		value, err := attempt(ctx)
		if err == nil {
			return value, nil
		}
		if len(onFailure) > 0 && onFailure[0] != nil {
			onFailure[0](attemptNumber, err)
		}
		timer := time.NewTimer(retryInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return zero, ctx.Err()
		case <-timer.C:
		}
	}
}

func receiverStreamLoadConfig(cfg config.Config) (starrocks.StreamLoadConfig, error) {
	if strings.ToLower(strings.TrimSpace(cfg.StarRocksWriteMode)) != "stream_load" {
		return starrocks.StreamLoadConfig{}, fmt.Errorf("STARROCKS_WRITE_MODE must be stream_load")
	}
	if strings.TrimSpace(cfg.StarRocksFEHTTP) == "" {
		return starrocks.StreamLoadConfig{}, fmt.Errorf("STARROCKS_FE_HTTP is required in stream_load mode")
	}
	if !cfg.StreamLoadStrictMode {
		return starrocks.StreamLoadConfig{}, fmt.Errorf("Stream Load strict mode must be enabled")
	}
	if cfg.StreamLoadMaxFilterRatio != 0 {
		return starrocks.StreamLoadConfig{}, fmt.Errorf("Stream Load max filter ratio must be zero")
	}
	dsn, err := mysql.ParseDSN(cfg.StarRocksDSN)
	if err != nil || dsn.DBName == "" {
		return starrocks.StreamLoadConfig{}, fmt.Errorf("invalid STARROCKS_DSN or missing database name")
	}

	return starrocks.StreamLoadConfig{
		FEAddr:            strings.TrimSpace(cfg.StarRocksFEHTTP),
		DB:                dsn.DBName,
		User:              dsn.User,
		Password:          dsn.Passwd,
		Timeout:           cfg.StreamLoadTimeout,
		EnableCompression: cfg.StreamLoadCompression,
		MaxFilterRatio:    0,
		StrictMode:        true,
		RetryBackoffMs:    cfg.StreamLoadRetryBackoffMs,
		// The prepared Batch owns stable-label retries. Keeping exactly one
		// HTTP request per Load call makes retries and metrics auditable.
		DisableInternalRetries: true,
	}, nil
}

func receiverDatabaseName(dsn string) (string, error) {
	parsed, err := mysql.ParseDSN(dsn)
	if err != nil || parsed.DBName == "" {
		return "", fmt.Errorf("invalid STARROCKS_DSN or missing database name")
	}
	return parsed.DBName, nil
}

// finishRecoveredBatch completes the one durable translated batch before the
// caller may start its HTTP listener. It loads recovery exactly once and then
// replays only the recovered immutable payload until success or process stop.
func finishRecoveredBatch(
	ctx context.Context,
	source recoveredBatchSource,
	attemptTimeout time.Duration,
	retryBackoff time.Duration,
) (bool, error) {
	if source == nil {
		return false, fmt.Errorf("batch recovery source is required")
	}
	prepared, found, err := source.RecoverPreparedBatch(ctx)
	if err != nil || !found {
		return found, err
	}
	if prepared == nil {
		return true, fmt.Errorf("batch recovery returned an empty prepared batch")
	}
	if retryBackoff <= 0 {
		retryBackoff = time.Second
	}

	for {
		attemptCtx := ctx
		cancel := func() {}
		if attemptTimeout > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, attemptTimeout)
		}
		writeErr := prepared.Write(attemptCtx)
		cancel()
		if writeErr == nil {
			if reporter, ok := prepared.(ingest.StorageWriteReporter); !ok || reporter.HasStorageWrites() {
				obs.SetLastSuccessfulFlush(time.Now())
			}
			return true, nil
		}

		timer := time.NewTimer(retryBackoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return true, ctx.Err()
		case <-timer.C:
		}
	}
}

func shutdownHitClassifications(
	stats ingest.ShutdownStats,
	recoveryPending bool,
	recoveryErr error,
) map[string]int {
	result := map[string]int{}
	if stats.QueuedHits > 0 {
		result["queued_final_loss"] = stats.QueuedHits
	}
	if stats.CurrentBatchHits <= 0 {
		return result
	}
	switch {
	case recoveryErr != nil:
		result["current_batch_recovery_unknown"] = stats.CurrentBatchHits
	case recoveryPending:
		result["current_batch_recoverable"] = stats.CurrentBatchHits
	default:
		result["current_batch_final_loss"] = stats.CurrentBatchHits
	}
	return result
}

func observeShutdownHitClassifications(classifications map[string]int) {
	for classification, count := range classifications {
		obs.ObserveShutdownHits(classification, count)
	}
}
