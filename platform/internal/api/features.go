package api

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SyngUp/amcore-hiro-go/recognize"

	"github.com/kadirjohn/amdl-platform/internal/amdlengine"
	"github.com/kadirjohn/amdl-platform/internal/guest"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

func (s *Server) featureRoutes(mux *http.ServeMux) {
	// Guest live catalog search, suggestions and Shazam recognition (no account required).
	mux.HandleFunc("GET /api/platform/v1/guest/suggestions", s.withGuest(false, s.handleGuestSuggestions))
	mux.HandleFunc("POST /api/platform/v1/guest/live-search", s.withGuest(true, s.handleGuestLiveSearch))
	mux.HandleFunc("POST /api/platform/v1/guest/recognize", s.withGuest(true, s.handleGuestRecognize))

	s.browseRoutes(mux)

	// Member live catalog search, suggestions and Shazam recognition.
	mux.HandleFunc("GET /api/platform/v1/catalog/suggestions", requirePerm(rbac.PermCatalogRead, s.handleCatalogSuggestions))
	mux.HandleFunc("GET /api/platform/v1/catalog/live-search", requirePerm(rbac.PermCatalogRead, s.handleCatalogLiveSearch))
	mux.HandleFunc("POST /api/platform/v1/catalog/recognize", requirePerm(rbac.PermCatalogRead, s.handleCatalogRecognize))

	// Admin ALAC remote v2 repair controls & manual record repair.
	mux.HandleFunc("GET /api/platform/v1/admin/engine/alac-repair", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminALACRepairGet))
	mux.HandleFunc("PUT /api/platform/v1/admin/engine/alac-repair", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminALACRepairPut))
	mux.HandleFunc("POST /api/platform/v1/admin/engine/library/{kind}/{id}/repair-alac", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminALACRepairRecord))

	// Admin Apple Music Cloud Library upload & cross-region transfer (mutates operator's iCloud library).
	mux.HandleFunc("GET /api/platform/v1/admin/cloud/accounts", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudAccounts))
	mux.HandleFunc("GET /api/platform/v1/admin/cloud/tracks", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudTracksGet))
	mux.HandleFunc("PATCH /api/platform/v1/admin/cloud/tracks", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudTracksEdit))
	mux.HandleFunc("DELETE /api/platform/v1/admin/cloud/tracks", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudTracksDelete))
	mux.HandleFunc("POST /api/platform/v1/admin/cloud/uploads/file", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudUploadFile))
	mux.HandleFunc("POST /api/platform/v1/admin/cloud/transfers/preview", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudTransferPreview))
	mux.HandleFunc("POST /api/platform/v1/admin/cloud/transfers", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudTransferStart))
	mux.HandleFunc("GET /api/platform/v1/admin/cloud/jobs", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudJobsList))
	mux.HandleFunc("POST /api/platform/v1/admin/cloud/jobs/{job_id}/cancel", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudJobCancel))
	mux.HandleFunc("POST /api/platform/v1/admin/cloud/jobs/{job_id}/retry", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudJobRetry))
	mux.HandleFunc("DELETE /api/platform/v1/admin/cloud/jobs/{job_id}", requirePerm(rbac.PermAdminStorageConfig, s.handleAdminCloudJobDelete))
}

func resolveAppleArtwork(raw string, size int) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	s := strconv.Itoa(size)
	raw = strings.ReplaceAll(raw, "{w}", s)
	raw = strings.ReplaceAll(raw, "{h}", s)
	return raw
}

type liveSongDTO struct {
	AppleID            string   `json:"apple_id"`
	URL                string   `json:"url"`
	Title              string   `json:"title"`
	Artist             string   `json:"artist"`
	Album              string   `json:"album,omitempty"`
	ArtworkURL         string   `json:"artwork_url,omitempty"`
	DurationMS         int64    `json:"duration_ms,omitempty"`
	ReleaseDate        string   `json:"release_date,omitempty"`
	LyricSnippet       string   `json:"lyric_snippet,omitempty"`
	AudioTraits        []string `json:"audio_traits,omitempty"`
	AppleDigitalMaster bool     `json:"apple_digital_master,omitempty"`
	ContentRating      string   `json:"content_rating,omitempty"`
	ArtistID           string   `json:"artist_id,omitempty"`
	AlbumID            string   `json:"album_id,omitempty"`
}

