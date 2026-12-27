package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// InsertDeliveryJob enqueues one delivery. operation_id is UNIQUE so re-running a
// logical delivery cannot create a second outbox entry.
func InsertDeliveryJob(ctx context.Context, tx DBTX, d domain.DeliveryJob) error {
	now := NowMS()
	_, err := tx.ExecContext(ctx, `
		INSERT INTO delivery_jobs (id, request_id, asset_id, destination_kind, target_ref, state,
		 operation_id, next_attempt_at, attempt_count, lease_generation, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)`,
		d.ID, d.RequestID, d.AssetID, d.DestinationKind, d.TargetRef,
		orDeliveryState(d.State), d.OperationID, ToMS(d.NextAttemptAt), now, now)
	return err
}

func orDeliveryState(s domain.DeliveryState) string {
	if s == "" {
		return string(domain.DeliveryQueued)
	}
	return string(s)
}

const deliveryCols = `id, request_id, asset_id, destination_kind, target_ref, state, operation_id,
	next_attempt_at, attempt_count, COALESCE(lease_token,''), lease_generation, lease_expires_at,
	receipt_id, last_error_code`

func scanDelivery(row interface{ Scan(...any) error }) (domain.DeliveryJob, error) {
	var d domain.DeliveryJob
	var next int64
	var leaseExp sql.NullInt64
	err := row.Scan(&d.ID, &d.RequestID, &d.AssetID, &d.DestinationKind, &d.TargetRef, &d.State,
		&d.OperationID, &next, &d.AttemptCount, &d.LeaseToken, &d.LeaseGeneration, &leaseExp,
		&d.ReceiptID, &d.LastErrorCode)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	d.NextAttemptAt = MS(next)
	d.LeaseExpiresAt = MSFromNull(leaseExp)
	return d, nil
}

// DeliveryByID fetches one delivery.
func (d *DB) DeliveryByID(ctx context.Context, id domain.DeliveryID) (domain.DeliveryJob, error) {
	return scanDelivery(d.SQL.QueryRowContext(ctx, `SELECT `+deliveryCols+` FROM delivery_jobs WHERE id = ?`, id))
}

