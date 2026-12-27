package api

import (
	"database/sql"
	"net/http"
	"strings"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
)

// -- tracks ------------------------------------------------------------------

func (s *Server) handleAdminTracks(w http.ResponseWriter, r *http.Request) {
	tracks, total, err := s.DB.ListTracks(r.Context(), intParam(r, "limit", 25), intParam(r, "offset", 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(tracks))
	for _, t := range tracks {
		tags, _ := s.DB.TagsForTrack(r.Context(), t.ID)
		slugs := make([]string, 0, len(tags))
		for _, tag := range tags {
			slugs = append(slugs, tag.Slug)
		}
		mapped := true
		if _, err := s.DB.RightsForTrack(r.Context(), t.ID); err != nil {
			mapped = false
		}
		items = append(items, map[string]any{
			"track_id": t.ID, "title": t.Title, "artist": t.Artist, "album": t.Album,
			"isrc": t.ISRC, "duration_ms": t.DurationMS, "tags": slugs, "rights_mapped": mapped,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"tracks": items, "total": total})
}

type createTrack struct {
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	DurationMS int64  `json:"duration_ms"`
	ISRC       string `json:"isrc"`
	SourceKind string `json:"source_kind"`
	ExternalID string `json:"external_id"`
	Storefront string `json:"storefront_scope"`
}

func (s *Server) handleAdminCreateTrack(w http.ResponseWriter, r *http.Request) {
	var in createTrack
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Artist) == "" || in.ExternalID == "" {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Başlık, sanatçı ve kaynak kimliği zorunlu.")
		return
	}
	trackID := domain.TrackID(ids.New(ids.Track))
	err := s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		if err := db.CreateTrack(r.Context(), tx, domain.Track{
			ID: trackID, Title: in.Title, Artist: in.Artist, Album: in.Album,
			DurationMS: in.DurationMS, ISRC: strings.ToUpper(strings.TrimSpace(in.ISRC)),
		}); err != nil {
			return err
		}
		sourceKind := in.SourceKind
		if sourceKind == "" {
			sourceKind = "fixture"
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO source_mappings (id, track_id, source_id, source_kind, external_id,
			  storefront_scope, source_revision, created_at)
			VALUES (?, ?, ?, ?, ?, ?, 'rev1', ?)`,
			ids.New(ids.SourceMapping), trackID, sourceKind, sourceKind, in.ExternalID,
			in.Storefront, db.NowMS()); err != nil {
			return err
		}
		return catalog.EnsureSearchIndexed(r.Context(), tx, trackID)
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "track.create", "track", string(trackID))
	writeJSON(w, r, http.StatusCreated, map[string]any{"track_id": trackID})
}

type patchTrack struct {
	Title      *string `json:"title,omitempty"`
	Artist     *string `json:"artist,omitempty"`
	Album      *string `json:"album,omitempty"`
	ISRC       *string `json:"isrc,omitempty"`
	DurationMS *int64  `json:"duration_ms,omitempty"`
}

func (s *Server) handleAdminTrackPatch(w http.ResponseWriter, r *http.Request) {
	var in patchTrack
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	id := domain.TrackID(r.PathValue("track_id"))
	track, err := s.DB.TrackByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if in.Title != nil {
		track.Title = *in.Title
	}
	if in.Artist != nil {
		track.Artist = *in.Artist
	}
	if in.Album != nil {
		track.Album = *in.Album
	}
	if in.ISRC != nil {
		track.ISRC = strings.ToUpper(strings.TrimSpace(*in.ISRC))
	}
	if in.DurationMS != nil {
		track.DurationMS = *in.DurationMS
	}
	if err := s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		if err := db.UpdateTrackFieldsInTx(r.Context(), tx, track); err != nil {
			return err
		}
		return catalog.EnsureSearchIndexed(r.Context(), tx, id)
	}); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "track.update", "track", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{"track_id": id})
}

// -- tags --------------------------------------------------------------------

func (s *Server) handleAdminGetTags(w http.ResponseWriter, r *http.Request) {
	id := domain.TrackID(r.PathValue("track_id"))
	tags, err := s.DB.TagsForTrack(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(tags))
	for _, t := range tags {
		items = append(items, map[string]any{"slug": t.Slug, "label": t.Label,
			"primary": t.Primary, "origin": t.Origin})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"track_id": id, "tags": items})
}

type tagsInput struct {
	Primary      string   `json:"primary"`
	Manual       []string `json:"manual"`
	TemplateName string   `json:"template,omitempty"`
}

func (s *Server) handleAdminSetTags(w http.ResponseWriter, r *http.Request) {
	var in tagsInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	id := domain.TrackID(r.PathValue("track_id"))
	track, err := s.DB.TrackByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	err = s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		// Replace manual tags wholesale (primary preserved separately).
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM track_tags WHERE track_id = ?`, id); err != nil {
			return err
		}
		primary := catalog.NormalizeTagSlug(in.Primary)
		if primary == "" {
			primary = catalog.SuggestedPrimaryTag(track.Artist, track.Title, string(id))
		}
		tagID, err := db.UpsertTag(r.Context(), tx, domain.TagID(ids.New(ids.Tag)), primary, primary, "manual")
		if err != nil {
			return err
		}
		if err := db.SetPrimaryTag(r.Context(), tx, id, tagID); err != nil {
			return err
		}
		for _, m := range in.Manual {
			slug := catalog.NormalizeTagSlug(m)
			if slug == "" || slug == primary {
				continue
			}
			tid, err := db.UpsertTag(r.Context(), tx, domain.TagID(ids.New(ids.Tag)), slug, slug, "manual")
			if err != nil {
				return err
			}
			if err := db.AddTrackTag(r.Context(), tx, id, tid); err != nil {
				return err
			}
		}
		// Changing the primary tag keeps the old slug searchable as an alias.
		if prev := r.URL.Query().Get("previous_primary"); prev != "" && prev != primary {
			_, _ = tx.ExecContext(r.Context(), `
				INSERT INTO track_aliases (track_id, alias, normalized_alias, kind) VALUES (?, ?, ?, 'tag')
				ON CONFLICT DO NOTHING`, id, prev, prev)
		}
		return catalog.EnsureSearchIndexed(r.Context(), tx, id)
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "track.tags", "track", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{"track_id": id})
}

