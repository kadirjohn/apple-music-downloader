package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/requests"
)

// errNotFoundForbidden is returned for another user's resource so the API answers
// 404 rather than confirming the resource exists (IDOR-safe).
var errNotFoundForbidden = db.ErrNotFound

// decodeJSON decodes exactly one JSON object and rejects unknown top-level noise by
// ignoring it (the schema is additive) while refusing trailing data.
func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errBadRequest
	}
	if dec.More() {
		return errBadRequest
	}
	return nil
}

// serverError logs the internal error and emits a sanitised 500.
func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	status, code, msg := mapError(err)
	if status >= 500 {
		s.log.Error("internal error", "request_id", requestIDFrom(r.Context()),
			"path", r.URL.Path, "error", err)
	}
	writeError(w, r, status, code, msg)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/", Expires: expires,
		HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteLaxMode,
	})
}

// requestDTO is the admission response projection.
func (s *Server) requestDTO(r *http.Request, out requests.Outcome) map[string]any {
	dto := s.requestSnapshot(r, out.Request)
	dto["idempotent_replay"] = out.Idempotent
	if out.Policy.PolicyID != "" {
		dto["delivery_policy_id"] = out.Policy.PolicyID
		dto["delivery_policy_version"] = out.Policy.PolicyVersion
	}
	return dto
}

// requestSnapshot builds the user-facing request projection: state, phase, queue
// position and ETA, but never internal ids, paths or credentials.
func (s *Server) requestSnapshot(r *http.Request, req domain.Request) map[string]any {
	ctx := r.Context()
	dto := map[string]any{
		"request_id":             req.ID,
		"track_id":               req.TrackID,
		"state":                  req.State,
		"resolution_kind":        req.ResolutionKind,
		"first_request_for_user": req.FirstRequestForUser,
		"delivery_preference":    req.DeliveryPreference,
		"fallback_allowed":       req.FallbackAllowed,
		"active_delivery_mode":   nil,
		"created_at":             req.CreatedAt,
		"updated_at":             req.UpdatedAt,
	}
	if t, err := s.DB.TrackByID(ctx, req.TrackID); err == nil {
		dto["title"] = t.Title
		dto["artist"] = t.Artist
	}
	if a, err := s.DB.AssetByID(ctx, req.AssetID); err == nil {
		dto["profile_id"] = a.ProfileID
	}

	// Any live web-compatible location makes the request downloadable, whichever
	// channel the user originally asked for: a Telegram-first request that has only a
	// prepared local file must still offer the web grant (fallback path). Both storage
	// families count — a request prepared into the persistent library is just as
	// downloadable as an ephemeral one, and reporting only ephemeral here hid the
	// download button for library and remote placements. The grant endpoint
	// re-authorizes on every call, so exposing it is safe.
	webAvailable := false
	if loc, err := s.DB.HealthyLocalLocationAny(ctx, req.AssetID, domain.StorageEphemeral, s.Now()); err == nil {
		webAvailable = true
		dto["active_delivery_mode"] = domain.ModeLocalEphemeral
		dto["availability"] = map[string]any{
			"available_until": loc.AvailableUntil,
			"grant_endpoint":  "/api/platform/v1/requests/" + string(req.ID) + "/download-grant",
		}
	} else if loc, err := s.DB.HealthyLocalLocationAny(ctx, req.AssetID, domain.StorageLibrary, s.Now()); err == nil {
		webAvailable = true
		dto["active_delivery_mode"] = domain.ModeLocalLibrary
		dto["availability"] = map[string]any{
			"available_until": loc.AvailableUntil,
			"grant_endpoint":  "/api/platform/v1/requests/" + string(req.ID) + "/download-grant",
		}
	}
	if !webAvailable && s.RemoteStore != nil {
		// A Remote Web asset keeps no local bytes, so its object location is the only
		// place the grant can stream from.
		if _, err := s.DB.HealthyObjectLocation(ctx, req.AssetID); err == nil {
			webAvailable = true
			dto["active_delivery_mode"] = domain.ModeWebRemote
			// A remote object has no expiry: it lives until the operator removes it.
			dto["availability"] = map[string]any{
				"available_until": nil,
				"grant_endpoint":  "/api/platform/v1/requests/" + string(req.ID) + "/download-grant",
			}
		}
	}
	if !webAvailable && req.DestinationKind == domain.DestTelegram && req.State == domain.RequestDelivering {
		dto["active_delivery_mode"] = domain.ModeTelegramNative
	}

	// Queue position + ETA only while waiting on an acquisition job.
	if req.State == domain.RequestQueued || req.State == domain.RequestWaiting || req.State == domain.RequestProcessing {
		s.attachQueueInfo(ctx, dto, req)
	}
	return dto
}

