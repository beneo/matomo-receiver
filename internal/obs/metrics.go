package obs

import (
	"context"
	"sync"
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

