package middleware

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
)

const adminSecretHeader = "X-Admin-Secret"

func RequireAdminSecret(secret string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			provided := r.Header.Get(adminSecretHeader)
			if subtle.ConstantTimeCompare([]byte(provided), []byte(secret)) != 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(errorResponse{
					Status:  "error",
					Message: "invalid admin secret",
				})
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
