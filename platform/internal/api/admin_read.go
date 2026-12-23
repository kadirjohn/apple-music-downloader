package api

import (
	"net/http"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// adminReadRoutes registers the read-only admin endpoints the spec lists but that were
// missing: record detail views, provider detail/events, the audit log, and the metrics
// summary as a first-class endpoint.
func (s *Server) adminReadRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/platform/v1/admin/users/{user_id}", requirePerm(rbac.PermAdminUsersManage, s.handleAdminUserDetail))
	mux.HandleFunc("GET /api/platform/v1/admin/requests/{request_id}", requirePerm(rbac.PermAdminQueueRead, s.handleAdminRequestDetail))
	mux.HandleFunc("GET /api/platform/v1/admin/deliveries/{delivery_id}", requirePerm(rbac.PermAdminDeliveryRecon, s.handleAdminDeliveryDetail))
	mux.HandleFunc("GET /api/platform/v1/admin/providers/{provider_id}", requirePerm(rbac.PermAdminProvidersRead, s.handleAdminProviderDetail))
	mux.HandleFunc("GET /api/platform/v1/admin/providers/{provider_id}/events", requirePerm(rbac.PermAdminProvidersRead, s.handleAdminProviderEvents))
	mux.HandleFunc("GET /api/platform/v1/admin/audit", requirePerm(rbac.PermAdminLogsRead, s.handleAdminAudit))
	mux.HandleFunc("GET /api/platform/v1/admin/logs", requirePerm(rbac.PermAdminLogsRead, s.handleAdminLogs))
	mux.HandleFunc("GET /api/platform/v1/admin/metrics/summary", requirePerm(rbac.PermAdminProvidersRead, s.handleAdminMetricsSummary))
}

func (s *Server) handleAdminUserDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u, err := s.DB.UserByID(ctx, domain.UserID(r.PathValue("user_id")))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	role, _ := s.DB.RoleName(ctx, u.RoleID)
	limits, _ := s.DB.LimitsForUser(ctx, u.ID, domain.UserLimits{})
	active, _ := s.DB.CountActiveRequestsForUser(ctx, u.ID)
	links := make([]map[string]any, 0, 2)
	if s.TelegramStore != nil {
		if rows, lerr := s.TelegramStore.LinksForUser(ctx, u.ID); lerr == nil {
			for _, l := range rows {
				links = append(links, map[string]any{
					"link_id": l.ID, "bot_id": l.BotID, "consented_at": l.ConsentedAt})
			}
		}
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"user_id": u.ID, "username": u.Username, "role": role, "status": u.Status,
		"created_at": u.CreatedAt, "limits": limits, "active_requests": active,
		"telegram_links": links,
	})
}

func (s *Server) handleAdminRequestDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	req, err := s.DB.RequestByID(ctx, domain.RequestID(r.PathValue("request_id")))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	asset, _ := s.DB.AssetByID(ctx, req.AssetID)
	track, _ := s.DB.TrackByID(ctx, req.TrackID)
	deliveries, _ := s.DB.DeliveriesForRequest(ctx, req.ID)
	// The user-facing projection adds queue position, ETA and availability, so the
	// admin detail view explains the same state without a second client.
	dto := s.requestSnapshot(r, req)
	writeJSON(w, r, http.StatusOK, map[string]any{
		"request":    dto,
		"track":      map[string]any{"track_id": track.ID, "title": track.Title, "artist": track.Artist},
		"asset":      assetDTO(asset),
		"deliveries": deliveries,
	})
}

func (s *Server) handleAdminDeliveryDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d, err := s.DB.DeliveryByID(ctx, domain.DeliveryID(r.PathValue("delivery_id")))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ops := make([]map[string]any, 0, 2)
	if d.OperationID != "" {
		if op, oerr := s.DB.RemoteOpByOperation(ctx, d.OperationID); oerr == nil {
			ops = append(ops, map[string]any{
				"operation_id": op.OperationID, "kind": op.Kind, "state": op.State,
				"started_at": op.StartedAt, "last_error_code": op.LastErrorCode,
			})
		}
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"delivery": d, "remote_operations": ops})
}

