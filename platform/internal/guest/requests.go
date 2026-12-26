package guest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// GrantTTL bounds one download permission. It is short by design: a grant is minted
// immediately before a transfer and never reused, so a leaked URL has a tiny window.
const GrantTTL = 120 * time.Second

// TransferTTL bounds one live HTTP transfer. A file is not deleted while a transfer is
// open, and a transfer that never lands is reclaimed after this window.
const TransferTTL = 10 * time.Minute

// Request is one visitor's claim on a track/profile pair.
type Request struct {
	ID         string
	SessionID  string
	TrackID    domain.TrackID
	ProfileID  domain.ProfileID
	AssetID    domain.AssetID
	JobID      domain.JobID
	State      domain.GuestRequestState
	Generation int64
	StorageKey string
	Bytes      int64
	SHA256     string
	FileName   string
	MIMEType   string
	ErrorCode  string
	ReadyAt    *time.Time
	ReadyUntil *time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
	FinishedAt *time.Time
	// QueueAhead/ETA are filled by the API layer from the shared scheduler.
	QueueAhead int
	ETASeconds int64
	ETAKnown   bool
}

// storageKeyFor builds the guest staging path for one delivery attempt. It embeds the
// request id and a per-attempt token so a later preparation of the same track can never
// be deleted by an earlier attempt's cleanup.
func storageKeyFor(requestID string, now time.Time) string {
	return path.Join("guest", requestID, fmt.Sprintf("f%d-%s.bin", now.UnixNano(), newToken()[:12]))
}

// Admit creates a guest request, or returns the existing one for the same idempotency
// key with the same body. The caller has already checked eligibility and budgets.
func (s *Store) Admit(ctx context.Context, in AdmitInput) (Request, error) {
	now := s.now()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	tx, err := s.guestDB.BeginTx(ctx, nil)
	if err != nil {
		return Request{}, err
	}
	defer tx.Rollback()

	// Idempotency first: the same key with the same body is a retry, not a new request.
	if in.IdempotencyHash != "" {
		var bodyHash, requestID string
		err := tx.QueryRowContext(ctx, `
			SELECT body_hash, request_id FROM guest_idempotency
			WHERE session_id = ? AND key_hash = ?`, in.SessionID, in.IdempotencyHash).
			Scan(&bodyHash, &requestID)
		switch {
		case err == nil:
			if bodyHash != in.BodyHash {
				return Request{}, ErrIdempotent
			}
			req, rerr := requestByIDTx(ctx, tx, requestID)
			if rerr != nil {
				return Request{}, rerr
			}
			return req, tx.Commit()
		case errors.Is(err, sql.ErrNoRows):
			// Fall through to admission.
		default:
			return Request{}, err
		}
	}

	// Reuse an active request for the same track+profile in this session, so a second
	// tab or a repeated search cannot start a duplicate job.
	var existingID string
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM guest_requests
		WHERE session_id = ? AND track_id = ? AND profile_id = ? AND state = 'queued'
		ORDER BY created_at DESC LIMIT 1`, in.SessionID, in.TrackID, in.ProfileID).Scan(&existingID)
	if err == nil {
		req, rerr := requestByIDTx(ctx, tx, existingID)
		if rerr != nil {
			return Request{}, rerr
		}
		if in.IdempotencyHash != "" {
			if err := storeIdempotency(ctx, tx, in.SessionID, in.IdempotencyHash, in.BodyHash, req.ID, now); err != nil {
				return Request{}, err
			}
		}
		return req, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Request{}, err
	}

	id := "gst_" + newToken()[:26]
	storageKey := storageKeyFor(id, now)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO guest_requests (id, session_id, track_id, profile_id, asset_id, job_id, sponsor,
		  state, generation, storage_key, created_at, updated_at)
		VALUES (?, ?, ?, ?, '', '', 'guest', 'queued', ?, ?, ?, ?)`,
		id, in.SessionID, string(in.TrackID), string(in.ProfileID), in.Generation, storageKey,
		msOf(now), msOf(now)); err != nil {
		return Request{}, err
	}
	req, err := requestByIDTx(ctx, tx, id)
	if err != nil {
		return Request{}, err
	}
	if in.IdempotencyHash != "" {
		if err := storeIdempotency(ctx, tx, in.SessionID, in.IdempotencyHash, in.BodyHash, id, now); err != nil {
			return Request{}, err
		}
	}
	return req, tx.Commit()
}

