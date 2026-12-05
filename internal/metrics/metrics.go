// Package metrics provides an isolated Prometheus registry and bounded cardinality metrics.
package metrics

import (
	"crypto/sha256"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// DefaultMaxTrackedUsers caps the in-memory set of hashed user identities to bound memory.
const DefaultMaxTrackedUsers = 100_000

// Metrics holds all service Prometheus collectors on a dedicated registry.
type Metrics struct {
	registry *prometheus.Registry

	httpRequestsTotal    *prometheus.CounterVec
	httpRequestDuration  *prometheus.HistogramVec
	fibRequestsTotal     *prometheus.CounterVec
	fibRequestedN        prometheus.Histogram
	authRejectionsTotal  *prometheus.CounterVec
	uniqueUsersObserved  prometheus.Gauge
	uniqueUsersSaturated prometheus.Gauge

	mu       sync.Mutex
	seen     map[[32]byte]struct{}
	maxUsers int
}

// New constructs a Metrics instance with a dedicated Prometheus registry.
// If maxTrackedUsers <= 0, DefaultMaxTrackedUsers is used.
func New(maxTrackedUsers int) *Metrics {
	if maxTrackedUsers <= 0 {
		maxTrackedUsers = DefaultMaxTrackedUsers
	}

	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)

	m := &Metrics{
		registry: reg,
		httpRequestsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "fibonacci_http_requests_total",
				Help: "Total HTTP requests processed by the Fibonacci API server.",
			},
			[]string{"method", "route", "status"},
		),
		httpRequestDuration: prometheus.NewHistogramVec(
			prometheus.HistogramOpts{
				Name:    "fibonacci_http_request_duration_seconds",
				Help:    "HTTP request latency distribution in seconds.",
				Buckets: prometheus.DefBuckets,
			},
			[]string{"method", "route", "status"},
		),
		fibRequestsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "fibonacci_requests_total",
				Help: "Total Fibonacci endpoint decisions grouped by caller tier and outcome.",
			},
			[]string{"tier", "outcome"},
		),
		fibRequestedN: prometheus.NewHistogram(
			prometheus.HistogramOpts{
				Name:    "fibonacci_requested_n",
				Help:    "Distribution of accepted Fibonacci sequence lengths n.",
				Buckets: []float64{0, 1, 5, 10, 20, 30, 50, 79, 100},
			},
		),
		authRejectionsTotal: prometheus.NewCounterVec(
			prometheus.CounterOpts{
				Name: "fibonacci_auth_rejections_total",
				Help: "Total requests rejected by trusted-proxy authentication middleware.",
			},
			[]string{"reason"},
		),
		uniqueUsersObserved: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "fibonacci_unique_users_observed",
				Help: "Approximate number of distinct authenticated users observed by this instance (bounded).",
			},
		),
		uniqueUsersSaturated: prometheus.NewGauge(
			prometheus.GaugeOpts{
				Name: "fibonacci_unique_users_tracker_saturated",
				Help: "1 if the bounded unique-user tracker reached capacity and dropped new entries, 0 otherwise.",
			},
		),
		seen:     make(map[[32]byte]struct{}),
		maxUsers: maxTrackedUsers,
	}

	reg.MustRegister(
		m.httpRequestsTotal,
		m.httpRequestDuration,
		m.fibRequestsTotal,
		m.fibRequestedN,
		m.authRejectionsTotal,
		m.uniqueUsersObserved,
		m.uniqueUsersSaturated,
	)

	return m
}

// ObserveHTTP records HTTP request count and duration for a normalized route pattern.
func (m *Metrics) ObserveHTTP(method, route string, status int, duration time.Duration) {
	statusStr := strconv.Itoa(status)
	m.httpRequestsTotal.WithLabelValues(method, route, statusStr).Inc()
	m.httpRequestDuration.WithLabelValues(method, route, statusStr).Observe(duration.Seconds())
}

// RecordFibonacciRequest increments the domain outcome counter for a caller tier.
func (m *Metrics) RecordFibonacciRequest(tier, outcome string) {
	m.fibRequestsTotal.WithLabelValues(tier, outcome).Inc()
}

// ObserveRequestedN records an accepted sequence length n.
func (m *Metrics) ObserveRequestedN(n int) {
	m.fibRequestedN.Observe(float64(n))
}

// RecordAuthRejection increments the authentication rejection counter by reason.
func (m *Metrics) RecordAuthRejection(reason string) {
	m.authRejectionsTotal.WithLabelValues(reason).Inc()
}

// ObserveUser records an authenticated user in a bounded, privacy-preserving SHA-256 set.
func (m *Metrics) ObserveUser(user string) {
	if user == "" {
		return
	}
	digest := sha256.Sum256([]byte(user))

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.seen[digest]; exists {
		return
	}
	if len(m.seen) >= m.maxUsers {
		m.uniqueUsersSaturated.Set(1)
		return
	}
	m.seen[digest] = struct{}{}
	m.uniqueUsersObserved.Set(float64(len(m.seen)))
}

// Handler returns the Prometheus HTTP handler bound to the isolated registry.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{
		EnableOpenMetrics: true,
	})
}

// Registry returns the underlying Prometheus registry for inspection or testing.
func (m *Metrics) Registry() *prometheus.Registry {
	return m.registry
}
