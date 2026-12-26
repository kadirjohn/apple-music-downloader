package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/limits"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// adminRoutes registers the admin surface. Every route declares its own permission.
func (s *Server) adminRoutes(mux *http.ServeMux) {
	// Dashboard.
	mux.HandleFunc("GET /api/platform/v1/admin/dashboard", requirePerm(rbac.PermAdminProvidersRead, s.handleAdminDashboard))

	// Queue.
	mux.HandleFunc("GET /api/platform/v1/admin/queue", requirePerm(rbac.PermAdminQueueRead, s.handleAdminQueue))
	mux.HandleFunc("GET /api/platform/v1/admin/queue/{job_id}", requirePerm(rbac.PermAdminQueueRead, s.handleAdminQueueJob))
	mux.HandleFunc("POST /api/platform/v1/admin/queue/{job_id}/pause", requirePerm(rbac.PermAdminQueueModify, s.handleAdminJobPause))
	mux.HandleFunc("POST /api/platform/v1/admin/queue/{job_id}/resume", requirePerm(rbac.PermAdminQueueModify, s.handleAdminJobResume))
	mux.HandleFunc("POST /api/platform/v1/admin/queue/{job_id}/cancel", requirePerm(rbac.PermAdminQueueModify, s.handleAdminJobCancel))

	// Requests + deliveries (review).
	mux.HandleFunc("GET /api/platform/v1/admin/requests", requirePerm(rbac.PermAdminQueueRead, s.handleAdminRequests))
	mux.HandleFunc("GET /api/platform/v1/admin/deliveries", requirePerm(rbac.PermAdminDeliveryRecon, s.handleAdminDeliveries))

	// Users + invites.
	mux.HandleFunc("GET /api/platform/v1/admin/users", requirePerm(rbac.PermAdminUsersManage, s.handleAdminUsers))
	mux.HandleFunc("PATCH /api/platform/v1/admin/users/{user_id}", requirePerm(rbac.PermAdminUsersManage, s.handleAdminUserPatch))
	mux.HandleFunc("PUT /api/platform/v1/admin/users/{user_id}/limits", requirePerm(rbac.PermAdminUsersManage, s.handleAdminUserLimits))
	mux.HandleFunc("POST /api/platform/v1/admin/invites", requirePerm(rbac.PermAdminUsersManage, s.handleAdminCreateInvite))

	// Quality profiles: an operator cannot pick a target they cannot list.
	mux.HandleFunc("GET /api/platform/v1/admin/profiles", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminProfiles))

	// Catalog + tags.
	mux.HandleFunc("GET /api/platform/v1/admin/tracks", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminTracks))
	mux.HandleFunc("POST /api/platform/v1/admin/tracks", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminCreateTrack))
	mux.HandleFunc("PATCH /api/platform/v1/admin/tracks/{track_id}", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminTrackPatch))
	mux.HandleFunc("GET /api/platform/v1/admin/tracks/{track_id}/tags", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminGetTags))
	mux.HandleFunc("PUT /api/platform/v1/admin/tracks/{track_id}/tags", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminSetTags))

	// Rights.
	mux.HandleFunc("GET /api/platform/v1/admin/rights/policies", requirePerm(rbac.PermAdminRightsReview, s.handleAdminRights))
	mux.HandleFunc("POST /api/platform/v1/admin/rights/policies", requirePerm(rbac.PermAdminRightsReview, s.handleAdminCreatePolicy))
	mux.HandleFunc("POST /api/platform/v1/admin/rights/policies/{policy_id}/revoke", requirePerm(rbac.PermAdminRightsRevoke, s.handleAdminRevokePolicy))

	// Providers + limits.
	mux.HandleFunc("GET /api/platform/v1/admin/providers", requirePerm(rbac.PermAdminProvidersRead, s.handleAdminProviders))
	mux.HandleFunc("PUT /api/platform/v1/admin/providers/{provider_id}/limits", requirePerm(rbac.PermAdminProvidersConf, s.handleAdminProviderLimits))
	mux.HandleFunc("POST /api/platform/v1/admin/providers/{provider_id}/pause", requirePerm(rbac.PermAdminProvidersConf, s.handleAdminProviderPause))
	mux.HandleFunc("POST /api/platform/v1/admin/providers/{provider_id}/resume", requirePerm(rbac.PermAdminProvidersConf, s.handleAdminProviderResume))
	mux.HandleFunc("GET /api/platform/v1/admin/amdl/status", requirePerm(rbac.PermAdminProvidersRead, s.handleAMDLStatus))

	// Storage policy.
	mux.HandleFunc("GET /api/platform/v1/admin/storage/policy", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminStorageGet))
	mux.HandleFunc("PUT /api/platform/v1/admin/storage/policy", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminStoragePut))
	mux.HandleFunc("GET /api/platform/v1/admin/storage/usage", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminStorageUsage))

	// Maintenance.
	mux.HandleFunc("GET /api/platform/v1/admin/settings/maintenance", requirePerm(rbac.PermAdminMaintenance, s.handleAdminGetMaintenance))
	mux.HandleFunc("PUT /api/platform/v1/admin/settings/maintenance", requirePerm(rbac.PermAdminMaintenance, s.handleAdminPutMaintenance))

	// Backups.
	mux.HandleFunc("GET /api/platform/v1/admin/backups", requirePerm(rbac.PermAdminBackupCreate, s.handleAdminListBackups))
	mux.HandleFunc("POST /api/platform/v1/admin/backups", requirePerm(rbac.PermAdminBackupCreate, s.handleAdminCreateBackup))
	mux.HandleFunc("POST /api/platform/v1/admin/backups/{backup_id}/restore-check", requirePerm(rbac.PermAdminBackupRestore, s.handleAdminRestoreCheck))
}

