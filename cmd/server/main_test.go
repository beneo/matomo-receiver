package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/beneo/matomo-receiver/internal/config"
	"github.com/beneo/matomo-receiver/internal/ingest"
)

func TestSetupLogger(t *testing.T) {
	setupLogger("debug")
	setupLogger("info")
}

func TestRequestLogSeverityDoesNotEmitSuccessfulHitsAtInfo(t *testing.T) {
	tests := []struct {
		status int
		want   requestLogSeverity
	}{
		{status: 200, want: requestLogDebug},
		{status: 204, want: requestLogDebug},
		{status: 400, want: requestLogWarn},
		{status: 413, want: requestLogWarn},
		{status: 503, want: requestLogError},
	}
	for _, test := range tests {
		if got := classifyRequestLog(test.status); got != test.want {
			t.Fatalf("status %d severity = %v, want %v", test.status, got, test.want)
		}
	}
}

func TestReceiverStreamLoadConfigRequiresFixedSynchronousContract(t *testing.T) {
	base := config.Config{
		StarRocksWriteMode:       "stream_load",
		StarRocksDSN:             "receiver:dummy-secret@tcp(sr.example:9030)/matomo?timeout=5s",
		StarRocksFEHTTP:          "sr.example:8030",
		StreamLoadTimeout:        30 * time.Second,
		StreamLoadStrictMode:     true,
		StreamLoadMaxFilterRatio: 0,
		StreamLoadRetryBackoffMs: 1000,
	}

	streamConfig, err := receiverStreamLoadConfig(base)
	if err != nil {
		t.Fatalf("receiverStreamLoadConfig: %v", err)
	}
	if streamConfig.DB != "matomo" || streamConfig.User != "receiver" || streamConfig.Password != "dummy-secret" {
		t.Fatalf("DSN identity not preserved in client config: %+v", streamConfig)
	}
	if !streamConfig.StrictMode || streamConfig.MaxFilterRatio != 0 {
		t.Fatalf("unsafe Stream Load contract: %+v", streamConfig)
	}
	if !streamConfig.DisableInternalRetries {
		t.Fatal("formal Receiver client retained hidden internal HTTP retries")
	}

	tests := []struct {
		name    string
		mutate  func(*config.Config)
		wantErr string
	}{
		{
			name: "INSERT rollback mode is not a formal runtime",
			mutate: func(cfg *config.Config) {
				cfg.StarRocksWriteMode = "insert"
			},
			wantErr: "stream_load",
		},
		{
			name: "missing FE HTTP address",
			mutate: func(cfg *config.Config) {
				cfg.StarRocksFEHTTP = ""
			},
			wantErr: "STARROCKS_FE_HTTP",
		},
		{
			name: "strict mode disabled",
			mutate: func(cfg *config.Config) {
				cfg.StreamLoadStrictMode = false
			},
			wantErr: "strict mode",
		},
		{
			name: "filtered rows allowed",
			mutate: func(cfg *config.Config) {
				cfg.StreamLoadMaxFilterRatio = 0.01
			},
			wantErr: "max filter ratio",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			candidate := base
			test.mutate(&candidate)
			_, err := receiverStreamLoadConfig(candidate)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, test.wantErr)
			}
		})
	}
}

func TestReceiverStreamLoadConfigDoesNotEchoInvalidDSNPassword(t *testing.T) {
	const secret = "must-not-appear"
	cfg := config.Config{
		StarRocksDSN:             "receiver:" + secret + "@tcp(sr.example:9030)",
		StarRocksFEHTTP:          "sr.example:8030",
		StreamLoadStrictMode:     true,
		StreamLoadMaxFilterRatio: 0,
	}
	_, err := receiverStreamLoadConfig(cfg)
	if err == nil {
		t.Fatal("invalid DSN unexpectedly accepted")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("configuration error leaked DSN password: %v", err)
	}
}

