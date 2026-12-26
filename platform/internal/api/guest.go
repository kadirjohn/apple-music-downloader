package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/guest"
)

// -- guest surface ------------------------------------------------------------
//
// Everything here is unauthenticated by design and deliberately narrow. The rules that
// keep it contained:
//
//   - No guest handler can read or write a member row. Ownership is always the guest
//     session id; a request id that names another session is reported as 404, never 403,
//     so an id guess cannot confirm that a record exists.
//   - The policy is re-read from the database on every call. A client-held cookie or a
//     cached setting is never treated as permission.
//   - Request bodies are allowlisted structurally (a struct with exactly the documented
//     fields), so an extra `user_id`, `chat_id` or `mode` key is ignored rather than
//     honoured.

// guestSessionCookie is separate from the member cookie: same host, different name and
// path, so a member browsing the guest preview never mixes the two identities.
const guestSessionCookie = "amdl_guest"

const guestCookiePath = "/api/platform/v1/guest"

// guestCookieMaxAge matches guest.SessionTTL.
const guestCookieMaxAge = 24 * 60 * 60

// withGuest wraps an unauthenticated guest endpoint: it enforces the same-origin JSON
// contract, resolves the session into the request context, and stamps
// Cache-Control: no-store.
func (s *Server) withGuest(mutating bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Cache-Control", "no-store")
		if s.Guests == nil {
			writeError(w, r, http.StatusServiceUnavailable, "guest_unavailable", guestMessage("guest_unavailable"))
			return
		}
		settings, err := s.DB.AccessSettings(r.Context())
		if err != nil {
			// Fail closed: an unreadable policy must not open access.
			writeError(w, r, http.StatusServiceUnavailable, "guest_unavailable", guestMessage("guest_unavailable"))
			return
		}
		if settings.LoginRequired {
			writeError(w, r, http.StatusForbidden, "guest_disabled", guestMessage("guest_disabled"))
			return
		}
		if mutating {
			// A cross-site page can send a GET but cannot set these headers, so requiring
			// both is what makes "same-origin JSON only" real.
			if !isJSONRequest(r) {
				writeError(w, r, http.StatusUnsupportedMediaType, "unsupported_media", guestMessage("unsupported_media"))
				return
			}
		}
		csr, cerr := r.Cookie(guestSessionCookie)
		token := ""
		if cerr == nil {
			token = csr.Value
		}
		gen, err := s.DB.GuestGeneration(r.Context())
		if err != nil {
			writeError(w, r, http.StatusServiceUnavailable, "guest_unavailable", guestMessage("guest_unavailable"))
			return
		}
		var sess guest.Session
		if mutating {
			sess, err = s.Guests.Authenticate(r.Context(), token, r.Header.Get("X-CSRF-Token"))
			if errors.Is(err, guest.ErrCSRF) {
				writeError(w, r, http.StatusForbidden, "csrf_failed", guestMessage("csrf_failed"))
				return
			}
			if err != nil {
				writeError(w, r, http.StatusUnauthorized, "guest_session_expired", guestMessage("guest_session_expired"))
				return
			}
			if sess.Generation != gen {
				writeError(w, r, http.StatusUnauthorized, "guest_session_expired", guestMessage("guest_session_expired"))
				return
			}
		} else {
			// A read still requires a live identity, but it may resume one. A cookie minted
			// under a previous access generation is replaced rather than silently continuing:
			// closing and reopening guest mode must give the visitor a clean slate.
			// Minting is charged like the session endpoint, or reads without a cookie would
			// be a free way to grow the workspace.
			if !s.Guests.SessionLive(r.Context(), token, gen) && !s.allowGuestSession(r) {
				writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
				return
			}
			sess, err = s.Guests.ResumeOrIssue(r.Context(), token, gen)
			if err != nil {
				s.writeGuestError(w, r, err)
				return
			}
			s.setGuestCookie(w, sess.Token, sess.ExpiresAt)
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxGuestSession, sess)))
	}
}

// allowGuestSession spends one unit of the caller's network budget for new sessions.
func (s *Server) allowGuestSession(r *http.Request) bool {
	ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkAdmit+":session", s.clientKey(r), time.Hour, 120)
	return err == nil && ok
}