// -- dashboard ---------------------------------------------------------------

func (s *Server) handleAdminDashboard(w http.ResponseWriter, r *http.Request) {
	if s.Metrics == nil || s.Maintenance == nil {
		writeError(w, r, http.StatusServiceUnavailable, "not_ready", "Panel verisi henüz hazır değil.")
		return
	}
	ctx := r.Context()
	days := intParam(r, "days", 30)
	summary, err := s.Metrics.Summary(ctx, days)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	depth, err := s.DB.QueueDepth(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	stagingCount, stagingBytes, _ := s.DB.LocalLocationUsage(ctx, domain.StorageEphemeral)
	libCount, libBytes, _ := s.DB.LocalLocationUsage(ctx, domain.StorageLibrary)
	maint, _ := s.Maintenance.Current(ctx)
	writeJSON(w, r, http.StatusOK, map[string]any{
		"summary":           summary,
		"queue_depth":       depth,
		"staging_locations": stagingCount,
		"staging_bytes":     stagingBytes,
		"library_locations": libCount,
		"library_bytes":     libBytes,
		"maintenance":       maint,
	})
}

// -- queue -------------------------------------------------------------------

func (s *Server) handleAdminQueue(w http.ResponseWriter, r *http.Request) {
	states := parseJobStates(r.URL.Query()["state"])
	jobs, total, err := s.DB.ListJobs(r.Context(), states, intParam(r, "limit", 25), intParam(r, "offset", 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(jobs))
	for _, j := range jobs {
		items = append(items, map[string]any{
			"job_id": j.Job.ID, "asset_id": j.Job.AssetID, "track_id": j.TrackID,
			"title": j.Title, "artist": j.Artist, "profile_id": j.ProfileID,
			"state": j.Job.State, "sponsor": j.Sponsor, "watchers": j.Watchers,
			"attempt_count": j.Job.AttemptCount, "max_attempts": j.Job.MaxAttempts,
			"next_attempt_at": j.Job.NextAttemptAt, "last_error_code": j.Job.LastErrorCode,
			"enqueue_seq": j.Job.EnqueueSeq, "paused_reason": j.Job.PausedReason,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"jobs": items, "total": total})
}

func (s *Server) handleAdminQueueJob(w http.ResponseWriter, r *http.Request) {
	job, err := s.DB.JobByID(r.Context(), domain.JobID(r.PathValue("job_id")))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	watchers, _ := s.DB.WatchersForJob(r.Context(), job.ID)
	writeJSON(w, r, http.StatusOK, map[string]any{"job": job, "watchers": len(watchers)})
}

func (s *Server) handleAdminJobPause(w http.ResponseWriter, r *http.Request) {
	id := domain.JobID(r.PathValue("job_id"))
	if err := s.DB.SetJobPaused(r.Context(), id, true, "operator"); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "queue.pause", "job", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{"job_id": id, "state": domain.JobPaused})
}

func (s *Server) handleAdminJobResume(w http.ResponseWriter, r *http.Request) {
	id := domain.JobID(r.PathValue("job_id"))
	if err := s.DB.SetJobPaused(r.Context(), id, false, ""); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "queue.resume", "job", string(id))
	if s.WakeAcquisition != nil {
		s.WakeAcquisition()
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"job_id": id, "state": domain.JobQueued})
}

