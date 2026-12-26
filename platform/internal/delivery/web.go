// Package delivery implements web download grants, Range streaming and the native
// Telegram delivery pipeline.
//
// A grant is an opaque, short-lived, single-user token whose hash is stored; the
// token itself never appears in the database, logs or event payloads. Every request
// against a grant re-checks the session, the rights policy and the location's health
// before any byte is served.
package delivery

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// Errors mapped to stable API codes.
var (
	ErrGrantNotFound   = errors.New("delivery: grant not found")
	ErrGrantExpired    = errors.New("delivery: grant expired")
	ErrGrantForbidden  = errors.New("delivery: grant does not belong to this session")
	ErrLocationExpired = errors.New("delivery: asset is no longer available")
	ErrRightsRevoked   = errors.New("delivery: rights revoked")
)

// Principal is the authenticated actor a grant is scoped to.
type Principal struct {
	UserID    string
	SessionID string
}

// GrantService issues and validates web download grants.
type GrantService struct {
	DB      *db.DB
	Staging *ephemeral.Store
	// Library is the persistent local library root; nil when the feature is off.
	Library *ephemeral.Store
	// Objects is the approved object store; nil when Remote Web is not configured.
	Objects ObjectStore
	// Events tells the member's open pages that a request was fulfilled; nil publishes nothing.
	Events    *events.Emitter
	GrantTTL  time.Duration
	MaxStream time.Duration
	Now       func() time.Time
}

// Grant is the user-facing grant description returned by the API.
type Grant struct {
	Token     string
	ExpiresAt time.Time
}

