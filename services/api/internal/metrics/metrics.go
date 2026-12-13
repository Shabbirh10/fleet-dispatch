// Package metrics owns the Prometheus registry and all custom instruments.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Metrics is the set of instruments exposed at /metrics. A nil *Metrics is not
// used; construct with New().
type Metrics struct {
	Registry *prometheus.Registry

	HTTPRequests        *prometheus.CounterVec
	HTTPDuration        *prometheus.HistogramVec
	DispatchLatency     prometheus.Histogram
	DispatchAttempts    *prometheus.CounterVec
	GeoMatchRequests    *prometheus.CounterVec
	GeoMatchCandidates  prometheus.Histogram
	ActiveWSConnections prometheus.Gauge
	OrderTransitions    *prometheus.CounterVec
	RateLimitRejections prometheus.Counter
	UsageEvents         *prometheus.CounterVec
	StaleEvictions      prometheus.Counter
	WorkerEvents        *prometheus.CounterVec
	WebhookDeliveries   *prometheus.CounterVec
	BuildInfo           *prometheus.GaugeVec
}

// New builds and registers the full instrument set on a private registry.
func New(service, version, env string) *Metrics {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	m := &Metrics{
		Registry: reg,
		HTTPRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "waypoint", Subsystem: "http", Name: "requests_total",
			Help: "HTTP requests by route, method and status.",
		}, []string{"route", "method", "status"}),
		HTTPDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "waypoint", Subsystem: "http", Name: "request_duration_seconds",
			Help: "HTTP request latency.", Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5},
		}, []string{"route", "method"}),
		DispatchLatency: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "waypoint", Subsystem: "dispatch", Name: "latency_seconds",
			Help:    "Time to complete a nearest-driver matching attempt.",
			Buckets: []float64{.002, .005, .01, .025, .05, .1, .25, .5, 1, 2},
		}),
		DispatchAttempts: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "waypoint", Subsystem: "dispatch", Name: "attempts_total",
			Help: "Dispatch matching attempts by result.",
		}, []string{"result"}),
		GeoMatchRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "waypoint", Subsystem: "geo", Name: "match_requests_total",
			Help: "Geo proximity queries by result.",
		}, []string{"result"}),
		GeoMatchCandidates: prometheus.NewHistogram(prometheus.HistogramOpts{
			Namespace: "waypoint", Subsystem: "geo", Name: "match_candidates",
			Help:    "Number of candidates returned by geo matching.",
			Buckets: []float64{0, 1, 2, 5, 10, 25, 50, 100},
		}),
		ActiveWSConnections: prometheus.NewGauge(prometheus.GaugeOpts{
			Namespace: "waypoint", Subsystem: "ws", Name: "active_connections",
			Help: "Currently connected WebSocket clients.",
		}),
		OrderTransitions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "waypoint", Subsystem: "orders", Name: "state_transitions_total",
			Help: "Order state transitions.",
		}, []string{"from", "to"}),
		RateLimitRejections: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "waypoint", Name: "rate_limit_rejections_total",
			Help: "Requests rejected by per-tenant rate limiting.",
		}),
		UsageEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "waypoint", Subsystem: "usage", Name: "events_total",
			Help: "Metered usage events.",
		}, []string{"metric"}),
		StaleEvictions: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: "waypoint", Subsystem: "drivers", Name: "stale_evictions_total",
			Help: "Drivers evicted after missing heartbeats.",
		}),
		WorkerEvents: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "waypoint", Subsystem: "worker", Name: "stream_events_total",
			Help: "Async stream events processed by result.",
		}, []string{"result"}),
		WebhookDeliveries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: "waypoint", Subsystem: "webhooks", Name: "deliveries_total",
			Help: "Webhook deliveries by result.",
		}, []string{"result"}),
		BuildInfo: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: "waypoint", Name: "build_info",
			Help: "Build metadata.",
		}, []string{"service", "version", "env"}),
	}

	reg.MustRegister(
		m.HTTPRequests, m.HTTPDuration, m.DispatchLatency, m.DispatchAttempts,
		m.GeoMatchRequests, m.GeoMatchCandidates, m.ActiveWSConnections,
		m.OrderTransitions, m.RateLimitRejections, m.UsageEvents, m.StaleEvictions,
		m.WorkerEvents, m.WebhookDeliveries, m.BuildInfo,
	)
	m.BuildInfo.WithLabelValues(service, version, env).Set(1)
	return m
}

// Handler returns the Prometheus scrape handler.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{})
}

// ObserveHTTP records one request.
func (m *Metrics) ObserveHTTP(route, method, status string, start time.Time) {
	m.HTTPRequests.WithLabelValues(route, method, status).Inc()
	m.HTTPDuration.WithLabelValues(route, method).Observe(time.Since(start).Seconds())
}