func (s *Server) handleAdminJobCancel(w http.ResponseWriter, r *http.Request) {
	id := domain.JobID(r.PathValue("job_id"))
	job, err := s.DB.JobByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	watchers, _ := s.DB.WatchersForJob(r.Context(), id)
	cancelled := false
	if !job.State.Terminal() {
		res, err := s.DB.SQL.ExecContext(r.Context(), `
			UPDATE acquisition_jobs SET state = 'cancelled', updated_at = ?, finished_at = ?
			WHERE id = ? AND state IN ('queued','paused','waiting_rate_limit','retry_wait')`,
			db.NowMS(), db.NowMS(), id)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		n, _ := res.RowsAffected()
		cancelled = n == 1
	}
	s.audit(r, "queue.cancel", "job", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{
		"job_id": id, "cancelled": cancelled, "affected_watchers": len(watchers),
	})
}

// -- requests + deliveries ---------------------------------------------------

func (s *Server) handleAdminRequests(w http.ResponseWriter, r *http.Request) {
	list, total, err := s.DB.ListRequests(r.Context(), domain.UserID(r.URL.Query().Get("user_id")),
		parseStates(r.URL.Query()["state"]), intParam(r, "limit", 25), intParam(r, "offset", 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]any, 0, len(list))
	for _, req := range list {
		items = append(items, s.requestSnapshot(r, req))
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"requests": items, "total": total})
}

func (s *Server) handleAdminDeliveries(w http.ResponseWriter, r *http.Request) {
	var states []domain.DeliveryState
	for _, v := range r.URL.Query()["state"] {
		states = append(states, domain.DeliveryState(v))
	}
	list, total, err := s.DB.ListDeliveries(r.Context(), states, intParam(r, "limit", 25), intParam(r, "offset", 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	uncertain, _ := s.DB.UncertainRemoteOps(r.Context(), 50)
	items := make([]map[string]any, 0, len(list))
	for _, d := range list {
		items = append(items, map[string]any{
			"delivery_id": d.ID, "request_id": d.RequestID, "kind": d.DestinationKind,
			"state": d.State, "attempt_count": d.AttemptCount, "last_error_code": d.LastErrorCode,
			"receipt_id": d.ReceiptID, "next_attempt_at": d.NextAttemptAt,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"deliveries": items, "total": total,
		"uncertain_operations": len(uncertain)})
}

// -- users -------------------------------------------------------------------

func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	users, total, err := s.DB.ListUsers(r.Context(), intParam(r, "limit", 25), intParam(r, "offset", 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(users))
	for _, u := range users {
		role, _ := s.DB.RoleName(r.Context(), u.RoleID)
		limits, _ := s.DB.LimitsForUser(r.Context(), u.ID, s.Requests.Defaults)
		items = append(items, map[string]any{
			"user_id": u.ID, "username": u.Username, "role": role, "status": u.Status,
			"created_at": u.CreatedAt, "limits": limits,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"users": items, "total": total})
}

type userPatch struct {
	Role   string `json:"role,omitempty"`
	Status string `json:"status,omitempty"`
}

func (s *Server) handleAdminUserPatch(w http.ResponseWriter, r *http.Request) {
	var in userPatch
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	uid := domain.UserID(r.PathValue("user_id"))
	u, err := s.DB.UserByID(r.Context(), uid)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	roleID := u.RoleID
	if in.Role != "" {
		roleID, err = s.DB.RoleIDByName(r.Context(), in.Role)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "bad_request", "Bilinmeyen rol.")
			return
		}
	}
	status := u.Status
	if in.Status != "" {
		switch in.Status {
		case "enabled", "suspended", "deleted":
			status = in.Status
		default:
			writeError(w, r, http.StatusBadRequest, "bad_request", "Bilinmeyen durum.")
			return
		}
	}
	if err := s.DB.UpdateUserRoleStatus(r.Context(), uid, roleID, status); err != nil {
		s.serverError(w, r, err)
		return
	}
	// Suspension/deletion ends the user's sessions immediately.
	if status != "enabled" {
		_, _ = s.DB.RevokeUserSessions(r.Context(), s.DB.SQL, uid, "")
	}
	s.audit(r, "user.update", "user", string(uid))
	writeJSON(w, r, http.StatusOK, map[string]any{"user_id": uid, "role": in.Role, "status": status})
}

func (s *Server) handleAdminUserLimits(w http.ResponseWriter, r *http.Request) {
	var in domain.UserLimits
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	uid := domain.UserID(r.PathValue("user_id"))
	if err := s.DB.SetUserLimits(r.Context(), uid, in); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "user.limits", "user", string(uid))
	writeJSON(w, r, http.StatusOK, in)
}

type inviteInput struct {
	Role     string `json:"role"`
	TTLHours int    `json:"ttl_hours"`
	Note     string `json:"note"`
}

func (s *Server) handleAdminCreateInvite(w http.ResponseWriter, r *http.Request) {
	var in inviteInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if in.Role == "" {
		in.Role = rbac.RoleUser
	}
	if in.TTLHours <= 0 || in.TTLHours > 24*30 {
		in.TTLHours = 72
	}
	roleID, err := s.DB.RoleIDByName(r.Context(), in.Role)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Bilinmeyen rol.")
		return
	}
	token := ids.RandomToken(24)
	p := principalFrom(r.Context())
	id := domain.InviteID(ids.New(ids.Invite))
	if err := s.DB.CreateInvite(r.Context(), id, auth.TokenHash(token), roleID,
		domain.UserID(p.UserID), s.Now().Add(time.Duration(in.TTLHours)*time.Hour), in.Note); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "invite.create", "invite", string(id))
	// The raw token is returned exactly once.
	writeJSON(w, r, http.StatusCreated, map[string]any{"invite_id": id, "token": token,
		"expires_in_hours": in.TTLHours})
}

