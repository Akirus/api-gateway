package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"api-gateway-task/internal/storage"
)

type TokenCreator interface {
	Create(ctx context.Context, token storage.Token) error
}

type AdminHandler struct {
	tokens TokenCreator
	now    func() time.Time
}

type CreateTokenRequest struct {
	RateLimit     int      `json:"rate_limit"`
	ExpiresAt     string   `json:"expires_at"`
	AllowedRoutes []string `json:"allowed_routes"`
}

type ErrorResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

func NewAdminHandler(tokens TokenCreator) *AdminHandler {
	return &AdminHandler{
		tokens: tokens,
		now:    time.Now,
	}
}

// CreateToken godoc
// @Summary Create bearer token
// @Description Creates a Redis-backed opaque bearer token with route and rate-limit metadata.
// @Tags admin
// @Accept json
// @Produce json
// @Param X-Admin-Secret header string true "Admin shared secret"
// @Param request body auth.CreateTokenRequest true "Token payload"
// @Success 201 {object} storage.Token
// @Failure 400 {object} auth.ErrorResponse
// @Failure 401 {object} auth.ErrorResponse
// @Failure 500 {object} auth.ErrorResponse
// @Router /admin/tokens [post]
func (h *AdminHandler) CreateToken(w http.ResponseWriter, r *http.Request) {
	var req CreateTokenRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Status:  "error",
			Message: "invalid request body",
		})
		return
	}

	token, err := h.tokenFromRequest(req)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{
			Status:  "error",
			Message: err.Error(),
		})
		return
	}

	if err := h.tokens.Create(r.Context(), token); err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{
			Status:  "error",
			Message: "failed to store token",
		})
		return
	}

	writeJSON(w, http.StatusCreated, token)
}

func (h *AdminHandler) tokenFromRequest(req CreateTokenRequest) (storage.Token, error) {
	expiresAt, err := time.Parse(time.RFC3339, strings.TrimSpace(req.ExpiresAt))
	if err != nil {
		return storage.Token{}, errors.New("expires_at must be a valid RFC3339 timestamp")
	}

	if req.RateLimit <= 0 {
		return storage.Token{}, errors.New("rate_limit must be greater than zero")
	}

	if len(req.AllowedRoutes) == 0 {
		return storage.Token{}, errors.New("allowed_routes must contain at least one route")
	}

	apiKey, err := generateAPIKey()
	if err != nil {
		return storage.Token{}, errors.New("failed to generate api_key")
	}

	allowedRoutes := normalizeRoutes(req.AllowedRoutes)
	if len(allowedRoutes) == 0 {
		return storage.Token{}, errors.New("allowed_routes must contain at least one non-empty route")
	}

	token := storage.Token{
		APIKey:        apiKey,
		RateLimit:     req.RateLimit,
		ExpiresAt:     expiresAt.UTC(),
		AllowedRoutes: allowedRoutes,
	}

	if !token.ExpiresAt.After(h.now()) {
		return storage.Token{}, errors.New("expires_at must be in the future")
	}

	return token, nil
}

func normalizeRoutes(routes []string) []string {
	normalized := make([]string, 0, len(routes))
	for _, route := range routes {
		trimmed := strings.TrimSpace(route)
		if trimmed == "" {
			continue
		}

		normalized = append(normalized, trimmed)
	}

	return normalized
}

func generateAPIKey() (string, error) {
	// The API key uses 12 random bytes from crypto/rand. That gives 96 bits of entropy.
	// With a uniformly random 96-bit space, accidental collisions are negligibly unlikely
	// for this gateway's token volumes. Even at 1 billion generated keys, the birthday-bound
	// collision probability is still on the order of 10^-12.
	randomBytes := make([]byte, 12)
	if _, err := rand.Read(randomBytes); err != nil {
		return "", err
	}

	encoded := hex.EncodeToString(randomBytes)
	// The 24 hex characters are formatted as 8-8-8 groups to keep the token readable
	// enough for logs and manual testing without changing the underlying entropy.
	return encoded[0:8] + "-" + encoded[8:16] + "-" + encoded[16:24], nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