// AdmitInput is the validated form of one guest request.
type AdmitInput struct {
	SessionID       string
	Generation      int64
	TrackID         domain.TrackID
	ProfileID       domain.ProfileID
	IdempotencyHash string
	BodyHash        string
}

func storeIdempotency(ctx context.Context, tx *sql.Tx, sessionID, keyHash, bodyHash, requestID string, now time.Time) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO guest_idempotency (session_id, key_hash, body_hash, request_id, expires_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(session_id, key_hash) DO UPDATE SET
		  body_hash = excluded.body_hash, request_id = excluded.request_id, expires_at = excluded.expires_at`,
		sessionID, keyHash, bodyHash, requestID, msOf(now.Add(24*time.Hour)))
	return err
}

// AttachJob records which shared acquisition job backs a guest request.
func (s *Store) AttachJob(ctx context.Context, requestID string, assetID domain.AssetID, jobID domain.JobID) error {
	_, err := s.guestDB.ExecContext(ctx, `
		UPDATE guest_requests SET asset_id = ?, job_id = ?, updated_at = ?
		WHERE id = ?`, string(assetID), string(jobID), msOf(s.now()), requestID)
	return err
}

// Get loads one request, enforcing ownership. A request belonging to another session is
// reported as ErrNotFound so an id guess cannot confirm that it exists.
func (s *Store) Get(ctx context.Context, sessionID, requestID string) (Request, error) {
	req, err := requestByID(ctx, s.guestDB, requestID)
	if err != nil {
		return Request{}, err
	}
	if req.SessionID != sessionID {
		return Request{}, ErrNotFound
	}
	return req, nil
}

// List returns the session's requests that are still active or recently finished, so a
// page refresh restores the queue and a repeated call is safe.
func (s *Store) List(ctx context.Context, sessionID string) ([]Request, error) {
	cutoff := msOf(s.now().Add(-10 * time.Minute))
	rows, err := s.guestDB.QueryContext(ctx, `
		SELECT `+requestCols+` FROM guest_requests
		WHERE session_id = ? AND (state IN ('queued','ready') OR (finished_at IS NOT NULL AND finished_at > ?))
		ORDER BY created_at DESC LIMIT 20`, sessionID, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		req, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, req)
	}
	return out, rows.Err()
}

// CountActive reports how many requests the session has in flight.
func (s *Store) CountActive(ctx context.Context, sessionID string) (int, error) {
	var n int
	err := s.guestDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM guest_requests WHERE session_id = ? AND state IN ('queued','ready')`,
		sessionID).Scan(&n)
	return n, err
}