// -- storage + maintenance ---------------------------------------------------

func (s *Server) handleAdminStorageGet(w http.ResponseWriter, r *http.Request) {
	sp, err := s.DB.StoragePolicy(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, sp)
}

type storagePut struct {
	Preset               string   `json:"preset"`
	Capabilities         []string `json:"capabilities"`
	AllowFallback        bool     `json:"allow_fallback"`
	ConsentRequired      bool     `json:"fallback_consent_required"`
	EphemeralTTLSec      int64    `json:"ephemeral_ttl_seconds"`
	GrantTTLSec          int64    `json:"grant_ttl_seconds"`
	LibraryEnabled       bool     `json:"library_enabled"`
	LibraryRetentionDays int64    `json:"library_retention_days"`
	ExpectedVersion      int64    `json:"expected_version"`
}

func (s *Server) handleAdminStoragePut(w http.ResponseWriter, r *http.Request) {
	var in storagePut
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if in.Preset == "" {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Preset gerekli.")
		return
	}
	caps := make([]domain.DeliveryMode, 0, len(in.Capabilities))
	for _, c := range in.Capabilities {
		caps = append(caps, domain.DeliveryMode(c))
	}
	p := principalFrom(r.Context())
	row := db.StoragePolicyRow{
		Preset: domain.Preset(in.Preset), Capabilities: caps, AllowFallback: in.AllowFallback,
		ConsentRequired: in.ConsentRequired, EphemeralTTLSec: in.EphemeralTTLSec,
		GrantTTLSec: in.GrantTTLSec, LibraryEnabled: in.LibraryEnabled,
		LibraryRetentionDays: in.LibraryRetentionDays, UpdatedBy: p.Username,
	}
	if row.EphemeralTTLSec <= 0 {
		row.EphemeralTTLSec = 900
	}
	if row.GrantTTLSec <= 0 {
		row.GrantTTLSec = 300
	}
	version, err := s.DB.SetStoragePolicy(r.Context(), row, in.ExpectedVersion)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	s.audit(r, "storage.policy", "settings", "storage_policy")
	writeJSON(w, r, http.StatusOK, map[string]any{"version": version, "preset": in.Preset})
}

