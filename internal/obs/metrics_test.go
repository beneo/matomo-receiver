package obs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/prometheus/client_golang/prometheus"
)

func TestMetricsHandler(t *testing.T) {
	InitMetrics()
	h := MetricsHandler()
	ctx := context.Background()
	c := app.NewContext(0)

	h(ctx, c)

	if c.Response.StatusCode() == 0 {
		t.Fatalf("expected status to be set")
	}
	if len(c.Response.Body()) == 0 {
		t.Fatalf("metrics body should not be empty")
	}
}

func TestQueueAndRecoveryAgesContinueAdvancingBetweenStateChanges(t *testing.T) {
	InitMetrics()
	SetQueueState(1, 10, 50*time.Millisecond)
	SetRecoveryRecord(true, 1, 100, 50, 50*time.Millisecond)
	queueBefore := operationalGaugeValue(t, "matomo_receiver_queue_oldest_hit_age_seconds")
	recoveryBefore := operationalGaugeValue(t, "matomo_receiver_recovery_record_age_seconds")

	time.Sleep(25 * time.Millisecond)
	queueAfter := operationalGaugeValue(t, "matomo_receiver_queue_oldest_hit_age_seconds")
	recoveryAfter := operationalGaugeValue(t, "matomo_receiver_recovery_record_age_seconds")
	if queueAfter < queueBefore+0.015 {
		t.Fatalf("queue oldest age did not advance: before=%f after=%f", queueBefore, queueAfter)
	}
	if recoveryAfter < recoveryBefore+0.015 {
		t.Fatalf("recovery record age did not advance: before=%f after=%f", recoveryBefore, recoveryAfter)
	}

	SetQueueState(0, 10, 0)
	SetRecoveryRecord(false, 0, 0, 0, 0)
	if got := operationalGaugeValue(t, "matomo_receiver_queue_oldest_hit_age_seconds"); got != 0 {
		t.Fatalf("empty queue age = %f, want 0", got)
	}
	if got := operationalGaugeValue(t, "matomo_receiver_recovery_record_age_seconds"); got != 0 {
		t.Fatalf("absent recovery age = %f, want 0", got)
	}
}

func operationalGaugeValue(t *testing.T, name string) float64 {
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

func TestOperationalMetricsExposeGapDiagnosisSignals(t *testing.T) {
	InitMetrics()
	ObserveIntakeHits("bulk", "accepted", 3)
	ObserveQueueAdmission("bulk", "accepted", 15*time.Millisecond)
	ObserveBatchTranslation("success", 20*time.Millisecond)
	ObserveBadHits("schema_contract", 1)
	SetQueueState(17, 5000, 12*time.Second)
	ObserveStreamLoad("link", "error", true, 200, 25*time.Millisecond)
	SetLastSuccessfulFlush(time.Unix(1_700_000_000, 0))
	SetRecoveryRecord(true, 200, 8192, 2048, 45*time.Second)
	ObserveRecovery("load", "success", 10*time.Millisecond)
	SetLeaseHeld(false)
	ObserveLeaseEvent("lost")
	SetReadiness(false, "lease_lost")
	ObserveShutdownHits("queued_final_loss", 4)

	c := app.NewContext(0)
	MetricsHandler()(context.Background(), c)
	body := string(c.Response.Body())
	for _, required := range []string{
		`matomo_receiver_intake_hits_total{mode="bulk",result="accepted"}`,
		`matomo_receiver_queue_admission_duration_seconds`,
		`matomo_receiver_batch_translation_attempts_total{result="success"}`,
		`matomo_receiver_bad_hits_total{reason="schema_contract"}`,
		`matomo_receiver_queue_depth 17`,
		`matomo_receiver_queue_capacity 5000`,
		`matomo_receiver_queue_oldest_hit_age_seconds`,
		`matomo_receiver_stream_load_attempts_total{result="error",retry="true",write_type="link"}`,
		`matomo_receiver_last_successful_flush_timestamp 1.7e+09`,
		`matomo_receiver_recovery_record_present 1`,
		`matomo_receiver_recovery_record_hits 200`,
		`matomo_receiver_recovery_record_raw_bytes 8192`,
		`matomo_receiver_recovery_record_stored_bytes 2048`,
		`matomo_receiver_recovery_record_age_seconds`,
		`matomo_receiver_recovery_operations_total{operation="load",result="success"}`,
		`matomo_receiver_single_writer_lease_held 0`,
		`matomo_receiver_single_writer_lease_events_total{event="lost"}`,
		`matomo_receiver_ready 0`,
		`matomo_receiver_readiness_transitions_total{ready="false",reason="lease_lost"}`,
		`matomo_receiver_shutdown_hits_total{classification="queued_final_loss"}`,
	} {
		if !strings.Contains(body, required) {
			t.Errorf("metrics output missing %q", required)
		}
	}
}

func TestUnexpectedFilteredRowsHaveADirectCounter(t *testing.T) {
	InitMetrics()
	before := operationalCounterValue(
		t,
		"matomo_receiver_stream_load_unexpected_filtered_rows_total",
		map[string]string{"write_type": "conversion_item"},
	)
	ObserveUnexpectedFilteredRows("conversion_item", 3)
	after := operationalCounterValue(
		t,
		"matomo_receiver_stream_load_unexpected_filtered_rows_total",
		map[string]string{"write_type": "conversion_item"},
	)
	if after-before != 3 {
		t.Fatalf("unexpected filtered row counter delta = %v, want 3", after-before)
	}
}

func TestRecoverySafetyLimitHasADirectCounter(t *testing.T) {
	InitMetrics()
	before := operationalCounterValue(
		t,
		"matomo_receiver_recovery_safety_limit_exceeded_total",
		map[string]string{"limit": "raw"},
	)
	ObserveRecoverySafetyLimitExceeded("raw")
	after := operationalCounterValue(
		t,
		"matomo_receiver_recovery_safety_limit_exceeded_total",
		map[string]string{"limit": "raw"},
	)
	if after-before != 1 {
		t.Fatalf("recovery safety counter delta = %v, want 1", after-before)
	}
}

func operationalCounterValue(t *testing.T, name string, labels map[string]string) float64 {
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
