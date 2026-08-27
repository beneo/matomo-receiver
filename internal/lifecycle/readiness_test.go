package lifecycle

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/beneo/matomo-receiver/internal/obs"
)

func TestReadinessMetricsCountOnlyRealStateTransitions(t *testing.T) {
	obs.InitMetrics()
	startingBefore := lifecycleCounterValue(t,
		"matomo_receiver_readiness_transitions_total",
		map[string]string{"ready": "false", "reason": "test_starting"},
	)
	readyBefore := lifecycleCounterValue(t,
		"matomo_receiver_readiness_transitions_total",
		map[string]string{"ready": "true", "reason": "ready"},
	)

	state := NewReadiness("test_starting")
	state.SetNotReady("test_starting")
	state.SetReady()
	state.SetReady()

	if got := lifecycleCounterValue(t,
		"matomo_receiver_readiness_transitions_total",
		map[string]string{"ready": "false", "reason": "test_starting"},
	) - startingBefore; got != 1 {
		t.Fatalf("starting transition delta = %v, want 1", got)
	}
	if got := lifecycleCounterValue(t,
		"matomo_receiver_readiness_transitions_total",
		map[string]string{"ready": "true", "reason": "ready"},
	) - readyBefore; got != 1 {
		t.Fatalf("ready transition delta = %v, want 1", got)
	}
	if got := lifecycleGaugeValue(t, "matomo_receiver_ready"); got != 1 {
		t.Fatalf("ready gauge = %v, want 1", got)
	}
}

func lifecycleCounterValue(t *testing.T, name string, labels map[string]string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.Metric {
			matched := len(metric.Label) == len(labels)
			for _, pair := range metric.Label {
				if labels[pair.GetName()] != pair.GetValue() {
					matched = false
					break
				}
			}
			if matched && metric.Counter != nil {
				return metric.Counter.GetValue()
			}
		}
	}
	return 0
}

func lifecycleGaugeValue(t *testing.T, name string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() == name && len(family.Metric) > 0 && family.Metric[0].Gauge != nil {
			return family.Metric[0].Gauge.GetValue()
		}
	}
	return 0
}