// DeliveriesForRequest lists a request's deliveries newest first.
func (d *DB) DeliveriesForRequest(ctx context.Context, reqID domain.RequestID) ([]domain.DeliveryJob, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+deliveryCols+` FROM delivery_jobs
		WHERE request_id = ? ORDER BY created_at DESC`, reqID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DeliveryJob{}
	for rows.Next() {
		job, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// DueDeliveries returns queued or retry-due deliveries, oldest due first.
func (d *DB) DueDeliveries(ctx context.Context, now time.Time, limit int) ([]domain.DeliveryJob, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+deliveryCols+` FROM delivery_jobs
		WHERE state IN ('queued','retry_wait') AND next_attempt_at <= ?
		ORDER BY next_attempt_at, created_at LIMIT ?`, ToMS(now), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.DeliveryJob{}
	for rows.Next() {
		job, err := scanDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// ClaimDelivery fences a delivery for one worker with a new lease generation.
func (d *DB) ClaimDelivery(ctx context.Context, id domain.DeliveryID, token string, leaseUntil, now time.Time) (bool, int64, error) {
	var gen int64
	err := d.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE delivery_jobs SET state = 'sending', lease_token = ?, lease_generation = lease_generation + 1,
			  lease_expires_at = ?, attempt_count = attempt_count + 1, updated_at = ?
			WHERE id = ? AND state IN ('queued','retry_wait') AND next_attempt_at <= ?`,
			token, ToMS(leaseUntil), ToMS(now), id, ToMS(now))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errClaimLost
		}
		return tx.QueryRowContext(ctx, `SELECT lease_generation FROM delivery_jobs WHERE id = ?`, id).Scan(&gen)
	})
	if errors.Is(err, errClaimLost) {
		return false, 0, nil
	}
	return err == nil, gen, err
}

// TransitionDelivery applies a fenced delivery state change.
func (d *DB) TransitionDelivery(ctx context.Context, tx DBTX, id domain.DeliveryID, token string, gen int64,
	from []domain.DeliveryState, to domain.DeliveryState, nextAttempt time.Time, receiptID, errCode string) (bool, error) {
	q := `UPDATE delivery_jobs SET state = ?, next_attempt_at = ?, receipt_id = ?, last_error_code = ?,
		updated_at = ?, lease_token = CASE WHEN ? IN ('succeeded','failed','cancelled') THEN NULL ELSE lease_token END
		WHERE id = ? AND lease_token = ? AND lease_generation = ?`
	args := []any{string(to), ToMS(nextAttempt), receiptID, errCode, NowMS(), string(to), id, token, gen}
	if len(from) > 0 {
		q += " AND state IN (" + placeholders(len(from)) + ")"
		for _, s := range from {
			args = append(args, string(s))
		}
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// -- remote operations -------------------------------------------------------

// RemoteOp is an external side-effect intent tracked across uncertain outcomes.
type RemoteOp struct {
	ID            domain.RemoteOpID
	OperationID   string
	Kind          string
	TargetID      string
	AssetID       string
	State         string
	StartedAt     time.Time
	ReceiptJSON   string
	LastErrorCode string
}

// InsertRemoteIntent persists the intent before the external call, so a crash or
// timeout leaves a record to reconcile instead of a silent duplicate.
func InsertRemoteIntent(ctx context.Context, tx DBTX, op RemoteOp) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO remote_operations (id, operation_id, kind, target_id, asset_id, state,
		  request_started_at, receipt_json_sanitized, last_error_code, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, '', '', ?)`,
		op.ID, op.OperationID, op.Kind, op.TargetID, op.AssetID, orRemoteState(op.State), ToMS(op.StartedAt), NowMS())
	return err
}

func orRemoteState(s string) string {
	if s == "" {
		return "pending"
	}
	return s
}

// SetRemoteOpState updates an intent's outcome.
func SetRemoteOpState(ctx context.Context, tx DBTX, operationID, state, receiptJSON, errCode string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE remote_operations SET state = ?, receipt_json_sanitized = ?, last_error_code = ?, updated_at = ?
		WHERE operation_id = ?`, state, receiptJSON, errCode, NowMS(), operationID)
	return err
}

// RemoteOpByOperation finds an intent by its operation id.
func (d *DB) RemoteOpByOperation(ctx context.Context, operationID string) (RemoteOp, error) {
	var op RemoteOp
	var started int64
	err := d.SQL.QueryRowContext(ctx, `
		SELECT id, operation_id, kind, target_id, asset_id, state, request_started_at,
		       receipt_json_sanitized, last_error_code FROM remote_operations WHERE operation_id = ?`, operationID).
		Scan(&op.ID, &op.OperationID, &op.Kind, &op.TargetID, &op.AssetID, &op.State, &started,
			&op.ReceiptJSON, &op.LastErrorCode)
	if errors.Is(err, sql.ErrNoRows) {
		return op, ErrNotFound
	}
	op.StartedAt = MS(started)
	return op, err
}

// UncertainRemoteOps lists intents stuck in flight/uncertain for the admin screen.
func (d *DB) UncertainRemoteOps(ctx context.Context, limit int) ([]RemoteOp, error) {
	rows, err := d.SQL.QueryContext(ctx, `
		SELECT id, operation_id, kind, target_id, asset_id, state, request_started_at,
		       receipt_json_sanitized, last_error_code FROM remote_operations
		WHERE state IN ('pending','in_flight','uncertain') ORDER BY request_started_at LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RemoteOp{}
	for rows.Next() {
		var op RemoteOp
		var started int64
		if err := rows.Scan(&op.ID, &op.OperationID, &op.Kind, &op.TargetID, &op.AssetID, &op.State,
			&started, &op.ReceiptJSON, &op.LastErrorCode); err != nil {
			return nil, err
		}
		op.StartedAt = MS(started)
		out = append(out, op)
	}
	return out, rows.Err()
}

// ListDeliveries pages deliveries for the admin view.
func (d *DB) ListDeliveries(ctx context.Context, states []domain.DeliveryState, limit, offset int) ([]domain.DeliveryJob, int, error) {
	where := ""
	args := []any{}
	if len(states) > 0 {
		where = " WHERE state IN (" + placeholders(len(states)) + ")"
		for _, s := range states {
			args = append(args, string(s))
		}
	}
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM delivery_jobs`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT ` + deliveryCols + ` FROM delivery_jobs` + where + ` ORDER BY created_at DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := d.SQL.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.DeliveryJob{}
	for rows.Next() {
		job, err := scanDelivery(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, job)
	}
	return out, total, rows.Err()
}

// ReconcileDelivery settles a delivery an operator has inspected. It is the only path
// from sending/uncertain to a terminal state that is not an automatic retry, because
// re-sending blindly could duplicate a message the user already received.
//
// A successful reconciliation also fulfils the request and clears the request's open
// remote-operation intent; a failed one leaves the request for the operator to retry.
func (d *DB) ReconcileDelivery(ctx context.Context, id domain.DeliveryID, final domain.DeliveryState, code string) error {
	return d.Tx(ctx, func(tx *sql.Tx) error {
		var reqID string
		if err := tx.QueryRowContext(ctx, `SELECT request_id FROM delivery_jobs WHERE id = ?`, id).Scan(&reqID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
			UPDATE delivery_jobs
			SET state = ?, last_error_code = ?, lease_token = NULL, updated_at = ?
			WHERE id = ? AND state IN ('sending','uncertain','retry_wait')`,
			string(final), code, NowMS(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if final != domain.DeliverySucceeded {
			return nil
		}
		if err := SetRequestState(ctx, tx, domain.RequestID(reqID), domain.RequestFulfilled); err != nil {
			return err
		}
		// The intent is now settled; a lingering `uncertain` row would keep the
		// delivery on the operator's reconciliation list forever.
		_, err = tx.ExecContext(ctx, `
			UPDATE remote_operations SET state = 'succeeded', updated_at = ?
			WHERE state IN ('in_flight','uncertain','pending') AND kind = 'telegram_send'
			  AND asset_id = (SELECT asset_id FROM delivery_jobs WHERE id = ?)`, NowMS(), id)
		return err
	})
}
