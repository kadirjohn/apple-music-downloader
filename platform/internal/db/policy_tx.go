package db

import (
	"context"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// StoragePolicyTx reads the singleton storage policy inside a transaction.
func StoragePolicyTx(ctx context.Context, tx DBTX) (StoragePolicyRow, error) {
	var p StoragePolicyRow
	var capsJSON string
	var fallback, consent, lib int
	var updated int64
	err := tx.QueryRowContext(ctx, `
		SELECT preset, ordered_capabilities_json, allow_fallback, fallback_consent_required,
		       ephemeral_ttl_seconds, grant_ttl_seconds, library_enabled, library_retention_days,
		       version, updated_by, updated_at
		FROM storage_policy WHERE singleton_id = 1`).
		Scan(&p.Preset, &capsJSON, &fallback, &consent, &p.EphemeralTTLSec, &p.GrantTTLSec,
			&lib, &p.LibraryRetentionDays, &p.Version, &p.UpdatedBy, &updated)
	if err != nil {
		return p, err
	}
	p.AllowFallback, p.ConsentRequired, p.LibraryEnabled = fallback == 1, consent == 1, lib == 1
	p.UpdatedAt = MS(updated)
	_ = jsonUnmarshalModes(capsJSON, &p.Capabilities)
	return p, nil
}

// CountActiveRequestsForUserTx counts non-terminal requests inside a transaction.
func CountActiveRequestsForUserTx(ctx context.Context, tx DBTX, userID domain.UserID) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests
		WHERE user_id = ? AND state IN ('queued','waiting','processing','ready','delivering','needs_review')`, userID).Scan(&n)
	return n, err
}

// CountRequestsForUserSinceTx counts requests created at or after a time inside a
// transaction.
func CountRequestsForUserSinceTx(ctx context.Context, tx DBTX, userID domain.UserID, since time.Time) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM requests WHERE user_id = ? AND created_at >= ?`,
		userID, ToMS(since)).Scan(&n)
	return n, err
}

// HealthyLocalLocationTx finds a live, healthy location of the given kind inside a
// transaction.
func HealthyLocalLocationTx(ctx context.Context, tx DBTX, assetID domain.AssetID, kind domain.StorageKind, now time.Time) (domain.LocalLocation, error) {
	if kind == domain.StorageEphemeral {
		return scanLocalLocation(tx.QueryRowContext(ctx, `SELECT `+localLocationCols+` FROM local_locations
			WHERE asset_id = ? AND storage_kind = 'ephemeral' AND availability = 'active'
			  AND health_state = 'healthy' AND available_until > ?
			ORDER BY created_at DESC LIMIT 1`, assetID, ToMS(now)))
	}
	return scanLocalLocation(tx.QueryRowContext(ctx, `SELECT `+localLocationCols+` FROM local_locations
		WHERE asset_id = ? AND storage_kind = 'library' AND availability = 'active' AND health_state = 'healthy'
		ORDER BY created_at DESC LIMIT 1`, assetID))
}

// HealthyTelegramLocationTx finds a healthy native location inside a transaction.
func HealthyTelegramLocationTx(ctx context.Context, tx DBTX, assetID domain.AssetID, _ time.Time) (domain.TelegramLocation, error) {
	return scanTelegramLocation(tx.QueryRowContext(ctx, `SELECT `+telegramLocationCols+` FROM telegram_locations
		WHERE asset_id = ? AND health_state = 'healthy' ORDER BY last_verified_at DESC LIMIT 1`, assetID))
}

// HealthyObjectLocation finds a healthy remote object outside a transaction, for
// read-only projections such as the request snapshot.
func (d *DB) HealthyObjectLocation(ctx context.Context, assetID domain.AssetID) (ObjectLocation, error) {
	return HealthyObjectLocationTx(ctx, d.SQL, assetID, time.Time{})
}

// HealthyObjectLocationTx finds a healthy remote object inside a transaction.
func HealthyObjectLocationTx(ctx context.Context, tx DBTX, assetID domain.AssetID, _ time.Time) (ObjectLocation, error) {
	return scanObjectLocation(tx.QueryRowContext(ctx, `SELECT `+objectLocationCols+` FROM object_locations
		WHERE asset_id = ? AND health_state IN ('healthy','unknown') ORDER BY created_at DESC LIMIT 1`, assetID))
}

// WatchersForJobTx lists watchers inside a transaction.
func WatchersForJobTx(ctx context.Context, tx DBTX, jobID domain.JobID) ([]Watcher, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT jr.request_id, r.user_id, r.state, jr.attached_at
		FROM job_requests jr JOIN requests r ON r.id = jr.request_id
		WHERE jr.job_id = ? AND jr.detached_at IS NULL ORDER BY jr.attached_at`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Watcher{}
	for rows.Next() {
		var w Watcher
		var attached int64
		if err := rows.Scan(&w.RequestID, &w.UserID, &w.State, &attached); err != nil {
			return nil, err
		}
		w.AttachedAt = MS(attached)
		out = append(out, w)
	}
	return out, rows.Err()
}

// JobForRequestAnyTx finds the job a request is or was attached to (including
// detached links), preferring the live job.
func JobForRequestAnyTx(ctx context.Context, tx DBTX, reqID domain.RequestID) (domain.AcquisitionJob, error) {
	return scanAcquisitionJob(tx.QueryRowContext(ctx, `SELECT `+jobsColsAliased+` FROM acquisition_jobs j
		JOIN job_requests jr ON jr.job_id = j.id
		WHERE jr.request_id = ? ORDER BY (jr.detached_at IS NULL) DESC, jr.attached_at DESC LIMIT 1`, reqID))
}

// HealthyLocalLocationAnyTx finds a live, healthy ephemeral or library location for
// an asset inside a transaction, preferring the library when both exist.
func HealthyLocalLocationAnyTx(ctx context.Context, tx DBTX, assetID domain.AssetID, now time.Time) (domain.LocalLocation, error) {
	return scanLocalLocation(tx.QueryRowContext(ctx, `SELECT `+localLocationCols+` FROM local_locations
		WHERE asset_id = ? AND availability = 'active' AND health_state = 'healthy'
		  AND (storage_kind = 'library' OR (storage_kind = 'ephemeral' AND available_until > ?))
		ORDER BY CASE storage_kind WHEN 'library' THEN 0 ELSE 1 END, created_at DESC LIMIT 1`,
		assetID, ToMS(now)))
}
