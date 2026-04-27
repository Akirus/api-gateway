package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"api-gateway-task/internal/storage"
)

func TestCreateTokenStoresGeneratedToken(t *testing.T) {
	store := &capturingTokenCreator{}
	handler := NewAdminHandler(store)

	body := `{"rate_limit":100,"expires_at":"2030-12-31T23:59:59Z","allowed_routes":["/api/v1/users/*","/api/v1/products/*"]}`
	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", strings.NewReader(body))
	rec := httptest.NewRecorder()

	handler.CreateToken(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status %d, got %d", http.StatusCreated, rec.Code)
	}

	if store.token.APIKey == "" {
		t.Fatal("expected generated api key")
	}

	if store.token.RateLimit != 100 {
		t.Fatalf("expected rate limit 100, got %d", store.token.RateLimit)
	}

	if len(store.token.AllowedRoutes) != 2 {
		t.Fatalf("expected two allowed routes, got %d", len(store.token.AllowedRoutes))
	}
}

func TestCreateTokenAlwaysGeneratesAPIKey(t *testing.T) {
	store := &capturingTokenCreator{}
	handler := NewAdminHandler(store)

	body := `{"rate_limit":100,"expires_at":"2030-12-31T23:59:59Z","allowed_routes":["/api/v1/users/*"]}`
	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", strings.NewReader(body))
	rec := httptest.NewRecorder()

	handler.CreateToken(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status %d, got %d", http.StatusCreated, rec.Code)
	}

	if store.token.APIKey == "" {
		t.Fatal("expected generated api key")
	}
}

func TestCreateTokenRejectsInvalidRequest(t *testing.T) {
	store := &capturingTokenCreator{}
	handler := NewAdminHandler(store)

	body := `{"rate_limit":0,"expires_at":"invalid","allowed_routes":[]}`
	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", strings.NewReader(body))
	rec := httptest.NewRecorder()

	handler.CreateToken(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}
}

func TestCreateTokenRejectsClientSuppliedAPIKey(t *testing.T) {
	store := &capturingTokenCreator{}
	handler := NewAdminHandler(store)

	body := `{"api_key":"client-supplied","rate_limit":100,"expires_at":"2030-12-31T23:59:59Z","allowed_routes":["/api/v1/users/*"]}`
	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", strings.NewReader(body))
	rec := httptest.NewRecorder()

	handler.CreateToken(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Code)
	}
}

func TestCreateTokenReturnsInternalServerErrorWhenStorageFails(t *testing.T) {
	store := &capturingTokenCreator{err: context.DeadlineExceeded}
	handler := NewAdminHandler(store)

	body := `{"rate_limit":100,"expires_at":"2030-12-31T23:59:59Z","allowed_routes":["/api/v1/users/*"]}`
	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", strings.NewReader(body))
	rec := httptest.NewRecorder()

	handler.CreateToken(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected status %d, got %d", http.StatusInternalServerError, rec.Code)
	}
}

func TestCreateTokenResponseContainsStoredToken(t *testing.T) {
	store := &capturingTokenCreator{}
	handler := NewAdminHandler(store)

	body := `{"rate_limit":100,"expires_at":"2030-12-31T23:59:59Z","allowed_routes":["/api/v1/users/*"]}`
	req := httptest.NewRequest(http.MethodPost, "/admin/tokens", strings.NewReader(body))
	rec := httptest.NewRecorder()

	handler.CreateToken(rec, req)

	var token storage.Token
	if err := json.Unmarshal(rec.Body.Bytes(), &token); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if token.APIKey == "" {
		t.Fatal("expected generated api key in response")
	}

	if !token.ExpiresAt.Equal(time.Date(2030, 12, 31, 23, 59, 59, 0, time.UTC)) {
		t.Fatalf("unexpected expires_at %s", token.ExpiresAt)
	}
}

type capturingTokenCreator struct {
	token storage.Token
	err   error
}

func (c *capturingTokenCreator) Create(ctx context.Context, token storage.Token) error {
	c.token = token
	return c.err
}