func (s *Server) handleAdminStorageUsage(w http.ResponseWriter, r *http.Request) {
	if s.Staging == nil {
		writeError(w, r, http.StatusServiceUnavailable, "not_ready", "Depolama hazır değil.")
		return
	}

	ephCount, ephBytes, _ := s.DB.LocalLocationUsage(r.Context(), domain.StorageEphemeral)
	libCount, libBytes, _ := s.DB.LocalLocationUsage(r.Context(), domain.StorageLibrary)
	writeJSON(w, r, http.StatusOK, map[string]any{
		"ephemeral":              map[string]any{"count": ephCount, "bytes": ephBytes},
		"library":                map[string]any{"count": libCount, "bytes": libBytes},
		"staging_reserved_bytes": s.Staging.Usage(),
	})
}

func (s *Server) handleAdminGetMaintenance(w http.ResponseWriter, r *http.Request) {
	st, err := s.Maintenance.Current(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, st)
}

type maintenancePut struct {
	Mode            string     `json:"mode"`
	ReasonPublic    string     `json:"reason_public"`
	ReasonPrivate   string     `json:"reason_private"`
	Until           *time.Time `json:"until,omitempty"`
	ExpectedVersion int64      `json:"expected_version"`
}

func (s *Server) handleAdminPutMaintenance(w http.ResponseWriter, r *http.Request) {
	var in maintenancePut
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	p := principalFrom(r.Context())
	st, err := s.Maintenance.Set(r.Context(), domain.MaintenanceMode(in.Mode), in.ReasonPublic,
		in.ReasonPrivate, p.Username, in.Until, in.ExpectedVersion)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	s.audit(r, "maintenance.set", "settings", in.Mode)
	writeJSON(w, r, http.StatusOK, st)
}

// -- providers ---------------------------------------------------------------

func (s *Server) handleAdminProviders(w http.ResponseWriter, r *http.Request) {
	if s.Limits == nil {
		writeJSON(w, r, http.StatusOK, map[string]any{"providers": []any{}, "events": []any{}})
		return
	}
	snap, err := s.Limits.Snapshot(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	events, _ := s.DB.LatestLimitEvents(r.Context(), s.Limits.ScopeID, 20)
	writeJSON(w, r, http.StatusOK, map[string]any{
		"providers": []map[string]any{{
			"provider_id": s.Limits.ScopeID, "enabled": true,
			"policy": snap.Policy, "next_allowed_at": snap.NextAllowedAt,
			"cooldown_until": snap.CooldownUntil, "paused_reason": snap.PausedReason,
			"used_budget": snap.UsedBudget, "remaining_budget": snap.RemainingBudget,
			"configured_budget": snap.ConfiguredBudget, "telemetry_coverage": snap.TelemetryCoverage,
		}},
		"events": events,
	})
}

type providerLimits struct {
	Mode                     string `json:"mode"`
	DailyBudget              int64  `json:"daily_budget"`
	WindowSeconds            int64  `json:"window_seconds"`
	MinIntervalSeconds       int64  `json:"min_interval_seconds"`
	FixedCooldownSeconds     int64  `json:"fixed_cooldown_seconds"`
	TransientBaseWaitSeconds int64  `json:"transient_base_wait_seconds"`
	TransientMaxWaitSeconds  int64  `json:"transient_max_wait_seconds"`
	SuccessHoldDownSeconds   int64  `json:"success_hold_down_seconds"`
	MaxConcurrent            int    `json:"max_concurrent"`
	MaxAttempts              int    `json:"max_attempts"`
	ExpectedVersion          int64  `json:"expected_version"`
}

func (s *Server) handleAdminProviderLimits(w http.ResponseWriter, r *http.Request) {
	var in providerLimits
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	p := limits.Policy{Mode: limits.Mode(in.Mode), DailyBudget: in.DailyBudget,
		WindowSeconds: in.WindowSeconds, MinIntervalSeconds: in.MinIntervalSeconds,
		FixedCooldownSeconds: in.FixedCooldownSeconds, TransientBaseWaitSeconds: in.TransientBaseWaitSeconds,
		TransientMaxWaitSeconds: in.TransientMaxWaitSeconds, SuccessHoldDownSeconds: in.SuccessHoldDownSeconds,
		MaxConcurrent: in.MaxConcurrent, MaxAttempts: in.MaxAttempts}
	if p.Mode == "" {
		p.Mode = limits.ModeFixed
	}
	if p.WindowSeconds <= 0 {
		p.WindowSeconds = 86400
	}
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = 3
	}
	if err := p.Validate(); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Politika doğrulanamadı.")
		return
	}
	providerID := r.PathValue("provider_id")
	version, err := s.DB.UpsertLimitPolicy(r.Context(), "provider", providerID, p, in.ExpectedVersion)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	s.audit(r, "provider.limits", "provider", providerID)
	writeJSON(w, r, http.StatusOK, map[string]any{"provider_id": providerID, "version": version})
}

