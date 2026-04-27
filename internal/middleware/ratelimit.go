package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"

	"api-gateway-task/internal/metrics"
	"api-gateway-task/internal/ratelimit"
	"api-gateway-task/internal/storage"
)

type RateLimiter interface {
	Allow(ctx context.Context, token storage.Token) (ratelimit.Decision, error)
}

func RequireRateLimit(limiter RateLimiter, httpMetrics *metrics.HTTPMetrics) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := TokenFromContext(r.Context())
			if !ok {
				httpMetrics.RecordRateLimit("missing_token_context")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(errorResponse{
					Status:  "error",
					Message: "missing authorized token context",
				})
				return
			}

			decision, err := limiter.Allow(r.Context(), token)
			if err != nil {
				httpMetrics.RecordRateLimit("error")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(errorResponse{
					Status:  "error",
					Message: "rate limit evaluation failed",
				})
				return
			}

			writeRateLimitHeaders(w.Header(), decision)
			if !decision.Allowed {
				httpMetrics.RecordRateLimit("rejected")
				if decision.RetryAfter > 0 {
					w.Header().Set("Retry-After", strconv.FormatInt(int64(decision.RetryAfter.Seconds()+0.999999999), 10))
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(errorResponse{
					Status:  "error",
					Message: "rate limit exceeded",
				})
				return
			}

			httpMetrics.RecordRateLimit("allowed")
			next.ServeHTTP(w, r)
		})
	}
}

func writeRateLimitHeaders(headers http.Header, decision ratelimit.Decision) {
	headers.Set("X-RateLimit-Limit", strconv.Itoa(decision.Limit))
	headers.Set("X-RateLimit-Remaining", strconv.Itoa(decision.Remaining))
	if decision.ResetAfter > 0 {
		headers.Set("X-RateLimit-Reset", strconv.FormatInt(int64(decision.ResetAfter.Seconds()+0.999999999), 10))
	}
}
