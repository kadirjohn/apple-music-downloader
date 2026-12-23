package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

const requestCols = `id, user_id, track_id, asset_id, rights_policy_id, destination_kind,
	destination_ref, delivery_policy_id, delivery_policy_version, delivery_preference,
	fallback_allowed, state, priority, COALESCE(batch_id,''), sequence_number,
	first_request_for_user, resolution_kind, created_at, updated_at, cancelled_at, fulfilled_at`

func scanRequest(row interface{ Scan(...any) error }) (domain.Request, error) {
	var r domain.Request
	var fallback, first int
	var created, updated int64
	var cancelled, fulfilled sql.NullInt64
	err := row.Scan(&r.ID, &r.UserID, &r.TrackID, &r.AssetID, &r.RightsPolicyID,
		&r.DestinationKind, &r.DestinationRef, &r.DeliveryPolicyID, &r.DeliveryPolicyVersion,
		&r.DeliveryPreference, &fallback, &r.State, &r.Priority, &r.BatchID, &r.SequenceNumber,
		&first, &r.ResolutionKind, &created, &updated, &cancelled, &fulfilled)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	r.FallbackAllowed, r.FirstRequestForUser = fallback == 1, first == 1
	r.CreatedAt, r.UpdatedAt = MS(created), MS(updated)
	r.CancelledAt, r.FulfilledAt = MSFromNull(cancelled), MSFromNull(fulfilled)
	return r, nil
}

