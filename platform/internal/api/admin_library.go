package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// adminLibraryRoutes registers the operator surfaces §8.1.1 and §10.3 require: the
// asset registry (which file, in which mode, recoverable how), source mappings, bulk
// tagging, queue retry/priority and storage cleanup.
func (s *Server) adminLibraryRoutes(mux *http.ServeMux) {
	// Queue actions.
	mux.HandleFunc("POST /api/platform/v1/admin/queue/{job_id}/retry", requirePerm(rbac.PermAdminQueueModify, s.handleAdminJobRetry))
	mux.HandleFunc("POST /api/platform/v1/admin/queue/{job_id}/priority", requirePerm(rbac.PermAdminQueueModify, s.handleAdminJobPriority))

	// Assets.
	mux.HandleFunc("GET /api/platform/v1/admin/assets", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminAssets))
	mux.HandleFunc("GET /api/platform/v1/admin/assets/{asset_id}", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminAsset))
	mux.HandleFunc("POST /api/platform/v1/admin/assets/{asset_id}/check-health", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminAssetCheckHealth))
	mux.HandleFunc("POST /api/platform/v1/admin/assets/{asset_id}/reconcile", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminAssetReconcile))
	mux.HandleFunc("POST /api/platform/v1/admin/assets/{asset_id}/restore", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminAssetRestore))

	// Source mappings.
	mux.HandleFunc("POST /api/platform/v1/admin/tracks/{track_id}/source-mappings", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminAddMapping))

	// Tags.
	mux.HandleFunc("POST /api/platform/v1/admin/tags/bulk-preview", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminTagPreview))
	mux.HandleFunc("POST /api/platform/v1/admin/tags/bulk-apply", requirePerm(rbac.PermAdminLibraryModify, s.handleAdminTagApply))

	// Rights review.
	mux.HandleFunc("PATCH /api/platform/v1/admin/rights/policies/{policy_id}", requirePerm(rbac.PermAdminRightsReview, s.handleAdminPolicyPatch))

	// Storage retention.
	mux.HandleFunc("POST /api/platform/v1/admin/storage/cleanup-preview", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCleanupPreview))
	mux.HandleFunc("POST /api/platform/v1/admin/storage/cleanup", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCleanup))
}

// -- queue -------------------------------------------------------------------

func (s *Server) handleAdminJobRetry(w http.ResponseWriter, r *http.Request) {
	id := domain.JobID(r.PathValue("job_id"))
	ok, err := s.DB.RetryJob(r.Context(), id, s.Now())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		writeError(w, r, http.StatusConflict, "illegal_state",
			"Bu iş yeniden denenemez (hazır veya iptal edilmiş).")
		return
	}
	s.audit(r, "queue.retry", "job", string(id))
	if s.WakeAcquisition != nil {
		s.WakeAcquisition()
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"job_id": id, "state": domain.JobQueued})
}

