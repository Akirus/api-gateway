package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"api-gateway-task/internal/auth"
	"api-gateway-task/internal/metrics"
	"api-gateway-task/internal/storage"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestRequireAuthRejectsMissingToken(t *testing.T) {
	mw := RequireAuth(staticAuthorizer{err: auth.ErrMissingBearerToken}, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not be called")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestRequireAuthRejectsForbiddenRoute(t *testing.T) {
	mw := RequireAuth(staticAuthorizer{err: auth.ErrRouteNotAllowed}, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not be called")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected status %d, got %d", http.StatusForbidden, rec.Code)
	}
}

func TestRequireAuthStoresTokenInRequestContext(t *testing.T) {
	expected := storage.Token{
		APIKey:        "xxx-xxx-xxx",
		RateLimit:     100,
		ExpiresAt:     time.Now().Add(time.Hour),
		AllowedRoutes: []string{"/api/v1/users/*"},
	}

	mw := RequireAuth(staticAuthorizer{token: expected}, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := TokenFromContext(r.Context())
		if !ok {
			t.Fatal("expected token in request context")
		}

		if token.APIKey != expected.APIKey {
			t.Fatalf("expected token api key %q, got %q", expected.APIKey, token.APIKey)
		}

		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
	}
}

func TestRequireAuthReturnsInternalServerErrorForUnexpectedFailure(t *testing.T) {
	mw := RequireAuth(staticAuthorizer{err: errors.New("redis unavailable")}, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not be called")
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
	}

	var resp errorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode error response: %v", err)
	}

	if resp.Message != "authorization failed" {
		t.Fatalf("expected generic authorization failure, got %q", resp.Message)
	}
}

func TestRequireAuthRecordsMetricsByOutcome(t *testing.T) {
	registry := prometheus.NewRegistry()
	httpMetrics := metrics.NewHTTPMetrics(registry, registry)

	authorized := RequireAuth(staticAuthorizer{
		token: storage.Token{APIKey: "xxx-xxx-xxx"},
	}, httpMetrics)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	missingToken := RequireAuth(staticAuthorizer{err: auth.ErrMissingBearerToken}, httpMetrics)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not be called")
	}))

	authorized.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil))
	missingToken.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/users/42", nil))

	if got := counterValue(t, registry, "gateway_auth_requests_total", map[string]string{"outcome": "authorized"}); got != 1 {
		t.Fatalf("expected authorized auth metric to be 1, got %v", got)
	}

	if got := counterValue(t, registry, "gateway_auth_requests_total", map[string]string{"outcome": "missing_token"}); got != 1 {
		t.Fatalf("expected missing_token auth metric to be 1, got %v", got)
	}
}

func TestRequireAdminSecretRejectsMissingSecret(t *testing.T) {
	mw := RequireAdminSecret("top-secret")
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("next handler should not be called")
	}))

	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestRequireAdminSecretAllowsMatchingSecret(t *testing.T) {
	mw := RequireAdminSecret("top-secret")
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", nil)
	req.Header.Set("X-Admin-Secret", "top-secret")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected status %d, got %d", http.StatusNoContent, rec.Code)
	}
}

type staticAuthorizer struct {
	token storage.Token
	err   error
}

func (s staticAuthorizer) Authorize(ctx context.Context, authorizationHeader, requestPath string) (storage.Token, error) {
	return s.token, s.err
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
			if labelsMatch(metric, labels) {
				return metric.GetCounter().GetValue()
			}
		}
	}

	t.Fatalf("metric %q with labels %v not found", familyName, labels)
	return 0
}

func labelsMatch(metric *dto.Metric, expected map[string]string) bool {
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