func toLiveSongDTO(h amdlengine.CatalogSong) liveSongDTO {
	return liveSongDTO{
		AppleID:            h.ID,
		URL:                h.URL,
		Title:              h.Name,
		Artist:             h.ArtistName,
		Album:              h.AlbumName,
		ArtworkURL:         resolveAppleArtwork(h.ArtworkURL, 600),
		DurationMS:         h.DurationMS,
		ReleaseDate:        h.ReleaseDate,
		LyricSnippet:       h.LyricSnippet,
		AudioTraits:        h.AudioTraits,
		AppleDigitalMaster: h.AppleDigitalMaster,
		ContentRating:      h.ContentRating,
		ArtistID:           h.ArtistID,
		AlbumID:            h.AlbumID,
	}
}

// -- 1. Live Apple Music Catalog Search & Suggestions -------------------------

func (s *Server) handleGuestSuggestions(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 || len(q) > 200 || s.Engine == nil || !s.GuestLinks {
		writeJSON(w, r, http.StatusOK, map[string]any{"suggestions": []string{}})
		return
	}
	if ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkSearch+":suggest", s.clientKey(r), 10*time.Minute, 300); err != nil || !ok {
		writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
		return
	}
	s.serveSuggestions(w, r, q)
}

func (s *Server) handleCatalogSuggestions(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(q) < 2 || len(q) > 200 || s.Engine == nil {
		writeJSON(w, r, http.StatusOK, map[string]any{"suggestions": []string{}})
		return
	}
	s.serveSuggestions(w, r, q)
}

// suggestionLimit keeps results visible beneath the completions (upstream #788).
const suggestionLimit = 3

func (s *Server) serveSuggestions(w http.ResponseWriter, r *http.Request, term string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	res, err := s.Engine.SearchSuggestions(ctx, term, "", suggestionLimit)
	if err != nil {
		// Suggestions are best-effort; never interrupt typing with an error toast.
		writeJSON(w, r, http.StatusOK, map[string]any{"suggestions": []string{}})
		return
	}
	items := res.Suggestions
	if items == nil {
		items = []string{}
	}
	if len(items) > suggestionLimit {
		items = items[:suggestionLimit]
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"term":        res.Term,
		"storefront":  res.Storefront,
		"suggestions": items,
	})
}

func (s *Server) handleGuestLiveSearch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := decodeGuestJSON(w, r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", guestMessage("bad_request"))
		return
	}
	q := strings.TrimSpace(in.Query)
	if q == "" || len(q) > 200 {
		writeError(w, r, http.StatusBadRequest, "bad_request", guestMessage("bad_request"))
		return
	}
	if ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkSearch+":live", s.clientKey(r), 10*time.Minute, 120); err != nil || !ok {
		writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
		return
	}
	if s.Engine == nil || !s.GuestLinks {
		writeJSON(w, r, http.StatusOK, map[string]any{"results": []liveSongDTO{}, "enabled": false})
		return
	}
	s.serveLiveSearch(w, r, q, in.Limit)
}

func (s *Server) handleCatalogLiveSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Arama metni gerekli.")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if s.Engine == nil {
		writeJSON(w, r, http.StatusOK, map[string]any{"results": []liveSongDTO{}, "enabled": false})
		return
	}
	s.serveLiveSearch(w, r, q, limit)
}

