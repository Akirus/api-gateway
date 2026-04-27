package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"api-gateway-task/internal/metrics"
	"api-gateway-task/internal/ratelimit"
	"api-gateway-task/internal/storage"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestRequireRateLimitRejectsMissingTokenContext(t *testing.T) {
	mw := RequireRateLimit(staticLimiter{}, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not be called")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
	}
}

func TestRequireRateLimitRejectsExceededLimit(t *testing.T) {
	mw := RequireRateLimit(staticLimiter{
		decision: ratelimit.Decision{
			Allowed:    false,
			Limit:      100,
			Remaining:  0,
			RetryAfter: 2 * time.Second,
			ResetAfter: 3 * time.Second,
		},
	}, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not be called")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	req = req.WithContext(context.WithValue(req.Context(), tokenContextKey, storage.Token{APIKey: "xxx"}))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, rec.Code)
	}
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Fatalf("expected Retry-After 2, got %q", got)
	}
}

func TestRequireRateLimitAllowsRequestAndWritesHeaders(t *testing.T) {
	mw := RequireRateLimit(staticLimiter{
		decision: ratelimit.Decision{
			Allowed:    true,
			Limit:      100,
			Remaining:  99,
			ResetAfter: 10 * time.Second,
		},
	}, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	req = req.WithContext(context.WithValue(req.Context(), tokenContextKey, storage.Token{APIKey: "xxx"}))
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
	}
	if got := rec.Header().Get("X-RateLimit-Limit"); got != "100" {
		t.Fatalf("expected X-RateLimit-Limit 100, got %q", got)
	}
	if got := rec.Header().Get("X-RateLimit-Remaining"); got != "99" {
		t.Fatalf("expected X-RateLimit-Remaining 99, got %q", got)
	}
}

func TestRequireRateLimitRecordsMetricsByOutcome(t *testing.T) {
	registry := prometheus.NewRegistry()
	httpMetrics := metrics.NewHTTPMetrics(registry, registry)

	allowed := RequireRateLimit(staticLimiter{
		decision: ratelimit.Decision{
			Allowed:   true,
			Limit:     10,
			Remaining: 9,
		},
	}, httpMetrics)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	rejected := RequireRateLimit(staticLimiter{
		decision: ratelimit.Decision{
			Allowed:   false,
			Limit:     10,
			Remaining: 0,
		},
	}, httpMetrics)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not be called")
	}))

	allowedReq := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	allowedReq = allowedReq.WithContext(context.WithValue(allowedReq.Context(), tokenContextKey, storage.Token{APIKey: "xxx"}))
	allowed.ServeHTTP(httptest.NewRecorder(), allowedReq)

	rejectedReq := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rejectedReq = rejectedReq.WithContext(context.WithValue(rejectedReq.Context(), tokenContextKey, storage.Token{APIKey: "xxx"}))
	rejected.ServeHTTP(httptest.NewRecorder(), rejectedReq)

	if got := counterValueFromRegistry(t, registry, "gateway_rate_limit_requests_total", map[string]string{"outcome": "allowed"}); got != 1 {
		t.Fatalf("expected allowed rate limit metric to be 1, got %v", got)
	}

	if got := counterValueFromRegistry(t, registry, "gateway_rate_limit_requests_total", map[string]string{"outcome": "rejected"}); got != 1 {
		t.Fatalf("expected rejected rate limit metric to be 1, got %v", got)
	}
}

type staticLimiter struct {
	decision ratelimit.Decision
	err      error
}

func (s staticLimiter) Allow(ctx context.Context, token storage.Token) (ratelimit.Decision, error) {
	return s.decision, s.err
}

func counterValueFromRegistry(t *testing.T, registry *prometheus.Registry, familyName string, labels map[string]string) float64 {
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
			if labelsMatchMetric(metric, labels) {
				return metric.GetCounter().GetValue()
			}
		}
	}

	t.Fatalf("metric %q with labels %v not found", familyName, labels)
	return 0
}

func labelsMatchMetric(metric *dto.Metric, expected map[string]string) bool {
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