// -- rights ------------------------------------------------------------------

func (s *Server) handleAdminRights(w http.ResponseWriter, r *http.Request) {
	policies, total, err := s.DB.ListRightsPolicies(r.Context(), intParam(r, "limit", 25), intParam(r, "offset", 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"policies": policies, "total": total})
}

type createPolicy struct {
	ScopeKey        string `json:"scope_key"`
	SourceAuthRef   string `json:"source_authorization_ref"`
	DistributionRef string `json:"distribution_authorization_ref"`
	AllowedWeb      bool   `json:"allowed_web"`
	AllowedTelegram bool   `json:"allowed_telegram"`
	AllowRemote     bool   `json:"allow_remote_retention"`
	AllowLocalLib   bool   `json:"allow_local_library_retention"`
	AllowGuest      bool   `json:"allow_guest_download"`
	TrackID         string `json:"track_id,omitempty"`
	SourceMappingID string `json:"source_mapping_id,omitempty"`
}

func (s *Server) handleAdminCreatePolicy(w http.ResponseWriter, r *http.Request) {
	var in createPolicy
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if strings.TrimSpace(in.ScopeKey) == "" {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Kapsam anahtarı zorunlu.")
		return
	}
	// Next version for the scope.
	var next int64 = 1
	var existing domain.RightsPolicy
	var err error
	existing, err = s.DB.LatestPolicyForScope(r.Context(), in.ScopeKey)
	if err == nil {
		next = existing.Version + 1
	} else if !isNotFound(err) {
		s.serverError(w, r, err)
		return
	}
	resp := principalFrom(r.Context())
	policyID := domain.RightsPolicyID(ids.New(ids.RightsPolicy))
	now := s.Now()
	policy := domain.RightsPolicy{
		ID: policyID, ScopeKey: in.ScopeKey, Version: next, Status: domain.RightsApproved,
		SourceAuthorizationRef: in.SourceAuthRef, DistributionAuthorizationRef: in.DistributionRef,
		AllowedWeb: in.AllowedWeb, AllowedTelegram: in.AllowedTelegram,
		AllowRemoteRetention: in.AllowRemote, AllowLocalLibraryRetention: in.AllowLocalLib,
		AllowGuestDownload: in.AllowGuest,
		ReviewedBy:         resp.Username, ReviewedAt: &now,
	}
	if err := s.DB.CreateRightsPolicy(r.Context(), policy); err != nil {
		s.serverError(w, r, err)
		return
	}
	// Bind the track when the caller supplied one.
	if in.TrackID != "" {
		err := s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
			mappingID := in.SourceMappingID
			if mappingID == "" {
				var got string
				if err := tx.QueryRowContext(r.Context(), `SELECT id FROM source_mappings WHERE track_id = ? ORDER BY created_at LIMIT 1`, in.TrackID).Scan(&got); err != nil {
					return err
				}
				mappingID = got
			}
			return db.UpsertTrackRights(r.Context(), tx, db.TrackRights{
				TrackID: domain.TrackID(in.TrackID), PolicyID: policyID,
				ApprovedSourceMapping: domain.SourceMappingID(mappingID),
			})
		})
		if err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.audit(r, "rights.create", "rights_policy", string(policyID))
	writeJSON(w, r, http.StatusCreated, policy)
}

func (s *Server) handleAdminRevokePolicy(w http.ResponseWriter, r *http.Request) {
	id := domain.RightsPolicyID(r.PathValue("policy_id"))
	p := principalFrom(r.Context())
	err := s.DB.Tx(r.Context(), func(tx *sql.Tx) error {
		if err := s.DB.SetPolicyStatus(r.Context(), tx, id, domain.RightsRevoked, p.Username); err != nil {
			return err
		}
		// New grants and unsent deliveries die with the policy.
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE download_grants SET revoked_at = ? WHERE revoked_at IS NULL AND request_id IN (
			  SELECT id FROM requests WHERE rights_policy_id = ?)`, db.NowMS(), id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `
			UPDATE delivery_jobs SET state = 'cancelled', updated_at = ? WHERE state IN ('queued','retry_wait')
			  AND request_id IN (SELECT id FROM requests WHERE rights_policy_id = ?)`, db.NowMS(), id); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "rights.revoke", "rights_policy", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{"policy_id": id, "status": domain.RightsRevoked})
}

func isNotFound(err error) bool {
	return err == db.ErrNotFound
}
