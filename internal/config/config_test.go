package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	cfg := Load()
	if cfg.BindAddr != ":8080" || cfg.BatchSize != 1000 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.BatchInterval == 0 || cfg.BatchQueue == 0 {
		t.Fatalf("interval/queue should be set")
	}
	if cfg.BatchRecoveryKey != "matomo_receiver:batch_recovery" {
		t.Fatalf("unexpected recovery key default: %q", cfg.BatchRecoveryKey)
	}
	if cfg.SingleWriterLeaseKey != "matomo_receiver:single_writer" || cfg.SingleWriterLeaseTTL != 15*time.Second {
		t.Fatalf("unexpected lease defaults: key=%q ttl=%s", cfg.SingleWriterLeaseKey, cfg.SingleWriterLeaseTTL)
	}
	if cfg.SingleWriterAcquireInterval != time.Second {
		t.Fatalf("unexpected lease acquisition interval: %s", cfg.SingleWriterAcquireInterval)
	}
	if cfg.StartupRetryInterval != time.Second {
		t.Fatalf("unexpected startup retry interval: %s", cfg.StartupRetryInterval)
	}
	if !cfg.EnableGoals {
		t.Fatal("goal translation must be enabled by default")
	}
	if cfg.StarRocksWriteMode != "stream_load" {
		t.Fatalf("write mode default = %q, want stream_load", cfg.StarRocksWriteMode)
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("BIND_ADDR", ":9000")
	t.Setenv("BATCH_SIZE", "10")
	t.Setenv("BATCH_INTERVAL_MS", "500")
	t.Setenv("BATCH_RECOVERY_KEY", "test:receiver:recovery")
	t.Setenv("SINGLE_WRITER_LEASE_KEY", "test:receiver:lease")
	t.Setenv("SINGLE_WRITER_LEASE_TTL_MS", "9000")
	t.Setenv("SINGLE_WRITER_ACQUIRE_INTERVAL_MS", "250")
	t.Setenv("STARTUP_RETRY_INTERVAL_MS", "400")
	cfg := Load()
	if cfg.BindAddr != ":9000" {
		t.Fatalf("bind addr override failed: %s", cfg.BindAddr)
	}
	if cfg.BatchSize != 10 || cfg.BatchInterval.Milliseconds() != 500 {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
	if cfg.BatchRecoveryKey != "test:receiver:recovery" {
		t.Fatalf("recovery key override failed: %q", cfg.BatchRecoveryKey)
	}
	if cfg.SingleWriterLeaseKey != "test:receiver:lease" || cfg.SingleWriterLeaseTTL != 9*time.Second {
		t.Fatalf("lease overrides failed: key=%q ttl=%s", cfg.SingleWriterLeaseKey, cfg.SingleWriterLeaseTTL)
	}
	if cfg.SingleWriterAcquireInterval != 250*time.Millisecond {
		t.Fatalf("lease acquisition interval override failed: %s", cfg.SingleWriterAcquireInterval)
	}
	if cfg.StartupRetryInterval != 400*time.Millisecond {
		t.Fatalf("startup retry interval override failed: %s", cfg.StartupRetryInterval)
	}
}
