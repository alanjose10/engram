package httpapi

import "net/http"

type healthStatus struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
}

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

	if err := s.tree.Ping(ctx); err != nil {
		checks["object_store"] = err.Error()
		healthy = false
	} else {
		checks["object_store"] = "ok"
	}

	status := http.StatusOK
	body := healthStatus{Status: "ok", Checks: checks}
	if !healthy {
		status = http.StatusServiceUnavailable
		body.Status = "unhealthy"
	}
	writeJSON(w, status, body)
}
