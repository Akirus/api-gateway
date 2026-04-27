package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"api-gateway-task/internal/config"
	"api-gateway-task/internal/metrics"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestNewRoutesByLongestPathPrefix(t *testing.T) {
	usersRoute := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream-Route", "users")
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	t.Cleanup(usersRoute.Close)

	rootRoute := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream-Route", "root")
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	t.Cleanup(rootRoute.Close)

	handler, err := New(proxyTestConfig(
		config.RouteConfig{
			PathPrefix: "/api/v1",
			Upstreams:  []string{rootRoute.URL},
		},
		config.RouteConfig{
			PathPrefix: "/api/v1/users",
			Upstreams:  []string{usersRoute.URL},
		},
	), nil)
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/123", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	if got := rec.Header().Get("X-Upstream-Route"); got != "users" {
		t.Fatalf("expected users route, got %q", got)
	}
}

func TestNewReturnsNotFoundWhenRouteIsNotConfigured(t *testing.T) {
	handler, err := New(proxyTestConfig(
		config.RouteConfig{
			PathPrefix: "/api/v1/users",
			Upstreams:  []string{"http://users:8080"},
		},
	), nil)
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/products/42", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, rec.Code)
	}
}

func TestNewProxiesRequestsRoundRobinAcrossRouteDestinations(t *testing.T) {
	upstreamOne := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream-Method", r.Method)
		w.Header().Set("X-Upstream-Name", "one")
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	t.Cleanup(upstreamOne.Close)

	upstreamTwo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream-Method", r.Method)
		w.Header().Set("X-Upstream-Name", "two")
		_, _ = io.WriteString(w, r.URL.Path)
	}))
	t.Cleanup(upstreamTwo.Close)

	handler, err := New(proxyTestConfig(config.RouteConfig{
		PathPrefix: "/api/v1/orders",
		Upstreams:  []string{upstreamOne.URL, upstreamTwo.URL},
	}), nil)
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}

	for i, expectedUpstream := range []string{"one", "two", "one"} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/orders/123", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: expected status %d, got %d", i, http.StatusOK, rec.Code)
		}

		if got := rec.Header().Get("X-Upstream-Method"); got != http.MethodPost {
			t.Fatalf("request %d: expected upstream method %q, got %q", i, http.MethodPost, got)
		}

		if got := rec.Header().Get("X-Upstream-Name"); got != expectedUpstream {
			t.Fatalf("request %d: expected upstream %q, got %q", i, expectedUpstream, got)
		}

		if got := rec.Body.String(); got != "/api/v1/orders/123" {
			t.Fatalf("request %d: expected path to be proxied unchanged, got %q", i, got)
		}
	}
}

func TestProxyHandlesRequestAndResponseHeadersProperly(t *testing.T) {
	var upstream *httptest.Server
	upstream = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Connection"); got != "" {
			t.Fatalf("expected Connection header to be stripped, got %q", got)
		}

		if got := r.Header.Get("Proxy-Authorization"); got != "" {
			t.Fatalf("expected Proxy-Authorization header to be stripped, got %q", got)
		}

		if got := r.Header.Get("X-Trace-Id"); got != "trace-123" {
			t.Fatalf("expected end-to-end header to be preserved, got %q", got)
		}

		if got := r.Header.Get("X-Forwarded-For"); got != "203.0.113.10, 198.51.100.24" {
			t.Fatalf("expected X-Forwarded-For chain to be appended, got %q", got)
		}

		if got := r.Header.Get("X-Forwarded-Host"); got != "gateway.example.test" {
			t.Fatalf("expected X-Forwarded-Host to be set, got %q", got)
		}

		if got := r.Header.Get("X-Forwarded-Proto"); got != "http" {
			t.Fatalf("expected X-Forwarded-Proto to be set, got %q", got)
		}

		if got := r.Host; got != hostFromURL(t, upstream.URL) {
			t.Fatalf("expected upstream host %q, got %q", hostFromURL(t, upstream.URL), got)
		}

		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("Keep-Alive", "timeout=5")
		w.Header().Set("X-Upstream-Header", "preserved")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(upstream.Close)

	handler, err := New(proxyTestConfig(config.RouteConfig{
		PathPrefix: "/api/v1/orders",
		Upstreams:  []string{upstream.URL},
	}), nil)
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orders/123", nil)
	req.Host = "gateway.example.test"
	req.RemoteAddr = "198.51.100.24:4567"
	req.Header.Set("Connection", "keep-alive, Proxy-Authorization")
	req.Header.Set("Keep-Alive", "timeout=10")
	req.Header.Set("Proxy-Authorization", "Basic abc123")
	req.Header.Set("X-Trace-Id", "trace-123")
	req.Header.Set("X-Forwarded-For", "203.0.113.10")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	if got := rec.Header().Get("Connection"); got != "" {
		t.Fatalf("expected Connection response header to be stripped, got %q", got)
	}

	if got := rec.Header().Get("Keep-Alive"); got != "" {
		t.Fatalf("expected Keep-Alive response header to be stripped, got %q", got)
	}

	if got := rec.Header().Get("X-Upstream-Header"); got != "preserved" {
		t.Fatalf("expected upstream response header to be preserved, got %q", got)
	}
}