// CountCreatedSince counts every request this session created since an instant. It is
// the daily quota: it counts attempts, not successes, so a failed preparation still
// spends the visitor's budget.
func (s *Store) CountCreatedSince(ctx context.Context, sessionID string, since time.Time) (int, error) {
	var n int
	err := s.guestDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM guest_requests WHERE session_id = ? AND created_at >= ?`,
		sessionID, msOf(since)).Scan(&n)
	return n, err
}

// Cancel cancels one owned request. Repeating it is safe and reports the same state.
func (s *Store) Cancel(ctx context.Context, sessionID, requestID string) (Request, error) {
	now := s.now()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	req, err := s.Get(ctx, sessionID, requestID)
	if err != nil {
		return Request{}, err
	}
	if req.State == domain.GuestCanceled || req.State == domain.GuestExpired {
		return req, nil
	}
	if _, err := s.guestDB.ExecContext(ctx, `
		UPDATE guest_requests SET state = 'cancelled', updated_at = ?, finished_at = ?
		WHERE id = ?`, msOf(now), msOf(now), req.ID); err != nil {
		return Request{}, err
	}
	_, _ = s.guestDB.ExecContext(ctx,
		`UPDATE guest_grants SET revoked_at = ? WHERE request_id = ? AND revoked_at IS NULL`,
		msOf(now), req.ID)
	req.State = domain.GuestCanceled
	req.FinishedAt = &now
	return req, nil
}

// MarkReady records that the request's file exists at `storageKey`. `readyUntil` is the
// deadline after which the bytes are removed; a status poll never extends it.
func (s *Store) MarkReady(ctx context.Context, requestID string, in ReadyFile, readyUntil time.Time) error {
	now := s.now()
	_, err := s.guestDB.ExecContext(ctx, `
		UPDATE guest_requests SET state = 'ready', storage_key = ?, file_bytes = ?, file_sha256 = ?,
		  file_name = ?, mime_type = ?, ready_at = ?, ready_until = ?, updated_at = ?, error_code = ''
		WHERE id = ? AND state = 'queued'`,
		in.StorageKey, in.Bytes, in.SHA256, in.FileName, in.MIME, msOf(now), msOf(readyUntil), msOf(now), requestID)
	return err
}

// ReadyFile is the verified payload a guest request points at.
type ReadyFile struct {
	StorageKey string
	Bytes      int64
	SHA256     string
	FileName   string
	MIME       string
}

// MarkFailed records a terminal failure with a stable code.
func (s *Store) MarkFailed(ctx context.Context, requestID, code string) error {
	now := s.now()
	_, err := s.guestDB.ExecContext(ctx, `
		UPDATE guest_requests SET state = 'failed', error_code = ?, updated_at = ?, finished_at = ?
		WHERE id = ? AND state = 'queued'`, code, msOf(now), msOf(now), requestID)
	return err
}

// Expire marks a ready request whose deadline passed.
func (s *Store) Expire(ctx context.Context, requestID string) error {
	now := s.now()
	_, err := s.guestDB.ExecContext(ctx, `
		UPDATE guest_requests SET state = 'expired', updated_at = ?, finished_at = ?
		WHERE id = ? AND state = 'ready'`, msOf(now), msOf(now), requestID)
	return err
}

// ExpireOverdue marks every ready request past its deadline. Called by the janitor and
// at the start of a status read so expiry is visible without a background tick.
func (s *Store) ExpireOverdue(ctx context.Context) ([]string, error) {
	now := s.now()
	rows, err := s.guestDB.QueryContext(ctx,
		`SELECT id FROM guest_requests WHERE state = 'ready' AND ready_until IS NOT NULL AND ready_until <= ?`,
		msOf(now))
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if err := s.Expire(ctx, id); err != nil {
			return ids, err
		}
	}
	return ids, nil
}

// FailEndedJobs ends every queued request whose shared job is over. The worker and the
// operator end jobs in the platform database and never write here, so this is where a
// visitor's request learns about it. A finished job counts too: publishing marks its
// requests ready first, so one still queued joined too late to get a file.
func (s *Store) FailEndedJobs(ctx context.Context) error {
	queued, err := s.QueuedRequests(ctx, 200)
	if err != nil {
		return err
	}
	for _, req := range queued {
		if req.JobID == "" {
			continue
		}
		var state, code string
		err := s.main.SQL().QueryRowContext(ctx,
			`SELECT state, last_error_code FROM acquisition_jobs WHERE id = ?`, string(req.JobID)).Scan(&state, &code)
		if errors.Is(err, sql.ErrNoRows) {
			state = string(domain.JobFailed)
		} else if err != nil {
			return err
		}
		switch domain.JobState(state) {
		case domain.JobFailed, domain.JobCancelled, domain.JobReady:
			if err := s.MarkFailed(ctx, req.ID, code); err != nil {
				return err
			}
		}
	}
	return nil
}

// -- grants ----------------------------------------------------------------

// Grant is a minted download permission.
type Grant struct {
	Token     string
	RequestID string
	ExpiresAt time.Time
}

// IssueGrant mints a grant for a ready, owned request. It re-checks ownership and the
// ready deadline here rather than trusting the caller: the grant endpoint is the last
// server-side gate before bytes.
func (s *Store) IssueGrant(ctx context.Context, sessionID, requestID string) (Grant, error) {
	now := s.now()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	req, err := s.Get(ctx, sessionID, requestID)
	if err != nil {
		return Grant{}, err
	}
	switch req.State {
	case domain.GuestReady:
	case domain.GuestExpired:
		return Grant{}, ErrExpired
	case domain.GuestFailed, domain.GuestCanceled:
		return Grant{}, ErrNotReady
	default:
		return Grant{}, ErrNotReady
	}
	if req.ReadyUntil != nil && !now.Before(*req.ReadyUntil) {
		_ = s.Expire(ctx, req.ID)
		return Grant{}, ErrExpired
	}
	token := newToken()
	expires := now.Add(GrantTTL)
	if req.ReadyUntil != nil && req.ReadyUntil.Before(expires) {
		expires = *req.ReadyUntil
	}
	// The grant inherits the request's generation, so closing and reopening guest mode
	// invalidates grants minted under the previous policy even if their TTL has not run.
	_, err = s.guestDB.ExecContext(ctx, `
		INSERT INTO guest_grants (id, token_hash, session_id, request_id, generation, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"gdl_"+token[:24], hashToken(token), sessionID, req.ID, req.Generation, msOf(expires), msOf(now))
	if err != nil {
		return Grant{}, err
	}
	return Grant{Token: token, RequestID: req.ID, ExpiresAt: expires}, nil
}

