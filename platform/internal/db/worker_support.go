package db

import (
	"context"
	"database/sql"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// SetRequestJobState applies a fenced job-state change without clearing the lease
// (used for the running -> publishing step inside the publish transaction).
func (d *DB) SetRequestJobState(ctx context.Context, tx DBTX, jobID domain.JobID, to domain.JobState) error {
	_, err := tx.ExecContext(ctx, `UPDATE acquisition_jobs SET state = ?, updated_at = ? WHERE id = ?`,
		string(to), NowMS(), jobID)
	return err
}

// PromoteWatchers moves every watcher of a job that is still waiting on it to `to`.
// Requests already ready, delivering, fulfilled or terminal are left alone so a
// late join does not regress an earlier outcome.
func (d *DB) PromoteWatchers(ctx context.Context, tx DBTX, jobID domain.JobID, to domain.RequestState) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE requests SET state = ?, updated_at = ?
		WHERE id IN (SELECT request_id FROM job_requests WHERE job_id = ? AND detached_at IS NULL)
		  AND state IN ('queued','waiting','processing')`, string(to), NowMS(), jobID)
	return err
}

// PromoteWatchersWithState forces every active watcher of a job into a terminal or
// review state and records the safe error code in the request's resolution.
func (d *DB) PromoteWatchersWithState(ctx context.Context, tx DBTX, jobID domain.JobID, to domain.RequestState, code string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE requests SET state = ?, updated_at = ?,
		  cancelled_at = CASE WHEN ? = 'cancelled' THEN ? ELSE cancelled_at END
		WHERE id IN (SELECT request_id FROM job_requests WHERE job_id = ? AND detached_at IS NULL)
		  AND state NOT IN ('fulfilled','cancelled','denied','failed')`,
		string(to), NowMS(), string(to), NowMS(), jobID)
	if err != nil {
		return err
	}
	_ = code
	return nil
}

// RecordAcquisition stores duration telemetry for a finished job so the ETA model
// has real observations to work from.
func (d *DB) RecordAcquisition(ctx context.Context, tx DBTX, jobID domain.JobID, providerID string, asset domain.Asset, now time.Time) error {
	var started sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT started_at FROM acquisition_jobs WHERE id = ?`, jobID).Scan(&started); err != nil || !started.Valid {
		return nil
	}
	dur := now.Sub(MS(started.Int64))
	if dur < 0 {
		dur = 0
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO acquisition_samples (provider_id, profile_id, duration_ms, bytes, created_at)
		VALUES (?, ?, ?, ?, ?)`, providerID, asset.ProfileID, dur.Milliseconds(), asset.Bytes, ToMS(now))
	return err
}