// isJSONRequest enforces the client contract: a JSON content type plus the app's own
// header. A plain HTML form submission or a cross-origin fetch cannot supply both.
func isJSONRequest(r *http.Request) bool {
	ct := r.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(ct), "application/json") {
		return false
	}
	return r.Header.Get("X-AMDL-Client") != ""
}

func (s *Server) setGuestCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: guestSessionCookie, Value: token, Path: guestCookiePath,
		Expires: expires, MaxAge: guestCookieMaxAge, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.SecureCookies,
	})
}

// handleGuestSession issues or resumes the visitor identity.
func (s *Server) handleGuestSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Guests == nil {
		writeError(w, r, http.StatusServiceUnavailable, "guest_unavailable", guestMessage("guest_unavailable"))
		return
	}
	settings, err := s.DB.AccessSettings(r.Context())
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "guest_unavailable", guestMessage("guest_unavailable"))
		return
	}
	if settings.LoginRequired {
		writeError(w, r, http.StatusForbidden, "guest_disabled", guestMessage("guest_disabled"))
		return
	}
	if !isJSONRequest(r) {
		writeError(w, r, http.StatusUnsupportedMediaType, "unsupported_media", guestMessage("unsupported_media"))
		return
	}
	// A network-scoped budget bounds session minting, so clearing cookies in a loop does
	// not become an unbounded write path.
	if !s.allowGuestSession(r) {
		writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
		return
	}
	gen, err := s.DB.GuestGeneration(r.Context())
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "guest_unavailable", guestMessage("guest_unavailable"))
		return
	}
	token := ""
	if c, cerr := r.Cookie(guestSessionCookie); cerr == nil {
		token = c.Value
	}
	sess, err := s.Guests.ResumeOrIssue(r.Context(), token, gen)
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	// The session endpoint is the one place a fresh CSRF is minted and handed to the
	// client, because it is the one response that can carry it. A resumed session keeps
	// whatever token the page already holds, so opening a second tab does not silently
	// break the first one's queue actions.
	csrf, err := s.Guests.RotateCSRF(r.Context(), sess.ID)
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	sess.CSRF = csrf
	s.setGuestCookie(w, sess.Token, sess.ExpiresAt)
	active, _ := s.Guests.CountActive(r.Context(), sess.ID)
	daily, _ := s.Guests.CountCreatedSince(r.Context(), sess.ID, startOfUTCDay(s.Now()))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, map[string]any{
		"csrf_token": sess.CSRF,
		"expires_at": sess.ExpiresAt,
		"limits": map[string]any{
			"max_active":  settings.GuestMaxActive,
			"daily_limit": settings.GuestDailyLimit,
			"active":      active,
			"used_today":  daily,
		},
		// Capabilities are informational only; the server never trusts them back.
		"capabilities": []string{"search", "request", "download"},
	})
}

// handleGuestSearch resolves text or a supported Apple track link.
func (s *Server) handleGuestSearch(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Query string `json:"query"`
	}
	if err := decodeGuestJSON(w, r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", guestMessage("bad_request"))
		return
	}
	q := strings.TrimSpace(in.Query)
	if q == "" || len(q) > 512 {
		writeError(w, r, http.StatusBadRequest, "bad_request", guestMessage("bad_request"))
		return
	}
	ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkSearch, s.clientKey(r), 10*time.Minute, 200)
	if err != nil || !ok {
		writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
		return
	}
	cands, kind, err := s.GuestMain.SearchTracks(r.Context(), q, 20)
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	results := make([]guest.PublicDTO, 0, len(cands))
	for _, c := range cands {
		results = append(results, guest.ToPublic(c))
	}
	// A URL-shaped input that produced nothing gets an explicit reason, never a silent
	// empty list that reads like "no such song in the catalogue".
	message := ""
	if len(results) == 0 {
		switch kind {
		case guest.KindInvalid:
			message = "single_track_link_required"
		case guest.KindURL:
			message = "link_not_available"
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, map[string]any{
		"query": q, "query_kind": kind, "results": results,
		"count": len(results), "message": message,
	})
}