// PrepareGrant validates a grant token for streaming and opens a transfer row. It
// returns the request plus the transfer id so the caller can record completion.
func (s *Store) PrepareGrant(ctx context.Context, token string, metadataRange string) (Request, domain.LeaseID, error) {
	now := s.now()
	// The link carries no cookie, so the session gate never saw this request.
	settings, err := s.main.AccessSettings(ctx)
	if err != nil {
		return Request{}, "", err
	}
	if settings.LoginRequired {
		return Request{}, "", ErrDisabled
	}
	current, err := s.main.GuestGeneration(ctx)
	if err != nil {
		return Request{}, "", err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	var (
		grantID, sessionID, requestID string
		expiresMS, generation         int64
		revoked                       sql.NullInt64
	)
	err = s.guestDB.QueryRowContext(ctx, `
		SELECT id, session_id, request_id, expires_at, generation, revoked_at
		FROM guest_grants WHERE token_hash = ?`, hashToken(token)).
		Scan(&grantID, &sessionID, &requestID, &expiresMS, &generation, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, "", ErrNotFound
	}
	if err != nil {
		return Request{}, "", err
	}
	if revoked.Valid || generation != current || !now.Before(timeOfMS(expiresMS)) {
		return Request{}, "", ErrExpired
	}
	req, err := requestByID(ctx, s.guestDB, requestID)
	if err != nil {
		return Request{}, "", err
	}
	if req.State != domain.GuestReady {
		return Request{}, "", ErrExpired
	}
	if req.ReadyUntil != nil && !now.Before(*req.ReadyUntil) {
		return Request{}, "", ErrExpired
	}
	leaseID := domain.LeaseID("gtr_" + newToken()[:24])
	if _, err := s.guestDB.ExecContext(ctx, `
		INSERT INTO guest_transfers (id, grant_id, request_id, started_at, expires_at)
		VALUES (?, ?, ?, ?, ?)`, string(leaseID), grantID, requestID, msOf(now), msOf(now.Add(TransferTTL))); err != nil {
		return Request{}, "", err
	}
	if metadataRange == "" {
		if _, err := s.guestDB.ExecContext(ctx,
			`UPDATE guest_grants SET opened_at = COALESCE(opened_at, ?) WHERE id = ?`, msOf(now), grantID); err != nil {
			return Request{}, "", err
		}
	}
	return req, leaseID, nil
}

// RecordRange records that `[start, end)` of the file was sent on a transfer, merging
// overlapping ranges so a repeated 206 never inflates coverage. It returns whether the
// sent ranges now provably cover the whole file.
func (s *Store) RecordRange(ctx context.Context, leaseID domain.LeaseID, start, end int64) (complete bool, err error) {
	if end <= start {
		return false, nil
	}
	// Coverage accumulates across *transfers*, not within one: a browser that resumes
	// with a fresh grant after a dropped connection has still delivered those bytes. The
	// key is therefore the request, and each transfer's ranges are re-attributed to it.
	var requestID string
	if err := s.guestDB.QueryRowContext(ctx,
		`SELECT request_id FROM guest_transfers WHERE id = ?`, string(leaseID)).Scan(&requestID); err != nil {
		return false, err
	}
	_, err = s.guestDB.ExecContext(ctx, `
		INSERT INTO guest_transfer_ranges (transfer_id, start_byte, end_byte) VALUES (?, ?, ?)
		ON CONFLICT(transfer_id, start_byte) DO UPDATE SET end_byte = MAX(end_byte, excluded.end_byte)`,
		requestID, start, end-1)
	if err != nil {
		return false, err
	}
	var size int64
	if err := s.guestDB.QueryRowContext(ctx,
		`SELECT file_bytes FROM guest_requests WHERE id = ?`, requestID).Scan(&size); err != nil {
		return false, err
	}
	if size <= 0 {
		return false, nil
	}
	// Coverage: walk the merged ranges in order and check they reach `size` with no gap.
	rows, err := s.guestDB.QueryContext(ctx, `
		SELECT start_byte, end_byte FROM guest_transfer_ranges
		WHERE transfer_id = ? ORDER BY start_byte`, requestID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var reach int64 = -1
	for rows.Next() {
		var a, b int64
		if err := rows.Scan(&a, &b); err != nil {
			return false, err
		}
		if reach < 0 {
			if a > 0 {
				return false, nil
			}
			reach = b
		} else if a <= reach+1 {
			if b > reach {
				reach = b
			}
		} else {
			return false, nil
		}
		if reach >= size-1 {
			return true, nil
		}
	}
	return false, rows.Err()
}

// FinishTransfer closes a transfer, marking completion when the ranges covered the file.
// Completion is what authorises immediate cleanup; a HEAD, a 416 or a narrow range that
// never reached the end leaves the file on its ready deadline instead.
func (s *Store) FinishTransfer(ctx context.Context, leaseID domain.LeaseID, completed bool, sent int64) error {
	now := s.now()
	_, err := s.guestDB.ExecContext(ctx, `
		UPDATE guest_transfers SET finished_at = ?, completed = ?, bytes_sent = bytes_sent + ?
		WHERE id = ?`, msOf(now), boolInt(completed), sent, string(leaseID))
	return err
}

// FinishedDeliveries lists requests whose transfer completed and whose bytes are now
// reclaimable. The janitor uses this to delete a delivered file within seconds rather
// than waiting for the ready deadline.
func (s *Store) FinishedDeliveries(ctx context.Context, limit int) ([]Request, error) {
	rows, err := s.guestDB.QueryContext(ctx, `
		SELECT `+requestCols+` FROM guest_requests
		WHERE state = 'ready'
		  AND id IN (SELECT request_id FROM guest_transfers WHERE completed = 1
		             AND 1)
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		req, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, req)
	}
	return out, rows.Err()
}

// OpenTransfers returns live transfer ids for a request, so cleanup waits for readers.
func (s *Store) OpenTransfers(ctx context.Context, requestID string) (int, error) {
	var n int
	err := s.guestDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM guest_transfers
		WHERE request_id = ? AND finished_at IS NULL AND expires_at > ?`,
		requestID, msOf(s.now())).Scan(&n)
	return n, err
}

// LiveGrants counts grants that are still valid and have not delivered yet.
//
// A visitor holding one of these is entitled to the bytes: they may be resuming, opening
// a second tab, or simply slower than the first reader. Deleting a delivered file purely
// because no transfer happened to be open at that instant turned a valid grant into a 410,
// which a concurrent-reader test caught intermittently.
//
// "Waiting" means a grant that has never opened a transfer. A grant whose transfer was
// opened — even a HEAD or a narrow range that did not complete the file — has already had
// its chance at the bytes, so it must not pin them; a finished delivery is entitled to
// its cleanup. This is the narrow condition that lets a concurrent reader in without
// deferring cleanup indefinitely.
func (s *Store) LiveGrants(ctx context.Context, requestID string) (int, error) {
	var n int
	err := s.guestDB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM guest_grants g
		WHERE g.request_id = ? AND g.revoked_at IS NULL AND g.expires_at > ?
		  AND NOT EXISTS (
		    SELECT 1 FROM guest_transfers t WHERE t.grant_id = g.id)`,
		requestID, msOf(s.now())).Scan(&n)
	return n, err
}

// DetachAndExpire is the cleanup transition: a request whose bytes are gone becomes
// expired regardless of whether delivery finished.
func (s *Store) DetachAndExpire(ctx context.Context, requestID string) error {
	now := s.now()
	_, err := s.guestDB.ExecContext(ctx, `
		UPDATE guest_requests SET state = 'expired', updated_at = ?, finished_at = ?
		WHERE id = ? AND state = 'ready'`, msOf(now), msOf(now), requestID)
	return err
}

// -- row plumbing ----------------------------------------------------------

const requestCols = `id, session_id, track_id, profile_id, asset_id, job_id, state, generation,
	storage_key, file_bytes, file_sha256, file_name, mime_type, error_code, ready_at, ready_until,
	created_at, updated_at, finished_at`

type scanner interface{ Scan(...any) error }

func scanRequest(row scanner) (Request, error) {
	var (
		req                                Request
		readyAt, readyUntil, finishedAt    sql.NullInt64
		createdMS, updatedMS               int64
		state                              string
		trackID, profileID, assetID, jobID string
	)
	if err := row.Scan(&req.ID, &req.SessionID, &trackID, &profileID, &assetID, &jobID, &state,
		&req.Generation, &req.StorageKey, &req.Bytes, &req.SHA256, &req.FileName, &req.MIMEType, &req.ErrorCode,
		&readyAt, &readyUntil, &createdMS, &updatedMS, &finishedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return req, ErrNotFound
		}
		return req, err
	}
	req.TrackID = domain.TrackID(trackID)
	req.ProfileID = domain.ProfileID(profileID)
	req.AssetID = domain.AssetID(assetID)
	req.JobID = domain.JobID(jobID)
	req.State = domain.GuestRequestState(state)
	req.CreatedAt, req.UpdatedAt = timeOfMS(createdMS), timeOfMS(updatedMS)
	if readyAt.Valid {
		t := timeOfMS(readyAt.Int64)
		req.ReadyAt = &t
	}
	if readyUntil.Valid {
		t := timeOfMS(readyUntil.Int64)
		req.ReadyUntil = &t
	}
	if finishedAt.Valid {
		t := timeOfMS(finishedAt.Int64)
		req.FinishedAt = &t
	}
	return req, nil
}

func requestByID(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, requestID string) (Request, error) {
	return scanRequest(q.QueryRowContext(ctx,
		`SELECT `+requestCols+` FROM guest_requests WHERE id = ?`, requestID))
}

func requestByIDTx(ctx context.Context, tx *sql.Tx, requestID string) (Request, error) {
	return scanRequest(tx.QueryRowContext(ctx,
		`SELECT `+requestCols+` FROM guest_requests WHERE id = ?`, requestID))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SanitizeError maps an internal failure onto a small vocabulary the UI renders. A
// guest never sees a provider id, a hash, or an English exception.
func SanitizeError(code string) string {
	switch strings.ToLower(code) {
	case "rights_revoked", "rights_denied":
		return "rights_denied"
	case "source_not_found", "asset_missing":
		return "unavailable"
	case "provider", "provider_transient", "limit_error":
		return "temporary"
	case "integrity_failed", "profile_mismatch":
		return "unavailable"
	}
	return "failed"
}

// GetByID loads a request without an ownership check. It exists for server-owned paths
// (the janitor, the download handler's cleanup after PrepareGrant already authorised the
// caller). No HTTP handler may call it with a user-supplied id.
func (s *Store) GetByID(ctx context.Context, requestID string) (Request, error) {
	return requestByID(ctx, s.guestDB, requestID)
}

// ReadyRequests lists requests still holding a file, for the janitor.
func (s *Store) ReadyRequests(ctx context.Context, limit int) ([]Request, error) {
	rows, err := s.guestDB.QueryContext(ctx,
		`SELECT `+requestCols+` FROM guest_requests WHERE state = 'ready' ORDER BY ready_until LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		req, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, req)
	}
	return out, rows.Err()
}

// QueuedRequests lists requests still waiting on a job, for the janitor's orphan check.
func (s *Store) QueuedRequests(ctx context.Context, limit int) ([]Request, error) {
	rows, err := s.guestDB.QueryContext(ctx,
		`SELECT `+requestCols+` FROM guest_requests WHERE state = 'queued' ORDER BY created_at LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		req, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, req)
	}
	return out, rows.Err()
}

// CountWaitingOnJob reports how many other queued guest requests still depend on a job.
// It lives here because the question is about the guest workspace, and the platform
// database cannot answer it: the two are separate files by design.
func (s *Store) CountWaitingOnJob(ctx context.Context, jobID string) (int, error) {
	var n int
	err := s.guestDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM guest_requests WHERE job_id = ? AND state = 'queued'`, jobID).Scan(&n)
	return n, err
}
