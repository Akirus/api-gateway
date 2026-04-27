package ratelimit

import (
	"context"
	"fmt"
	"time"

	"api-gateway-task/internal/config"
	"api-gateway-task/internal/storage"

	"github.com/redis/go-redis/v9"
)

var tokenBucketScript = redis.NewScript(`
local key = KEYS[1]
local now_ms = tonumber(ARGV[1])
local capacity = tonumber(ARGV[2])
local refill_per_ms = tonumber(ARGV[3])
local requested = tonumber(ARGV[4])
local ttl_ms = tonumber(ARGV[5])

local bucket = redis.call("HMGET", key, "tokens", "last_refill_ms")
local tokens = tonumber(bucket[1])
local last_refill_ms = tonumber(bucket[2])

if tokens == nil then
  tokens = capacity
end

if last_refill_ms == nil then
  last_refill_ms = now_ms
end

local elapsed = now_ms - last_refill_ms
if elapsed < 0 then
  elapsed = 0
end

tokens = math.min(capacity, tokens + (elapsed * refill_per_ms))
local allowed = 0
local retry_after_ms = 0

if tokens >= requested then
  tokens = tokens - requested
  allowed = 1
else
  local missing = requested - tokens
  retry_after_ms = math.ceil(missing / refill_per_ms)
end

redis.call("HSET", key, "tokens", tokens, "last_refill_ms", now_ms)
redis.call("PEXPIRE", key, ttl_ms)

return {allowed, tokens, retry_after_ms}
`)

type Decision struct {
	Allowed    bool
	Limit      int
	Remaining  int
	RetryAfter time.Duration
	ResetAfter time.Duration
}

type Service struct {
	client redis.Scripter
	window time.Duration
	now    func() time.Time
}

func NewService(client redis.Scripter, cfg config.RateLimitConfig) *Service {
	return &Service{
		client: client,
		window: cfg.Window,
		now:    time.Now,
	}
}

func (s *Service) Allow(ctx context.Context, token storage.Token) (Decision, error) {
	if token.RateLimit <= 0 {
		return Decision{}, fmt.Errorf("token rate limit must be greater than zero")
	}

	now := s.now()
	nowMs := now.UnixMilli()
	capacity := token.RateLimit
	refillPerMs := float64(capacity) / float64(s.window.Milliseconds())
	ttl := s.window * 2

	result, err := tokenBucketScript.Run(
		ctx,
		s.client,
		[]string{s.bucketKey(token.APIKey)},
		nowMs,
		capacity,
		refillPerMs,
		1,
		ttl.Milliseconds(),
	).Result()
	if err != nil {
		return Decision{}, fmt.Errorf("evaluate rate limit: %w", err)
	}

	values, ok := result.([]interface{})
	if !ok || len(values) != 3 {
		return Decision{}, fmt.Errorf("unexpected rate limit response: %T", result)
	}

	allowed, err := int64Value(values[0])
	if err != nil {
		return Decision{}, err
	}

	remainingFloat, err := float64Value(values[1])
	if err != nil {
		return Decision{}, err
	}

	retryAfterMs, err := int64Value(values[2])
	if err != nil {
		return Decision{}, err
	}

	remaining := int(remainingFloat)
	if remaining < 0 {
		remaining = 0
	}

	decision := Decision{
		Allowed:    allowed == 1,
		Limit:      capacity,
		Remaining:  remaining,
		RetryAfter: time.Duration(retryAfterMs) * time.Millisecond,
	}
	if remaining < capacity {
		missing := capacity - remaining
		refillPerToken := float64(s.window) / float64(capacity)
		decision.ResetAfter = time.Duration(float64(missing) * refillPerToken)
	}

	return decision, nil
}

func (s *Service) bucketKey(apiKey string) string {
	return "ratelimit:" + apiKey
}

func int64Value(value interface{}) (int64, error) {
	switch v := value.(type) {
	case int64:
		return v, nil
	case string:
		var parsed int64
		_, err := fmt.Sscan(v, &parsed)
		if err != nil {
			return 0, fmt.Errorf("parse int64 value %q: %w", v, err)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("unexpected int64 value type %T", value)
	}
}

func float64Value(value interface{}) (float64, error) {
	switch v := value.(type) {
	case float64:
		return v, nil
	case int64:
		return float64(v), nil
	case string:
		var parsed float64
		_, err := fmt.Sscan(v, &parsed)
		if err != nil {
			return 0, fmt.Errorf("parse float64 value %q: %w", v, err)
		}
		return parsed, nil
	default:
		return 0, fmt.Errorf("unexpected float64 value type %T", value)
	}
}