// handleGuestTrack returns one track by id, for a shared link that names a single song.
//
// It shares the search budget and the search's visibility rule, and an id that does not
// exist answers exactly like one that is not open to guests: a shared link must not become
// a way to probe a private catalogue.
func (s *Server) handleGuestTrack(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("track_id"))
	if id == "" || len(id) > 128 {
		writeError(w, r, http.StatusNotFound, "not_available", guestMessage("not_available"))
		return
	}
	ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkSearch, s.clientKey(r), 10*time.Minute, 200)
	if err != nil || !ok {
		writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
		return
	}
	cand, err := s.GuestMain.TrackCandidate(r.Context(), domain.TrackID(id))
	if err != nil && !errors.Is(err, db.ErrNotFound) {
		s.writeGuestError(w, r, err)
		return
	}
	if err != nil || !cand.Eligible {
		writeError(w, r, http.StatusNotFound, "not_available", guestMessage("not_available"))
		return
	}
	writeJSON(w, r, http.StatusOK, guest.ToPublic(cand))
}

// handleGuestCreateRequest admits one request for one track.
func (s *Server) handleGuestCreateRequest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TrackID   string `json:"track_id"`
		ProfileID string `json:"profile_id"`
	}
	if err := decodeGuestJSON(w, r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", guestMessage("bad_request"))
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 200 {
		writeError(w, r, http.StatusBadRequest, "idempotency_required", guestMessage("idempotency_required"))
		return
	}
	sess := guestSessionOf(r)
	settings, err := s.DB.AccessSettings(r.Context())
	if err != nil {
		writeError(w, r, http.StatusServiceUnavailable, "guest_unavailable", guestMessage("guest_unavailable"))
		return
	}
	ok, err := s.Guests.Allow(r.Context(), guest.ScopeNetworkAdmit, s.clientKey(r), time.Hour, 60)
	if err != nil || !ok {
		writeError(w, r, http.StatusTooManyRequests, "rate_limited", guestMessage("rate_limited"))
		return
	}
	_ = s.Guests.FailEndedJobs(r.Context())
	active, err := s.Guests.CountActive(r.Context(), sess.ID)
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	if settings.GuestMaxActive > 0 && active >= settings.GuestMaxActive {
		writeError(w, r, http.StatusTooManyRequests, "guest_active_limit", guestMessage("guest_active_limit"))
		return
	}
	used, err := s.Guests.CountCreatedSince(r.Context(), sess.ID, startOfUTCDay(s.Now()))
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	if settings.GuestDailyLimit > 0 && used >= settings.GuestDailyLimit {
		writeError(w, r, http.StatusTooManyRequests, "guest_daily_limit", guestMessage("guest_daily_limit"))
		return
	}
	// Eligibility is checked here, before any job exists: an ineligible track never
	// spends provider budget.
	cand, err := s.GuestMain.TrackCandidate(r.Context(), domain.TrackID(in.TrackID))
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	if err := s.Guests.CheckTrack(r.Context(), cand, s.Now()); err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	profileID := domain.ProfileID(in.ProfileID)
	if profileID == "" {
		profileID = cand.ProfileID
	}
	if profileID != cand.ProfileID {
		// The candidate carries exactly one deliverable profile for a guest; asking for
		// another one is a client bug, not a permission the visitor can acquire.
		writeError(w, r, http.StatusUnprocessableEntity, "profile_unavailable", guestMessage("profile_unavailable"))
		return
	}

	req, err := s.Guests.Admit(r.Context(), guest.AdmitInput{
		SessionID: sess.ID, Generation: sess.Generation,
		TrackID: cand.TrackID, ProfileID: profileID,
		IdempotencyHash: guestHash(key),
		BodyHash:        guestHash(string(cand.TrackID) + "|" + string(profileID)),
	})
	if errors.Is(err, guest.ErrIdempotent) {
		writeError(w, r, http.StatusConflict, "idempotency_conflict", guestMessage("idempotency_conflict"))
		return
	}
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}

	// Only a fresh request that has no job yet starts one. A replayed idempotency key
	// returns the stored request untouched, so a double-click costs nothing.
	if req.JobID == "" {
		res, aerr := s.GuestMain.AdmitGuest(r.Context(), guest.GuestAdmission{
			SessionID: sess.ID, TrackID: cand.TrackID, ProfileID: profileID, Now: s.Now(),
		})
		if aerr != nil {
			_ = s.Guests.MarkFailed(r.Context(), req.ID, guest.SanitizeError(aerr.Error()))
			s.writeGuestError(w, r, aerr)
			return
		}
		if err := s.Guests.AttachJob(r.Context(), req.ID, res.AssetID, res.JobID); err != nil {
			s.writeGuestError(w, r, err)
			return
		}
		req.AssetID, req.JobID = res.AssetID, res.JobID
		if s.WakeAcquisition != nil {
			s.WakeAcquisition()
		}
	}
	s.writeGuestRequest(w, r, req, http.StatusCreated)
}

