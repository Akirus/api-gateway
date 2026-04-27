package metrics

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type HTTPMetrics struct {
	requestsTotal           *prometheus.CounterVec
	requestDuration         *prometheus.HistogramVec
	authRequestsTotal       *prometheus.CounterVec
	rateLimitRequestsTotal  *prometheus.CounterVec
	upstreamRequestsTotal   *prometheus.CounterVec
	upstreamRequestDuration *prometheus.HistogramVec
	proxyRetriesTotal       *prometheus.CounterVec
	proxyFailoversTotal     *prometheus.CounterVec
	breakerTransitionsTotal *prometheus.CounterVec
	breakerState            *prometheus.GaugeVec
	gatherer                prometheus.Gatherer
}

func NewHTTPMetrics(registerer prometheus.Registerer, gatherer prometheus.Gatherer) *HTTPMetrics {
	requestsTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_http_requests_total",
			Help: "Total number of HTTP requests handled by the gateway.",
		},
		[]string{"method", "route", "status"},
	)

	requestDuration := prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "gateway_http_request_duration_seconds",
			Help:    "HTTP request duration in seconds.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"method", "route"},
	)

	authRequestsTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_auth_requests_total",
			Help: "Total number of authorization checks by outcome.",
		},
		[]string{"outcome"},
	)

	rateLimitRequestsTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_rate_limit_requests_total",
			Help: "Total number of rate limit evaluations by outcome.",
		},
		[]string{"outcome"},
	)

	upstreamRequestsTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_proxy_upstream_requests_total",
			Help: "Total number of upstream proxy attempts by route, upstream, and result.",
		},
		[]string{"route", "upstream", "status"},
	)

	upstreamRequestDuration := prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "gateway_proxy_upstream_request_duration_seconds",
			Help:    "Duration of upstream proxy attempts in seconds.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"route", "upstream"},
	)

	proxyRetriesTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_proxy_retries_total",
			Help: "Total number of proxy retries grouped by route and reason.",
		},
		[]string{"route", "reason"},
	)

	proxyFailoversTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_proxy_failovers_total",
			Help: "Total number of proxy requests that succeeded after failing over to another upstream.",
		},
		[]string{"route"},
	)

	breakerTransitionsTotal := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "gateway_circuit_breaker_transitions_total",
			Help: "Total number of circuit breaker state transitions by upstream.",
		},
		[]string{"upstream", "from", "to"},
	)

	breakerState := prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "gateway_circuit_breaker_state",
			Help: "Current circuit breaker state by upstream. 0=closed, 1=open, 2=half-open.",
		},
		[]string{"upstream"},
	)

	registerer.MustRegister(requestsTotal, requestDuration)
	registerer.MustRegister(
		authRequestsTotal,
		rateLimitRequestsTotal,
		upstreamRequestsTotal,
		upstreamRequestDuration,
		proxyRetriesTotal,
		proxyFailoversTotal,
		breakerTransitionsTotal,
		breakerState,
	)

	return &HTTPMetrics{
		requestsTotal:           requestsTotal,
		requestDuration:         requestDuration,
		authRequestsTotal:       authRequestsTotal,
		rateLimitRequestsTotal:  rateLimitRequestsTotal,
		upstreamRequestsTotal:   upstreamRequestsTotal,
		upstreamRequestDuration: upstreamRequestDuration,
		proxyRetriesTotal:       proxyRetriesTotal,
		proxyFailoversTotal:     proxyFailoversTotal,
		breakerTransitionsTotal: breakerTransitionsTotal,
		breakerState:            breakerState,
		gatherer:                gatherer,
	}
}

func (m *HTTPMetrics) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder := &statusRecorder{
			ResponseWriter: w,
			status:         http.StatusOK,
		}

		start := time.Now()
		next.ServeHTTP(recorder, r)

		route := routePattern(r)
		m.requestsTotal.WithLabelValues(r.Method, route, strconv.Itoa(recorder.status)).Inc()
		m.requestDuration.WithLabelValues(r.Method, route).Observe(time.Since(start).Seconds())
	})
}

func (m *HTTPMetrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.gatherer, promhttp.HandlerOpts{})
}

func (m *HTTPMetrics) RecordAuth(outcome string) {
	if m == nil {
		return
	}

	m.authRequestsTotal.WithLabelValues(outcome).Inc()
}

func (m *HTTPMetrics) RecordRateLimit(outcome string) {
	if m == nil {
		return
	}

	m.rateLimitRequestsTotal.WithLabelValues(outcome).Inc()
}

func (m *HTTPMetrics) ObserveUpstream(route, upstream string, statusCode int, duration time.Duration, err error) {
	if m == nil {
		return
	}

	status := "error"
	if err == nil {
		status = strconv.Itoa(statusCode)
	}

	m.upstreamRequestsTotal.WithLabelValues(route, upstream, status).Inc()
	m.upstreamRequestDuration.WithLabelValues(route, upstream).Observe(duration.Seconds())
}

func (m *HTTPMetrics) RecordRetry(route, reason string) {
	if m == nil {
		return
	}

	m.proxyRetriesTotal.WithLabelValues(route, reason).Inc()
}

func (m *HTTPMetrics) RecordFailover(route string) {
	if m == nil {
		return
	}

	m.proxyFailoversTotal.WithLabelValues(route).Inc()
}

func (m *HTTPMetrics) RecordCircuitBreakerTransition(upstream, from, to string) {
	if m == nil {
		return
	}

	m.breakerTransitionsTotal.WithLabelValues(upstream, from, to).Inc()
}

func (m *HTTPMetrics) SetCircuitBreakerState(upstream, state string) {
	if m == nil {
		return
	}

	m.breakerState.WithLabelValues(upstream).Set(breakerStateValue(state))
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func routePattern(r *http.Request) string {
	routeContext := chi.RouteContext(r.Context())
	if routeContext == nil {
		return "unmatched"
	}

	pattern := routeContext.RoutePattern()
	if pattern == "" {
		return "unmatched"
	}

	return pattern
}

func breakerStateValue(state string) float64 {
	switch state {
	case "open":
		return 1
	case "half-open":
		return 2
	default:
		return 0
	}
}
