package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const defaultTokenKeyPrefix = "token:"

var ErrTokenNotFound = errors.New("token not found")

type RedisClient interface {
	Get(ctx context.Context, key string) *redis.StringCmd
	Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
}

type Token struct {
	APIKey        string    `json:"api_key"`
	RateLimit     int       `json:"rate_limit"`
	ExpiresAt     time.Time `json:"expires_at"`
	AllowedRoutes []string  `json:"allowed_routes"`
}

type TokenStore struct {
	client    RedisClient
	keyPrefix string
	now       func() time.Time
}

func NewTokenStore(client RedisClient) *TokenStore {
	return &TokenStore{
		client:    client,
		keyPrefix: defaultTokenKeyPrefix,
		now:       time.Now,
	}
}

func (s *TokenStore) Create(ctx context.Context, token Token) error {
	if token.APIKey == "" {
		return errors.New("token api key must not be empty")
	}

	ttl := time.Until(token.ExpiresAt)
	if ttl <= 0 {
		return errors.New("token expiration must be in the future")
	}

	payload, err := json.Marshal(token)
	if err != nil {
		return fmt.Errorf("marshal token: %w", err)
	}

	if err := s.client.Set(ctx, s.tokenKey(token.APIKey), payload, ttl).Err(); err != nil {
		return fmt.Errorf("store token: %w", err)
	}

	return nil
}

func (s *TokenStore) Get(ctx context.Context, apiKey string) (Token, error) {
	rawToken, err := s.client.Get(ctx, s.tokenKey(apiKey)).Result()
	if errors.Is(err, redis.Nil) {
		return Token{}, ErrTokenNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("read token: %w", err)
	}

	var token Token
	if err := json.Unmarshal([]byte(rawToken), &token); err != nil {
		return Token{}, fmt.Errorf("decode token: %w", err)
	}

	// Redis TTL should remove expired tokens, but the explicit check protects callers
	// if an old value is present without expiry or during migration/debug scenarios.
	if !token.ExpiresAt.After(s.now()) {
		_, _ = s.client.Del(ctx, s.tokenKey(apiKey)).Result()
		return Token{}, ErrTokenNotFound
	}

	return token, nil
}

func (s *TokenStore) tokenKey(apiKey string) string {
	return s.keyPrefix + apiKey
}