func (s *Server) handleAdminProviderDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("provider_id")
	ctx := r.Context()
	policy, state, err := s.DB.LimitPolicyByScope(ctx, "provider", id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	depth, _ := s.DB.QueueDepth(ctx)
	events, _ := s.DB.LatestLimitEvents(ctx, id, 20)
	items := make([]map[string]any, 0, len(events))
	for _, e := range events {
		items = append(items, map[string]any{
			"outcome": e.Outcome, "http_status": e.HTTPStatus, "safe_error_code": e.SafeErrorCode,
			"requested_at": e.RequestedAt, "retry_after_ms": e.RetryAfterMS,
			"cooldown_until": e.CooldownUntil,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"provider_id": id, "limits": policy, "state": state,
		"queue_depth": depth, "recent_events": items,
	})
}

func (s *Server) handleAdminProviderEvents(w http.ResponseWriter, r *http.Request) {
	events, err := s.DB.LatestLimitEvents(r.Context(), r.PathValue("provider_id"), intParam(r, "limit", 50))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(events))
	for _, e := range events {
		items = append(items, map[string]any{
			"provider_id": e.ProviderID, "account_id": e.AccountID,
			"service_class": e.ServiceClass, "job_id": e.JobID, "outcome": e.Outcome,
			"http_status": e.HTTPStatus, "requested_at": e.RequestedAt,
			"retry_after_ms": e.RetryAfterMS, "cooldown_until": e.CooldownUntil,
			"safe_error_code": e.SafeErrorCode,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"events": items})
}

func (s *Server) handleAdminAudit(w http.ResponseWriter, r *http.Request) {
	entries, total, err := s.DB.ListAudit(r.Context(), intParam(r, "limit", 50), intParam(r, "offset", 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		items = append(items, map[string]any{
			"actor_user_id": e.ActorUserID, "action": e.Action,
			"resource_type": e.ResourceType, "resource_id": e.ResourceID,
			"outcome": e.Outcome, "request_id": e.RequestID, "created_at": e.CreatedAt,
			"diff_redacted": e.DiffRedacted,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"entries": items, "total": total})
}

// handleAdminLogs returns the structured request log the process already retains.
//
// There is no log database by design: logs are redacted at the source and shipped to
// stdout. This endpoint therefore serves the bounded in-memory ring the server keeps,
// which is what an operator looking at the admin UI needs, without ever exposing
// headers, cookies or tokens.
func (s *Server) handleAdminLogs(w http.ResponseWriter, r *http.Request) {
	items := s.recentLogs(intParam(r, "limit", 100))
	writeJSON(w, r, http.StatusOK, map[string]any{
		"entries": items, "source": "memory",
		"hint": "Kalıcı log için süreç çıktısını toplayın; bu uç yalnız son istekleri gösterir.",
	})
}

func (s *Server) handleAdminMetricsSummary(w http.ResponseWriter, r *http.Request) {
	if s.Metrics == nil {
		writeError(w, r, http.StatusServiceUnavailable, "not_ready", humanMessage("not_ready"))
		return
	}
	summary, err := s.Metrics.Summary(r.Context(), intParam(r, "days", 30))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, summary)
}

// assetDTO renders an asset without leaking internal paths.
func assetDTO(a domain.Asset) map[string]any {
	return map[string]any{
		"asset_id": a.ID, "track_id": a.TrackID, "profile_id": a.ProfileID,
		"state": a.State, "recoverability": a.Recoverability, "container": a.Container,
		"codec": a.ActualCodec, "mime_type": a.MIMEType, "bytes": a.Bytes,
		"sha256": a.SHA256, "duration_ms": a.DurationMS, "verified_at": a.VerifiedAt,
		"created_at": a.CreatedAt,
	}
}
