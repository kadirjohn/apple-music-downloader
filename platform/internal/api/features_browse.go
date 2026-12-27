package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/amdlengine"
	"github.com/kadirjohn/amdl-platform/internal/guest"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// The ids go into the engine's request path, so they are matched exactly.
// Only catalog playlists (pl.*) are accepted: the engine also answers p.* ids,
// which are the operator's personal library playlists.
var (
	catalogNumericID  = regexp.MustCompile(`^[0-9]{1,20}$`)
	catalogPlaylistID = regexp.MustCompile(`^pl\.[A-Za-z0-9._-]{1,200}$`)
	storefrontCode    = regexp.MustCompile(`^[a-z]{2}$`)
)

var artistIncludes = map[string]bool{
	"": true, "all": true, "albums": true, "singles": true,
	"live": true, "compilations": true, "appears_on": true,
}

const (
	browseTimeout       = 20 * time.Second
	artistPageDefault   = 50
	artistPageMax       = 100
	artistOffsetMax     = 10000
	guestBrowsePerSlice = 240
)

func (s *Server) browseRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/platform/v1/guest/albums/{album_id}", s.withGuest(false, s.guestBrowse(s.serveAlbum)))
	mux.HandleFunc("GET /api/platform/v1/guest/playlists/{playlist_id}", s.withGuest(false, s.guestBrowse(s.servePlaylist)))
	mux.HandleFunc("GET /api/platform/v1/guest/artists/{artist_id}/albums", s.withGuest(false, s.guestBrowse(s.serveArtistAlbums)))

	mux.HandleFunc("GET /api/platform/v1/catalog/albums/{album_id}", requirePerm(rbac.PermCatalogRead, s.serveAlbum))
	mux.HandleFunc("GET /api/platform/v1/catalog/playlists/{playlist_id}", requirePerm(rbac.PermCatalogRead, s.servePlaylist))
	mux.HandleFunc("GET /api/platform/v1/catalog/artists/{artist_id}/albums", requirePerm(rbac.PermCatalogRead, s.serveArtistAlbums))
}

// guestBrowse applies the visitor budget and the deployment's link policy:
// browsing is only useful where a visitor may bring a new song by its link.
func (s *Server) guestBrowse(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkSearch+":browse", s.clientKey(r), 10*time.Minute, guestBrowsePerSlice); err != nil || !ok {
			writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
			return
		}
		if !s.GuestLinks {
			writeBrowseUnavailable(w, r)
			return
		}
		next(w, r)
	}
}

func writeBrowseUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusServiceUnavailable, "catalog_unavailable", "Apple Music kataloğu şu anda kullanılamıyor.")
}

// writeBrowseError hides engine error codes: only "no such item" is the caller's
// business.
func writeBrowseError(w http.ResponseWriter, r *http.Request, err error) {
	var apiErr *amdlengine.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		writeError(w, r, http.StatusNotFound, "not_found", "Apple Music'te bulunamadı.")
		return
	}
	writeError(w, r, http.StatusBadGateway, "engine_unavailable", "Apple Music kataloğu şu anda yanıt vermiyor.")
}

// browseParams validates the path id and optional storefront, and confirms the
// engine is connected. It writes the response itself when it returns false.
func (s *Server) browseParams(w http.ResponseWriter, r *http.Request, name string, pattern *regexp.Regexp) (id, storefront string, ok bool) {
	id = r.PathValue(name)
	storefront = strings.ToLower(r.URL.Query().Get("storefront"))
	if !pattern.MatchString(id) || (storefront != "" && !storefrontCode.MatchString(storefront)) {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz katalog kimliği.")
		return "", "", false
	}
	if s.Engine == nil {
		writeBrowseUnavailable(w, r)
		return "", "", false
	}
	return id, storefront, true
}

func (s *Server) serveAlbum(w http.ResponseWriter, r *http.Request) {
	id, storefront, ok := s.browseParams(w, r, "album_id", catalogNumericID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), browseTimeout)
	defer cancel()
	album, err := s.Engine.GetAlbum(ctx, id, storefront)
	if err != nil {
		writeBrowseError(w, r, err)
		return
	}
	writeAlbum(w, r, album)
}

