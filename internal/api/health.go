package api

import (
	"context"
	"net/http"
	"time"
)

type ReadinessCheck func(context.Context) error

type HealthHandler struct {
	check   ReadinessCheck
	timeout time.Duration
}

func NewHealthHandler(
	check ReadinessCheck,
	timeout time.Duration,
) *HealthHandler {
	if timeout <= 0 {
		timeout = time.Second
	}
	return &HealthHandler{check: check, timeout: timeout}
}

func (h *HealthHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /live", h.Live)
	mux.HandleFunc("GET /ready", h.Ready)
	mux.HandleFunc("GET /health", h.Ready)
}

func (h *HealthHandler) Live(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *HealthHandler) Ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()

	if h.check == nil || h.check(ctx) != nil {
		writeJSON(
			w,
			http.StatusServiceUnavailable,
			map[string]string{"status": "not ready"},
		)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