func TestFinishRecoveredBatchRetriesSameFrozenBatchBeforeServing(t *testing.T) {
	prepared := &scriptedPreparedBatch{failures: 2}
	recoverer := &scriptedBatchRecoverer{prepared: prepared, found: true}

	found, err := finishRecoveredBatch(t.Context(), recoverer, 20*time.Millisecond, time.Millisecond)
	if err != nil {
		t.Fatalf("finishRecoveredBatch: %v", err)
	}
	if !found || recoverer.calls != 1 || prepared.calls != 3 {
		t.Fatalf("found=%v recover calls=%d write calls=%d, want true/1/3", found, recoverer.calls, prepared.calls)
	}
}

func TestFinishRecoveredBatchHonorsStartupCancellation(t *testing.T) {
	prepared := &scriptedPreparedBatch{failures: 1000}
	recoverer := &scriptedBatchRecoverer{prepared: prepared, found: true}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()

	found, err := finishRecoveredBatch(ctx, recoverer, time.Millisecond, time.Millisecond)
	if !found || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("found=%v err=%v, want found and context deadline", found, err)
	}
}

func TestRetryStartupDependencySurvivesTransientFailures(t *testing.T) {
	attempts := 0
	value, err := retryStartupDependency(t.Context(), time.Millisecond, func(context.Context) (string, error) {
		attempts++
		if attempts < 3 {
			return "", errors.New("transient dependency outage")
		}
		return "connected", nil
	})
	if err != nil || value != "connected" || attempts != 3 {
		t.Fatalf("value=%q err=%v attempts=%d, want connected nil 3", value, err, attempts)
	}
}

func TestRetryStartupDependencyStopsOnProcessCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	attempts := 0
	_, err := retryStartupDependency(ctx, time.Millisecond, func(context.Context) (string, error) {
		attempts++
		return "", errors.New("still unavailable")
	})
	if !errors.Is(err, context.DeadlineExceeded) || attempts == 0 {
		t.Fatalf("err=%v attempts=%d, want deadline and at least one attempt", err, attempts)
	}
}

func TestShutdownHitClassificationsDoNotTurnUnknownRecoveryIntoConfirmedLoss(t *testing.T) {
	stats := ingest.ShutdownStats{QueuedHits: 4, CurrentBatchHits: 2}

	recoverable := shutdownHitClassifications(stats, true, nil)
	if recoverable["queued_final_loss"] != 4 || recoverable["current_batch_recoverable"] != 2 {
		t.Fatalf("recoverable classifications = %+v", recoverable)
	}
	if recoverable["current_batch_final_loss"] != 0 {
		t.Fatalf("recoverable current batch was classified as final loss: %+v", recoverable)
	}

	confirmedLoss := shutdownHitClassifications(stats, false, nil)
	if confirmedLoss["current_batch_final_loss"] != 2 {
		t.Fatalf("confirmed-loss classifications = %+v", confirmedLoss)
	}

	unknown := shutdownHitClassifications(stats, false, errors.New("Redis unavailable"))
	if unknown["current_batch_recovery_unknown"] != 2 {
		t.Fatalf("unknown classifications = %+v", unknown)
	}
	if unknown["current_batch_final_loss"] != 0 {
		t.Fatalf("unknown recovery was asserted as final loss: %+v", unknown)
	}
}

type scriptedBatchRecoverer struct {
	prepared ingest.PreparedBatch
	found    bool
	err      error
	calls    int
}

func (r *scriptedBatchRecoverer) RecoverPreparedBatch(context.Context) (ingest.PreparedBatch, bool, error) {
	r.calls++
	return r.prepared, r.found, r.err
}

type scriptedPreparedBatch struct {
	failures int
	calls    int
}

func (p *scriptedPreparedBatch) Write(context.Context) error {
	p.calls++
	if p.calls <= p.failures {
		return errors.New("scripted storage outage")
	}
	return nil
}
