package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/artwork"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/guest"
)

// handleTrackArtwork serves catalog artwork after the member route's existing
// PermCatalogRead middleware has authorized the request.
func (s *Server) handleTrackArtwork(w http.ResponseWriter, r *http.Request) {
	id := domain.TrackID(strings.TrimSpace(r.PathValue("track_id")))
	if id == "" || len(id) > 128 {
		writeError(w, r, http.StatusNotFound, "not_found", humanMessage("not_found"))
		return
	}
	s.serveArtwork(w, r, id, false)
}

// handleGuestTrackArtwork applies the same visibility decision as guest search
// before proxying any bytes. A track id is never an artwork authorization bypass.
func (s *Server) handleGuestTrackArtwork(w http.ResponseWriter, r *http.Request) {
	id := domain.TrackID(strings.TrimSpace(r.PathValue("track_id")))
	if id == "" || len(id) > 128 {
		writeError(w, r, http.StatusNotFound, "not_available", guestMessage("not_available"))
		return
	}
	ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkSearch, s.clientKey(r), 10*time.Minute, 200)
	if err != nil || !ok {
		writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
		return
	}
	cand, err := s.GuestMain.TrackCandidate(r.Context(), id)
	if err != nil && !errors.Is(err, db.ErrNotFound) {
		s.writeGuestError(w, r, err)
		return
	}
	if err != nil || !cand.Eligible || !cand.HasArtwork {
		writeError(w, r, http.StatusNotFound, "not_available", guestMessage("not_available"))
		return
	}
	s.serveArtwork(w, r, id, true)
}

func (s *Server) serveArtwork(w http.ResponseWriter, r *http.Request, id domain.TrackID, guestAudience bool) {
	width := artwork.DefaultWidth
	if raw := strings.TrimSpace(r.URL.Query().Get("w")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
			return
		}
		width = parsed
	}
	if s.Artwork == nil {
		writeError(w, r, http.StatusNotFound, "not_found", humanMessage("not_found"))
		return
	}
	image, err := s.Artwork.Fetch(r.Context(), id, width)
	switch {
	case err == nil:
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Set("Vary", "Cookie")
		w.Header().Set("Content-Type", image.ContentType)
		w.Header().Set("Content-Length", strconv.Itoa(len(image.Bytes)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(image.Bytes)
	case errors.Is(err, artwork.ErrInvalidWidth):
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
	case errors.Is(err, artwork.ErrNotFound):
		if guestAudience {
			writeError(w, r, http.StatusNotFound, "not_available", guestMessage("not_available"))
		} else {
			writeError(w, r, http.StatusNotFound, "not_found", humanMessage("not_found"))
		}
	case errors.Is(err, artwork.ErrUpstream):
		s.log.Warn("artwork upstream refused", "track_id", id, "error", err)
		writeError(w, r, http.StatusBadGateway, "artwork_unavailable", "Kapak şu anda yüklenemiyor.")
	default:
		s.serverError(w, r, err)
	}
}
