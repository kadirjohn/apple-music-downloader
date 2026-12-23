package api

import (
	"errors"
	"net/http"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
)

// publicActionRoutes registers the user actions the spec lists that were missing:
// retrying a failed request and asking for an existing asset through another channel.
func (s *Server) publicActionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/platform/v1/requests/{request_id}/retry",
		requirePerm(rbac.PermRequestsCreate, s.handleRetryRequest))
	mux.HandleFunc("POST /api/platform/v1/requests/{request_id}/deliveries",
		requirePerm(rbac.PermRequestsCreate, s.handleRequestDelivery))
}

// handleRetryRequest re-queues the caller's own failed request.
func (s *Server) handleRetryRequest(w http.ResponseWriter, r *http.Request) {
	req, err := s.ownedRequest(r)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	p := principalFrom(r.Context())
	updated, err := s.Requests.Retry(r.Context(), domain.UserID(p.UserID), req.ID)
	if err != nil {
		switch {
		case errors.Is(err, requests.ErrNotOwner):
			writeError(w, r, http.StatusForbidden, "forbidden", humanMessage("forbidden"))
		case errors.Is(err, requests.ErrIllegalState):
			writeError(w, r, http.StatusConflict, "illegal_state",
				"Bu talep yeniden denenemez (zaten sırada veya hazır).")
		case errors.Is(err, requests.ErrMaintenance):
			writeError(w, r, http.StatusServiceUnavailable, "maintenance", humanMessage("maintenance"))
		default:
			s.serverError(w, r, err)
		}
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"request_id": updated.ID, "state": updated.State})
}

// handleRequestDelivery asks for an already available asset through another permitted
// channel. It never triggers a new acquisition.
func (s *Server) handleRequestDelivery(w http.ResponseWriter, r *http.Request) {
	req, err := s.ownedRequest(r)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	var in struct {
		Mode string `json:"mode"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	p := principalFrom(r.Context())
	job, err := s.Requests.Redeliver(r.Context(), domain.UserID(p.UserID), req.ID,
		domain.DeliveryMode(in.Mode))
	if err != nil {
		switch {
		case errors.Is(err, requests.ErrNotOwner):
			writeError(w, r, http.StatusForbidden, "forbidden", humanMessage("forbidden"))
		case errors.Is(err, requests.ErrDeliveryNotPermitted):
			writeError(w, r, http.StatusForbidden, "delivery_not_permitted", humanMessage("delivery_not_permitted"))
		case errors.Is(err, requests.ErrNotReady):
			writeError(w, r, http.StatusConflict, "not_ready",
				"Dosya henüz hazır değil; önce hazırlanmasını bekleyin.")
		default:
			s.serverError(w, r, err)
		}
		return
	}
	writeJSON(w, r, http.StatusAccepted, map[string]any{
		"delivery_id": job.ID, "mode": job.TargetRef, "state": job.State})
}
