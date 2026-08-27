package obs

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/expfmt"
)

var (
	initOnce sync.Once

	requestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_requests_total",
			Help: "Total number of tracking requests received.",
		},
		[]string{"mode", "status"},
	)
	requestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "matomo_receiver_request_duration_seconds",
			Help:    "Duration of tracking request processing.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"mode"},
	)
	batchTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_batch_total",
			Help: "Total batch insert attempts.",
		},
		[]string{"result"},
	)
	batchDuration = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Name:    "matomo_receiver_batch_duration_seconds",
			Help:    "Duration of batch insert operations.",
			Buckets: prometheus.DefBuckets,
		},
	)
	batchItems = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Name:    "matomo_receiver_batch_items",
			Help:    "Number of events per batch insert.",
			Buckets: []float64{1, 10, 50, 100, 200, 500, 1000},
		},
	)
	intakeHitsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_intake_hits_total",
			Help: "Tracking hits accepted, rejected, or found invalid at HTTP intake.",
		},
		[]string{"mode", "result"},
	)
	queueAdmissionDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "matomo_receiver_queue_admission_duration_seconds",
			Help:    "Time spent attempting request-atomic queue admission.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"mode", "result"},
	)
	batchTranslationAttempts = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_batch_translation_attempts_total",
			Help: "Batch translation attempts by result.",
		},
		[]string{"result"},
	)
	batchTranslationDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "matomo_receiver_batch_translation_duration_seconds",
			Help:    "Duration of each Batch translation attempt.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"result"},
	)
	badHitsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_bad_hits_total",
			Help: "Whole hits isolated before fixed Batch payload creation by bounded reason.",
		},
		[]string{"reason"},
	)
	queueDepth = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_queue_depth",
			Help: "Current number of untranslated hits in the in-process queue.",
		},
	)
	queueCapacity = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_queue_capacity",
			Help: "Configured capacity of the in-process hit queue.",
		},
	)
	queueOldestHitAt  atomic.Int64
	queueOldestHitAge = prometheus.NewGaugeFunc(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_queue_oldest_hit_age_seconds",
			Help: "Age of the oldest untranslated queued hit.",
		},
		func() float64 {
			return ageSinceUnixNano(queueOldestHitAt.Load())
		},
	)
	streamLoadAttempts = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_stream_load_attempts_total",
			Help: "Ordinary synchronous Stream Load attempts by write type and result.",
		},
		[]string{"write_type", "result", "retry"},
	)
	streamLoadRows = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_stream_load_rows_total",
			Help: "Rows carried by Stream Load attempts by write type and result.",
		},
		[]string{"write_type", "result"},
	)
	streamLoadUnexpectedFilteredRows = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_stream_load_unexpected_filtered_rows_total",
			Help: "Rows unexpectedly filtered after local validation, by write type.",
		},
		[]string{"write_type"},
	)
	streamLoadDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "matomo_receiver_stream_load_duration_seconds",
			Help:    "Duration of each ordinary synchronous Stream Load attempt.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"write_type", "result"},
	)
	streamLoadLastSuccess = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_stream_load_last_success_timestamp",
			Help: "Unix timestamp of the last terminal successful write by Stream Load type.",
		},
		[]string{"write_type"},
	)
	lastSuccessfulFlush = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_last_successful_flush_timestamp",
			Help: "Unix timestamp of the last Batch whose required writes and state publication completed.",
		},
	)
	recoveryRecordPresent = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_recovery_record_present",
			Help: "Whether a durable translated current-Batch recovery record exists.",
		},
	)
	recoveryRecordHits = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_recovery_record_hits",
			Help: "Source hit count in the current recovery record.",
		},
	)
	recoveryRecordRawBytes = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_recovery_record_raw_bytes",
			Help: "Uncompressed JSON size of the current recovery record.",
		},
	)
	recoveryRecordStoredBytes = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_recovery_record_stored_bytes",
			Help: "Compressed Redis value size of the current recovery record.",
		},
	)
	recoveryRecordCreatedAt atomic.Int64
	recoveryRecordAge       = prometheus.NewGaugeFunc(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_recovery_record_age_seconds",
			Help: "Age of the current durable recovery record.",
		},
		func() float64 {
			return ageSinceUnixNano(recoveryRecordCreatedAt.Load())
		},
	)
	recoveryOperations = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_recovery_operations_total",
			Help: "Recovery record operations by operation and result.",
		},
		[]string{"operation", "result"},
	)
	recoveryOperationDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "matomo_receiver_recovery_operation_duration_seconds",
			Help:    "Duration of recovery record operations.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"operation"},
	)
	recoverySafetyLimitExceeded = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_recovery_safety_limit_exceeded_total",
			Help: "Recovery records blocked because raw or stored size exceeded the configured safety bound.",
		},
		[]string{"limit"},
	)
	singleWriterLeaseHeld = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_single_writer_lease_held",
			Help: "Whether this process currently owns the Redis single-writer lease.",
		},
	)
	singleWriterLeaseEvents = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_single_writer_lease_events_total",
			Help: "Single-writer lease lifecycle events.",
		},
		[]string{"event"},
	)
	readyGauge = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_ready",
			Help: "Whether this process currently accepts tracking hits.",
		},
	)
	readinessTransitions = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_readiness_transitions_total",
			Help: "Readiness state transitions by bounded reason.",
		},
		[]string{"ready", "reason"},
	)
	shutdownHits = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_shutdown_hits_total",
			Help: "Hits remaining at shutdown classified by recoverability and final loss.",
		},
		[]string{"classification"},
	)

	// GeoIP metrics
	geoIPLookupsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_geoip_lookups_total",
			Help: "Total GeoIP lookups by result.",
		},
		[]string{"result"}, // "hit", "miss", "error", "disabled"
	)
	geoIPCacheHits = prometheus.NewCounter(
		prometheus.CounterOpts{
			Name: "matomo_receiver_geoip_cache_hits_total",
			Help: "GeoIP cache hits.",
		},
	)
	geoIPCacheMisses = prometheus.NewCounter(
		prometheus.CounterOpts{
			Name: "matomo_receiver_geoip_cache_misses_total",
			Help: "GeoIP cache misses.",
		},
	)
	geoIPCacheSize = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_geoip_cache_size",
			Help: "Current GeoIP cache size.",
		},
	)
	geoIPReloadTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_geoip_reload_total",
			Help: "GeoIP database reload attempts by result.",
		},
		[]string{"result"}, // "success", "error"
	)
	geoIPUpdateTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "matomo_receiver_geoip_update_total",
			Help: "GeoIP database download attempts by result.",
		},
		[]string{"result"}, // "success", "error"
	)
	geoIPLastUpdateTime = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_geoip_last_update_timestamp",
			Help: "Timestamp of last successful GeoIP database update.",
		},
	)
	geoIPDatabaseAge = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "matomo_receiver_geoip_database_age_seconds",
			Help: "Age of current GeoIP database in seconds.",
		},
	)
)