// handleGuestListRequests restores the queue after a refresh.
func (s *Server) handleGuestListRequests(w http.ResponseWriter, r *http.Request) {
	sess := guestSessionOf(r)
	_, _ = s.Guests.ExpireOverdue(r.Context())
	_ = s.Guests.FailEndedJobs(r.Context())
	list, err := s.Guests.List(r.Context(), sess.ID)
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	items := make([]map[string]any, 0, len(list))
	for _, req := range list {
		items = append(items, s.guestRequestDTO(r.Context(), req))
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, map[string]any{"requests": items, "count": len(items)})
}

// handleGuestGetRequest returns one owned request's state.
func (s *Server) handleGuestGetRequest(w http.ResponseWriter, r *http.Request) {
	sess := guestSessionOf(r)
	_, _ = s.Guests.ExpireOverdue(r.Context())
	_ = s.Guests.FailEndedJobs(r.Context())
	req, err := s.Guests.Get(r.Context(), sess.ID, r.PathValue("request_id"))
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	s.refreshGuestRequest(r.Context(), &req)
	s.writeGuestRequest(w, r, req, http.StatusOK)
}

// handleGuestCancelRequest cancels an owned request; repeating is safe.
func (s *Server) handleGuestCancelRequest(w http.ResponseWriter, r *http.Request) {
	sess := guestSessionOf(r)
	req, err := s.Guests.Cancel(r.Context(), sess.ID, r.PathValue("request_id"))
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	// Cancel the shared job only when nobody else still wants it: another guest on the
	// same job keeps it alive, and the adapter separately checks for member watchers.
	if req.JobID != "" {
		if others, err := s.Guests.CountWaitingOnJob(r.Context(), string(req.JobID)); err == nil && others == 0 {
			if err := s.GuestMain.CancelGuest(r.Context(), req.AssetID, req.JobID); err != nil {
				s.serverError(w, r, err)
				return
			}
		}
	}
	s.writeGuestRequest(w, r, req, http.StatusOK)
}

// handleGuestGrant mints a short-lived download permission.
func (s *Server) handleGuestGrant(w http.ResponseWriter, r *http.Request) {
	sess := guestSessionOf(r)
	// Ownership is checked before readiness so a guessed id answers 404 even when the
	// request is not ready yet: the two refusals must not be distinguishable.
	if _, err := s.Guests.Get(r.Context(), sess.ID, r.PathValue("request_id")); err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	gr, err := s.Guests.IssueGrant(r.Context(), sess.ID, r.PathValue("request_id"))
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, http.StatusOK, map[string]any{
		"url":        "/api/platform/v1/guest/downloads/" + gr.Token,
		"expires_at": gr.ExpiresAt,
	})
}