func TestGetRetriesOnUpstreamServerError(t *testing.T) {
	var firstAttempts uint64
	upstreamOne := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddUint64(&firstAttempts, 1)
		http.Error(w, "unavailable", http.StatusBadGateway)
	}))
	t.Cleanup(upstreamOne.Close)

	var secondAttempts uint64
	upstreamTwo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddUint64(&secondAttempts, 1)
		w.Header().Set("X-Upstream-Name", "two")
		_, _ = io.WriteString(w, "retried")
	}))
	t.Cleanup(upstreamTwo.Close)

	handler, err := New(proxyTestConfig(config.RouteConfig{
		PathPrefix: "/api/v1/orders",
		Upstreams:  []string{upstreamOne.URL, upstreamTwo.URL},
	}), nil)
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orders/123", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	if got := rec.Header().Get("X-Upstream-Name"); got != "two" {
		t.Fatalf("expected retried response from upstream two, got %q", got)
	}

	if got := rec.Body.String(); got != "retried" {
		t.Fatalf("expected retried body, got %q", got)
	}

	if attempts := atomic.LoadUint64(&firstAttempts); attempts != 1 {
		t.Fatalf("expected one attempt to first upstream, got %d", attempts)
	}

	if attempts := atomic.LoadUint64(&secondAttempts); attempts != 1 {
		t.Fatalf("expected one retry to second upstream, got %d", attempts)
	}
}

func TestPostDoesNotRetryOnUpstreamServerError(t *testing.T) {
	var firstAttempts uint64
	upstreamOne := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddUint64(&firstAttempts, 1)
		http.Error(w, "unavailable", http.StatusBadGateway)
	}))
	t.Cleanup(upstreamOne.Close)

	var secondAttempts uint64
	upstreamTwo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddUint64(&secondAttempts, 1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(upstreamTwo.Close)

	handler, err := New(proxyTestConfig(config.RouteConfig{
		PathPrefix: "/api/v1/orders",
		Upstreams:  []string{upstreamOne.URL, upstreamTwo.URL},
	}), nil)
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/orders/123", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected status %d, got %d", http.StatusBadGateway, rec.Code)
	}

	if attempts := atomic.LoadUint64(&firstAttempts); attempts != 1 {
		t.Fatalf("expected one attempt to first upstream, got %d", attempts)
	}

	if attempts := atomic.LoadUint64(&secondAttempts); attempts != 0 {
		t.Fatalf("expected no attempts to second upstream, got %d", attempts)
	}
}

func TestCircuitBreakerSkipsOpenUpstream(t *testing.T) {
	var firstAttempts uint64
	upstreamOne := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddUint64(&firstAttempts, 1)
		http.Error(w, "unavailable", http.StatusBadGateway)
	}))
	t.Cleanup(upstreamOne.Close)

	var secondAttempts uint64
	upstreamTwo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddUint64(&secondAttempts, 1)
		w.Header().Set("X-Upstream-Name", "two")
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(upstreamTwo.Close)

	cfg := proxyTestConfig(config.RouteConfig{
		PathPrefix: "/api/v1/orders",
		Upstreams:  []string{upstreamOne.URL, upstreamTwo.URL},
	})
	cfg.CBFailureThreshold = 1
	cfg.CBOpenTimeout = time.Minute
	handler, err := New(cfg, nil)
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}

	reqOne := httptest.NewRequest(http.MethodGet, "/api/v1/orders/123", nil)
	recOne := httptest.NewRecorder()
	handler.ServeHTTP(recOne, reqOne)

	reqTwo := httptest.NewRequest(http.MethodGet, "/api/v1/orders/123", nil)
	recTwo := httptest.NewRecorder()
	handler.ServeHTTP(recTwo, reqTwo)

	if recTwo.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, recTwo.Code)
	}

	if got := recTwo.Header().Get("X-Upstream-Name"); got != "two" {
		t.Fatalf("expected second request to skip open upstream one, got %q", got)
	}

	if attempts := atomic.LoadUint64(&firstAttempts); attempts != 1 {
		t.Fatalf("expected one attempt to first upstream before breaker opened, got %d", attempts)
	}

	if attempts := atomic.LoadUint64(&secondAttempts); attempts != 2 {
		t.Fatalf("expected two attempts to second upstream, got %d", attempts)
	}
}