// InitMetrics registers all Prometheus collectors; safe to call once at startup.
func InitMetrics() {
	initOnce.Do(func() {
		prometheus.MustRegister(
			requestsTotal, requestDuration, batchTotal, batchDuration, batchItems,
			intakeHitsTotal, queueAdmissionDuration,
			batchTranslationAttempts, batchTranslationDuration, badHitsTotal,
			queueDepth, queueCapacity, queueOldestHitAge,
			streamLoadAttempts, streamLoadRows, streamLoadUnexpectedFilteredRows,
			streamLoadDuration, streamLoadLastSuccess,
			lastSuccessfulFlush, recoveryRecordPresent, recoveryRecordHits,
			recoveryRecordRawBytes, recoveryRecordStoredBytes, recoveryRecordAge,
			recoveryOperations, recoveryOperationDuration, recoverySafetyLimitExceeded,
			singleWriterLeaseHeld, singleWriterLeaseEvents, readyGauge, readinessTransitions,
			shutdownHits,
			geoIPLookupsTotal, geoIPCacheHits, geoIPCacheMisses, geoIPCacheSize,
			geoIPReloadTotal, geoIPUpdateTotal, geoIPLastUpdateTime, geoIPDatabaseAge,
		)
	})
}

// MetricsHandler renders Prometheus metrics in text format.
func MetricsHandler() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		mfs, err := prometheus.DefaultGatherer.Gather()
		if err != nil {
			c.SetStatusCode(500)
			c.SetBodyString(err.Error())
			return
		}
		c.Response.Header.SetContentType("text/plain; version=0.0.4; charset=utf-8")
		enc := expfmt.NewEncoder(c.Response.BodyWriter(), expfmt.FmtText)
		for _, mf := range mfs {
			if err := enc.Encode(mf); err != nil {
				c.SetStatusCode(500)
				return
			}
		}
	}
}