// handleGuestDownload streams a guest file for an active grant.
func (s *Server) handleGuestDownload(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("grant")
	req, lease, err := s.Guests.PrepareGrant(r.Context(), token, r.Header.Get("Range"))
	if err != nil {
		s.writeGuestError(w, r, err)
		return
	}
	// Re-check the content policy on every GET/HEAD: rights can be revoked between the
	// grant being minted and the first byte.
	cand, err := s.GuestMain.TrackCandidate(r.Context(), req.TrackID)
	if err != nil || s.Guests.CheckTrack(r.Context(), cand, s.Now()) != nil {
		s.writeGuestError(w, r, guest.ErrRightsDenied)
		return
	}
	path, err := s.GuestFiles.FilePath(req.StorageKey)
	if err != nil {
		s.writeGuestError(w, r, guest.ErrExpired)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		// The file is gone: report the same expiry a visitor would see for a late link.
		_ = s.Guests.DetachAndExpire(r.Context(), req.ID)
		s.writeGuestError(w, r, guest.ErrExpired)
		return
	}
	defer f.Close()

	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Type", firstNonEmpty(req.MIMEType, "application/octet-stream"))
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": req.FileName}))
	h.Set("Accept-Ranges", "bytes")

	size := req.Bytes
	if size <= 0 {
		if st, serr := f.Stat(); serr == nil {
			size = st.Size()
		}
	}

	// HEAD proves nothing about delivery: it neither completes the file nor consumes the
	// grant. It is answered and the transfer is closed as incomplete.
	if r.Method == http.MethodHead {
		h.Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		_ = s.Guests.FinishTransfer(context.Background(), lease, false, 0)
		return
	}

	start, length, rngErr := parseSingleRangeHeader(r.Header.Get("Range"), size)
	if rngErr != nil {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		_ = s.Guests.FinishTransfer(context.Background(), lease, false, 0)
		return
	}
	if start > 0 || length != size {
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, size))
		h.Set("Content-Length", strconv.FormatInt(length, 10))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		h.Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		_ = s.Guests.FinishTransfer(context.Background(), lease, false, 0)
		return
	}
	sent, copyErr := io.CopyN(w, f, length)
	sentOK := copyErr == nil && sent == length
	// Coverage, not byte count, decides completion: two overlapping ranges that each
	// copied the whole file are still one file delivered, and a range that stopped short
	// of the end is not a delivery.
	complete := false
	if sentOK {
		complete, _ = s.Guests.RecordRange(context.Background(), lease, start, start+sent)
	}
	// The request context is cancelled when the client disconnects, so closing the lease
	// uses an independent bounded context — otherwise a dropped connection would leave a
	// transfer open and the file pinned.
	finishCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.Guests.FinishTransfer(finishCtx, lease, complete, sent)
	if complete {
		// A finished delivery is cleaned up immediately rather than at the ready deadline.
		s.guestCleanup(finishCtx, req.ID)
	}
}

// parseSingleRangeHeader mirrors the member delivery semantics: one range, 416 on an
// unsatisfiable or malformed spec, whole entity when there is no Range header.
func parseSingleRangeHeader(header string, size int64) (start, length int64, err error) {
	if header == "" {
		return 0, size, nil
	}
	const prefix = "bytes="
	if !strings.HasPrefix(header, prefix) {
		return 0, 0, errors.New("unsupported range unit")
	}
	spec := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	if strings.Contains(spec, ",") {
		return 0, 0, errors.New("multiple ranges unsupported")
	}
	lo, hi, ok := strings.Cut(spec, "-")
	if !ok {
		return 0, 0, errors.New("malformed range")
	}
	lo, hi = strings.TrimSpace(lo), strings.TrimSpace(hi)
	if lo == "" {
		n, perr := strconv.ParseInt(hi, 10, 64)
		if perr != nil || n <= 0 || size == 0 {
			return 0, 0, errors.New("malformed suffix range")
		}
		if n > size {
			n = size
		}
		return size - n, n, nil
	}
	start, perr := strconv.ParseInt(lo, 10, 64)
	if perr != nil || start < 0 || start >= size {
		return 0, 0, errors.New("unsatisfiable range start")
	}
	if hi == "" {
		return start, size - start, nil
	}
	end, perr := strconv.ParseInt(hi, 10, 64)
	if perr != nil || end < start {
		return 0, 0, errors.New("malformed range end")
	}
	if end >= size {
		end = size - 1
	}
	return start, end - start + 1, nil
}

// -- DTOs and helpers -------------------------------------------------------

func (s *Server) writeGuestRequest(w http.ResponseWriter, r *http.Request, req guest.Request, status int) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, r, status, s.guestRequestDTO(r.Context(), req))
}

