package handler_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"
	"github.com/cloudwego/hertz/pkg/protocol/consts"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/handler"
	"github.com/beneo/matomo-receiver/internal/ingest"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/beneo/matomo-receiver/internal/tracker"
)

type unusedSink struct{}

func (unusedSink) Insert(_ context.Context, _ []model.Event) error {
	return nil
}

type recordingSink struct {
	batches chan []model.Event
}

type fixedTokenAuthenticator struct {
	validToken string
}

type fixedAuthResultAuthenticator struct {
	result tracker.AuthResult
}

type failingAuthenticator struct {
	err error
}

type staticSiteCache struct {
	site *tracker.Site
	err  error
}

type exactBatchSiteSource struct {
	expected []int64
	sites    map[int64]*tracker.Site
	used     bool
}

type exactAuthFactSource struct {
	expected []tracker.AuthFactQuery
	results  map[tracker.AuthFactQuery]tracker.AuthResult
	used     bool
}

type exactBatchGoalSource struct {
	expected []int64
	goals    map[int64][]*tracker.Goal
	used     bool
}

type exactOrderFactSource struct {
	expected []tracker.OrderKey
	existing map[tracker.OrderKey]bool
	used     bool
}

type sequentialOrderBatchSource struct {
	expected [][]tracker.OrderKey
	calls    int
}

type failSecondSiteCache struct{}

func (failSecondSiteCache) GetSite(_ context.Context, siteID int64) (*tracker.Site, error) {
	if siteID == 2 {
		return nil, errors.New("site source unavailable")
	}
	return &tracker.Site{IDSite: siteID, Timezone: "UTC"}, nil
}

func (failSecondSiteCache) GetGoals(_ context.Context, _ int64) ([]*tracker.Goal, error) {
	return nil, nil
}

func (failSecondSiteCache) GetCustomDimensions(_ context.Context, _ int64) ([]*tracker.CustomDimension, error) {
	return nil, nil
}

type phaseBlockingDeviceDetector struct {
	entered chan struct{}
	release chan struct{}
}

type fixedDeviceDetector struct {
	result tracker.DeviceDetectorResult
}

func (a fixedTokenAuthenticator) Authenticate(_ context.Context, token string, _ int64) (*tracker.AuthResult, error) {
	valid := token == a.validToken
	return &tracker.AuthResult{
		IsValid:        valid,
		HasWriteAccess: valid,
		CanSetIPTime:   valid,
	}, nil
}

func (a fixedAuthResultAuthenticator) Authenticate(_ context.Context, _ string, _ int64) (*tracker.AuthResult, error) {
	result := a.result
	return &result, nil
}

func (a failingAuthenticator) Authenticate(_ context.Context, _ string, _ int64) (*tracker.AuthResult, error) {
	return nil, a.err
}

func (c staticSiteCache) GetSite(_ context.Context, _ int64) (*tracker.Site, error) {
	return c.site, c.err
}

func (staticSiteCache) GetGoals(_ context.Context, _ int64) ([]*tracker.Goal, error) {
	return nil, nil
}

func (staticSiteCache) GetCustomDimensions(_ context.Context, _ int64) ([]*tracker.CustomDimension, error) {
	return nil, nil
}

func (s *exactBatchSiteSource) FindSites(_ context.Context, siteIDs []int64) (map[int64]*tracker.Site, error) {
	if s.used || !slices.Equal(siteIDs, s.expected) {
		return nil, errors.New("site facts were not requested as one exact batch")
	}
	s.used = true
	return s.sites, nil
}

func (s *exactAuthFactSource) FindAuthResults(
	_ context.Context,
	queries []tracker.AuthFactQuery,
) (map[tracker.AuthFactQuery]tracker.AuthResult, error) {
	if s.used || !slices.Equal(queries, s.expected) {
		return nil, errors.New("auth facts were not requested as one exact batch")
	}
	s.used = true
	return s.results, nil
}

func (s *exactBatchGoalSource) FindGoals(_ context.Context, siteIDs []int64) (map[int64][]*tracker.Goal, error) {
	if s.used || !slices.Equal(siteIDs, s.expected) {
		return nil, errors.New("goal facts were not requested as one exact batch")
	}
	s.used = true
	return s.goals, nil
}