// InsertRequest writes a request row.
func InsertRequest(ctx context.Context, tx DBTX, r domain.Request) error {
	now := NowMS()
	if r.CreatedAt.IsZero() {
		r.CreatedAt = MS(now)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO requests (id, user_id, track_id, asset_id, rights_policy_id, destination_kind,
		 destination_ref, delivery_policy_id, delivery_policy_version, delivery_preference,
		 fallback_allowed, state, priority, batch_id, sequence_number, first_request_for_user,
		 resolution_kind, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.UserID, r.TrackID, r.AssetID, r.RightsPolicyID, r.DestinationKind,
		r.DestinationRef, r.DeliveryPolicyID, r.DeliveryPolicyVersion, r.DeliveryPreference,
		boolInt(r.FallbackAllowed), r.State, r.Priority, nullIfEmpty(string(r.BatchID)),
		r.SequenceNumber, boolInt(r.FirstRequestForUser), r.ResolutionKind, ToMS(r.CreatedAt), now)
	return err
}

// RequestByID fetches one request.
func (d *DB) RequestByID(ctx context.Context, id domain.RequestID) (domain.Request, error) {
	return scanRequest(d.SQL.QueryRowContext(ctx, `SELECT `+requestCols+` FROM requests WHERE id = ?`, id))
}

// RequestByIDTx fetches a request inside a transaction.
func RequestByIDTx(ctx context.Context, tx DBTX, id domain.RequestID) (domain.Request, error) {
	return scanRequest(tx.QueryRowContext(ctx, `SELECT `+requestCols+` FROM requests WHERE id = ?`, id))
}

// SetRequestState transitions a request and stamps cancel/fulfil timestamps.
func SetRequestState(ctx context.Context, tx DBTX, id domain.RequestID, state domain.RequestState) error {
	now := NowMS()
	_, err := tx.ExecContext(ctx, `
		UPDATE requests SET state = ?, updated_at = ?,
		 cancelled_at = CASE WHEN ? = 'cancelled' THEN ? ELSE cancelled_at END,
		 fulfilled_at = CASE WHEN ? = 'fulfilled' THEN ? ELSE fulfilled_at END
		WHERE id = ?`, string(state), now, string(state), now, string(state), now, id)
	return err
}

// SetRequestResolution records the resolution kind chosen at admission.
func SetRequestResolution(ctx context.Context, tx DBTX, id domain.RequestID, kind domain.ResolutionKind) error {
	_, err := tx.ExecContext(ctx, `UPDATE requests SET resolution_kind = ?, updated_at = ? WHERE id = ?`, kind, NowMS(), id)
	return err
}

// ListRequestsByUser pages a user's own request history.
func (d *DB) ListRequestsByUser(ctx context.Context, userID domain.UserID, states []domain.RequestState, limit, offset int) ([]domain.Request, int, error) {
	where := " WHERE user_id = ?"
	args := []any{userID}
	if len(states) > 0 {
		where += " AND state IN (" + placeholders(len(states)) + ")"
		for _, s := range states {
			args = append(args, string(s))
		}
	}
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT ` + requestCols + ` FROM requests` + where + ` ORDER BY created_at DESC, id LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := d.SQL.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// ListRequests pages all requests for the admin view. An empty userID means "every
// user": ListRequestsByUser always filters on user_id, so delegating with "" produced
// `WHERE user_id = ”` and returned nothing — the admin list was permanently empty
// however many requests existed.
func (d *DB) ListRequests(ctx context.Context, userID domain.UserID, states []domain.RequestState, limit, offset int) ([]domain.Request, int, error) {
	if userID == "" {
		return d.listRequestsUnscoped(ctx, states, limit, offset)
	}
	return d.ListRequestsByUser(ctx, userID, states, limit, offset)
}

// listRequestsUnscoped is ListRequestsByUser without the user filter.
func (d *DB) listRequestsUnscoped(ctx context.Context, states []domain.RequestState, limit, offset int) ([]domain.Request, int, error) {
	where := ""
	args := []any{}
	if len(states) > 0 {
		where = " WHERE state IN (" + placeholders(len(states)) + ")"
		for _, s := range states {
			args = append(args, string(s))
		}
	}
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT ` + requestCols + ` FROM requests` + where + ` ORDER BY created_at DESC, id LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := d.SQL.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// CountActiveRequestsForUser counts requests that still hold interest.
func (d *DB) CountActiveRequestsForUser(ctx context.Context, userID domain.UserID) (int, error) {
	var n int
	err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests
		WHERE user_id = ? AND state IN ('queued','waiting','processing','ready','delivering','needs_review')`, userID).Scan(&n)
	return n, err
}

// CountRequestsForUserSince counts requests created at or after a time, for the
// daily budget.
func (d *DB) CountRequestsForUserSince(ctx context.Context, userID domain.UserID, since time.Time) (int, error) {
	var n int
	err := d.SQL.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM requests WHERE user_id = ? AND created_at >= ?`, userID, ToMS(since)).Scan(&n)
	return n, err
}

// HasPriorRequest reports whether a user already requested this track+profile+scope,
// which decides `first_request_for_user`.
func HasPriorRequest(ctx context.Context, tx DBTX, userID domain.UserID, trackID domain.TrackID, assetID domain.AssetID) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM requests WHERE user_id = ? AND track_id = ? AND asset_id = ?`,
		userID, trackID, assetID).Scan(&n)
	return n > 0, err
}

// -- idempotency -------------------------------------------------------------

// IdempotencyRecord is a stored user idempotency key.
type IdempotencyRecord struct {
	BodyHash  string
	RequestID domain.RequestID
	ExpiresAt time.Time
}

// LookupIdempotency returns a stored key for the user, if it exists and has not
// expired.
func LookupIdempotency(ctx context.Context, tx DBTX, userID domain.UserID, keyHash string, now time.Time) (IdempotencyRecord, error) {
	var rec IdempotencyRecord
	var expires int64
	err := tx.QueryRowContext(ctx, `
		SELECT request_body_hash, request_id, expires_at FROM request_keys
		WHERE user_id = ? AND idempotency_key_hash = ?`, userID, keyHash).
		Scan(&rec.BodyHash, &rec.RequestID, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return rec, ErrNotFound
	}
	if err != nil {
		return rec, err
	}
	rec.ExpiresAt = MS(expires)
	if now.After(rec.ExpiresAt) {
		return rec, ErrNotFound
	}
	return rec, nil
}

// StoreIdempotency records a key after the request row exists.
func StoreIdempotency(ctx context.Context, tx DBTX, userID domain.UserID, keyHash, bodyHash string, reqID domain.RequestID, expires time.Time) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO request_keys (user_id, idempotency_key_hash, request_body_hash, request_id, expires_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user_id, idempotency_key_hash) DO NOTHING`,
		userID, keyHash, bodyHash, reqID, ToMS(expires))
	return err
}

// -- batches -----------------------------------------------------------------

// InsertBatch creates a batch aggregate.
func InsertBatch(ctx context.Context, tx DBTX, b domain.Batch) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO request_batches (id, user_id, title, total_tracks, created_at) VALUES (?, ?, ?, ?, ?)`,
		b.ID, b.UserID, b.Title, b.TotalTracks, NowMS())
	return err
}

// InsertBatchItem links a request to its batch with an explicit order.
func InsertBatchItem(ctx context.Context, tx DBTX, batchID domain.BatchID, reqID domain.RequestID, seq int64) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO request_batch_items (batch_id, request_id, sequence_number) VALUES (?, ?, ?)`,
		batchID, reqID, seq)
	return err
}

// BatchProgressProjection derives a batch's progress from its child requests.
type BatchProgress struct {
	BatchID domain.BatchID
	Total   int
	States  map[domain.RequestState]int
}