// guestRequestDTO is the complete guest-visible projection of a request.
func (s *Server) guestRequestDTO(ctx context.Context, req guest.Request) map[string]any {
	dto := map[string]any{
		"request_id": req.ID,
		"track_id":   req.TrackID,
		"state":      req.State,
		"created_at": req.CreatedAt,
	}
	if cand, err := s.GuestMain.TrackCandidate(ctx, req.TrackID); err == nil {
		dto["title"] = cand.Title
		dto["artist"] = cand.Artist
		dto["album"] = cand.Album
		if cand.ProfileName != "" {
			dto["profile"] = cand.ProfileName
		}
		dto["revision"] = cand.Revision
	}
	dto["profile_id"] = req.ProfileID
	switch req.State {
	case domain.GuestQueued:
		if req.JobID != "" {
			if prog, active := s.Progress.Get(req.JobID); active {
				dto["state"] = "processing"
				dto["progress"] = prog.Fraction
				if prog.Stage != "" {
					dto["progress_stage"] = prog.Stage
				}
				break
			}
			// QueuePosition already reports a 1-based scheduler position (queue.Position
			// returns i+1), so adding another one made the only guest in an empty queue
			// say "2nd". Report it as given.
			if position, eta, known, err := s.GuestMain.QueuePosition(ctx, req.JobID); err == nil && position > 0 {
				dto["queue_position"] = position
				if known {
					dto["eta_seconds"] = eta
				}
			}
		}
	case domain.GuestReady:
		dto["file"] = map[string]any{
			"bytes": req.Bytes, "mime": req.MIMEType,
			"filename": req.FileName, "sha256": req.SHA256,
		}
		dto["expires_at"] = req.ReadyUntil
		if req.ReadyUntil != nil {
			dto["expires_in_seconds"] = int64(time.Until(*req.ReadyUntil).Seconds())
		}
	case domain.GuestExpired:
		dto["message"] = "expired"
	case domain.GuestFailed:
		dto["message"] = guest.SanitizeError(req.ErrorCode)
	}
	return dto
}

// refreshGuestRequest promotes a queued request to ready/failed by reading the shared
// asset's state — the guest DB is never told by the worker directly, so the status read
// is where readiness becomes visible.
func (s *Server) refreshGuestRequest(ctx context.Context, req *guest.Request) {
	if req.State != domain.GuestQueued || req.AssetID == "" {
		return
	}
	st, err := s.GuestMain.GuestAssetState(ctx, req.AssetID)
	if err != nil || !st.Ready {
		return
	}
	// The publisher writes guest readiness into the workspace, so re-read rather than
	// guessing a file name or deadline here.
	updated, err := s.Guests.Get(ctx, req.SessionID, req.ID)
	if err != nil {
		return
	}
	*req = updated
}

// guestCleanup deletes one request's bytes and marks it expired. It is safe to call
// more than once: the physical delete is idempotent and the state transition is guarded.
//
// A file another reader is still streaming is left alone — the transfer lease, not a
// timer, is what decides when the last reader is done.
func (s *Server) guestCleanup(ctx context.Context, requestID string) {
	if s.GuestFiles == nil {
		return
	}
	// An open transfer is the obvious reason to keep the bytes, but it is not the only
	// one. A visitor can hold a valid grant that has not opened a transfer yet — a
	// resumed download, a second tab, or simply a slower connection. Deleting the file on
	// the first completed delivery turned that pending grant into a 410 for a file the
	// visitor was entitled to receive. Keep the bytes while any live grant remains and let
	// the janitor, which runs after the ready deadline, do the final sweep.
	if n, err := s.Guests.OpenTransfers(ctx, requestID); err == nil && n > 0 {
		return
	}
	if n, err := s.Guests.LiveGrants(ctx, requestID); err == nil && n > 0 {
		return
	}
	req, err := s.Guests.GetByID(ctx, requestID)
	if err != nil {
		return
	}
	if req.StorageKey != "" {
		if p, perr := s.GuestFiles.FilePath(req.StorageKey); perr == nil {
			// Physical delete first: a row marked expired whose file still exists is an
			// orphan nothing will ever reclaim.
			if rmErr := os.Remove(p); rmErr != nil && !os.IsNotExist(rmErr) {
				s.log.Warn("guest cleanup", "request", requestID, "error", rmErr)
				return
			}
		}
	}
	if err := s.Guests.DetachAndExpire(ctx, requestID); err != nil {
		s.log.Warn("guest expire", "request", requestID, "error", err)
	}
}

