package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"api-gateway-task/internal/auth"
	"api-gateway-task/internal/metrics"
	"api-gateway-task/internal/storage"
)

type Authorizer interface {
	Authorize(ctx context.Context, authorizationHeader, requestPath string) (storage.Token, error)
}

type authContextKey string

const tokenContextKey authContextKey = "auth-token"

type errorResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

func RequireAuth(authorizer Authorizer, httpMetrics *metrics.HTTPMetrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, err := authorizer.Authorize(r.Context(), r.Header.Get("Authorization"), r.URL.Path)
			if err != nil {
				httpMetrics.RecordAuth(authOutcome(err))
				writeAuthError(w, err)
				return
			}

			httpMetrics.RecordAuth("authorized")
			ctx := context.WithValue(r.Context(), tokenContextKey, token)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func TokenFromContext(ctx context.Context) (storage.Token, bool) {
	token, ok := ctx.Value(tokenContextKey).(storage.Token)
	return token, ok
}

func writeAuthError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	message := "authorization failed"

	switch {
	case errors.Is(err, auth.ErrMissingBearerToken), errors.Is(err, auth.ErrInvalidToken):
		status = http.StatusUnauthorized
		message = err.Error()
	case errors.Is(err, auth.ErrRouteNotAllowed):
		status = http.StatusForbidden
		message = err.Error()
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorResponse{
		Status:  "error",
		Message: message,
	})
}

func authOutcome(err error) string {
	switch {
	case errors.Is(err, auth.ErrMissingBearerToken):
		return "missing_token"
	case errors.Is(err, auth.ErrInvalidToken):
		return "invalid_token"
	case errors.Is(err, auth.ErrRouteNotAllowed):
		return "forbidden"
	default:
		return "error"
	}
}