func TestProxyRecordsUpstreamRetryAndBreakerMetrics(t *testing.T) {
	registry := prometheus.NewRegistry()
	httpMetrics := metrics.NewHTTPMetrics(registry, registry)

	var firstAttempts uint64
	upstreamOne := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddUint64(&firstAttempts, 1)
		http.Error(w, "unavailable", http.StatusBadGateway)
	}))
	t.Cleanup(upstreamOne.Close)

	upstreamTwo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	}))
	t.Cleanup(upstreamTwo.Close)

	cfg := proxyTestConfig(config.RouteConfig{
		PathPrefix: "/api/v1/orders",
		Upstreams:  []string{upstreamOne.URL, upstreamTwo.URL},
	})
	cfg.CBFailureThreshold = 1
	cfg.CBOpenTimeout = time.Minute

	handler, err := New(cfg, httpMetrics)
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/orders/123", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: expected status %d, got %d", i, http.StatusOK, rec.Code)
		}
	}

	if attempts := atomic.LoadUint64(&firstAttempts); attempts != 1 {
		t.Fatalf("expected one failed attempt on first upstream, got %d", attempts)
	}

	if got := counterValue(t, registry, "gateway_proxy_retries_total", map[string]string{"route": "/api/v1/orders", "reason": "5xx"}); got != 1 {
		t.Fatalf("expected retry metric to be 1, got %v", got)
	}

	if got := counterValue(t, registry, "gateway_proxy_failovers_total", map[string]string{"route": "/api/v1/orders"}); got != 1 {
		t.Fatalf("expected failover metric to be 1, got %v", got)
	}

	if got := counterValue(t, registry, "gateway_circuit_breaker_transitions_total", map[string]string{
		"upstream": hostFromURL(t, upstreamOne.URL),
		"from":     "closed",
		"to":       "open",
	}); got != 1 {
		t.Fatalf("expected breaker transition metric to be 1, got %v", got)
	}

	if got := counterValue(t, registry, "gateway_proxy_upstream_requests_total", map[string]string{
		"route":    "/api/v1/orders",
		"upstream": hostFromURL(t, upstreamOne.URL),
		"status":   "502",
	}); got != 1 {
		t.Fatalf("expected upstream 502 metric to be 1, got %v", got)
	}
}

func proxyTestConfig(routes ...config.RouteConfig) config.ProxyConfig {
	return config.ProxyConfig{
		RequestTimeout:        time.Second,
		GetRetries:            2,
		CBFailureThreshold:    3,
		CBOpenTimeout:         time.Second,
		CBHalfOpenMaxRequests: 1,
		Routes:                routes,
	}
}

func hostFromURL(t *testing.T, rawURL string) string {
	t.Helper()

	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse url %q: %v", rawURL, err)
	}

	return parsed.Host
}

func counterValue(t *testing.T, registry *prometheus.Registry, familyName string, labels map[string]string) float64 {
	t.Helper()

	metricFamilies, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}

	for _, family := range metricFamilies {
		if family.GetName() != familyName {
			continue
		}

		for _, metric := range family.GetMetric() {
			if metricLabelsMatch(metric, labels) {
				return metric.GetCounter().GetValue()
			}
		}
	}

	t.Fatalf("metric %q with labels %v not found", familyName, labels)
	return 0
}

func metricLabelsMatch(metric *dto.Metric, expected map[string]string) bool {
	if len(metric.GetLabel()) != len(expected) {
		return false
	}

	for _, label := range metric.GetLabel() {
		if expected[label.GetName()] != label.GetValue() {
			return false
		}
	}

	return true
}
