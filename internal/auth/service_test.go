package auth

import (
	"context"
	"errors"
	"testing"
	"time"

	"api-gateway-task/internal/storage"
)

func TestAuthorizeReturnsTokenForAllowedRoute(t *testing.T) {
	service := NewService(staticTokenReader{
		token: storage.Token{
			APIKey:        "xxx-xxx-xxx",
			RateLimit:     100,
			ExpiresAt:     time.Now().Add(time.Hour),
			AllowedRoutes: []string{"/api/v1/users/*", "/api/v1/products/*"},
		},
	})

	token, err := service.Authorize(context.Background(), "Bearer xxx-xxx-xxx", "/api/v1/users/42")
	if err != nil {
		t.Fatalf("authorize token: %v", err)
	}

	if token.APIKey != "xxx-xxx-xxx" {
		t.Fatalf("expected token api key xxx-xxx-xxx, got %q", token.APIKey)
	}
}

func TestAuthorizeRejectsMissingBearerHeader(t *testing.T) {
	service := NewService(staticTokenReader{})

	_, err := service.Authorize(context.Background(), "", "/api/v1/users/42")
	if !errors.Is(err, ErrMissingBearerToken) {
		t.Fatalf("expected ErrMissingBearerToken, got %v", err)
	}
}

func TestAuthorizeRejectsUnknownToken(t *testing.T) {
	service := NewService(staticTokenReader{
		err: storage.ErrTokenNotFound,
	})

	_, err := service.Authorize(context.Background(), "Bearer missing-token", "/api/v1/users/42")
	if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
}

func TestAuthorizeRejectsExpiredToken(t *testing.T) {
	service := NewService(staticTokenReader{
		token: storage.Token{
			APIKey:        "expired-token",
			ExpiresAt:     time.Now().Add(-time.Minute),
			AllowedRoutes: []string{"/api/v1/users/*"},
		},
	})

	_, err := service.Authorize(context.Background(), "Bearer expired-token", "/api/v1/users/42")
	if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
}

func TestAuthorizeRejectsRouteOutsideAllowedPatterns(t *testing.T) {
	service := NewService(staticTokenReader{
		token: storage.Token{
			APIKey:        "xxx-xxx-xxx",
			ExpiresAt:     time.Now().Add(time.Hour),
			AllowedRoutes: []string{"/api/v1/users/*"},
		},
	})

	_, err := service.Authorize(context.Background(), "Bearer xxx-xxx-xxx", "/api/v1/products/42")
	if !errors.Is(err, ErrRouteNotAllowed) {
		t.Fatalf("expected ErrRouteNotAllowed, got %v", err)
	}
}

type staticTokenReader struct {
	token storage.Token
	err   error
}

func (s staticTokenReader) Get(ctx context.Context, apiKey string) (storage.Token, error) {
	return s.token, s.err
}
