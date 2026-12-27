package api

import (
	"net/http"
	"strings"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// Uncertain deliveries exist because a Telegram send timed out: the platform cannot
// know whether the message was delivered. Only a human can settle that, by checking
// the chat. This endpoint records their decision; it never re-sends automatically,
// because doing so could duplicate a message the user already has.
func (s *Server) deliveryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/platform/v1/admin/deliveries/{delivery_id}/reconcile",
		requirePerm(rbac.PermAdminDeliveryRecon, s.handleReconcileDelivery))
	mux.HandleFunc("GET /api/platform/v1/admin/operations/uncertain",
		requirePerm(rbac.PermAdminDeliveryRecon, s.handleUncertainOps))
}

func (s *Server) handleUncertainOps(w http.ResponseWriter, r *http.Request) {
	ops, err := s.DB.UncertainRemoteOps(r.Context(), 100)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	out := make([]map[string]any, 0, len(ops))
	for _, op := range ops {
		out = append(out, map[string]any{
			"operation_id": op.OperationID, "kind": op.Kind, "asset_id": op.AssetID,
			"state": op.State, "started_at": op.StartedAt,
			"last_error_code": op.LastErrorCode,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"operations": out, "count": len(out)})
}

type reconcileInput struct {
	// Outcome is the operator's finding: "delivered" or "not_delivered".
	Outcome string `json:"outcome"`
	// Note is a short operator memo kept in the audit log.
	Note string `json:"note"`
}

func (s *Server) handleReconcileDelivery(w http.ResponseWriter, r *http.Request) {
	var in reconcileInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	outcome := strings.ToLower(strings.TrimSpace(in.Outcome))
	if outcome != "delivered" && outcome != "not_delivered" {
		writeErrorDetails(w, r, http.StatusBadRequest, "bad_request",
			"Sonuç 'delivered' veya 'not_delivered' olmalı.",
			map[string]any{"allowed": []string{"delivered", "not_delivered"}})
		return
	}
	id := domain.DeliveryID(r.PathValue("delivery_id"))
	job, err := s.DB.DeliveryByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// Only an uncertain delivery needs reconciling; anything else is a mistake the
	// operator should see rather than have silently accepted.
	if job.State != domain.DeliveryUncertain && job.State != domain.DeliverySending && job.State != domain.DeliveryRetryWait {
		writeErrorDetails(w, r, http.StatusConflict, "illegal_state",
			"Bu teslimat mutabakat gerektiren bir durumda değil.",
			map[string]any{"state": job.State})
		return
	}

	final := domain.DeliveryFailed
	if outcome == "delivered" {
		final = domain.DeliverySucceeded
	}
	if err := s.DB.ReconcileDelivery(r.Context(), id, final, "reconciled_"+outcome); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "delivery.reconcile", "delivery", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{
		"delivery_id": id, "outcome": outcome, "state": final,
	})
}
