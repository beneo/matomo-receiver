package main

import (
	"context"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/middlewares/server/recovery"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/hlog"
	hertztracing "github.com/hertz-contrib/obs-opentelemetry/tracing"
	"github.com/hertz-contrib/requestid"

	"github.com/beneo/matomo-receiver/internal/config"
	"github.com/beneo/matomo-receiver/internal/lifecycle"
	"github.com/beneo/matomo-receiver/internal/obs"
)

type trackingSwitch struct {
	state *lifecycle.Readiness
	mu    sync.RWMutex
	next  app.HandlerFunc
}

func newTrackingSwitch(state *lifecycle.Readiness) *trackingSwitch {
	return &trackingSwitch{state: state}
}

func newReceiverHTTPServer(
	cfg config.Config,
	state *lifecycle.Readiness,
	tracking *trackingSwitch,
) *server.Hertz {
	tracer, tracerCfg := hertztracing.NewServerTracer()
	h := server.New(
		server.WithHostPorts(cfg.BindAddr),
		server.WithMaxRequestBodySize(2<<20),
		tracer,
	)
	if trustedCIDRs := parseTrustedCIDRs(cfg.TrustedProxies); len(trustedCIDRs) > 0 {
		opts := app.ClientIPOptions{
			RemoteIPHeaders: []string{"X-Forwarded-For", "X-Real-IP"},
			TrustedCIDRs:    trustedCIDRs,
		}
		h.SetClientIPFunc(app.ClientIPWithOption(opts))
		hlog.Infof("Hertz ClientIP configured with trusted proxies: %s", cfg.TrustedProxies)
	} else {
		hlog.Info("No trusted proxies configured, using RemoteAddr directly")
	}

	h.Use(recovery.Recovery())
	h.Use(hertztracing.ServerMiddleware(tracerCfg))
	h.Use(requestid.New())
	h.Use(loggingMiddleware())
	h.GET("/health", healthHandler())
	h.GET("/healthz", healthHandler())
	h.GET("/ready", readinessHandler(state))
	h.StaticFile("/matomo.js", cfg.MatomoJSPath)
	h.GET(cfg.MetricsPath, obs.MetricsHandler())
	h.GET("/matomo.php", tracking.Handle)
	h.POST("/matomo.php", tracking.Handle)
	h.OPTIONS("/matomo.php", tracking.Handle)
	return h
}

func (s *trackingSwitch) SetTarget(next app.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = next
}

func (s *trackingSwitch) Handle(ctx context.Context, c *app.RequestContext) {
	snapshot := s.state.Snapshot()
	if !snapshot.Ready {
		writeNotReady(c, snapshot.Reason)
		return
	}
	s.mu.RLock()
	next := s.next
	s.mu.RUnlock()
	if next == nil {
		writeNotReady(c, "tracker_unavailable")
		return
	}
	next(ctx, c)
}

func readinessHandler(state *lifecycle.Readiness) app.HandlerFunc {
	return func(_ context.Context, c *app.RequestContext) {
		snapshot := state.Snapshot()
		status := 200
		if !snapshot.Ready {
			status = 503
			c.Response.Header.Set("Retry-After", "1")
		}
		c.JSON(status, map[string]any{
			"ready":  snapshot.Ready,
			"reason": snapshot.Reason,
		})
	}
}

func healthHandler() app.HandlerFunc {
	return func(_ context.Context, c *app.RequestContext) {
		now := time.Now()
		c.JSON(200, map[string]any{
			"status":   "ok",
			"version":  Version,
			"time":     now.Format("2006-01-02 15:04:05"),
			"timezone": now.Location().String(),
		})
	}
}

func writeNotReady(c *app.RequestContext, reason string) {
	c.Response.Header.Set("Retry-After", "1")
	c.JSON(503, map[string]any{
		"status": "not_ready",
		"reason": reason,
	})
}