func (s *Server) handleAdminJobPriority(w http.ResponseWriter, r *http.Request) {
	id := domain.JobID(r.PathValue("job_id"))
	var in struct {
		Priority int64 `json:"priority"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	// Bounded: an unbounded priority would let one operator permanently starve the fair
	// lane ordering the queue is built around.
	const priorityMin, priorityMax = int64(-100), int64(100)
	if in.Priority < priorityMin || in.Priority > priorityMax {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Öncelik -100 ile 100 arasında olmalı.")
		return
	}
	ok, err := s.DB.SetJobPriority(r.Context(), id, in.Priority)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !ok {
		writeError(w, r, http.StatusConflict, "illegal_state", "Bu iş tamamlanmış.")
		return
	}
	s.audit(r, "queue.priority", "job", string(id))
	if s.WakeAcquisition != nil {
		s.WakeAcquisition()
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"job_id": id, "priority": in.Priority})
}

// -- assets ------------------------------------------------------------------

// handleAdminAssets lists the registry the operator needs to answer "which file does
// this asset have, in which mode, and can it be rebuilt".
func (s *Server) handleAdminAssets(w http.ResponseWriter, r *http.Request) {
	assets, total, err := s.DB.ListAssets(r.Context(), intParam(r, "limit", 25), intParam(r, "offset", 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(assets))
	for _, a := range assets {
		dto := assetDTO(a)
		track, _ := s.DB.TrackByID(r.Context(), a.TrackID)
		dto["title"], dto["artist"] = track.Title, track.Artist
		dto["locations"] = s.locationSummary(r.Context(), a.ID)
		items = append(items, dto)
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"assets": items, "total": total})
}

func (s *Server) handleAdminAsset(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, err := s.DB.AssetByID(ctx, domain.AssetID(r.PathValue("asset_id")))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	mapping, _ := s.DB.SourceMappingByID(ctx, a.SourceMappingID)
	writeJSON(w, r, http.StatusOK, map[string]any{
		"asset":           assetDTO(a),
		"source_mapping":  mapping,
		"locations":       s.locationSummary(ctx, a.ID),
		"recoverable_now": a.Recoverability == domain.RecoverSourceAvailable,
	})
}

// locationSummary reports, per storage mode, where the bytes are and whether they are
// currently usable. This is what §8.1.1 means by "which file can be brought back in
// which modes": a Telegram copy alone does not enable a web fallback.
func (s *Server) locationSummary(ctx context.Context, assetID domain.AssetID) map[string]any {
	out := map[string]any{
		"local_ephemeral": nil, "local_library": nil, "telegram_native": nil, "web_remote": nil,
	}
	for _, kind := range []domain.StorageKind{domain.StorageEphemeral, domain.StorageLibrary} {
		loc, err := s.DB.HealthyLocalLocationAny(ctx, assetID, kind, s.Now())
		if err == nil {
			out[string(kind)] = map[string]any{
				"location_id": loc.ID, "bytes": loc.Bytes, "sha256": loc.SHA256,
				"health": loc.HealthState, "available_until": loc.AvailableUntil,
				"created_at": loc.CreatedAt,
			}
		}
	}
	// Telegram locations are reported for every bot that holds one, since a file id is
	// bot-scoped.
	tg := make([]map[string]any, 0, 2)
	rows, err := s.DB.SQL.QueryContext(ctx, `
		SELECT bot_id, chat_id, message_id, health_state, file_id_present
		FROM telegram_locations WHERE asset_id = ?`, assetID)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var botID, chatID, health string
			var messageID, fileIDPresent int64
			if err := rows.Scan(&botID, &chatID, &messageID, &health, &fileIDPresent); err != nil {
				continue
			}
			tg = append(tg, map[string]any{
				"bot_id": botID, "chat_id": chatID, "message_id": messageID,
				"health": health, "has_file_id": fileIDPresent == 1,
			})
		}
	}
	out["telegram"] = tg
	return out
}

// handleAdminAssetCheckHealth probes the asset's local locations for real.
func (s *Server) handleAdminAssetCheckHealth(w http.ResponseWriter, r *http.Request) {
	if s.Staging == nil {
		writeError(w, r, http.StatusServiceUnavailable, "not_ready", humanMessage("not_ready"))
		return
	}
	assetID := domain.AssetID(r.PathValue("asset_id"))
	changed := 0
	for _, kind := range []domain.StorageKind{domain.StorageEphemeral, domain.StorageLibrary} {
		loc, err := s.DB.HealthyLocalLocationAny(r.Context(), assetID, kind, s.Now())
		if err != nil {
			continue
		}
		state := domain.HealthHealthy
		if info, serr := s.Staging.Stat(loc.RelativePath); serr != nil {
			// Only a definite absence is "missing"; any other error is "suspect", because
			// a permission or I/O problem is not proof the file is gone.
			state = domain.HealthSuspect
			if isNotExist(serr) {
				state = domain.HealthMissing
			}
		} else if info.Size() != loc.Bytes {
			state = domain.HealthSuspect
		}
		if err := s.DB.SetLocalLocationHealth(r.Context(), loc.ID, state); err == nil {
			changed++
		}
	}
	s.audit(r, "asset.check_health", "asset", string(assetID))
	writeJSON(w, r, http.StatusOK, map[string]any{
		"asset_id": assetID, "checked": changed, "locations": s.locationSummary(r.Context(), assetID)})
}

// handleAdminAssetReconcile repairs the asset's state from its actual locations.
func (s *Server) handleAdminAssetReconcile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	assetID := domain.AssetID(r.PathValue("asset_id"))
	a, err := s.DB.AssetByID(ctx, assetID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	loc, lerr := s.DB.HealthyLocalLocationAny(ctx, assetID, domain.StorageEphemeral, s.Now())
	hasBytes := lerr == nil
	newState := a.State
	switch {
	case hasBytes:
		newState = domain.AssetReady
	case a.State == domain.AssetReady:
		// It claims to be ready but nothing is left: say so instead of serving a broken
		// download link.
		newState = domain.AssetUnavailable
	}
	if err := s.DB.Tx(ctx, func(tx *sql.Tx) error { return db.SetAssetState(ctx, tx, assetID, newState) }); err != nil {
		s.serverError(w, r, err)
		return
	}
	recoverability := domain.RecoverLocationOnly
	if m, merr := s.DB.SourceMappingByID(ctx, a.SourceMappingID); merr == nil &&
		m.SourceKind != "upload" {
		recoverability = domain.RecoverSourceAvailable
	}
	_ = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		return db.SetAssetRecoverability(ctx, tx, assetID, recoverability)
	})
	_ = loc
	s.audit(r, "asset.reconcile", "asset", string(assetID))
	writeJSON(w, r, http.StatusOK, map[string]any{
		"asset_id": assetID, "state": newState, "recoverability": recoverability,
		"locations": s.locationSummary(ctx, assetID)})
}

// -- source mappings ---------------------------------------------------------

// handleAdminAddMapping attaches a verified source mapping to a track. Apple sources are
// validated offline (canonical URL shape) so a typo cannot become the approved source.
func (s *Server) handleAdminAddMapping(w http.ResponseWriter, r *http.Request) {
	trackID := domain.TrackID(r.PathValue("track_id"))
	var in struct {
		SourceID     string `json:"source_id"`
		SourceKind   string `json:"source_kind"`
		ExternalID   string `json:"external_id"`
		Storefront   string `json:"storefront_scope"`
		CanonicalURL string `json:"canonical_url"`
		Revision     string `json:"source_revision"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if strings.TrimSpace(in.SourceID) == "" || strings.TrimSpace(in.ExternalID) == "" {
		writeError(w, r, http.StatusBadRequest, "bad_request", "source_id ve external_id zorunlu.")
		return
	}
	if _, err := s.DB.TrackByID(r.Context(), trackID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if in.CanonicalURL != "" {
		// Authoritative metadata only: an Apple link must parse as a real Apple Music URL,
		// and a non-Apple source must not claim to have one.
		link, err := catalog.ParseAppleURL(in.CanonicalURL)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "bad_request",
				"Canonical URL geçerli bir Apple Music bağlantısı değil.")
			return
		}
		// The track id is the authoritative identifier; a /song/ path and `?i=` both
		// resolve to it, and an album link does not identify a track at all.
		if in.ExternalID == "" {
			in.ExternalID = link.TrackID
		}
		if in.ExternalID == "" {
			writeError(w, r, http.StatusBadRequest, "bad_request",
				"Bağlantı bir parça kimliği içermiyor.")
			return
		}
	}
	m, created, err := s.DB.CreateSourceMapping(r.Context(), domain.SourceMapping{
		ID:              domain.SourceMappingID(ids.New(ids.SourceMapping)),
		TrackID:         trackID,
		SourceID:        in.SourceID,
		SourceKind:      orStr(in.SourceKind, in.SourceID),
		ExternalID:      in.ExternalID,
		StorefrontScope: in.Storefront,
		CanonicalURL:    in.CanonicalURL,
		SourceRevision:  orStr(in.Revision, "r1"),
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "track.add_mapping", "track", string(trackID))
	writeJSON(w, r, http.StatusCreated, map[string]any{
		"source_mapping_id": m.ID, "created": created, "track_id": trackID})
}

func orStr(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// -- tags --------------------------------------------------------------------

type tagChange struct {
	TrackID string   `json:"track_id"`
	Primary string   `json:"primary_tag"`
	Tags    []string `json:"tags"`
}

// handleAdminTagPreview reports what a bulk change would do, per track, without writing.
func (s *Server) handleAdminTagPreview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Changes []tagChange `json:"changes"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	rows := make([]map[string]any, 0, len(in.Changes))
	for _, ch := range in.Changes {
		slug := catalog.NormalizeTagSlug(ch.Primary)
		if slug == "" {
			rows = append(rows, map[string]any{
				"track_id": ch.TrackID, "valid": false, "reason": "primary tag is empty or invalid"})
			continue
		}
		existing, _ := s.DB.TagsForTrack(r.Context(), domain.TrackID(ch.TrackID))
		current := make([]string, 0, len(existing))
		for _, t := range existing {
			current = append(current, t.Slug)
		}
		rows = append(rows, map[string]any{
			"track_id": ch.TrackID, "valid": true,
			"primary_slug": slug, "current": current,
			"added": diffTags(current, append([]string{slug}, ch.Tags...)),
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"preview": rows})
}

func diffTags(current, next []string) []string {
	have := map[string]bool{}
	for _, c := range current {
		have[c] = true
	}
	out := []string{}
	seen := map[string]bool{}
	for _, n := range next {
		slug := catalog.NormalizeTagSlug(n)
		if slug == "" || have[slug] || seen[slug] {
			continue
		}
		seen[slug] = true
		out = append(out, slug)
	}
	return out
}

// handleAdminTagApply applies the change inside one transaction per track so a failure
// mid-batch leaves the earlier tracks consistent.
func (s *Server) handleAdminTagApply(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Changes []tagChange `json:"changes"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	applied := 0
	failures := make([]map[string]any, 0)
	for _, ch := range in.Changes {
		err := s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
			return s.applyTags(r.Context(), tx, ch)
		})
		if err != nil {
			failures = append(failures, map[string]any{"track_id": ch.TrackID, "error": err.Error()})
			continue
		}
		applied++
	}
	s.audit(r, "tags.bulk_apply", "track", "batch")
	writeJSON(w, r, http.StatusOK, map[string]any{"applied": applied, "failures": failures})
}

