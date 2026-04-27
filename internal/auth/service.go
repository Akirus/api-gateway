package auth

import (
	"context"
	"errors"
	"strings"
	"time"

	"api-gateway-task/internal/storage"
)

var (
	ErrMissingBearerToken = errors.New("missing bearer token")
	ErrInvalidToken       = errors.New("invalid token")
	ErrRouteNotAllowed    = errors.New("route not allowed for token")
)

type TokenReader interface {
	Get(ctx context.Context, apiKey string) (storage.Token, error)
}

type Service struct {
	tokens TokenReader
	now    func() time.Time
}

func NewService(tokens TokenReader) *Service {
	return &Service{
		tokens: tokens,
		now:    time.Now,
	}
}

func (s *Service) Authorize(ctx context.Context, authorizationHeader, requestPath string) (storage.Token, error) {
	apiKey, err := bearerToken(authorizationHeader)
	if err != nil {
		return storage.Token{}, err
	}

	token, err := s.tokens.Get(ctx, apiKey)
	if err != nil {
		if errors.Is(err, storage.ErrTokenNotFound) {
			return storage.Token{}, ErrInvalidToken
		}

		return storage.Token{}, err
	}

	if !token.ExpiresAt.After(s.now()) {
		return storage.Token{}, ErrInvalidToken
	}

	if !routeAllowed(requestPath, token.AllowedRoutes) {
		return storage.Token{}, ErrRouteNotAllowed
	}

	return token, nil
}

func bearerToken(header string) (string, error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return "", ErrMissingBearerToken
	}

	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", ErrMissingBearerToken
	}

	token := strings.TrimSpace(parts[1])
	if token == "" {
		return "", ErrMissingBearerToken
	}

	return token, nil
}

func routeAllowed(requestPath string, allowedRoutes []string) bool {
	for _, allowedRoute := range allowedRoutes {
		if matchesAllowedRoute(requestPath, allowedRoute) {
			return true
		}
	}

	return false
}

func matchesAllowedRoute(requestPath, allowedRoute string) bool {
	if strings.HasSuffix(allowedRoute, "/*") {
		prefix := strings.TrimSuffix(allowedRoute, "*")
		return strings.HasPrefix(requestPath, prefix)
	}

	return requestPath == allowedRoute
}