func (s *exactOrderFactSource) FindExistingOrders(
	_ context.Context,
	keys []tracker.OrderKey,
) (map[tracker.OrderKey]bool, error) {
	if s.used || !slices.Equal(keys, s.expected) {
		return nil, errors.New("order facts were not requested as one exact batch")
	}
	s.used = true
	return s.existing, nil
}

func (s *sequentialOrderBatchSource) FindExistingOrders(
	_ context.Context,
	keys []tracker.OrderKey,
) (map[tracker.OrderKey]bool, error) {
	if s.calls >= len(s.expected) || !slices.Equal(keys, s.expected[s.calls]) {
		return nil, errors.New("unexpected order fact batch")
	}
	s.calls++
	return map[tracker.OrderKey]bool{}, nil
}

func (d *phaseBlockingDeviceDetector) Parse(_ string) *tracker.DeviceDetectorResult {
	select {
	case d.entered <- struct{}{}:
	default:
	}
	<-d.release
	return &tracker.DeviceDetectorResult{}
}

func (d fixedDeviceDetector) Parse(_ string) *tracker.DeviceDetectorResult {
	result := d.result
	return &result
}

func (s *recordingSink) Insert(ctx context.Context, events []model.Event) error {
	select {
	case s.batches <- slices.Clone(events):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestHTTPIntakeMetricsCountHitsAtTheQueueBoundary(t *testing.T) {
	obs.InitMetrics()
	acceptedBefore := intakeCounterValue(t, "bulk", "accepted")
	invalidBefore := intakeCounterValue(t, "bulk", "invalid")
	rejectedBefore := intakeCounterValue(t, "single", "rejected")
	bulkAdmissionBefore := intakeHistogramCount(t,
		"matomo_receiver_queue_admission_duration_seconds",
		map[string]string{"mode": "bulk", "result": "accepted"},
	)
	singleAdmissionBefore := intakeHistogramCount(t,
		"matomo_receiver_queue_admission_duration_seconds",
		map[string]string{"mode": "single", "result": "full"},
	)

	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{Batcher: batcher})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)
	h.GET("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111","?idsite=0&rec=1","?idsite=1&rec=1&_id=2222222222222222"]}`
	bulkResponse := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()
	if bulkResponse.StatusCode() != consts.StatusOK {
		t.Fatalf("bulk status = %d body=%s, want 200", bulkResponse.StatusCode(), bulkResponse.Body())
	}

	singleResponse := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=3333333333333333",
		nil,
	).Result()
	if singleResponse.StatusCode() != consts.StatusServiceUnavailable {
		t.Fatalf("single status = %d body=%s, want queue-pressure 503", singleResponse.StatusCode(), singleResponse.Body())
	}

	if got := intakeCounterValue(t, "bulk", "accepted") - acceptedBefore; got != 2 {
		t.Fatalf("bulk accepted hit delta = %v, want 2", got)
	}
	if got := intakeCounterValue(t, "bulk", "invalid") - invalidBefore; got != 1 {
		t.Fatalf("bulk invalid hit delta = %v, want 1", got)
	}
	if got := intakeCounterValue(t, "single", "rejected") - rejectedBefore; got != 1 {
		t.Fatalf("single rejected hit delta = %v, want 1", got)
	}
	if got := intakeHistogramCount(t,
		"matomo_receiver_queue_admission_duration_seconds",
		map[string]string{"mode": "bulk", "result": "accepted"},
	) - bulkAdmissionBefore; got != 1 {
		t.Fatalf("bulk accepted admission count delta = %v, want 1", got)
	}
	if got := intakeHistogramCount(t,
		"matomo_receiver_queue_admission_duration_seconds",
		map[string]string{"mode": "single", "result": "full"},
	) - singleAdmissionBefore; got != 1 {
		t.Fatalf("single full admission count delta = %v, want 1", got)
	}
}

func intakeCounterValue(t *testing.T, mode, result string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != "matomo_receiver_intake_hits_total" {
			continue
		}
		for _, metric := range family.Metric {
			labels := map[string]string{}
			for _, pair := range metric.Label {
				labels[pair.GetName()] = pair.GetValue()
			}
			if labels["mode"] == mode && labels["result"] == result && metric.Counter != nil {
				return metric.Counter.GetValue()
			}
		}
	}
	return 0
}

func intakeHistogramCount(t *testing.T, name string, labels map[string]string) uint64 {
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
			if matched && metric.Histogram != nil {
				return metric.Histogram.GetSampleCount()
			}
		}
	}
	return 0
}

func TestBulkQueuePressureEnqueuesNoHits(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)

	if err := batcher.Submit(t.Context(), model.Event{EventID: "already-queued", SiteID: 1}); err != nil {
		t.Fatalf("prefill queue: %v", err)
	}

	tracking := tracker.New(tracker.Config{Batcher: batcher})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone","?idsite=1&rec=1&_id=2222222222222222&url=https%3A%2F%2Fexample.test%2Ftwo"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", response.StatusCode(), consts.StatusServiceUnavailable)
	}

	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("Bulk consumed queue capacity before returning 503: %v", err)
	}

	if got := string(response.Header.Peek("Retry-After")); got == "" {
		t.Fatal("503 response is missing Retry-After")
	}
}

func TestBulkLargerThanTotalQueueCapacityIsDeterministicallyRejected(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{Batcher: batcher})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111","?idsite=1&rec=1&_id=2222222222222222"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d body=%s, want deterministic 413", response.StatusCode(), response.Body())
	}
	if got := string(response.Header.Peek("Retry-After")); got != "" {
		t.Fatalf("oversized request advertised a futile retry: Retry-After=%q", got)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("oversized Bulk partially consumed queue: %v", err)
	}
}

func TestBulkJSONDoesNotRequireContentType(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{Batcher: batcher})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got := string(response.Header.ContentType()); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":1,"invalid":0}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}

	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("tracked Bulk hit was not followed by one free slot: %v", err)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "overflow-probe", SiteID: 1}); !errors.Is(err, ingest.ErrQueueFull) {
		t.Fatalf("queue accepted too many probes, got %v", err)
	}
}

func TestBulkSendImageZeroReturnsNoContentAfterDelivery(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{Batcher: batcher})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&send_image=1&url=https%3A%2F%2Fexample.test%2Fone"],"send_image":0}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
	).Result()

	if response.StatusCode() != consts.StatusNoContent {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusNoContent, response.Body())
	}
	if len(response.Body()) != 0 {
		t.Fatalf("body = %q, want empty", response.Body())
	}

	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("delivered Bulk hit was not followed by one free slot: %v", err)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "overflow-probe", SiteID: 1}); !errors.Is(err, ingest.ErrQueueFull) {
		t.Fatalf("queue accepted too many probes, got %v", err)
	}
}

func TestBulkWithOnlyInvalidRequestsReturnsCountsWithoutDelivery(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{Batcher: batcher})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["","   ","?idsite=not-a-number&rec=1"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":0,"invalid":3}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("invalid Bulk requests consumed queue capacity: %v", err)
	}
}

func TestBulkSentAtDoesNotOverrideServerReceiveTime(t *testing.T) {
	sink := &recordingSink{batches: make(chan []model.Event, 1)}
	batcher := ingest.NewBatcher(sink, 1, time.Hour, 1, time.Second)
	batcher.Start()
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{Batcher: batcher})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone"],"sent_at":"2001-02-03 04:05:06"}`
	before := time.Now()
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
	).Result()
	after := time.Now()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}

	select {
	case batch := <-sink.batches:
		if len(batch) != 1 {
			t.Fatalf("sink batch size = %d, want 1", len(batch))
		}
		if eventTime := batch[0].EventTime; eventTime.Before(before) || eventTime.After(after) {
			t.Fatalf("event time = %v, want server receive window [%v, %v]", eventTime, before, after)
		}
	case <-t.Context().Done():
		t.Fatal("timed out waiting for delivered Bulk hit")
	}
}

