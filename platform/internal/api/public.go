package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
)

// -- health ------------------------------------------------------------------

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, r, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := s.DB.IntegrityCheck(ctx); err != nil {
		writeJSON(w, r, http.StatusServiceUnavailable, map[string]any{"status": "unavailable", "db": "unhealthy"})
		return
	}
	v, err := s.DB.SchemaVersion(ctx)
	if err != nil {
		writeJSON(w, r, http.StatusServiceUnavailable, map[string]any{"status": "unavailable", "db": "error"})
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"status": "ready", "schema_version": v})
}

// -- status ------------------------------------------------------------------

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.Maintenance.Current(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sp, err := s.DB.StoragePolicy(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// The login requirement is the only access fact the public status exposes. A client
	// that receives no field at all must treat it as required, so a partial or failed
	// response can never be read as "open to everyone".
	access, aerr := s.DB.AccessSettings(r.Context())
	if aerr != nil {
		access = domain.DefaultAccess()
	}
	// Deliberately public-safe: no provider ids, accounts or error bodies.
	status := "normal"
	switch {
	case st.Mode == domain.ModeFullMaintenance:
		status = "maintenance"
	case st.Mode == domain.ModeIngestPaused || st.Mode == domain.ModeReadOnly:
		status = "degraded"
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"status":             status,
		"maintenance":        st.Mode,
		"reason":             st.ReasonPublic,
		"until":              st.Until,
		"accepting_requests": !st.BlocksNewRequests(),
		"cache_delivery":     st.CacheDeliveryAllowed(),
		"delivery_modes":     sp.Capabilities,
		"public_url":         s.PublicURL(r),
		"login_required":     access.LoginRequired,
	})
}

// PublicURL derives the canonical origin for links.
func (s *Server) PublicURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// -- auth --------------------------------------------------------------------

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in loginRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	res, err := s.Auth.Login(r.Context(), in.Username, in.Password, clientKey(r))
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	s.setSessionCookie(w, res.SessionToken, res.ExpiresAt)
	writeJSON(w, r, http.StatusOK, map[string]any{
		"csrf_token": res.CSRFToken,
		"user":       s.userDTO(res.Principal),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if sess := sessionFrom(r.Context()); sess != nil {
		_ = s.Auth.Logout(r.Context(), sess.SessionID)
	}
	s.clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		writeJSON(w, r, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          s.userDTO(p),
		"csrf_token":    sessionFrom(r.Context()).CSRF,
	})
}

func (s *Server) userDTO(p *rbac.Principal) map[string]any {
	modes := []domain.DeliveryMode{}
	if p.Can(rbac.PermDeliveryTelegram) {
		modes = append(modes, domain.ModeTelegramNative)
	}
	if p.Can(rbac.PermDeliveryWeb) {
		modes = append(modes, domain.ModeLocalEphemeral)
	}
	return map[string]any{
		"user_id":       p.UserID,
		"username":      p.Username,
		"role":          p.Role,
		"permissions":   p.PermissionList(),
		"allowed_modes": modes,
		"is_admin":      p.IsAdminish(),
	}
}