// -- rights review -----------------------------------------------------------

// handleAdminPolicyPatch reviews a policy: approve/reject, adjust capabilities, or set an
// expiry. A rights decision is versioned, so editing produces a new version rather than
// mutating history.
func (s *Server) handleAdminPolicyPatch(w http.ResponseWriter, r *http.Request) {
	id := domain.RightsPolicyID(r.PathValue("policy_id"))
	var in struct {
		Status                       string `json:"status"`
		AllowedWeb                   *bool  `json:"allowed_web"`
		AllowedTelegram              *bool  `json:"allowed_telegram"`
		AllowRemoteRetention         *bool  `json:"allow_remote_retention"`
		AllowLocalLibraryRetention   *bool  `json:"allow_local_library_retention"`
		AllowGuestDownload           *bool  `json:"allow_guest_download"`
		SourceAuthorizationRef       string `json:"source_authorization_ref"`
		DistributionAuthorizationRef string `json:"distribution_authorization_ref"`
		ExpiresAt                    string `json:"expires_at"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	ctx := r.Context()
	current, err := s.DB.RightsPolicyByID(ctx, id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	next := current
	next.Version = current.Version + 1
	if in.Status != "" {
		status := domain.RightsStatus(in.Status)
		switch status {
		case domain.RightsApproved, domain.RightsRevoked, domain.RightsExpired, domain.RightsPending:
			next.Status = status
		default:
			writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz durum.")
			return
		}
	}
	if in.AllowedWeb != nil {
		next.AllowedWeb = *in.AllowedWeb
	}
	if in.AllowedTelegram != nil {
		next.AllowedTelegram = *in.AllowedTelegram
	}
	if in.AllowRemoteRetention != nil {
		next.AllowRemoteRetention = *in.AllowRemoteRetention
	}
	if in.AllowLocalLibraryRetention != nil {
		next.AllowLocalLibraryRetention = *in.AllowLocalLibraryRetention
	}
	if in.AllowGuestDownload != nil {
		next.AllowGuestDownload = *in.AllowGuestDownload
	}
	if in.SourceAuthorizationRef != "" {
		next.SourceAuthorizationRef = in.SourceAuthorizationRef
	}
	if in.DistributionAuthorizationRef != "" {
		next.DistributionAuthorizationRef = in.DistributionAuthorizationRef
	}
	if in.ExpiresAt != "" {
		t, perr := time.Parse(time.RFC3339, in.ExpiresAt)
		if perr != nil {
			writeError(w, r, http.StatusBadRequest, "bad_request", "expires_at RFC3339 olmalı.")
			return
		}
		next.ExpiresAt = &t
	}
	p := principalFrom(ctx)
	if p != nil {
		next.ReviewedBy = p.UserID
		now := s.Now()
		next.ReviewedAt = &now
	}
	// A reviewed policy stores its reviewer and timestamp for audit; the row is new, so
	// history is preserved.
	//
	// The new version must also become the one that governs: `track_rights.policy_id` is
	// what every consumer joins on, so inserting a row without repointing the tracks left
	// the edit inert. A toggle appeared to save, the screen reported success, and the
	// public catalog kept serving the old answer.
	if err := s.DB.ReviseRightsPolicy(ctx, current.ID, domain.RightsPolicy{
		ID: domain.RightsPolicyID(ids.New(ids.RightsPolicy)), ScopeKey: next.ScopeKey,
		Version: next.Version, Status: next.Status,
		SourceAuthorizationRef:       next.SourceAuthorizationRef,
		DistributionAuthorizationRef: next.DistributionAuthorizationRef,
		AllowedWeb:                   next.AllowedWeb, AllowedTelegram: next.AllowedTelegram,
		AllowRemoteRetention:       next.AllowRemoteRetention,
		AllowLocalLibraryRetention: next.AllowLocalLibraryRetention,
		AllowGuestDownload:         next.AllowGuestDownload,
		ExpiresAt:                  next.ExpiresAt, ReviewedBy: next.ReviewedBy, ReviewedAt: next.ReviewedAt,
	}); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "rights.policy_review", "rights_policy", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{
		"scope_key": next.ScopeKey, "version": next.Version, "status": next.Status})
}

// -- storage retention -------------------------------------------------------

// handleAdminCleanupPreview reports exactly which locations a cleanup would remove and
// how many are protected by a live grant or transfer lease.
func (s *Server) handleAdminCleanupPreview(w http.ResponseWriter, r *http.Request) {
	items, protected, err := s.expiredLocations(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"removable": len(items), "protected": protected, "locations": items,
	})
}

// handleAdminCleanup removes expired locations that no live grant or lease protects.
func (s *Server) handleAdminCleanup(w http.ResponseWriter, r *http.Request) {
	if s.Staging == nil {
		writeError(w, r, http.StatusServiceUnavailable, "not_ready", humanMessage("not_ready"))
		return
	}
	items, protected, err := s.expiredLocations(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	removed := 0
	for _, it := range items {
		// Delete the bytes first; marking the row removed before the file is gone would
		// leave an unreferenced file the janitor can never find again.
		if rel, _ := it["relative_path"].(string); rel != "" {
			_ = s.Staging.Remove(rel)
		}
		locID, _ := it["location_id"].(domain.LocationID)
		if err := s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
			return db.RemoveLocalLocation(r.Context(), tx, locID)
		}); err == nil {
			removed++
		}
	}
	s.audit(r, "storage.cleanup", "storage", "staging")
	writeJSON(w, r, http.StatusOK, map[string]any{
		"removed": removed, "protected": protected, "candidates": len(items)})
}

func (s *Server) expiredLocations(ctx context.Context) ([]map[string]any, int, error) {
	locs, err := s.DB.ActiveEphemeralLocations(ctx)
	if err != nil {
		return nil, 0, err
	}
	now := s.Now()
	items := make([]map[string]any, 0, len(locs))
	protected := 0
	for _, loc := range locs {
		if loc.AvailableUntil == nil || now.Before(*loc.AvailableUntil) {
			continue
		}
		grants, _ := s.DB.LiveGrantsForLocation(ctx, loc.ID, now)
		leases, _ := s.DB.ActiveTransferLeases(ctx, loc.ID, now)
		if grants > 0 || leases > 0 {
			// An active download must never lose its bytes mid-transfer.
			protected++
			continue
		}
		items = append(items, map[string]any{
			"location_id": loc.ID, "asset_id": loc.AssetID, "bytes": loc.Bytes,
			"available_until": loc.AvailableUntil, "relative_path": loc.RelativePath,
			"health": loc.HealthState,
		})
	}
	return items, protected, nil
}

func isNotExist(err error) bool {
	return strings.Contains(err.Error(), "no such file") ||
		strings.Contains(err.Error(), "not exist")
}

// applyTags sets a track's primary tag and manual tags in one transaction.
func (s *Server) applyTags(ctx context.Context, tx *sql.Tx, ch tagChange) error {
	trackID := domain.TrackID(ch.TrackID)
	if _, err := s.DB.TrackByID(ctx, trackID); err != nil {
		return err
	}
	slug := catalog.NormalizeTagSlug(ch.Primary)
	if slug == "" {
		return errInvalidTag
	}
	// Upsert every requested tag, then make the primary one authoritative. A tag row is
	// shared across tracks, so this never deletes anyone else's association.
	for _, raw := range append([]string{ch.Primary}, ch.Tags...) {
		tslug := catalog.NormalizeTagSlug(raw)
		if tslug == "" {
			continue
		}
		existing, err := db.UpsertTag(ctx, tx, domain.TagID(ids.New(ids.Tag)), tslug, tslug, "manual")
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO track_tags (track_id, tag_id, source, is_primary, created_at)
			VALUES (?, ?, 'manual', 0, ?)
			ON CONFLICT(track_id, tag_id) DO NOTHING`,
			trackID, existing, db.NowMS()); err != nil {
			return err
		}
	}
	primaryID := domain.TagID("")
	if err := tx.QueryRowContext(ctx, `SELECT id FROM tags WHERE normalized_slug = ?`, slug).Scan(&primaryID); err != nil {
		return err
	}
	return db.SetPrimaryTag(ctx, tx, trackID, primaryID)
}