// ObserveRequest records request metrics.
func ObserveRequest(mode string, success bool, dur time.Duration) {
	status := "error"
	if success {
		status = "ok"
	}
	requestsTotal.WithLabelValues(mode, status).Inc()
	requestDuration.WithLabelValues(mode).Observe(dur.Seconds())
}

// ObserveBatch records batch insert metrics.
func ObserveBatch(size int, err error, dur time.Duration) {
	result := "ok"
	if err != nil {
		result = "error"
	}
	batchTotal.WithLabelValues(result).Inc()
	batchDuration.Observe(dur.Seconds())
	batchItems.Observe(float64(size))
}

func ObserveIntakeHits(mode, result string, count int) {
	if count <= 0 {
		return
	}
	intakeHitsTotal.WithLabelValues(mode, result).Add(float64(count))
}

func ObserveQueueAdmission(mode, result string, dur time.Duration) {
	queueAdmissionDuration.WithLabelValues(mode, result).Observe(dur.Seconds())
}

func ObserveBatchTranslation(result string, dur time.Duration) {
	batchTranslationAttempts.WithLabelValues(result).Inc()
	batchTranslationDuration.WithLabelValues(result).Observe(dur.Seconds())
}

func ObserveBadHits(reason string, count int) {
	if count <= 0 {
		return
	}
	badHitsTotal.WithLabelValues(reason).Add(float64(count))
}

func SetQueueState(depth, capacity int, oldestAge time.Duration) {
	queueDepth.Set(float64(depth))
	queueCapacity.Set(float64(capacity))
	if depth <= 0 {
		queueOldestHitAt.Store(0)
		return
	}
	age := oldestAge.Seconds()
	if age < 0 {
		oldestAge = 0
	}
	queueOldestHitAt.Store(time.Now().Add(-oldestAge).UnixNano())
}

func ObserveStreamLoad(writeType, result string, retry bool, rows int, dur time.Duration) {
	retryLabel := "false"
	if retry {
		retryLabel = "true"
	}
	streamLoadAttempts.WithLabelValues(writeType, result, retryLabel).Inc()
	if rows > 0 {
		streamLoadRows.WithLabelValues(writeType, result).Add(float64(rows))
	}
	streamLoadDuration.WithLabelValues(writeType, result).Observe(dur.Seconds())
	if result == "success" || result == "publish_timeout" || result == "label_finished" {
		streamLoadLastSuccess.WithLabelValues(writeType).SetToCurrentTime()
	}
}

func ObserveUnexpectedFilteredRows(writeType string, rows int64) {
	if rows <= 0 {
		return
	}
	streamLoadUnexpectedFilteredRows.WithLabelValues(writeType).Add(float64(rows))
}

func SetLastSuccessfulFlush(at time.Time) {
	if at.IsZero() {
		return
	}
	lastSuccessfulFlush.Set(float64(at.UnixNano()) / float64(time.Second))
}