func (s *Server) serveLiveSearch(w http.ResponseWriter, r *http.Request, term string, limit int) {
	if limit <= 0 || limit > 20 {
		limit = 12
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	res, err := s.Engine.SearchCatalog(ctx, term, "", limit)
	if err != nil {
		writeEngineError(w, r, err, "Apple Music araması şu anda yanıt vermiyor.")
		return
	}
	songs := make([]liveSongDTO, 0)
	if res.Songs != nil {
		for _, h := range res.Songs.Items {
			if h.URL == "" {
				continue
			}
			songs = append(songs, toLiveSongDTO(h))
		}
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"term":       res.Term,
		"storefront": res.Storefront,
		"enabled":    true,
		"results":    songs,
		"albums":     toLiveHits(res.Albums),
		"playlists":  toLiveHits(res.Playlists),
		"artists":    toLiveHits(res.Artists),
	})
}

// -- 2. Shazam Audio Recognition (No Login Required) --------------------------

type recognizeRequest struct {
	PCMB64     string                          `json:"pcm_b64,omitempty"`
	Storefront string                          `json:"storefront,omitempty"`
	Signatures []amdlengine.RecognizeSignature `json:"signatures,omitempty"`
}

func (s *Server) handleGuestRecognize(w http.ResponseWriter, r *http.Request) {
	if ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkSearch+":recognize", s.clientKey(r), 10*time.Minute, 60); err != nil || !ok {
		writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
		return
	}
	if s.Engine == nil || !s.GuestLinks {
		writeError(w, r, http.StatusServiceUnavailable, "recognize_unavailable", "Şarkı tanıma şu anda kullanılamıyor.")
		return
	}
	var in recognizeRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz ses verisi.")
		return
	}
	s.serveRecognize(w, r, in)
}

func (s *Server) handleCatalogRecognize(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "recognize_unavailable", "Şarkı tanıma şu anda kullanılamıyor.")
		return
	}
	var in recognizeRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 2<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz ses verisi.")
		return
	}
	s.serveRecognize(w, r, in)
}

func (s *Server) serveRecognize(w http.ResponseWriter, r *http.Request, in recognizeRequest) {
	sigs := in.Signatures
	if len(sigs) == 0 {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(in.PCMB64))
		if err != nil || len(raw) < 2*recognize.TargetSampleRate {
			writeError(w, r, http.StatusBadRequest, "bad_request", "Tanımak için en az 1 saniye ses gerekli.")
			return
		}
		// Cap at ~20s of 16 kHz mono Int16 PCM (~640 KB).
		const maxPCMBytes = 20 * recognize.TargetSampleRate * 2
		if len(raw) > maxPCMBytes {
			raw = raw[:maxPCMBytes]
		}
		n := len(raw) / 2
		pcm := make([]int16, n)
		for i := 0; i < n; i++ {
			pcm[i] = int16(binary.LittleEndian.Uint16(raw[i*2 : i*2+2]))
		}
		wins, err := recognize.SelectWindows(pcm, 3)
		if err != nil || len(wins) == 0 {
			// Fall back to direct single-window signature if clip is shorter than multi-window threshold.
			sig := recognize.Generate(pcm)
			uri, encErr := sig.EncodeURI()
			if encErr != nil {
				writeError(w, r, http.StatusBadRequest, "invalid_audio", "Ses parmak izi oluşturulamadı.")
				return
			}
			sigs = []amdlengine.RecognizeSignature{{
				URI:      uri,
				SampleMS: sig.DurationMS(),
			}}
		} else {
			sigs = make([]amdlengine.RecognizeSignature, 0, len(wins))
			for _, win := range wins {
				sig := recognize.Generate(win.Samples)
				uri, encErr := sig.EncodeURI()
				if encErr != nil {
					continue
				}
				sigs = append(sigs, amdlengine.RecognizeSignature{
					URI:      uri,
					SampleMS: sig.DurationMS(),
					StartSec: win.StartSec,
				})
			}
		}
	}
	if len(sigs) == 0 || len(sigs) > 5 {
		writeError(w, r, http.StatusBadRequest, "invalid_audio", "Geçerli ses parmak izi üretilemedi.")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 28*time.Second)
	defer cancel()
	res, err := s.Engine.RecognizeSignatures(ctx, in.Storefront, sigs)
	if err != nil {
		writeEngineError(w, r, err, "Şarkı tanıma servisi yanıt vermedi.")
		return
	}
	var song *liveSongDTO
	if res.Song != nil {
		dto := toLiveSongDTO(*res.Song)
		song = &dto
	}
	editions := make([]liveSongDTO, 0, len(res.Editions))
	for _, ed := range res.Editions {
		editions = append(editions, toLiveSongDTO(ed))
	}
	match := res.Match
	if match.ArtworkURL == "" && match.CoverURL != "" {
		match.ArtworkURL = match.CoverURL
	}
	match.ArtworkURL = resolveAppleArtwork(match.ArtworkURL, 600)
	writeJSON(w, r, http.StatusOK, map[string]any{
		"matched":    res.Matched,
		"storefront": res.Storefront,
		"match":      match,
		"song":       song,
		"editions":   editions,
	})
}