func (s *Server) servePlaylist(w http.ResponseWriter, r *http.Request) {
	id, storefront, ok := s.browseParams(w, r, "playlist_id", catalogPlaylistID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), browseTimeout)
	defer cancel()
	playlist, err := s.Engine.GetPlaylist(ctx, id, storefront)
	if err != nil {
		writeBrowseError(w, r, err)
		return
	}
	writeAlbum(w, r, playlist)
}

func writeAlbum(w http.ResponseWriter, r *http.Request, album amdlengine.CatalogAlbum) {
	album.ArtworkURL = resolveAppleArtwork(album.ArtworkURL, 600)
	if album.Tracks == nil {
		album.Tracks = []amdlengine.CatalogTrack{}
	}
	for i := range album.Tracks {
		album.Tracks[i].ArtworkURL = resolveAppleArtwork(album.Tracks[i].ArtworkURL, 600)
	}
	writeJSON(w, r, http.StatusOK, album)
}

// liveHitDTO is an album, playlist or artist. ReleaseKind is Apple's own shelf
// name and is never derived here.
type liveHitDTO struct {
	AppleID            string   `json:"apple_id"`
	URL                string   `json:"url"`
	Title              string   `json:"title"`
	Artist             string   `json:"artist,omitempty"`
	ArtistID           string   `json:"artist_id,omitempty"`
	ArtworkURL         string   `json:"artwork_url,omitempty"`
	ReleaseDate        string   `json:"release_date,omitempty"`
	Genre              string   `json:"genre,omitempty"`
	TrackCount         int      `json:"track_count,omitempty"`
	ReleaseKind        string   `json:"release_kind,omitempty"`
	AudioTraits        []string `json:"audio_traits,omitempty"`
	AppleDigitalMaster bool     `json:"apple_digital_master,omitempty"`
	ContentRating      string   `json:"content_rating,omitempty"`
}

func toLiveHit(h amdlengine.CatalogHit) liveHitDTO {
	return liveHitDTO{
		AppleID:            h.ID,
		URL:                h.URL,
		Title:              h.Name,
		Artist:             h.ArtistName,
		ArtistID:           h.ArtistID,
		ArtworkURL:         resolveAppleArtwork(h.ArtworkURL, 600),
		ReleaseDate:        h.ReleaseDate,
		Genre:              h.Genre,
		TrackCount:         h.TrackCount,
		ReleaseKind:        h.ReleaseKind,
		AudioTraits:        h.AudioTraits,
		AppleDigitalMaster: h.AppleDigitalMaster,
		ContentRating:      h.ContentRating,
	}
}

func toLiveHits(group *amdlengine.CatalogSearchGroup) []liveHitDTO {
	out := []liveHitDTO{}
	if group == nil {
		return out
	}
	for _, h := range group.Items {
		out = append(out, toLiveHit(h))
	}
	return out
}

func (s *Server) serveArtistAlbums(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	include := q.Get("include")
	if !artistIncludes[include] {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz bölüm.")
		return
	}
	id, storefront, ok := s.browseParams(w, r, "artist_id", catalogNumericID)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > artistPageMax {
		limit = artistPageDefault
	}
	offset, _ := strconv.Atoi(q.Get("offset"))
	offset = min(max(offset, 0), artistOffsetMax)
	ctx, cancel := context.WithTimeout(r.Context(), browseTimeout)
	defer cancel()
	disc, err := s.Engine.GetArtistAlbums(ctx, id, storefront, include, limit, offset)
	if err != nil {
		writeBrowseError(w, r, err)
		return
	}
	var artist *liveHitDTO
	if disc.Artist != nil {
		dto := toLiveHit(*disc.Artist)
		artist = &dto
	}
	sections := disc.Sections
	if sections == nil {
		sections = []amdlengine.ArtistSection{}
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"storefront":  disc.Storefront,
		"artist":      artist,
		"include":     disc.Include,
		"sections":    sections,
		"albums":      toLiveHits(&disc.Albums),
		"next_offset": disc.Albums.NextOffset,
	})
}
