package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"api-gateway-task/internal/auth"
	"api-gateway-task/internal/config"
	"api-gateway-task/internal/health"
	"api-gateway-task/internal/metrics"
	"api-gateway-task/internal/ratelimit"
	"api-gateway-task/internal/storage"
	"github.com/prometheus/client_golang/prometheus"
)

func TestHealthHandler(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	router, err := newRouter(testConfig(), staticAuthorizer{}, staticRateLimiter{decision: allowedDecision()}, auth.NewAdminHandler(&capturingTokenCreator{}), testMetrics())
	if err != nil {
		t.Fatalf("create router: %v", err)
	}

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("expected application/json content type, got %q", got)
	}

	var resp health.StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if resp.Status != "ok" {
		t.Fatalf("expected status ok, got %q", resp.Status)
	}

	if resp.Service != "api-gateway" {
		t.Fatalf("expected service api-gateway, got %q", resp.Service)
	}
}

func TestReadinessHandler(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rec := httptest.NewRecorder()

	router, err := newRouter(testConfig(), staticAuthorizer{}, staticRateLimiter{decision: allowedDecision()}, auth.NewAdminHandler(&capturingTokenCreator{}), testMetrics())
	if err != nil {
		t.Fatalf("create router: %v", err)
	}

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}

	var resp health.StatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if resp.Status != "ready" {
		t.Fatalf("expected status ready, got %q", resp.Status)
	}

	if resp.Checks["http-server"] != "ok" {
		t.Fatalf("expected http-server check to be ok, got %q", resp.Checks["http-server"])
	}
}

func TestProxyRouteRequiresAuthorization(t *testing.T) {
	router, err := newRouter(testConfig(), staticAuthorizer{err: auth.ErrMissingBearerToken}, staticRateLimiter{decision: allowedDecision()}, auth.NewAdminHandler(&capturingTokenCreator{}), testMetrics())
	if err != nil {
		t.Fatalf("create router: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/test/orders", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestProxyRouteRespectsRateLimitMiddleware(t *testing.T) {
	router, err := newRouter(testConfig(), staticAuthorizer{
		token: storage.Token{
			APIKey:        "xxx-xxx-xxx",
			RateLimit:     100,
			ExpiresAt:     time.Now().Add(time.Hour),
			AllowedRoutes: []string{"/api/v1/test/*"},
		},
	}, staticRateLimiter{
		decision: ratelimit.Decision{
			Allowed:    false,
			Limit:      100,
			Remaining:  0,
			RetryAfter: time.Second,
		},
	}, auth.NewAdminHandler(&capturingTokenCreator{}), testMetrics())
	if err != nil {
		t.Fatalf("create router: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/test/orders", nil)
	req.Header.Set("Authorization", "Bearer xxx-xxx-xxx")
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d", http.StatusTooManyRequests, rec.Code)
	}
}

func TestAdminTokenEndpointCreatesToken(t *testing.T) {
	tokenStore := &capturingTokenCreator{}
	router, err := newRouter(testConfig(), staticAuthorizer{}, staticRateLimiter{decision: allowedDecision()}, auth.NewAdminHandler(tokenStore), testMetrics())
	if err != nil {
		t.Fatalf("create router: %v", err)
	}

	body := `{"rate_limit":100,"expires_at":"2030-12-31T23:59:59Z","allowed_routes":["/api/v1/test/*"]}`
	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", strings.NewReader(body))
	req.Header.Set("X-Admin-Secret", "test-admin-secret")
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status %d, got %d", http.StatusCreated, rec.Code)
	}

	if tokenStore.token.APIKey == "" {
		t.Fatal("expected stored api key to be generated")
	}
}

func TestAdminTokenEndpointRejectsMissingSecret(t *testing.T) {
	tokenStore := &capturingTokenCreator{}
	router, err := newRouter(testConfig(), staticAuthorizer{}, staticRateLimiter{decision: allowedDecision()}, auth.NewAdminHandler(tokenStore), testMetrics())
	if err != nil {
		t.Fatalf("create router: %v", err)
	}

	body := `{"rate_limit":100,"expires_at":"2030-12-31T23:59:59Z","allowed_routes":["/api/v1/test/*"]}`
	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", strings.NewReader(body))
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestProxyRouteWithoutMatchingConfigReturnsNotFound(t *testing.T) {
	router, err := newRouter(testConfig(), staticAuthorizer{
		token: storage.Token{
			APIKey:        "xxx-xxx-xxx",
			RateLimit:     100,
			ExpiresAt:     time.Now().Add(time.Hour),
			AllowedRoutes: []string{"/api/v1/test/*"},
		},
	}, staticRateLimiter{decision: allowedDecision()}, auth.NewAdminHandler(&capturingTokenCreator{}), testMetrics())
	if err != nil {
		t.Fatalf("create router: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orders", nil)
	req.Header.Set("Authorization", "Bearer xxx-xxx-xxx")
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, rec.Code)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	router, err := newRouter(testConfig(), staticAuthorizer{}, staticRateLimiter{decision: allowedDecision()}, auth.NewAdminHandler(&capturingTokenCreator{}), testMetrics())
	if err != nil {
		t.Fatalf("create router: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()

	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, rec.Code)
	}
}

func testConfig() config.Config {
	return config.Config{
		Admin: config.AdminConfig{
			Secret: "test-admin-secret",
		},
		HTTP: config.HTTPConfig{
			Port: "8080",
		},
		Proxy: config.ProxyConfig{
			RequestTimeout:        configTestTimeout,
			GetRetries:            2,
			CBFailureThreshold:    3,
			CBOpenTimeout:         configTestTimeout,
			CBHalfOpenMaxRequests: 1,
			Routes: []config.RouteConfig{
				{
					PathPrefix: "/api/v1/test",
					Upstreams:  []string{"http://example.invalid"},
				},
			},
		},
	}
}

const configTestTimeout = time.Second

type staticAuthorizer struct {
	token storage.Token
	err   error
}

func (s staticAuthorizer) Authorize(rctx context.Context, authorizationHeader, requestPath string) (storage.Token, error) {
	if s.err != nil {
		return storage.Token{}, s.err
	}
	if authorizationHeader == "" {
		return storage.Token{}, auth.ErrMissingBearerToken
	}
	if s.token.APIKey == "" {
		return storage.Token{}, errors.New("no test token configured")
	}

	return s.token, nil
}

type capturingTokenCreator struct {
	token storage.Token
	err   error
}

func (c *capturingTokenCreator) Create(ctx context.Context, token storage.Token) error {
	c.token = token
	return c.err
}

type staticRateLimiter struct {
	decision ratelimit.Decision
	err      error
}

func (s staticRateLimiter) Allow(ctx context.Context, token storage.Token) (ratelimit.Decision, error) {
	return s.decision, s.err
}

func allowedDecision() ratelimit.Decision {
	return ratelimit.Decision{
		Allowed:   true,
		Limit:     100,
		Remaining: 99,
	}
}

func testMetrics() *metrics.HTTPMetrics {
	registry := prometheus.NewRegistry()
	return metrics.NewHTTPMetrics(registry, registry)
}