// writeGuestError maps a guest error onto the documented envelope.
func (s *Server) writeGuestError(w http.ResponseWriter, r *http.Request, err error) {
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case errors.Is(err, guest.ErrSessionNotFound), errors.Is(err, guest.ErrSessionRevoked):
		writeError(w, r, http.StatusUnauthorized, "guest_session_expired", guestMessage("guest_session_expired"))
	case errors.Is(err, guest.ErrCSRF):
		writeError(w, r, http.StatusForbidden, "csrf_failed", guestMessage("csrf_failed"))
	case errors.Is(err, guest.ErrDisabled):
		writeError(w, r, http.StatusForbidden, "guest_disabled", guestMessage("guest_disabled"))
	case errors.Is(err, guest.ErrNotFound):
		writeError(w, r, http.StatusNotFound, "not_found", guestMessage("not_found"))
	case errors.Is(err, guest.ErrExpired):
		writeError(w, r, http.StatusGone, "guest_file_expired", guestMessage("guest_file_expired"))
	case errors.Is(err, guest.ErrNotReady):
		writeError(w, r, http.StatusConflict, "not_ready", guestMessage("not_ready"))
	case errors.Is(err, guest.ErrIdempotent):
		writeError(w, r, http.StatusConflict, "idempotency_conflict", guestMessage("idempotency_conflict"))
	case errors.Is(err, guest.ErrActiveLimit):
		writeError(w, r, http.StatusTooManyRequests, "guest_active_limit", guestMessage("guest_active_limit"))
	case errors.Is(err, guest.ErrDailyLimit):
		writeError(w, r, http.StatusTooManyRequests, "guest_daily_limit", guestMessage("guest_daily_limit"))
	case errors.Is(err, guest.ErrTrackInactive), errors.Is(err, guest.ErrRightsDenied),
		errors.Is(err, guest.ErrPolicyExpired), errors.Is(err, guest.ErrSourceNotServable):
		// One message for every reason: telling a visitor precisely why a specific track
		// is not available would disclose the rights state of a private catalogue.
		writeError(w, r, http.StatusNotFound, "not_available", guestMessage("not_available"))
	case errors.Is(err, guest.ErrProfileDisabled):
		writeError(w, r, http.StatusUnprocessableEntity, "profile_unavailable", guestMessage("profile_unavailable"))
	case errors.Is(err, guest.ErrNoApprovedSource):
		writeError(w, r, http.StatusNotFound, "not_available", guestMessage("not_available"))
	default:
		s.serverError(w, r, err)
	}
}

// guestMessage keeps visitor-facing copy in one place and free of internals.
func guestMessage(code string) string {
	switch code {
	case "guest_disabled":
		return "Misafir erişimi şu anda kapalı."
	case "guest_unavailable":
		return "Misafir erişimi şu anda kullanılamıyor."
	case "guest_session_expired":
		return "Oturumun süresi doldu. Sayfayı yenileyin."
	case "csrf_failed":
		return "İstek doğrulanamadı. Sayfayı yenileyin."
	case "unsupported_media":
		return "Bu istek biçimi desteklenmiyor."
	case "idempotency_required":
		return "İndirme isteği için bir anahtar gerekli."
	case "idempotency_conflict":
		return "Bu istek zaten farklı bir içerikle gönderildi."
	case "guest_active_limit":
		return "Aynı anda en fazla birkaç indirme sıraya alınabilir."
	case "guest_daily_limit":
		return "Günlük indirme sınırına ulaşıldı. Yarın tekrar deneyin."
	case "rate_limited":
		return "Çok fazla istek gönderildi. Kısa bir süre sonra tekrar deneyin."
	case "not_found":
		return "İstenen kayıt bulunamadı."
	case "not_available":
		return "Bu parça şu anda indirilemiyor."
	case "guest_file_expired":
		return "Dosyanın hazır olma süresi doldu. Yeniden hazırlayın."
	case "not_ready":
		return "Dosya henüz hazır değil."
	case "profile_unavailable":
		return "Bu kalite şu anda sunulmuyor."
	case "bad_request":
		return "İstek anlaşılamadı."
	}
	return "İşlem tamamlanamadı."
}

func decodeGuestJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	return nil
}

func guestHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func startOfUTCDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func firstNonEmpty(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

// guestSessionOf reads the session the wrapper attached.
func guestSessionOf(r *http.Request) guest.Session {
	sess, _ := r.Context().Value(ctxGuestSession).(guest.Session)
	return sess
}

var _ = sql.ErrNoRows
