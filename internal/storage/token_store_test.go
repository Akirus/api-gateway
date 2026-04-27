package storage

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestTokenStoreCreateAndGet(t *testing.T) {
	store, cleanup := newTestTokenStore(t)
	defer cleanup()

	token := Token{
		APIKey:        "xxx-xxx-xxx",
		RateLimit:     100,
		ExpiresAt:     time.Now().Add(time.Hour).UTC().Round(time.Second),
		AllowedRoutes: []string{"/api/v1/users/*", "/api/v1/products/*"},
	}

	if err := store.Create(context.Background(), token); err != nil {
		t.Fatalf("create token: %v", err)
	}

	stored, err := store.Get(context.Background(), token.APIKey)
	if err != nil {
		t.Fatalf("get token: %v", err)
	}

	if !reflect.DeepEqual(stored, token) {
		t.Fatalf("expected token %+v, got %+v", token, stored)
	}
}

func TestTokenStoreGetReturnsNotFoundForMissingToken(t *testing.T) {
	store, cleanup := newTestTokenStore(t)
	defer cleanup()

	_, err := store.Get(context.Background(), "missing-token")
	if !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("expected ErrTokenNotFound, got %v", err)
	}
}

func TestTokenStoreCreateRejectsExpiredToken(t *testing.T) {
	store, cleanup := newTestTokenStore(t)
	defer cleanup()

	err := store.Create(context.Background(), Token{
		APIKey:    "expired-token",
		ExpiresAt: time.Now().Add(-time.Minute),
	})
	if err == nil {
		t.Fatal("expected create to fail for expired token")
	}
}

func TestTokenStoreReturnsNotFoundAfterExpiry(t *testing.T) {
	store, redisServer, cleanup := newExpiringTestTokenStore(t)
	defer cleanup()

	token := Token{
		APIKey:        "short-lived-token",
		RateLimit:     10,
		ExpiresAt:     time.Now().Add(2 * time.Second).UTC(),
		AllowedRoutes: []string{"/api/v1/users/*"},
	}

	if err := store.Create(context.Background(), token); err != nil {
		t.Fatalf("create token: %v", err)
	}

	redisServer.FastForward(3 * time.Second)

	_, err := store.Get(context.Background(), token.APIKey)
	if !errors.Is(err, ErrTokenNotFound) {
		t.Fatalf("expected ErrTokenNotFound after expiry, got %v", err)
	}
}

func newTestTokenStore(t *testing.T) (*TokenStore, func()) {
	t.Helper()

	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}

	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	store := NewTokenStore(client)

	return store, func() {
		_ = client.Close()
		server.Close()
	}
}

func newExpiringTestTokenStore(t *testing.T) (*TokenStore, *miniredis.Miniredis, func()) {
	t.Helper()

	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}

	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	store := NewTokenStore(client)

	return store, server, func() {
		_ = client.Close()
		server.Close()
	}
}