type inviteRequest struct {
	Token    string `json:"token"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// handleInvitePreview lets the signup screen show what an invite grants before the
// user commits. It is unauthenticated because the invitee has no account yet, and it
// reveals only the role and expiry — never the invite id or who created it.
func (s *Server) handleInvitePreview(w http.ResponseWriter, r *http.Request) {
	preview, err := s.Auth.PreviewInvite(r.Context(), r.URL.Query().Get("token"))
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"role":       preview.Role,
		"expires_at": preview.ExpiresAt,
	})
}

func (s *Server) handleAcceptInvite(w http.ResponseWriter, r *http.Request) {
	var in inviteRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	p, token, csrf, expires, err := s.Auth.AcceptInvite(r.Context(), in.Token, in.Username, in.Password)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	s.setSessionCookie(w, token, expires)
	writeJSON(w, r, http.StatusCreated, map[string]any{"csrf_token": csrf, "user": s.userDTO(p)})
}

type changePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var in changePasswordRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	p := principalFrom(r.Context())
	sess := sessionFrom(r.Context())
	if err := s.Auth.ChangePassword(r.Context(), domain.UserID(p.UserID), sess.SessionID, in.CurrentPassword, in.NewPassword); err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// -- catalog -----------------------------------------------------------------

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	limit := intParam(r, "limit", 25)
	results, kind, err := s.Catalog.Search(r.Context(), q, limit)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"query":      q,
		"query_kind": string(kind),
		"results":    results,
		"count":      len(results),
	})
}

type resolveRequest struct {
	Input string `json:"input"`
}

func (s *Server) handleResolve(w http.ResponseWriter, r *http.Request) {
	var in resolveRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	res, err := s.Catalog.Resolve(r.Context(), in.Input)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, res)
}

func (s *Server) handleTrack(w http.ResponseWriter, r *http.Request) {
	id := domain.TrackID(r.PathValue("track_id"))
	detail, err := s.Catalog.Detail(r.Context(), id)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	writeJSON(w, r, http.StatusOK, detail)
}

func (s *Server) handleTrackProfiles(w http.ResponseWriter, r *http.Request) {
	id := domain.TrackID(r.PathValue("track_id"))
	detail, err := s.Catalog.Detail(r.Context(), id)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"track_id":         id,
		"profiles":         detail.Profiles,
		"permitted_modes":  detail.PermittedModes,
		"fallback_allowed": detail.FallbackAllowed,
	})
}

// -- requests ----------------------------------------------------------------

type createRequest struct {
	TrackID            string `json:"track_id"`
	ProfileID          string `json:"profile_id"`
	DeliveryPreference string `json:"delivery_preference"`
	FallbackAllowed    bool   `json:"fallback_allowed"`
}

func (s *Server) handleCreateRequest(w http.ResponseWriter, r *http.Request) {
	var in createRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	p := principalFrom(r.Context())
	key := r.Header.Get("Idempotency-Key")
	out, err := s.Requests.Create(r.Context(), requests.AdmissionRequest{
		UserID: domain.UserID(p.UserID), Principal: p, TrackID: domain.TrackID(in.TrackID),
		ProfileID:       domain.ProfileID(in.ProfileID),
		Preference:      domain.DeliveryPreference(defaultPref(in.DeliveryPreference)),
		FallbackAllowed: in.FallbackAllowed, IdempotencyKey: key,
	})
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	s.publishRequestEvent(r, out.Request)
	status := http.StatusCreated
	if out.Idempotent {
		status = http.StatusOK
	}
	writeJSON(w, r, status, s.requestDTO(r, out))
}

type batchRequest struct {
	TrackIDs           []string `json:"track_ids"`
	ProfileID          string   `json:"profile_id"`
	Title              string   `json:"title"`
	DeliveryPreference string   `json:"delivery_preference"`
	FallbackAllowed    bool     `json:"fallback_allowed"`
}

func (s *Server) handleCreateBatch(w http.ResponseWriter, r *http.Request) {
	var in batchRequest
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	p := principalFrom(r.Context())
	batch, err := s.Requests.CreateBatch(r.Context(), requests.BatchRequest{
		UserID: domain.UserID(p.UserID), Principal: p, Title: in.Title,
		TrackIDs: toTrackIDs(in.TrackIDs), ProfileID: domain.ProfileID(in.ProfileID),
		Preference:      domain.DeliveryPreference(defaultPref(in.DeliveryPreference)),
		FallbackAllowed: in.FallbackAllowed,
	})
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	items := make([]any, 0, len(batch.Outcomes))
	for _, res := range batch.Outcomes {
		items = append(items, s.requestDTO(r, res))
	}
	failures := make([]any, 0, len(batch.Failures))
	for _, f := range batch.Failures {
		failures = append(failures, map[string]any{"track_id": f.TrackID, "code": f.Code})
	}
	writeJSON(w, r, http.StatusAccepted, map[string]any{
		"batch_id": batch.BatchID, "batch_size": len(items), "requests": items, "failures": failures,
	})
}

func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	states := parseStates(r.URL.Query()["state"])
	limit := intParam(r, "limit", 25)
	offset := intParam(r, "offset", 0)
	list, total, err := s.DB.ListRequestsByUser(r.Context(), domain.UserID(p.UserID), states, limit, offset)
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

func (s *Server) handleGetRequest(w http.ResponseWriter, r *http.Request) {
	req, err := s.ownedRequest(r)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	writeJSON(w, r, http.StatusOK, s.requestSnapshot(r, req))
}

func (s *Server) handleCancelRequest(w http.ResponseWriter, r *http.Request) {
	req, err := s.ownedRequest(r)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	p := principalFrom(r.Context())
	res, err := s.Requests.Cancel(r.Context(), domain.UserID(p.UserID), req.ID)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"request_id": res.Request.ID, "state": domain.RequestCancelled,
		"job_cancelled": res.JobCancelled, "remaining_watchers": res.RemainingWatchers,
	})
}

func (s *Server) handleRequestDeliveries(w http.ResponseWriter, r *http.Request) {
	req, err := s.ownedRequest(r)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	list, err := s.DB.DeliveriesForRequest(r.Context(), req.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(list))
	for _, d := range list {
		items = append(items, map[string]any{
			"delivery_id": d.ID, "kind": d.DestinationKind, "state": d.State,
			"attempt_count": d.AttemptCount, "last_error_code": d.LastErrorCode,
			"next_attempt_at": d.NextAttemptAt,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"deliveries": items})
}

type fallbackRequest struct {
	Reason string `json:"reason"`
}

func (s *Server) handleFallback(w http.ResponseWriter, r *http.Request) {
	req, err := s.ownedRequest(r)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	var in fallbackRequest
	_ = decodeJSON(r, &in)
	out, err := s.Fallback.Apply(r.Context(), delivery.Fallback{
		Request: req, Reason: delivery.FallbackReason(orString(in.Reason, string(delivery.FallbackUserChoice))),
		ConsentAllowed: req.FallbackAllowed,
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"request_id": req.ID, "ready": out.Ready, "needs_acquisition": out.NeedsAcquisition,
		"unavailable": out.Unavailable, "reason": out.Reason, "available_until": out.AvailableUntil,
	})
}

func (s *Server) handleDownloadGrant(w http.ResponseWriter, r *http.Request) {
	req, err := s.ownedRequest(r)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	p := principalFrom(r.Context())
	sess := sessionFrom(r.Context())
	grant, err := s.Grants.Issue(r.Context(), delivery.Principal{UserID: p.UserID, SessionID: string(sess.SessionID)}, req.ID)
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	// The grant URL is returned exactly once and never logged.
	writeJSON(w, r, http.StatusOK, map[string]any{
		"url":        "/api/platform/v1/downloads/" + grant.Token,
		"expires_at": grant.ExpiresAt,
	})
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if sess == nil {
		writeError(w, r, http.StatusUnauthorized, "unauthenticated", humanMessage("unauthenticated"))
		return
	}
	token := r.PathValue("grant")
	serving, err := s.Grants.Prepare(r.Context(), token, string(sess.SessionID))
	if err != nil {
		status, code, msg := mapError(err)
		writeError(w, r, status, code, msg)
		return
	}
	s.Grants.ServeHTTP(w, r, serving)
}

// -- account -----------------------------------------------------------------

func (s *Server) handleMyLimits(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	limits, err := s.DB.LimitsForUser(r.Context(), domain.UserID(p.UserID), s.Requests.Defaults)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	active, err := s.DB.CountActiveRequestsForUser(r.Context(), domain.UserID(p.UserID))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"daily_request_limit": limits.DailyRequestLimit,
		"max_active_requests": limits.MaxActiveRequests,
		"max_batch_tracks":    limits.MaxBatchTracks,
		"active_requests":     active,
	})
}

func (s *Server) handleDataDeletion(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	id, err := s.DB.CreateDeletionRequest(r.Context(), p.UserID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusAccepted, map[string]any{"request_id": id, "state": "pending"})
}

// -- helpers -----------------------------------------------------------------

func (s *Server) ownedRequest(r *http.Request) (domain.Request, error) {
	p := principalFrom(r.Context())
	id := domain.RequestID(r.PathValue("request_id"))
	req, err := s.DB.RequestByID(r.Context(), id)
	if err != nil {
		return req, err
	}
	// IDOR guard: a user only ever sees their own requests.
	if string(req.UserID) != p.UserID {
		return domain.Request{}, errNotFoundForbidden
	}
	return req, nil
}

func intParam(r *http.Request, name string, def int) int {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return def
	}
	return n
}

func toTrackIDs(in []string) []domain.TrackID {
	out := make([]domain.TrackID, 0, len(in))
	for _, s := range in {
		out = append(out, domain.TrackID(s))
	}
	return out
}

func parseStates(raw []string) []domain.RequestState {
	var out []domain.RequestState
	for _, r := range raw {
		for _, part := range strings.Split(r, ",") {
			part = strings.TrimSpace(part)
			if part != "" {
				out = append(out, domain.RequestState(part))
			}
		}
	}
	return out
}

func defaultPref(p string) string {
	if p == "" {
		return string(domain.PrefTelegramFirst)
	}
	return p
}

func orString(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
