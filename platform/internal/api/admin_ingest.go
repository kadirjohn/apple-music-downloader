package api

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ingest"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// IngestMaxBytes is the ceiling for one upload. It matches the largest single file the
// worker will stage; the body is rejected before it is read past this point.
const IngestMaxBytes = 512 << 20

func (s *Server) ingestRoutes(mux *http.ServeMux) {
	// Upload bodies can be hundreds of megabytes, far above the 1 MiB JSON default. The
	// handler raises its own ceiling (see handleIngestUpload) rather than wrapping the
	// route, so the registration stays a plain HandleFunc and remains visible to the
	// OpenAPI contract test.
	mux.HandleFunc("POST /api/platform/v1/admin/ingest/uploads",
		requirePerm(rbac.PermAdminLibraryModify, s.handleIngestUpload))
}

// handleIngestUpload accepts a licensed audio file from an operator and records it as an
// approved source. It never publishes: the ordinary acquisition path does that when a
// user requests the asset.
//
// The multipart body is streamed straight to the staging root. Nothing here reads the
// file into memory, and the only value taken from the operator's client is the part
// stream — the filename is carried for the audit trail only and never used as a path.
func (s *Server) handleIngestUpload(w http.ResponseWriter, r *http.Request) {
	if s.Ingest == nil || s.Staging == nil {
		writeError(w, r, http.StatusServiceUnavailable, "not_ready", humanMessage("not_ready"))
		return
	}
	// The global middleware caps every body at 1 MiB, which is right for JSON and far
	// too small for audio. Wrapping here raises the ceiling for this one route and
	// leaves every other endpoint on the strict limit.
	r.Body = http.MaxBytesReader(w, r.Body, IngestMaxBytes+1<<20)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		if errors.Is(err, http.ErrBodyReadAfterClose) || strings.Contains(err.Error(), "request body too large") {
			writeError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", humanMessage("payload_too_large"))
			return
		}
		writeError(w, r, http.StatusBadRequest, "bad_request", "Dosya formu okunamadı.")
		return
	}
	// ParseMultipartForm has already buffered small parts; the file itself is on disk.
	defer func() { _ = r.MultipartForm.RemoveAll() }()

	trackID := strings.TrimSpace(r.FormValue("track_id"))
	profileID := strings.TrimSpace(r.FormValue("profile_id"))
	if trackID == "" || profileID == "" {
		writeError(w, r, http.StatusBadRequest, "bad_request", "track_id ve profile_id zorunlu.")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "file alanı zorunlu.")
		return
	}
	defer file.Close()

	// FormFile returns an *os.File when the part spilled to disk, which it always does
	// for audio above the 1 MiB threshold. Seek to the start so the streamer sees the
	// whole file regardless of how the parser probed it.
	if seeker, ok := file.(io.Seeker); ok {
		if _, serr := seeker.Seek(0, io.SeekStart); serr != nil {
			s.serverError(w, r, serr)
			return
		}
	}

	res, err := s.Ingest.Upload(r.Context(), ingest.Request{
		TrackID:         domain.TrackID(trackID),
		ProfileID:       domain.ProfileID(profileID),
		Filename:        header.Filename,
		StorefrontScope: r.FormValue("storefront_scope"),
		Body:            file,
		DeclaredSize:    header.Size,
	})
	if err != nil {
		switch {
		case errors.Is(err, ingest.ErrTooLarge):
			writeError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", humanMessage("payload_too_large"))
		case errors.Is(err, ingest.ErrRightsNotApproved):
			writeError(w, r, http.StatusForbidden, "rights_not_approved",
				"Bu parça için onaylı dağıtım hakkı yok. Önce hak kaydını onaylayın.")
		case errors.Is(err, ingest.ErrUnsupportedContainer):
			writeError(w, r, http.StatusUnsupportedMediaType, "unsupported_media",
				"Yalnızca WAV, FLAC, M4A, MP3 ve OGG ses dosyaları kabul edilir.")
		case errors.Is(err, ingest.ErrProfileMismatch):
			writeError(w, r, http.StatusUnprocessableEntity, "profile_mismatch",
				"Dosya biçimi seçilen kalite profiliyle uyuşmuyor.")
		case errors.Is(err, ingest.ErrNotFound):
			writeError(w, r, http.StatusNotFound, "not_found", humanMessage("not_found"))
		default:
			s.serverError(w, r, err)
		}
		return
	}

	// Audit records the measured facts, never the uploaded bytes or the client filename.
	s.audit(r, "ingest.upload", "asset", res.AssetID)
	writeJSON(w, r, http.StatusCreated, res)
}