func SetRecoveryRecord(present bool, hits, rawBytes, storedBytes int, age time.Duration) {
	if !present {
		recoveryRecordPresent.Set(0)
		recoveryRecordHits.Set(0)
		recoveryRecordRawBytes.Set(0)
		recoveryRecordStoredBytes.Set(0)
		recoveryRecordCreatedAt.Store(0)
		return
	}
	recoveryRecordPresent.Set(1)
	recoveryRecordHits.Set(float64(hits))
	recoveryRecordRawBytes.Set(float64(rawBytes))
	recoveryRecordStoredBytes.Set(float64(storedBytes))
	if age < 0 {
		age = 0
	}
	recoveryRecordCreatedAt.Store(time.Now().Add(-age).UnixNano())
}

func ageSinceUnixNano(unixNano int64) float64 {
	if unixNano <= 0 {
		return 0
	}
	age := time.Since(time.Unix(0, unixNano)).Seconds()
	if age < 0 {
		return 0
	}
	return age
}

func ObserveRecovery(operation, result string, dur time.Duration) {
	recoveryOperations.WithLabelValues(operation, result).Inc()
	recoveryOperationDuration.WithLabelValues(operation).Observe(dur.Seconds())
}

func ObserveRecoverySafetyLimitExceeded(limit string) {
	recoverySafetyLimitExceeded.WithLabelValues(limit).Inc()
}

func SetLeaseHeld(held bool) {
	if held {
		singleWriterLeaseHeld.Set(1)
		return
	}
	singleWriterLeaseHeld.Set(0)
}

func ObserveLeaseEvent(event string) {
	singleWriterLeaseEvents.WithLabelValues(event).Inc()
}

func SetReadiness(ready bool, reason string) {
	readyLabel := "false"
	if ready {
		readyGauge.Set(1)
		readyLabel = "true"
	} else {
		readyGauge.Set(0)
	}
	readinessTransitions.WithLabelValues(readyLabel, reason).Inc()
}

func ObserveShutdownHits(classification string, count int) {
	if count <= 0 {
		return
	}
	shutdownHits.WithLabelValues(classification).Add(float64(count))
}

// GeoIP metrics helper functions

// ObserveGeoIPLookup records a GeoIP lookup result.
// result: "hit" (found), "miss" (not found), "error", "disabled"
func ObserveGeoIPLookup(result string) {
	geoIPLookupsTotal.WithLabelValues(result).Inc()
}

// ObserveGeoIPCacheHit records a cache hit.
func ObserveGeoIPCacheHit() {
	geoIPCacheHits.Inc()
}

// ObserveGeoIPCacheMiss records a cache miss.
func ObserveGeoIPCacheMiss() {
	geoIPCacheMisses.Inc()
}

// SetGeoIPCacheSize sets the current cache size.
func SetGeoIPCacheSize(size int) {
	geoIPCacheSize.Set(float64(size))
}

// ObserveGeoIPReload records a reload attempt.
// result: "success" or "error"
func ObserveGeoIPReload(success bool) {
	result := "error"
	if success {
		result = "success"
	}
	geoIPReloadTotal.WithLabelValues(result).Inc()
}

// ObserveGeoIPUpdate records a database download attempt.
// result: "success" or "error"
func ObserveGeoIPUpdate(success bool) {
	result := "error"
	if success {
		result = "success"
	}
	geoIPUpdateTotal.WithLabelValues(result).Inc()
}

// SetGeoIPLastUpdateTime sets the last successful update timestamp.
func SetGeoIPLastUpdateTime() {
	geoIPLastUpdateTime.SetToCurrentTime()
}

// SetGeoIPDatabaseAge sets the database age in seconds.
func SetGeoIPDatabaseAge(ageSeconds float64) {
	geoIPDatabaseAge.Set(ageSeconds)
}
