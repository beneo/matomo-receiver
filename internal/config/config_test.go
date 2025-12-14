package config

import (
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	cfg := Load()
	if cfg.BindAddr != ":8080" || cfg.BatchSize != 200 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.BatchInterval == 0 || cfg.BatchQueue == 0 {
		t.Fatalf("interval/queue should be set")
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("BIND_ADDR", ":9000")
	t.Setenv("BATCH_SIZE", "10")
	t.Setenv("BATCH_INTERVAL_MS", "500")
	cfg := Load()
	if cfg.BindAddr != ":9000" {
		t.Fatalf("bind addr override failed: %s", cfg.BindAddr)
	}
	if cfg.BatchSize != 10 || cfg.BatchInterval.Milliseconds() != 500 {
		t.Fatalf("overrides not applied: %+v", cfg)
	}
}