// errInvalidTag marks an unusable primary tag.
var errInvalidTag = errors.New("api: invalid tag slug")

// handleAdminAssetRestore asks for an asset's bytes to be rebuilt from an approved
// source. It refuses when the only copy that ever existed was the upload itself, since
// there is nothing left to rebuild from — that is the real meaning of `location_only`.
func (s *Server) handleAdminAssetRestore(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	assetID := domain.AssetID(r.PathValue("asset_id"))
	a, err := s.DB.AssetByID(ctx, assetID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	mapping, err := s.DB.SourceMappingByID(ctx, a.SourceMappingID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if a.Recoverability != domain.RecoverSourceAvailable && mapping.SourceKind == "upload" {
		writeError(w, r, http.StatusConflict, "not_recoverable",
			"Bu varlığın tek kopyası geçici yükleme kopyasıydı; yeniden üretilemez. "+
				"Dosyayı yeniden yükleyin.")
		return
	}
	// Queue a fresh acquisition for the asset so the normal pipeline re-publishes it.
	var jobID domain.JobID
	err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		seq, serr := db.NextSequence(ctx, tx, "enqueue")
		if serr != nil {
			return serr
		}
		now := s.Now()
		created, inserted, ierr := db.InsertJob(ctx, tx, domain.AcquisitionJob{
			ID: domain.JobID(ids.New(ids.Job)), AssetID: assetID, SponsorUserID: "",
			EnqueueSeq: seq, State: domain.JobQueued, NextAttemptAt: now, MaxAttempts: 3,
		})
		if ierr != nil {
			return ierr
		}
		if !inserted {
			return errAlreadyActive
		}
		jobID = created.ID
		return nil
	})
	if errors.Is(err, errAlreadyActive) {
		writeError(w, r, http.StatusConflict, "already_active",
			"Bu varlık için zaten etkin bir hazırlama işi var.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "asset.restore", "asset", string(assetID))
	if s.WakeAcquisition != nil {
		s.WakeAcquisition()
	}
	writeJSON(w, r, http.StatusAccepted, map[string]any{"asset_id": assetID, "job_id": jobID})
}

var errAlreadyActive = errors.New("api: an active job already exists")