func TestBulkOuterTokenOverridesChildTokenBeforeValidation(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	childToken := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	outerToken := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tracking := tracker.New(tracker.Config{
		Batcher:          batcher,
		Authenticator:    fixedTokenAuthenticator{validToken: childToken},
		EnableAuth:       true,
		RequireAuthForIP: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"token_auth":"` + outerToken + `","requests":["?idsite=1&rec=1&_id=1111111111111111&token_auth=` + childToken + `&cip=203.0.113.10&url=https%3A%2F%2Fexample.test%2Fone"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":0,"invalid":1}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("invalid token override consumed queue capacity: %v", err)
	}
}

func TestInvalidTokenWithoutSensitiveOverridesTracksAnonymously(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{
		Batcher:          batcher,
		Authenticator:    fixedTokenAuthenticator{validToken: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
		EnableAuth:       true,
		RequireAuthForIP: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&token_auth=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&url=https%3A%2F%2Fexample.test%2Fone",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusNoContent {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusNoContent, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); !errors.Is(err, ingest.ErrQueueFull) {
		t.Fatalf("anonymous hit was not delivered, probe got %v", err)
	}
}

func TestExcludedBulkHitCountsAsTrackedWithoutDelivery(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)

	exclusions := tracker.NewExclusionCheckerWithParams([]tracker.ParamExclusionRule{
		{ParamName: "url", Patterns: []string{"https://example.test/excluded"}},
	})
	tracking := tracker.New(tracker.Config{
		Batcher:          batcher,
		ExclusionChecker: exclusions,
		EnableExclusions: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fexcluded","?idsite=1&rec=1&_id=2222222222222222&url=https%3A%2F%2Fexample.test%2Fkept"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":2,"invalid":0}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("only one non-excluded hit should consume capacity: %v", err)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "overflow-probe", SiteID: 1}); !errors.Is(err, ingest.ErrQueueFull) {
		t.Fatalf("excluded hit consumed queue capacity, got %v", err)
	}
}

func TestExcludedSingleHitReturnsSuccessWithoutDelivery(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	exclusions := tracker.NewExclusionCheckerWithParams([]tracker.ParamExclusionRule{
		{ParamName: "url", Patterns: []string{"https://example.test/excluded"}},
	})
	tracking := tracker.New(tracker.Config{
		Batcher:          batcher,
		ExclusionChecker: exclusions,
		EnableExclusions: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fexcluded",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusNoContent {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusNoContent, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("excluded Single hit consumed queue capacity: %v", err)
	}
}

func TestHTTPDeliveryDoesNotCreateVisitBeforeWorker(t *testing.T) {
	sink := &recordingSink{batches: make(chan []model.Event, 1)}
	batcher := ingest.NewBatcher(sink, 1, time.Hour, 1, time.Second)
	batcher.Start()
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{
		Batcher:            batcher,
		VisitManager:       tracker.NewVisitManager(tracker.VisitConfig{}),
		EnableVisitManager: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone",
		nil,
	).Result()
	if response.StatusCode() != consts.StatusNoContent {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusNoContent, response.Body())
	}

	select {
	case batch := <-sink.batches:
		if len(batch) != 1 {
			t.Fatalf("sink batch size = %d, want 1", len(batch))
		}
		if batch[0].IDVisit != 0 || batch[0].NewVisit {
			t.Fatalf("HTTP advanced visit state before worker: IDVisit=%d NewVisit=%v", batch[0].IDVisit, batch[0].NewVisit)
		}
	case <-t.Context().Done():
		t.Fatal("timed out waiting for delivered hit")
	}
}

func TestBulkSuperUserResponseIncludesInvalidIndices(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	superUserToken := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	tracking := tracker.New(tracker.Config{
		Batcher: batcher,
		Authenticator: tracker.NewAuthenticator(tracker.AuthConfig{
			AllowAnonymous:  true,
			SuperUserTokens: []string{superUserToken},
		}),
		EnableAuth: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"token_auth":"` + superUserToken + `","requests":["?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone","?idsite=not-a-number&rec=1"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":1,"invalid":1,"invalid_indices":[1]}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestBulkAdminResponseDoesNotIncludeInvalidIndices(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{
		Batcher: batcher,
		Authenticator: fixedAuthResultAuthenticator{result: tracker.AuthResult{
			IsValid:        true,
			HasAdminAccess: true,
			HasWriteAccess: true,
			CanSetIPTime:   true,
		}},
		EnableAuth: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"token_auth":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","requests":["?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone","?idsite=not-a-number&rec=1"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":1,"invalid":1}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestUnknownWellFormedTokenCannotAuthorizeIPOverride(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{
		Batcher: batcher,
		Authenticator: tracker.NewAuthenticator(tracker.AuthConfig{
			AllowAnonymous: true,
		}),
		EnableAuth:       true,
		RequireAuthForIP: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&token_auth=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&cip=203.0.113.10&url=https%3A%2F%2Fexample.test%2Fone",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusBadRequest, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("unknown token with protected override consumed queue capacity: %v", err)
	}
}

func TestTokenCacheMissUsesFactSourceBeforeAuthorizingIPOverride(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	token := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	query := tracker.AuthFactQuery{Token: token, SiteID: 1}
	source := &exactAuthFactSource{
		expected: []tracker.AuthFactQuery{query},
		results: map[tracker.AuthFactQuery]tracker.AuthResult{
			query: {
				IsValid:        true,
				HasWriteAccess: true,
				CanSetIPTime:   true,
			},
		},
	}
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{
		Batcher: batcher,
		Authenticator: tracker.NewAuthenticator(tracker.AuthConfig{
			TokenCache:     cache.NewTokenAuthCache(redisClient, time.Minute),
			FactSource:     source,
			AllowAnonymous: true,
		}),
		EnableAuth:       true,
		RequireAuthForIP: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&token_auth="+token+"&cip=203.0.113.10&url=https%3A%2F%2Fexample.test%2Fone",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusNoContent {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusNoContent, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); !errors.Is(err, ingest.ErrQueueFull) {
		t.Fatalf("fact-backed hit was not delivered, probe got %v", err)
	}
}

func TestBulkResolvesTokenPermissionsInOneFactSourceBatch(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	token := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	globalQuery := tracker.AuthFactQuery{Token: token, SiteID: 0}
	siteOneQuery := tracker.AuthFactQuery{Token: token, SiteID: 1}
	siteTwoQuery := tracker.AuthFactQuery{Token: token, SiteID: 2}
	writeResult := tracker.AuthResult{IsValid: true, HasWriteAccess: true, CanSetIPTime: true}
	source := &exactAuthFactSource{
		expected: []tracker.AuthFactQuery{globalQuery, siteOneQuery, siteTwoQuery},
		results: map[tracker.AuthFactQuery]tracker.AuthResult{
			globalQuery:  {IsValid: true},
			siteOneQuery: writeResult,
			siteTwoQuery: writeResult,
		},
	}
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{
		Batcher: batcher,
		Authenticator: tracker.NewAuthenticator(tracker.AuthConfig{
			TokenCache:     cache.NewTokenAuthCache(redisClient, time.Minute),
			FactSource:     source,
			AllowAnonymous: true,
		}),
		EnableAuth:       true,
		RequireAuthForIP: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"token_auth":"` + token + `","requests":["?idsite=1&rec=1&_id=1111111111111111&cip=203.0.113.1&url=https%3A%2F%2Fexample.test%2Fone","?idsite=2&rec=1&_id=2222222222222222&cip=203.0.113.2&url=https%3A%2F%2Fexample.test%2Ftwo"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":2,"invalid":0}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestAuthenticationFactSourceFailureReturnsServiceUnavailable(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{
		Batcher:       batcher,
		Authenticator: failingAuthenticator{err: errors.New("identity store unavailable")},
		EnableAuth:    true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&token_auth=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&url=https%3A%2F%2Fexample.test%2Fone",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusServiceUnavailable, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("fact-source failure consumed queue capacity: %v", err)
	}
}

func TestBulkAuthenticationFactSourceFailureReturnsServiceUnavailable(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{
		Batcher:       batcher,
		Authenticator: failingAuthenticator{err: errors.New("identity store unavailable")},
		EnableAuth:    true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"token_auth":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","requests":["?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone","?idsite=1&rec=1&_id=2222222222222222&url=https%3A%2F%2Fexample.test%2Ftwo"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusServiceUnavailable, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe-1", SiteID: 1}); err != nil {
		t.Fatalf("Bulk fact-source failure consumed queue capacity: %v", err)
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe-2", SiteID: 1}); err != nil {
		t.Fatalf("Bulk fact-source failure consumed queue capacity: %v", err)
	}
}

func TestUnknownSiteIsRejectedBeforeDelivery(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{
		Batcher:   batcher,
		SiteCache: staticSiteCache{},
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=999&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusBadRequest, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("unknown site consumed queue capacity: %v", err)
	}
}

func TestBulkResolvesDistinctSitesInOneFactSourceBatch(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	source := &exactBatchSiteSource{
		expected: []int64{1, 2},
		sites: map[int64]*tracker.Site{
			1: {IDSite: 1, Timezone: "UTC"},
			2: {IDSite: 2, Timezone: "UTC"},
		},
	}
	siteCache := tracker.NewSiteCache(cache.NewSiteCacheStore(redisClient, time.Minute), source)
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{Batcher: batcher, SiteCache: siteCache})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&url=https%3A%2F%2Fexample.test%2Fone","?idsite=2&rec=1&_id=2222222222222222&url=https%3A%2F%2Fexample.test%2Ftwo"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":2,"invalid":0}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestUnknownManualGoalIsRejectedBeforeDelivery(t *testing.T) {
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)

	tracking := tracker.New(tracker.Config{
		Batcher:     batcher,
		SiteCache:   staticSiteCache{site: &tracker.Site{IDSite: 1, Timezone: "UTC"}},
		EnableGoals: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&idgoal=42&url=https%3A%2F%2Fexample.test%2Fgoal",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusBadRequest, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("unknown manual goal consumed queue capacity: %v", err)
	}
}

func TestManualGoalCacheMissUsesFactSourceBeforeDelivery(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	siteSource := &exactBatchSiteSource{
		expected: []int64{1},
		sites:    map[int64]*tracker.Site{1: {IDSite: 1, Timezone: "UTC"}},
	}
	goalSource := &exactBatchGoalSource{
		expected: []int64{1},
		goals: map[int64][]*tracker.Goal{
			1: {{IDGoal: 42, IDSite: 1, MatchType: "manually"}},
		},
	}
	siteCache := tracker.NewSiteCacheWithFactSources(
		cache.NewSiteCacheStore(redisClient, time.Minute),
		siteSource,
		goalSource,
	)
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{
		Batcher:     batcher,
		SiteCache:   siteCache,
		EnableGoals: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&idgoal=42&url=https%3A%2F%2Fexample.test%2Fgoal",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusNoContent {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusNoContent, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); !errors.Is(err, ingest.ErrQueueFull) {
		t.Fatalf("fact-backed manual goal was not delivered, probe got %v", err)
	}
}

func TestBulkResolvesManualGoalsInOneFactSourceBatch(t *testing.T) {
	redisServer := miniredis.RunT(t)
	redisClient, err := cache.NewRedisClient(cache.RedisConfig{Addr: redisServer.Addr()})
	if err != nil {
		t.Fatalf("create Redis client: %v", err)
	}
	t.Cleanup(func() { _ = redisClient.Close() })

	siteSource := &exactBatchSiteSource{
		expected: []int64{1, 2},
		sites: map[int64]*tracker.Site{
			1: {IDSite: 1, Timezone: "UTC"},
			2: {IDSite: 2, Timezone: "UTC"},
		},
	}
	goalSource := &exactBatchGoalSource{
		expected: []int64{1, 2},
		goals: map[int64][]*tracker.Goal{
			1: {{IDGoal: 41, IDSite: 1, MatchType: "manually"}},
			2: {{IDGoal: 42, IDSite: 2, MatchType: "manually"}},
		},
	}
	siteCache := tracker.NewSiteCacheWithFactSources(
		cache.NewSiteCacheStore(redisClient, time.Minute),
		siteSource,
		goalSource,
	)
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{
		Batcher:     batcher,
		SiteCache:   siteCache,
		EnableGoals: true,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&idgoal=41&url=https%3A%2F%2Fexample.test%2Fone","?idsite=2&rec=1&_id=2222222222222222&idgoal=42&url=https%3A%2F%2Fexample.test%2Ftwo"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":2,"invalid":0}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestExistingOrderIsRejectedBeforeDelivery(t *testing.T) {
	key := tracker.OrderKey{SiteID: 1, OrderID: "ORDER-1"}
	source := &exactOrderFactSource{
		expected: []tracker.OrderKey{key},
		existing: map[tracker.OrderKey]bool{key: true},
	}
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{
		Batcher:    batcher,
		SiteCache:  staticSiteCache{site: &tracker.Site{IDSite: 1, Timezone: "UTC"}},
		OrderGuard: tracker.NewOrderGuard(source),
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&idgoal=0&ec_id=ORDER-1&revenue=10&url=https%3A%2F%2Fexample.test%2Forder",
		nil,
	).Result()

	if response.StatusCode() != consts.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusBadRequest, response.Body())
	}
	if err := batcher.Submit(t.Context(), model.Event{EventID: "capacity-probe", SiteID: 1}); err != nil {
		t.Fatalf("existing order consumed queue capacity: %v", err)
	}
}

func TestQueueRejectionReleasesOrderReservation(t *testing.T) {
	key := tracker.OrderKey{SiteID: 1, OrderID: "ORDER-RETRY"}
	source := &sequentialOrderBatchSource{
		expected: [][]tracker.OrderKey{{key}, {key}},
	}
	sink := &recordingSink{batches: make(chan []model.Event, 2)}
	batcher := ingest.NewBatcher(sink, 1, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)
	if err := batcher.Submit(t.Context(), model.Event{EventID: "already-queued", SiteID: 1}); err != nil {
		t.Fatalf("prefill queue: %v", err)
	}

	tracking := tracker.New(tracker.Config{
		Batcher:    batcher,
		SiteCache:  staticSiteCache{site: &tracker.Site{IDSite: 1, Timezone: "UTC"}},
		OrderGuard: tracker.NewOrderGuard(source),
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)
	path := "/matomo.php?idsite=1&rec=1&_id=1111111111111111&idgoal=0&ec_id=ORDER-RETRY&revenue=10&url=https%3A%2F%2Fexample.test%2Forder"

	first := ut.PerformRequest(h.Engine, "GET", path, nil).Result()
	if first.StatusCode() != consts.StatusServiceUnavailable {
		t.Fatalf("first status = %d, want %d; body=%s", first.StatusCode(), consts.StatusServiceUnavailable, first.Body())
	}

	batcher.Start()
	select {
	case <-sink.batches:
	case <-t.Context().Done():
		t.Fatal("timed out waiting for prefilled queue item to drain")
	}

	second := ut.PerformRequest(h.Engine, "GET", path, nil).Result()
	if second.StatusCode() != consts.StatusNoContent {
		t.Fatalf("second status = %d, want %d; body=%s", second.StatusCode(), consts.StatusNoContent, second.Body())
	}
}

func TestBulkResolvesOrdersInOneFactSourceBatch(t *testing.T) {
	firstKey := tracker.OrderKey{SiteID: 1, OrderID: "ORDER-1"}
	secondKey := tracker.OrderKey{SiteID: 1, OrderID: "ORDER-2"}
	source := &exactOrderFactSource{
		expected: []tracker.OrderKey{firstKey, secondKey},
		existing: map[tracker.OrderKey]bool{},
	}
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{
		Batcher:    batcher,
		SiteCache:  staticSiteCache{site: &tracker.Site{IDSite: 1, Timezone: "UTC"}},
		OrderGuard: tracker.NewOrderGuard(source),
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)

	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&idgoal=0&ec_id=ORDER-1&revenue=10&url=https%3A%2F%2Fexample.test%2Fone","?idsite=1&rec=1&_id=2222222222222222&idgoal=0&ec_id=ORDER-2&revenue=20&url=https%3A%2F%2Fexample.test%2Ftwo"]}`
	response := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()

	if response.StatusCode() != consts.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusOK, response.Body())
	}
	if got, want := string(response.Body()), `{"status":"success","tracked":2,"invalid":0}`; got != want {
		t.Fatalf("body = %s, want %s", got, want)
	}
}

func TestBulkSystemFailureReleasesEarlierOrderReservations(t *testing.T) {
	firstKey := tracker.OrderKey{SiteID: 1, OrderID: "ORDER-FIRST"}
	secondKey := tracker.OrderKey{SiteID: 2, OrderID: "ORDER-SECOND"}
	source := &sequentialOrderBatchSource{expected: [][]tracker.OrderKey{
		{firstKey, secondKey},
		{firstKey},
	}}
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 2, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{
		Batcher:    batcher,
		SiteCache:  failSecondSiteCache{},
		OrderGuard: tracker.NewOrderGuard(source),
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.POST("/matomo.php", adapter.Handle)
	h.GET("/matomo.php", adapter.Handle)
	body := `{"requests":["?idsite=1&rec=1&_id=1111111111111111&idgoal=0&ec_id=ORDER-FIRST&revenue=10","?idsite=2&rec=1&_id=2222222222222222&idgoal=0&ec_id=ORDER-SECOND&revenue=20"]}`
	failed := ut.PerformRequest(
		h.Engine,
		"POST",
		"/matomo.php",
		&ut.Body{Body: bytes.NewBufferString(body), Len: len(body)},
		ut.Header{Key: "Content-Type", Value: "application/json"},
	).Result()
	if failed.StatusCode() != consts.StatusServiceUnavailable {
		t.Fatalf("bulk status = %d body=%s, want 503", failed.StatusCode(), failed.Body())
	}

	retry := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&idgoal=0&ec_id=ORDER-FIRST&revenue=10",
		nil,
	).Result()
	if retry.StatusCode() != consts.StatusNoContent {
		t.Fatalf("retry status = %d body=%s, want released reservation", retry.StatusCode(), retry.Body())
	}
}

func TestHTTPDeliveryDoesNotRunDeviceEnrichmentBeforeWorker(t *testing.T) {
	detector := &phaseBlockingDeviceDetector{
		entered: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	t.Cleanup(func() { close(detector.release) })
	batcher := ingest.NewBatcher(unusedSink{}, 10, time.Hour, 1, time.Second)
	t.Cleanup(batcher.Close)
	tracking := tracker.New(tracker.Config{
		Batcher:        batcher,
		DeviceDetector: detector,
	})
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	type httpResult struct {
		status int
		body   string
	}
	responses := make(chan httpResult, 1)
	go func() {
		response := ut.PerformRequest(
			h.Engine,
			"GET",
			"/matomo.php?idsite=1&rec=1&_id=1111111111111111&ua=blocking-agent&url=https%3A%2F%2Fexample.test%2Fone",
			nil,
		).Result()
		responses <- httpResult{status: response.StatusCode(), body: string(response.Body())}
	}()

	select {
	case result := <-responses:
		if result.status != consts.StatusNoContent {
			t.Fatalf("status = %d, want %d; body=%s", result.status, consts.StatusNoContent, result.body)
		}
	case <-detector.entered:
		t.Fatal("HTTP path invoked device enrichment before Worker")
	case <-t.Context().Done():
		t.Fatal("timed out waiting for HTTP delivery")
	}
}

func TestWorkerEnrichesDeviceBeforeSink(t *testing.T) {
	sink := &recordingSink{batches: make(chan []model.Event, 1)}
	batcher := ingest.NewBatcher(sink, 1, time.Hour, 1, time.Second)
	tracking := tracker.New(tracker.Config{
		Batcher: batcher,
		DeviceDetector: fixedDeviceDetector{result: tracker.DeviceDetectorResult{
			BrowserShortName: "WK",
			BrowserVersion:   "1.2.3",
			OSShortName:      "TDD",
			OSVersion:        "4.5.6",
			DeviceType:       7,
			Brand:            "Worker",
			Model:            "Async",
			BrowserEngine:    "Queue",
			ClientTypeInt:    2,
		}},
	})
	batcher.Start()
	t.Cleanup(batcher.Close)
	adapter := handler.NewTrackerAdapter(tracking)
	h := server.New()
	h.GET("/matomo.php", adapter.Handle)

	response := ut.PerformRequest(
		h.Engine,
		"GET",
		"/matomo.php?idsite=1&rec=1&_id=1111111111111111&ua=worker-agent&url=https%3A%2F%2Fexample.test%2Fone",
		nil,
	).Result()
	if response.StatusCode() != consts.StatusNoContent {
		t.Fatalf("status = %d, want %d; body=%s", response.StatusCode(), consts.StatusNoContent, response.Body())
	}

	select {
	case events := <-sink.batches:
		if len(events) != 1 {
			t.Fatalf("sink event count = %d, want 1", len(events))
		}
		event := events[0]
		if event.ConfigBrowserName != "WK" ||
			event.ConfigBrowserVersion != "1.2.3" ||
			event.ConfigOS != "TDD" ||
			event.ConfigOSVersion != "4.5.6" ||
			event.ConfigDeviceType != 7 ||
			event.ConfigDeviceBrand != "Worker" ||
			event.ConfigDeviceModel != "Async" ||
			event.ConfigBrowserEngine != "Queue" ||
			event.ConfigClientType != 2 {
			t.Fatalf("sink received event before Worker enrichment: %+v", event)
		}
	case <-t.Context().Done():
		t.Fatal("timed out waiting for enriched event")
	}
}
