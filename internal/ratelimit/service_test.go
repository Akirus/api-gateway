package ratelimit

import (
	"context"
	"testing"
	"time"

	"api-gateway-task/internal/config"
	"api-gateway-task/internal/storage"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestAllowConsumesTokensUntilLimitIsReached(t *testing.T) {
	service, cleanup := newTestService(t, time.Minute)
	defer cleanup()
	now := time.Unix(1_700_000_000, 0)
	service.now = func() time.Time { return now }

	token := storage.Token{
		APIKey:    "xxx-xxx-xxx",
		RateLimit: 2,
	}

	first, err := service.Allow(context.Background(), token)
	if err != nil {
		t.Fatalf("first allow: %v", err)
	}
	if !first.Allowed || first.Remaining != 1 {
		t.Fatalf("expected first request allowed with 1 remaining, got %+v", first)
	}

	second, err := service.Allow(context.Background(), token)
	if err != nil {
		t.Fatalf("second allow: %v", err)
	}
	if !second.Allowed || second.Remaining != 0 {
		t.Fatalf("expected second request allowed with 0 remaining, got %+v", second)
	}

	third, err := service.Allow(context.Background(), token)
	if err != nil {
		t.Fatalf("third allow: %v", err)
	}
	if third.Allowed {
		t.Fatalf("expected third request denied, got %+v", third)
	}
	if third.RetryAfter <= 0 {
		t.Fatalf("expected positive retry-after, got %+v", third)
	}
}

func TestAllowRefillsAfterWindowProgress(t *testing.T) {
	service, cleanup := newTestService(t, time.Second)
	defer cleanup()
	now := time.Unix(1_700_000_000, 0)
	service.now = func() time.Time { return now }

	token := storage.Token{
		APIKey:    "refill-token",
		RateLimit: 1,
	}

	first, err := service.Allow(context.Background(), token)
	if err != nil {
		t.Fatalf("first allow: %v", err)
	}
	if !first.Allowed {
		t.Fatalf("expected first request allowed, got %+v", first)
	}

	second, err := service.Allow(context.Background(), token)
	if err != nil {
		t.Fatalf("second allow: %v", err)
	}
	if second.Allowed {
		t.Fatalf("expected second request denied, got %+v", second)
	}

	now = now.Add(time.Second)

	third, err := service.Allow(context.Background(), token)
	if err != nil {
		t.Fatalf("third allow: %v", err)
	}
	if !third.Allowed {
		t.Fatalf("expected third request allowed after refill, got %+v", third)
	}
}

func newTestService(t *testing.T, window time.Duration) (*Service, func()) {
	t.Helper()

	server, err := miniredis.Run()
	if err != nil {
		t.Fatalf("start miniredis: %v", err)
	}

	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	service := NewService(client, config.RateLimitConfig{Window: window})

	return service, func() {
		_ = client.Close()
		server.Close()
	}
}
