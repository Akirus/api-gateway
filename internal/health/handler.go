package health

import (
	"encoding/json"
	"net/http"
	"time"
)

type StatusResponse struct {
	Status    string            `json:"status"`
	Service   string            `json:"service"`
	Timestamp string            `json:"timestamp"`
	Checks    map[string]string `json:"checks,omitempty"`
}

// LivenessHandler godoc
// @Summary Liveness probe
// @Description Returns the gateway liveness status.
// @Tags system
// @Produce json
// @Success 200 {object} health.StatusResponse
// @Router /healthz [get]
func LivenessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, StatusResponse{
			Status:    "ok",
			Service:   "api-gateway",
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		})
	}
}

// ReadinessHandler godoc
// @Summary Readiness probe
// @Description Returns the gateway readiness status.
// @Tags system
// @Produce json
// @Success 200 {object} health.StatusResponse
// @Router /readyz [get]
func ReadinessHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Redis and other dependency checks will plug in here once storage is wired.
		writeJSON(w, http.StatusOK, StatusResponse{
			Status:    "ready",
			Service:   "api-gateway",
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Checks: map[string]string{
				"http-server": "ok",
			},
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, payload StatusResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(payload); err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
	}
}