// attachQueueInfo computes the fair position and ETA for a waiting request.
func (s *Server) attachQueueInfo(ctx context.Context, dto map[string]any, req domain.Request) {
	job, err := s.DB.JobForRequest(ctx, req.ID)
	if err != nil {
		dto["queue_position"] = nil
		return
	}
	eligible, err := s.DB.EligibleJobs(ctx, s.Now(), 1000)
	if err == nil {
		pos := queue.Position(eligible, job.ID)
		if pos > 0 {
			dto["queue_position"] = pos
			dto["jobs_ahead"] = pos - 1
		} else {
			dto["queue_position"] = nil
		}
		profileID, _ := dto["profile_id"].(domain.ProfileID)
		samples, _ := s.DB.RecentAcquisitionDurations(ctx, "fixture", profileID, 50)
		est := queue.Estimator{Now: s.Now, Workers: 1, DeliveryBuffer: 5 * time.Second}
		var target db.EligibleJob
		for _, e := range eligible {
			if e.Job.ID == job.ID {
				target = e
				break
			}
		}
		eta := est.Estimate(queue.QueueInput{Eligible: eligible, TargetJob: target,
			TargetFound: pos > 0, Stats: queue.Summarize(samples)})
		dto["eta"] = eta
	}
	switch job.State {
	case domain.JobWaitingRateLimit:
		dto["waiting_reason"] = "provider_cooldown"
		if !job.NextAttemptAt.IsZero() && job.NextAttemptAt.Unix() > 0 {
			dto["next_eligible_at"] = job.NextAttemptAt
		}
	case domain.JobRetryWait:
		dto["waiting_reason"] = "retry_wait"
		if !job.NextAttemptAt.IsZero() && job.NextAttemptAt.Unix() > 0 {
			dto["next_eligible_at"] = job.NextAttemptAt
		}
	case domain.JobPaused:
		dto["waiting_reason"] = "paused"
	default:
		dto["waiting_reason"] = "queue"
	}
}

// publishRequestEvent appends a request event and fans it out to SSE subscribers.
func (s *Server) publishRequestEvent(r *http.Request, req domain.Request) {
	ctx := r.Context()
	var ev domain.Event
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		ev = domain.Event{
			EventType: "request_created", EntityKind: "request", EntityID: string(req.ID),
			ActorUserID: req.UserID, AudienceScope: "user:" + string(req.UserID),
			PayloadJSON: `{"request_id":"` + string(req.ID) + `","state":"` + string(req.State) + `"}`,
			CreatedAt:   s.Now(),
		}
		return s.Events.Append(ctx, tx, ev)
	})
	if err == nil && s.Hub != nil {
		s.Hub.Publish(ev)
	}
}

// -- SSE ---------------------------------------------------------------------

// handleSSE streams the caller's own events with durable replay.
func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, r, http.StatusInternalServerError, "internal_error", humanMessage("internal_error"))
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	audience := "user:" + p.UserID
	cursor := parseCursor(r)
	// Replay from the durable ledger first.
	for {
		batch, err := s.Events.Since(r.Context(), audience, cursor, 200)
		if err != nil {
			return
		}
		if len(batch) == 0 {
			break
		}
		for _, ev := range batch {
			if err := writeSSE(w, ev); err != nil {
				return
			}
			cursor = ev.ID
		}
		flusher.Flush()
		if len(batch) < 200 {
			break
		}
	}

	_, ch, cancel := s.Hub.Subscribe(audience)
	defer cancel()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	// If the cursor falls behind the retention window the client must resync.
	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.ID <= cursor {
				continue
			}
			if err := writeSSE(w, ev); err != nil {
				return
			}
			cursor = ev.ID
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func parseCursor(r *http.Request) int64 {
	if v := r.URL.Query().Get("cursor"); v != "" {
		var n int64
		for _, c := range v {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + int64(c-'0')
		}
		return n
	}
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		var n int64
		for _, c := range v {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + int64(c-'0')
		}
		return n
	}
	return 0
}

func writeSSE(w io.Writer, ev domain.Event) error {
	payload := ev.PayloadJSON
	if payload == "" {
		payload = "{}"
	}
	_, err := io.WriteString(w, "id: "+itoa(ev.ID)+"\nevent: "+ev.EventType+"\ndata: "+payload+"\n\n")
	return err
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// catalogServiceCheck keeps the catalog import used if handlers change.
var _ = catalog.ErrUnmapped
var _ = delivery.ErrGrantExpired
var _ = errors.Is