// -- 3. Admin Remote ALAC Repair ----------------------------------------------

func (s *Server) handleAdminALACRepairGet(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cfg, err := s.Engine.GetALACRepairConfig(ctx)
	if err != nil {
		writeEngineError(w, r, err, "ALAC onarım ayarları okunamadı.")
		return
	}
	albums, _ := s.Engine.ListLibraryAlbums(ctx, 40, 0)
	if len(albums) == 0 {
		albums = json.RawMessage(`{"items":[]}`)
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"enabled": cfg.Enabled,
		"url":     cfg.URL,
		"albums":  albums,
	})
}

func (s *Server) handleAdminALACRepairPut(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	var in struct {
		Enabled bool   `json:"enabled"`
		URL     string `json:"url"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz istek gövdesi.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	cfg, err := s.Engine.SetALACRepairConfig(ctx, in.Enabled, in.URL)
	if err != nil {
		writeEngineError(w, r, err, "ALAC onarım ayarı güncellenemedi.")
		return
	}
	s.audit(r, "engine.alac_repair_config", "settings", "alac_repair")
	writeJSON(w, r, http.StatusOK, cfg)
}

func (s *Server) handleAdminALACRepairRecord(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	kind := r.PathValue("kind")
	id := r.PathValue("id")
	var in struct {
		SongID string `json:"song_id"`
	}
	_ = decodeJSON(r, &in)
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	out, err := s.Engine.RepairRecordALAC(ctx, kind, id, in.SongID)
	if err != nil {
		writeEngineError(w, r, err, "ALAC onarımı başlatılamadı.")
		return
	}
	s.audit(r, "engine.alac_repair_run", kind, id)
	writeRawJSON(w, http.StatusOK, out)
}

// -- 4. Admin Cloud Library Upload & Cross-Region Transfer --------------------

func (s *Server) handleAdminCloudAccounts(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	accounts, err := s.Engine.ListAccounts(ctx)
	if err != nil {
		writeEngineError(w, r, err, "Hesap listesi okunamadı.")
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"accounts": accounts})
}

func (s *Server) handleAdminCloudTracksGet(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	accountID := strings.TrimSpace(r.URL.Query().Get("account_id"))
	if accountID == "" {
		writeError(w, r, http.StatusBadRequest, "bad_request", "account_id gerekli.")
		return
	}
	uploadedOnly := r.URL.Query().Get("uploaded_only") == "true"
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	out, err := s.Engine.CloudTracks(ctx, accountID, uploadedOnly)
	if err != nil {
		writeEngineError(w, r, err, "Bulut parçaları okunamadı.")
		return
	}
	writeRawJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminCloudTracksEdit(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	body, err := readRawJSON(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz JSON gövdesi.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	out, err := s.Engine.CloudEditTracks(ctx, body)
	if err != nil {
		writeEngineError(w, r, err, "Bulut parçası güncellenemedi.")
		return
	}
	s.audit(r, "cloud.tracks_edit", "cloud_library", "tracks")
	writeRawJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminCloudTracksDelete(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	body, err := readRawJSON(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz JSON gövdesi.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	out, err := s.Engine.CloudDeleteTracks(ctx, body)
	if err != nil {
		writeEngineError(w, r, err, "Bulut parçası silinemedi.")
		return
	}
	s.audit(r, "cloud.tracks_delete", "cloud_library", "tracks")
	writeRawJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminCloudUploadFile(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	ct := r.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(ct), "multipart/form-data") {
		writeError(w, r, http.StatusUnsupportedMediaType, "unsupported_media", "multipart/form-data gerekli.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	out, err := s.Engine.CloudUploadFile(ctx, ct, r.Body)
	if err != nil {
		writeEngineError(w, r, err, "Bulut yüklemesi başlatılamadı.")
		return
	}
	s.audit(r, "cloud.upload_file", "cloud_library", "upload")
	writeRawJSON(w, http.StatusAccepted, out)
}

func (s *Server) handleAdminCloudTransferPreview(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	body, err := readRawJSON(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz JSON gövdesi.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out, err := s.Engine.CloudTransferPreview(ctx, body)
	if err != nil {
		writeEngineError(w, r, err, "Transfer önizlemesi alınamadı.")
		return
	}
	writeRawJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminCloudTransferStart(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	body, err := readRawJSON(r)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Geçersiz JSON gövdesi.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out, err := s.Engine.CloudStartTransfer(ctx, body)
	if err != nil {
		writeEngineError(w, r, err, "Bölge transferi başlatılamadı.")
		return
	}
	s.audit(r, "cloud.transfer_start", "cloud_library", "transfer")
	writeRawJSON(w, http.StatusAccepted, out)
}

func (s *Server) handleAdminCloudJobsList(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, err := s.Engine.CloudListJobs(ctx, q.Get("account_id"), q.Get("status"), q.Get("kind"), limit, offset)
	if err != nil {
		writeEngineError(w, r, err, "Bulut görevleri okunamadı.")
		return
	}
	writeRawJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminCloudJobCancel(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	jobID := r.PathValue("job_id")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, err := s.Engine.CloudCancelJob(ctx, jobID)
	if err != nil {
		writeEngineError(w, r, err, "Bulut görevi iptal edilemedi.")
		return
	}
	s.audit(r, "cloud.job_cancel", "cloud_job", jobID)
	writeRawJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminCloudJobRetry(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	jobID := r.PathValue("job_id")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out, err := s.Engine.CloudRetryJob(ctx, jobID)
	if err != nil {
		writeEngineError(w, r, err, "Bulut görevi yeniden başlatılamadı.")
		return
	}
	s.audit(r, "cloud.job_retry", "cloud_job", jobID)
	writeRawJSON(w, http.StatusAccepted, out)
}

func (s *Server) handleAdminCloudJobDelete(w http.ResponseWriter, r *http.Request) {
	if s.Engine == nil {
		writeError(w, r, http.StatusServiceUnavailable, "engine_unavailable", "AMDL motoru bağlı değil.")
		return
	}
	jobID := r.PathValue("job_id")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.Engine.CloudDeleteJob(ctx, jobID); err != nil {
		writeEngineError(w, r, err, "Bulut görevi silinemedi.")
		return
	}
	s.audit(r, "cloud.job_delete", "cloud_job", jobID)
	w.WriteHeader(http.StatusNoContent)
}

func readRawJSON(r *http.Request) (json.RawMessage, error) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return nil, errors.New("invalid json")
	}
	return json.RawMessage(data), nil
}

func writeRawJSON(w http.ResponseWriter, status int, data json.RawMessage) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeEngineError(w http.ResponseWriter, r *http.Request, err error, fallback string) {
	var apiErr *amdlengine.APIError
	if errors.As(err, &apiErr) {
		status := apiErr.Status
		if status < 400 || status >= 600 {
			status = http.StatusBadGateway
		}
		writeError(w, r, status, "engine_error", apiErr.Code)
		return
	}
	writeError(w, r, http.StatusBadGateway, "engine_unavailable", fallback)
}