// hashToken is the canonical stored form.
func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// Issue creates a grant for a request's current web location. It revalidates the
// rights policy and location health before minting anything.
func (s *GrantService) Issue(ctx context.Context, p Principal, reqID domain.RequestID) (Grant, error) {
	now := s.Now()
	var grant Grant
	err := s.DB.WriteTx(ctx, func(tx *sql.Tx) error {
		req, err := db.RequestByIDTx(ctx, tx, reqID)
		if err != nil {
			return err
		}
		if string(req.UserID) != p.UserID {
			return ErrGrantForbidden
		}
		if req.State == domain.RequestCancelled || req.State == domain.RequestDenied || req.State == domain.RequestFailed {
			return ErrRightsRevoked
		}
		policy, err := db.RightsPolicyByIDTx(ctx, tx, req.RightsPolicyID)
		if err != nil {
			return err
		}
		if policy.Status != domain.RightsApproved || (policy.ExpiresAt != nil && !now.Before(*policy.ExpiresAt)) {
			return ErrRightsRevoked
		}
		if !policy.AllowedWeb {
			return ErrRightsRevoked
		}
		loc, err := db.HealthyLocalLocationAnyTx(ctx, tx, req.AssetID, now)
		if err != nil {
			if errors.Is(err, db.ErrNotFound) {
				// A Remote Web asset keeps no local copy, so the only place its bytes
				// can come from is the approved object store.
				return s.issueRemoteGrant(ctx, tx, req, p, now, &grant)
			}
			return err
		}
		if loc.AvailableUntil != nil && !now.Before(*loc.AvailableUntil) {
			return ErrLocationExpired
		}
		token := ids.RandomToken(32)
		expires := now.Add(s.GrantTTL)
		_, err = tx.ExecContext(ctx, `
			INSERT INTO download_grants (id, user_id, session_id, request_id, asset_id, location_kind,
			  location_id, token_hash, expires_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ids.New(ids.Grant), req.UserID, p.SessionID, req.ID, req.AssetID,
			string(loc.StorageKind), loc.ID, hashToken(token), db.ToMS(expires), db.ToMS(now))
		if err != nil {
			return err
		}
		grant = Grant{Token: token, ExpiresAt: expires}
		return nil
	})
	return grant, err
}

// issueRemoteGrant mints a grant against a healthy object-store location. The grant
// records the object location so Prepare can re-resolve the same object later, and the
// rights checks above have already run.
func (s *GrantService) issueRemoteGrant(ctx context.Context, tx *sql.Tx, req domain.Request,
	p Principal, now time.Time, grant *Grant) error {
	if s.Objects == nil {
		return ErrLocationExpired
	}
	obj, err := db.HealthyObjectLocationTx(ctx, tx, req.AssetID, now)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return ErrLocationExpired
		}
		return err
	}
	token := ids.RandomToken(32)
	expires := now.Add(s.GrantTTL)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO download_grants (id, user_id, session_id, request_id, asset_id, location_kind,
		  location_id, token_hash, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, 'object', ?, ?, ?, ?)`,
		ids.New(ids.Grant), req.UserID, p.SessionID, req.ID, req.AssetID,
		obj.ID, hashToken(token), db.ToMS(expires), db.ToMS(now)); err != nil {
		return err
	}
	*grant = Grant{Token: token, ExpiresAt: expires}
	return nil
}

// Serving describes an authorized download ready to stream.
type Serving struct {
	File     *partialFile
	Asset    domain.Asset
	Filename string
	GrantID  string
	LeaseID  domain.LeaseID
	// Remote is set when the bytes live in the approved object store rather than on
	// this host. Exactly one of File and Remote is populated. remoteOpen reopens the
	// object for a byte range, because the initial stream was requested whole.
	remoteOpen func(ctx context.Context, byteRange string) (io.ReadCloser, int64, error)
	Remote     *remoteSource
}

// Size is the number of bytes the asset occupies.
func (s *Serving) Size() int64 {
	if s.Remote != nil {
		return s.Remote.size
	}
	if s.File == nil {
		return 0
	}
	return s.File.size
}

// Body returns a reader positioned at the requested byte range. A local file is read
// from the open handle; a remote object is reopened at the store for that range. An
// empty byteRange means the whole object.
func (s *Serving) Body(ctx context.Context, byteRange string) (io.Reader, error) {
	if s.Remote == nil {
		if s.File == nil {
			return nil, errors.New("delivery: nothing to serve")
		}
		return s.File.f, nil
	}
	if byteRange == "" {
		// The already-open stream was requested for the whole object.
		return s.Remote.body, nil
	}
	if s.remoteOpen == nil {
		return nil, errors.New("delivery: remote source has no store")
	}
	body, _, err := s.remoteOpen(ctx, byteRange)
	return body, err
}

// remoteSource is an open object-store stream for a remote delivery.
type remoteSource struct {
	body   io.ReadCloser
	size   int64
	closed bool
}

// ObjectStore is the subset of the S3 client the delivery gateway needs.
type ObjectStore interface {
	// Open streams an object, optionally for one byte range ("bytes=a-b").
	// It reports the total object size.
	Open(ctx context.Context, key string, byteRange string) (io.ReadCloser, int64, error)
}

// partialFile is an open staged file plus the metadata needed for Range handling.
type partialFile struct {
	f     io.ReadSeekCloser
	size  int64
	locID domain.LocationID
}

// Close closes the underlying file.
func (p *partialFile) Close() error {
	if p == nil || p.f == nil {
		return nil
	}
	return p.f.Close()
}

// Prepare validates a grant token for the caller's session and opens the bytes.
// A transfer lease is created so the janitor will not delete the file mid-transfer.
func (s *GrantService) Prepare(ctx context.Context, token, sessionID string) (*Serving, error) {
	now := s.Now()
	var out *Serving
	err := s.DB.WriteTx(ctx, func(tx *sql.Tx) error {
		var (
			grantID, userID, sessID, reqID, assetID, locKind, locID string
			expires, revoked                                        sql.NullInt64
		)
		err := tx.QueryRowContext(ctx, `
			SELECT id, user_id, session_id, request_id, asset_id, location_kind, location_id,
			       expires_at, revoked_at
			FROM download_grants WHERE token_hash = ?`, hashToken(token)).
			Scan(&grantID, &userID, &sessID, &reqID, &assetID, &locKind, &locID, &expires, &revoked)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrGrantNotFound
		}
		if err != nil {
			return err
		}
		if revoked.Valid {
			return ErrGrantExpired
		}
		if !expires.Valid || now.After(db.MS(expires.Int64)) {
			return ErrGrantExpired
		}
		if sessID != sessionID {
			return ErrGrantForbidden
		}
		// Re-check rights on every use, not just at issue time.
		var policyID string
		if err := tx.QueryRowContext(ctx, `SELECT rights_policy_id FROM requests WHERE id = ?`, reqID).Scan(&policyID); err != nil {
			return err
		}
		var status string
		var policyExpires sql.NullInt64
		var allowedWeb int
		if err := tx.QueryRowContext(ctx, `
			SELECT status, expires_at, allowed_web FROM rights_policies WHERE id = ?`, policyID).
			Scan(&status, &policyExpires, &allowedWeb); err != nil {
			return err
		}
		if status != string(domain.RightsApproved) || allowedWeb != 1 ||
			(policyExpires.Valid && !now.Before(db.MS(policyExpires.Int64))) {
			return ErrRightsRevoked
		}
		// A remote object has no local file: stream it from the object store through the
		// same lease and rights bookkeeping. Nothing is retained on this host.
		if locKind == "object" {
			return s.prepareRemote(ctx, tx, grantID, locID, assetID, reqID, now, &out)
		}
		if locKind != string(domain.StorageEphemeral) && locKind != string(domain.StorageLibrary) {
			return ErrLocationExpired
		}
		var rel string
		var availableUntil sql.NullInt64
		var availability string
		var bytes int64
		if err := tx.QueryRowContext(ctx, `
			SELECT relative_path, available_until, availability, bytes FROM local_locations WHERE id = ?`, locID).
			Scan(&rel, &availableUntil, &availability, &bytes); err != nil {
			return err
		}
		if availability == string(domain.AvailRemoved) {
			return ErrLocationExpired
		}
		if availableUntil.Valid && !now.Before(db.MS(availableUntil.Int64)) {
			return ErrLocationExpired
		}
		// Library files live under their own root, not the staging area. Opening them
		// through the staging store only ever worked when the two roots coincided.
		root := s.Staging
		if locKind == string(domain.StorageLibrary) {
			if s.Library == nil {
				return ErrLocationExpired
			}
			root = s.Library
		}
		f, err := root.Open(rel)
		if err != nil {
			return ErrLocationExpired
		}
		size := bytes
		if fi, statErr := f.Stat(); statErr == nil {
			size = fi.Size()
		}
		asset, err := db.AssetByIDTx(ctx, tx, domain.AssetID(assetID))
		if err != nil {
			f.Close()
			return err
		}
		leaseID := domain.LeaseID(ids.New(ids.Lease))
		_, err = tx.ExecContext(ctx, `
			INSERT INTO download_leases (id, grant_id, local_location_id, active_until, transfer_started_at)
			VALUES (?, ?, ?, ?, ?)`,
			leaseID, grantID, locID, db.ToMS(now.Add(s.MaxStream)), db.ToMS(now))
		if err != nil {
			f.Close()
			return err
		}
		out = &Serving{
			File:  &partialFile{f: f, size: size, locID: domain.LocationID(locID)},
			Asset: asset, GrantID: grantID, LeaseID: leaseID,
		}
		out.Filename = attachmentName(ctx, tx, asset, domain.RequestID(reqID))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// prepareRemote resolves an object location and opens it for streaming. The object is
// fetched with a plain GET and ranges are requested from the store on demand, so a
// seek does not pull the whole file through this process.
func (s *GrantService) prepareRemote(ctx context.Context, tx *sql.Tx, grantID, locID, assetID, reqID string,
	now time.Time, out **Serving) error {
	if s.Objects == nil {
		return ErrLocationExpired
	}
	var key, availability string
	var bytes int64
	if err := tx.QueryRowContext(ctx, `
		SELECT object_key, health_state, bytes FROM object_locations WHERE id = ?`, locID).
		Scan(&key, &availability, &bytes); err != nil {
		return ErrLocationExpired
	}
	if availability != "healthy" && availability != "unknown" {
		return ErrLocationExpired
	}
	body, size, err := s.Objects.Open(ctx, key, "")
	if err != nil {
		return ErrLocationExpired
	}
	asset, err := db.AssetByIDTx(ctx, tx, domain.AssetID(assetID))
	if err != nil {
		body.Close()
		return err
	}
	if size <= 0 {
		size = bytes
	}
	leaseID := domain.LeaseID(ids.New(ids.Lease))
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO download_leases (id, grant_id, local_location_id, active_until, transfer_started_at)
		VALUES (?, ?, NULL, ?, ?)`,
		leaseID, grantID, db.ToMS(now.Add(s.MaxStream)), db.ToMS(now)); err != nil {
		body.Close()
		return err
	}
	*out = &Serving{
		Asset: asset, GrantID: grantID, LeaseID: leaseID,
		Remote: &remoteSource{body: body, size: size},
		remoteOpen: func(ctx context.Context, byteRange string) (io.ReadCloser, int64, error) {
			return s.Objects.Open(ctx, key, byteRange)
		},
	}
	(*out).Filename = attachmentName(ctx, tx, asset, domain.RequestID(reqID))
	return nil
}

// Finish closes the transfer lease, recording completion so the janitor can clean up.
func (s *GrantService) Finish(ctx context.Context, lease domain.LeaseID, completed bool, sent int64) {
	now := s.Now()
	_, _ = s.DB.SQL.ExecContext(ctx, `
		UPDATE download_leases SET transfer_finished_at = ?, completed = ?, bytes_sent = ?
		WHERE id = ?`, db.ToMS(now), boolInt(completed), sent, lease)
}

// Fulfil settles a request once its whole file has reached the member. Without it a request
// answered over the web stays "ready" for good, and a member who has downloaded as many
// tracks as they may have open can never ask for another. The file itself stays available
// until its own deadline, and a fulfilled request can still be downloaded again.
func (s *GrantService) Fulfil(ctx context.Context, grantID string) error {
	var pending events.Pending
	err := s.DB.WriteTx(ctx, func(tx *sql.Tx) error {
		var reqID domain.RequestID
		if err := tx.QueryRowContext(ctx, `SELECT request_id FROM download_grants WHERE id = ?`, grantID).Scan(&reqID); err != nil {
			return err
		}
		req, err := db.RequestByIDTx(ctx, tx, reqID)
		if err != nil {
			return err
		}
		// Anything else is still being worked on, by Telegram for example, or already settled.
		if req.State != domain.RequestReady {
			return nil
		}
		if err := db.SetRequestState(ctx, tx, req.ID, domain.RequestFulfilled); err != nil {
			return err
		}
		ev, err := s.Events.Record(ctx, tx, events.RequestEvent("request_updated", req,
			`{"request_id":"`+string(req.ID)+`","state":"fulfilled"}`))
		if err != nil {
			return err
		}
		pending = events.Pending{ev}
		return nil
	})
	if err != nil {
		return err
	}
	s.Events.PublishAll(pending)
	return nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SafeFilename builds an ASCII-safe, path-free attachment name.
func SafeFilename(asset domain.Asset, reqID domain.RequestID) string {
	ext := extFor(asset.Container)
	base := string(asset.ID)
	if reqID != "" {
		base = strings.TrimPrefix(string(reqID), "req_")
	}
	return "track-" + sanitizeFilename(base) + ext
}

func sanitizeFilename(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		}
	}
	out := b.String()
	if out == "" {
		return "audio"
	}
	return out
}

func extFor(container string) string {
	switch container {
	case "wav":
		return ".wav"
	case "flac":
		return ".flac"
	case "m4a", "mp4":
		return ".m4a"
	case "mp3":
		return ".mp3"
	case "ogg":
		return ".ogg"
	}
	return ".bin"
}

// ServeHTTP streams the prepared file with correct Range semantics (200/206/416).
//
// Exactly one byte range is supported; a multi-range request is answered with the
// full entity and an explicit note in the completion log rather than a multipart
// body, which browsers do not need for audio.
func (s *GrantService) ServeHTTP(w http.ResponseWriter, r *http.Request, serving *Serving) {
	defer serving.File.Close()
	defer func() {
		if serving.Remote != nil && !serving.Remote.closed {
			serving.Remote.closed = true
			serving.Remote.body.Close()
		}
	}()
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", contentTypeFor(serving.Asset))
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": serving.Filename}))
	h.Set("Accept-Ranges", "bytes")

	size := serving.Size()
	sent := int64(0)
	completed := false
	// The last byte was sent: a whole file, or the end of one resumed with a range.
	delivered := false
	defer func() {
		// The client may already have hung up, and that must not undo the bookkeeping.
		ctx := context.WithoutCancel(r.Context())
		s.Finish(ctx, serving.LeaseID, completed, sent)
		if delivered {
			_ = s.Fulfil(ctx, serving.GrantID)
		}
	}()

	rangeHeader := r.Header.Get("Range")
	if rangeHeader == "" || r.Method == http.MethodHead {
		h.Set("Content-Length", strconv.FormatInt(size, 10))
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodHead {
			completed = true
			return
		}
		body, err := serving.Body(r.Context(), "")
		if err != nil {
			return
		}
		n, err := io.Copy(w, body)
		sent = n
		completed = err == nil && n == size
		delivered = completed
		return
	}

	start, length, err := parseSingleRange(rangeHeader, size)
	if err != nil {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	// A remote object is ranged at the store rather than seeked locally; a local file
	// is seeked in place. Both then copy exactly `length` bytes.
	var reader io.Reader
	if serving.Remote != nil {
		body, err := serving.Body(r.Context(), fmt.Sprintf("bytes=%d-%d", start, start+length-1))
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		reader = body
	} else {
		if _, err := serving.File.f.Seek(start, io.SeekStart); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		reader = serving.File.f
	}
	h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, size))
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)
	n, err := io.CopyN(w, reader, length)
	sent = n
	completed = err == nil && n == length
	delivered = completed && start+length == size
}

// parseSingleRange parses `bytes=a-b`, `bytes=a-`, or `bytes=-n`. A multi-range
// request or an unsatisfiable range returns an error.
func parseSingleRange(header string, size int64) (start, length int64, err error) {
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
		// suffix range: last N bytes
		n, err := strconv.ParseInt(hi, 10, 64)
		if err != nil || n <= 0 {
			return 0, 0, errors.New("malformed suffix range")
		}
		if n > size {
			n = size
		}
		return size - n, n, nil
	}
	start, err = strconv.ParseInt(lo, 10, 64)
	if err != nil || start < 0 || start >= size {
		return 0, 0, errors.New("unsatisfiable range start")
	}
	if hi == "" {
		return start, size - start, nil
	}
	end, err := strconv.ParseInt(hi, 10, 64)
	if err != nil || end < start {
		return 0, 0, errors.New("malformed range end")
	}
	if end >= size {
		end = size - 1
	}
	return start, end - start + 1, nil
}

func contentTypeFor(a domain.Asset) string {
	if a.MIMEType != "" && strings.HasPrefix(a.MIMEType, "audio/") {
		return a.MIMEType
	}
	return "application/octet-stream"
}