func (s *Server) handleAdminProviderPause(w http.ResponseWriter, r *http.Request) {
	if err := s.Limits.Pause(r.Context(), "operator_pause"); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "provider.pause", "provider", r.PathValue("provider_id"))
	writeJSON(w, r, http.StatusOK, map[string]any{"paused": true})
}

func (s *Server) handleAdminProviderResume(w http.ResponseWriter, r *http.Request) {
	if err := s.Limits.Resume(r.Context()); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "provider.resume", "provider", r.PathValue("provider_id"))
	if s.WakeAcquisition != nil {
		s.WakeAcquisition()
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"paused": false})
}

func (s *Server) handleAMDLStatus(w http.ResponseWriter, r *http.Request) {
	if s.AMDL == nil {
		writeJSON(w, r, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	status, err := s.AMDL.Status(r.Context())
	if err != nil {
		writeJSON(w, r, http.StatusOK, map[string]any{"enabled": true, "reachable": false})
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"enabled": true, "reachable": true, "status": status})
}

// -- backups -----------------------------------------------------------------

func (s *Server) handleAdminListBackups(w http.ResponseWriter, r *http.Request) {
	runs, err := s.DB.ListBackupRuns(r.Context(), 50)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"backups": runs})
}

func (s *Server) handleAdminCreateBackup(w http.ResponseWriter, r *http.Request) {
	if s.Backups == nil {
		writeError(w, r, http.StatusServiceUnavailable, "backup_unavailable", "Yedekleme yapılandırılmamış.")
		return
	}
	p := principalFrom(r.Context())
	run, err := s.Backups.Create(r.Context(), "manual", p.Username)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "backup.create", "backup", string(run.ID))
	writeJSON(w, r, http.StatusAccepted, run)
}

func (s *Server) handleAdminRestoreCheck(w http.ResponseWriter, r *http.Request) {
	if s.Backups == nil {
		writeError(w, r, http.StatusServiceUnavailable, "backup_unavailable", "Yedekleme yapılandırılmamış.")
		return
	}
	report, err := s.Backups.RestoreCheck(r.Context(), domain.BackupID(r.PathValue("backup_id")))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "backup.restore_check", "backup", r.PathValue("backup_id"))
	writeJSON(w, r, http.StatusOK, report)
}

// -- audit helper ------------------------------------------------------------

func (s *Server) audit(r *http.Request, action, resourceType, resourceID string) {
	p := principalFrom(r.Context())
	_ = s.DB.AppendAudit(r.Context(), db.AuditEntry{
		ActorUserID: p.UserID, Action: action, ResourceType: resourceType,
		ResourceID: resourceID, RequestID: requestIDFrom(r.Context()), CreatedAt: s.Now(),
	})
}

var _ = context.Background
var _ = maintenance.State{}

// parseJobStates parses repeated/comma-separated job state filters.
func parseJobStates(raw []string) []domain.JobState {
	var out []domain.JobState
	for _, v := range raw {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, domain.JobState(part))
			}
		}
	}
	return out
}

// handleAdminProfiles lists quality profiles with their enabled flag. A source_id
// query restricts the result to profiles that source can actually acquire.
func (s *Server) handleAdminProfiles(w http.ResponseWriter, r *http.Request) {
	var profiles []domain.QualityProfile
	var err error
	if sourceID := strings.TrimSpace(r.URL.Query().Get("source_id")); sourceID != "" {
		profiles, err = s.DB.ListEnabledProfilesForSource(r.Context(), sourceID)
	} else {
		profiles, err = s.DB.ListProfiles(r.Context())
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(profiles))
	for _, p := range profiles {
		items = append(items, map[string]any{
			"profile_id": p.ID, "code": p.Code, "display_name": p.DisplayName,
			"expected_codec": p.ExpectedCodec, "expected_container": p.ExpectedContainer,
			"source_id": p.SourceID, "enabled": p.Enabled, "version": p.Version,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"profiles": items})
}
