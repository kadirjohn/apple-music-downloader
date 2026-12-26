package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// handleAdminAccessGet returns the public-access policy plus the two facts an operator
// needs to decide: how many tracks are actually eligible, and the canonical share link.
//
// It never writes. A GET that created the first settings row would make "the policy is
// absent" unobservable, and the spec requires an absent row to read as login-required.
func (s *Server) handleAdminAccessGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	settings, err := s.DB.AccessSettings(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	eligible, err := s.DB.CountGuestEligibleTracks(r.Context(), s.Now())
	if err != nil {
		eligible = 0
	}
	base := strings.TrimRight(s.PublicBase, "/")
	shareURL := base + "/public"
	writeJSON(w, r, http.StatusOK, map[string]any{
		"login_required":          settings.LoginRequired,
		"guest_max_active":        settings.GuestMaxActive,
		"guest_daily_limit":       settings.GuestDailyLimit,
		"guest_ready_ttl_seconds": settings.GuestReadyTTLSeconds,
		"guest_open_until":        settings.GuestOpenUntil,
		"version":                 settings.Version,
		"eligible_track_count":    eligible,
		"share_url":               shareURL,
		"local_only":              isLocalHost(base),
		"guest_links":             s.GuestLinks,
	})
}

// accessPut is the documented request body. Pointers distinguish "absent" from "false",
// so a partial PUT cannot accidentally disable a login requirement by omission.
type accessPut struct {
	LoginRequired        *bool `json:"login_required"`
	GuestMaxActive       *int  `json:"guest_max_active"`
	GuestDailyLimit      *int  `json:"guest_daily_limit"`
	GuestReadyTTLSeconds *int  `json:"guest_ready_ttl_seconds"`
	// GuestOpenSeconds is a duration, not a time, so the deadline never depends on the
	// browser's clock. Zero opens without a deadline; absent keeps the current one.
	GuestOpenSeconds *int64 `json:"guest_open_seconds"`
	Version          *int64 `json:"version"`
}

// handleAdminAccessPut saves the policy under a compare-and-swap.
func (s *Server) handleAdminAccessPut(w http.ResponseWriter, r *http.Request) {
	var in accessPut
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if in.LoginRequired == nil {
		// The primary switch is mandatory: accepting a body without it would let a
		// malformed client silently keep whatever is stored.
		writeError(w, r, http.StatusBadRequest, "bad_request", "login_required zorunlu.")
		return
	}
	next := domain.DefaultAccess()
	next.LoginRequired = *in.LoginRequired
	if in.GuestMaxActive != nil {
		next.GuestMaxActive = *in.GuestMaxActive
	}
	if in.GuestDailyLimit != nil {
		next.GuestDailyLimit = *in.GuestDailyLimit
	}
	if in.GuestReadyTTLSeconds != nil {
		next.GuestReadyTTLSeconds = *in.GuestReadyTTLSeconds
	}
	if msg, ok := validateAccess(next); !ok {
		writeError(w, r, http.StatusBadRequest, "bad_request", msg)
		return
	}
	switch {
	case next.LoginRequired:
	case in.GuestOpenSeconds == nil:
		current, err := s.DB.AccessSettings(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		next.GuestOpenUntil = current.GuestOpenUntil
	case *in.GuestOpenSeconds == 0:
	case *in.GuestOpenSeconds < 60 || *in.GuestOpenSeconds > 30*24*3600:
		writeError(w, r, http.StatusBadRequest, "bad_request", "Açık kalma süresi 1 dakika ile 30 gün arasında olmalı.")
		return
	default:
		until := time.Now().UTC().Add(time.Duration(*in.GuestOpenSeconds) * time.Second).Truncate(time.Second)
		next.GuestOpenUntil = &until
	}
	expected := int64(0)
	if in.Version != nil {
		expected = *in.Version
	}
	p := principalFrom(r.Context())
	actor := ""
	if p != nil {
		actor = p.UserID
	}
	saved, err := s.DB.SetAccessSettings(r.Context(), next, actor, expected)
	if errors.Is(err, db.ErrStaleVersion) {
		current, _ := s.DB.AccessSettings(r.Context())
		writeErrorDetails(w, r, http.StatusConflict, "stale_version",
			"Ayar başka bir yerde değiştirildi. Güncel değeri yükleyin.", map[string]any{
				"current": map[string]any{
					"login_required":          current.LoginRequired,
					"guest_max_active":        current.GuestMaxActive,
					"guest_daily_limit":       current.GuestDailyLimit,
					"guest_ready_ttl_seconds": current.GuestReadyTTLSeconds,
					"guest_open_until":        current.GuestOpenUntil,
					"version":                 current.Version,
				},
			})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "access.settings_update", "settings", db.AccessSettingsKey)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, map[string]any{
		"login_required":          saved.LoginRequired,
		"guest_max_active":        saved.GuestMaxActive,
		"guest_daily_limit":       saved.GuestDailyLimit,
		"guest_ready_ttl_seconds": saved.GuestReadyTTLSeconds,
		"guest_open_until":        saved.GuestOpenUntil,
		"version":                 saved.Version,
	})
}

// validateAccess bounds every numeric field so a typo cannot produce an unusable server.
func validateAccess(a domain.AccessSettings) (string, bool) {
	if a.GuestMaxActive < 1 || a.GuestMaxActive > 10 {
		return "Eşzamanlı misafir talebi 1–10 arasında olmalı.", false
	}
	if a.GuestDailyLimit < 1 || a.GuestDailyLimit > 500 {
		return "Günlük misafir kotası 1–500 arasında olmalı.", false
	}
	if a.GuestReadyTTLSeconds < 60 || a.GuestReadyTTLSeconds > 3600 {
		return "Hazır dosyanın bekleme süresi 60–3600 saniye arasında olmalı.", false
	}
	return "", true
}

// isLocalHost reports whether a base URL only works on this machine, so the admin screen
// can warn instead of handing out a link that a phone cannot open.
func isLocalHost(base string) bool {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(base, "http://"), "https://")
	host := trimmed
	if i := strings.IndexAny(host, ":/"); i >= 0 {
		host = host[:i]
	}
	switch host {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0", "":
		return true
	}
	return false
}
