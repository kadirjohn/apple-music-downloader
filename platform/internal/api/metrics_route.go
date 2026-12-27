package api

import "net/http"

// handleMetrics serves Prometheus text for internal scrapers. It is mounted on the
// private network only (the reverse proxy does not forward /metrics publicly).
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if s.Metrics == nil {
		http.NotFound(w, r)
		return
	}
	text, err := s.Metrics.Prometheus(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(text))
}