// BatchProgress counts child request states.
func (d *DB) BatchProgress(ctx context.Context, batchID domain.BatchID) (BatchProgress, error) {
	bp := BatchProgress{BatchID: batchID, States: map[domain.RequestState]int{}}
	rows, err := d.SQL.QueryContext(ctx, `
		SELECT r.state, COUNT(*) FROM request_batch_items bi JOIN requests r ON r.id = bi.request_id
		WHERE bi.batch_id = ? GROUP BY r.state`, batchID)
	if err != nil {
		return bp, err
	}
	defer rows.Close()
	for rows.Next() {
		var s domain.RequestState
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return bp, err
		}
		bp.States[s] = n
		bp.Total += n
	}
	return bp, rows.Err()
}

// requestColsAliased qualifies requestCols with a table alias for joins.
const requestColsAliased = `r.id, r.user_id, r.track_id, r.asset_id, r.rights_policy_id,
	r.destination_kind, r.destination_ref, r.delivery_policy_id, r.delivery_policy_version,
	r.delivery_preference, r.fallback_allowed, r.state, r.priority, COALESCE(r.batch_id,''),
	r.sequence_number, r.first_request_for_user, r.resolution_kind, r.created_at, r.updated_at,
	r.cancelled_at, r.fulfilled_at`

// RequestsForJob lists the requests attached to a job.
func (d *DB) RequestsForJob(ctx context.Context, jobID domain.JobID) ([]domain.Request, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+requestColsAliased+`
		FROM requests r JOIN job_requests jr ON jr.request_id = r.id
		WHERE jr.job_id = ? AND jr.detached_at IS NULL ORDER BY jr.attached_at`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Request{}
	for rows.Next() {
		r, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// jobsColsAliased qualifies jobsCols with the `j` alias for joins.
const jobsColsAliased = `j.id, j.asset_id, j.sponsor_user_id, j.priority, j.enqueue_seq, j.state,
	j.next_attempt_at, j.attempt_count, j.max_attempts, COALESCE(j.lease_token,''), j.lease_generation,
	j.lease_expires_at, j.started_at, j.finished_at, j.last_error_code, j.paused_reason, j.fair_served_seq`

// CancelDeliveriesForRequest cancels delivery jobs that have not started sending.
func CancelDeliveriesForRequest(ctx context.Context, tx DBTX, reqID domain.RequestID) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE delivery_jobs SET state = 'cancelled', updated_at = ?
		WHERE request_id = ? AND state IN ('queued','retry_wait')`, NowMS(), reqID)
	return err
}

// RequestJobAbort sets a cancellation flag on a running job so its worker stops at
// the next safe checkpoint (no external side effect mid-flight).
func RequestJobAbort(ctx context.Context, tx DBTX, jobID domain.JobID) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE acquisition_jobs SET paused_reason = 'cancel_requested', updated_at = ?
		WHERE id = ? AND state IN ('running','verifying','publishing','queued','waiting_rate_limit','retry_wait')`,
		NowMS(), jobID)
	return err
}

// RecoverToUncertain parks an expired publishing job as uncertain: an external side
// effect may or may not have happened, so it must be reconciled rather than repeated.
func (d *DB) RecoverToUncertain(ctx context.Context, jobID domain.JobID, gen int64, now time.Time) (bool, error) {
	res, err := d.SQL.ExecContext(ctx, `
		UPDATE acquisition_jobs
		SET state = 'uncertain', lease_token = NULL, lease_expires_at = NULL, updated_at = ?
		WHERE id = ? AND lease_generation = ? AND state = 'publishing'`,
		ToMS(now), jobID, gen)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// CreateDeletionRequest records a privacy/data-deletion request.
func (d *DB) CreateDeletionRequest(ctx context.Context, userID string) (string, error) {
	id := "ddr_" + sanitizeScopeID(userID)
	if _, err := d.SQL.ExecContext(ctx, `
		INSERT INTO data_deletion_requests (id, user_id, created_at) VALUES (?, ?, ?)`,
		id, userID, NowMS()); err != nil {
		if IsUniqueViolation(err) {
			return id, nil // already requested
		}
		return "", err
	}
	return id, nil
}

// QueueFallbackAcquisition creates a new acquisition job for an asset that has no
// web-compatible location, attaching the request whose native delivery failed. The
// atomic asset row is reused; only a fresh job is created, so the worker publishes an
// additional capability without re-deriving identity.
func (d *DB) QueueFallbackAcquisition(ctx context.Context, req domain.Request, jobID domain.JobID, enqueueSeq int64, now time.Time) error {
	return d.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO acquisition_jobs (id, asset_id, sponsor_user_id, priority, enqueue_seq, state,
			  next_attempt_at, attempt_count, max_attempts, lease_generation, created_at, updated_at)
			VALUES (?, ?, ?, 0, ?, 'queued', ?, 0, 3, 0, ?, ?)`,
			jobID, req.AssetID, req.UserID, enqueueSeq, ToMS(now), ToMS(now), ToMS(now))
		if err != nil {
			return err
		}
		return AttachRequest(ctx, tx, jobID, req.ID)
	})
}
