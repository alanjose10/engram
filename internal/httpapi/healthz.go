package httpapi

import (
	"encoding/json"
	"net/http"
)

type healthStatus struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

// TODO: Use writeJSON helper
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	checks := map[string]string{}
	healthy := true

	if err := s.pool.Ping(ctx); err != nil {
		checks["database"] = err.Error()
		healthy = false
	} else {
		checks["database"] = "ok"
	}

	if _, err := s.store.BucketExists(ctx, s.bucket); err != nil {
		checks["object_store"] = err.Error()
		healthy = false
	} else {
		checks["object_store"] = "ok"
	}

	status := healthStatus{Checks: checks, Status: "ok"}
	w.Header().Set("Content-Type", "application/json")
	if !healthy {
		status.Status = "unhealthy"
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	json.NewEncoder(w).Encode(status)
}
