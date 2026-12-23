package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

const assetCols = `id, logical_key, track_id, profile_id, source_mapping_id, rights_policy_id,
	source_revision, recoverability, actual_codec, container, sample_rate_hz, bit_depth,
	bitrate_kbps, channels, duration_ms, mime_type, bytes, sha256, state, created_at, verified_at`

func scanAsset(row interface{ Scan(...any) error }) (domain.Asset, error) {
	var a domain.Asset
	var created int64
	var verified sql.NullInt64
	err := row.Scan(&a.ID, &a.LogicalKey, &a.TrackID, &a.ProfileID, &a.SourceMappingID,
		&a.RightsPolicyID, &a.SourceRevision, &a.Recoverability, &a.ActualCodec, &a.Container,
		&a.SampleRateHz, &a.BitDepth, &a.BitrateKbps, &a.Channels, &a.DurationMS, &a.MIMEType,
		&a.Bytes, &a.SHA256, &a.State, &created, &verified)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	if err != nil {
		return a, err
	}
	a.CreatedAt, a.VerifiedAt = MS(created), MSFromNull(verified)
	return a, nil
}

// InsertAsset creates the asset row for a logical key. A UNIQUE race on logical_key
// returns the row that won so concurrent admissions converge on one asset.
func InsertAsset(ctx context.Context, tx DBTX, a domain.Asset) (domain.Asset, bool, error) {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO assets (id, logical_key, track_id, profile_id, source_mapping_id, rights_policy_id,
		 source_revision, recoverability, state, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.LogicalKey, a.TrackID, a.ProfileID, a.SourceMappingID, a.RightsPolicyID,
		a.SourceRevision, orRecover(a.Recoverability), orAssetState(a.State), NowMS())
	if err != nil {
		if IsUniqueViolation(err) {
			var id string
			if qerr := tx.QueryRowContext(ctx, `SELECT id FROM assets WHERE logical_key = ?`, a.LogicalKey).Scan(&id); qerr != nil {
				return a, false, qerr
			}
			var existing domain.Asset
			row := tx.(interface {
				QueryRowContext(context.Context, string, ...any) *sql.Row
			})
			var created int64
			var verified sql.NullInt64
			if qerr := row.QueryRowContext(ctx, `SELECT `+assetCols+` FROM assets WHERE id = ?`, id).Scan(
				&existing.ID, &existing.LogicalKey, &existing.TrackID, &existing.ProfileID,
				&existing.SourceMappingID, &existing.RightsPolicyID, &existing.SourceRevision,
				&existing.Recoverability, &existing.ActualCodec, &existing.Container,
				&existing.SampleRateHz, &existing.BitDepth, &existing.BitrateKbps, &existing.Channels,
				&existing.DurationMS, &existing.MIMEType, &existing.Bytes, &existing.SHA256,
				&existing.State, &created, &verified); qerr != nil {
				return a, false, qerr
			}
			existing.CreatedAt, existing.VerifiedAt = MS(created), MSFromNull(verified)
			return existing, false, nil
		}
		return a, false, err
	}
	return a, true, nil
}

func orRecover(r domain.Recoverability) string {
	if r == "" {
		return string(domain.RecoverSourceAvailable)
	}
	return string(r)
}

func orAssetState(s domain.AssetState) string {
	if s == "" {
		return string(domain.AssetPending)
	}
	return string(s)
}

// AssetByID fetches one asset.
func (d *DB) AssetByID(ctx context.Context, id domain.AssetID) (domain.Asset, error) {
	return scanAsset(d.SQL.QueryRowContext(ctx, `SELECT `+assetCols+` FROM assets WHERE id = ?`, id))
}

// AssetByIDTx fetches one asset inside a transaction.
func AssetByIDTx(ctx context.Context, tx DBTX, id domain.AssetID) (domain.Asset, error) {
	return scanAsset(tx.QueryRowContext(ctx, `SELECT `+assetCols+` FROM assets WHERE id = ?`, id))
}

// AssetByLogicalKey looks an asset up by its cache key.
func (d *DB) AssetByLogicalKey(ctx context.Context, tx DBTX, key string) (domain.Asset, error) {
	return scanAsset(tx.QueryRowContext(ctx, `SELECT `+assetCols+` FROM assets WHERE logical_key = ?`, key))
}

// MarkAssetVerified records the measured media properties and flips the asset ready.
func MarkAssetVerified(ctx context.Context, tx DBTX, a domain.Asset) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE assets SET actual_codec = ?, container = ?, sample_rate_hz = ?, bit_depth = ?,
		 bitrate_kbps = ?, channels = ?, duration_ms = ?, mime_type = ?, bytes = ?, sha256 = ?,
		 state = ?, recoverability = ?, verified_at = ?
		WHERE id = ?`,
		a.ActualCodec, a.Container, a.SampleRateHz, a.BitDepth, a.BitrateKbps, a.Channels,
		a.DurationMS, a.MIMEType, a.Bytes, a.SHA256, a.State, a.Recoverability, NowMS(), a.ID)
	return err
}

// SetAssetVerifiedFacts records measured media properties without changing the asset
// state. Used when bytes arrive through an operator upload: the file is real and has
// been hashed, but nothing is published yet, so the asset must not read as "ready".
func (d *DB) SetAssetVerifiedFacts(ctx context.Context, id domain.AssetID, a domain.Asset) error {
	_, err := d.SQL.ExecContext(ctx, `
		UPDATE assets SET actual_codec = ?, container = ?, sample_rate_hz = ?, bit_depth = ?,
		 bitrate_kbps = ?, channels = ?, duration_ms = ?, mime_type = ?, bytes = ?, sha256 = ?
		WHERE id = ?`,
		a.ActualCodec, a.Container, a.SampleRateHz, a.BitDepth, a.BitrateKbps, a.Channels,
		a.DurationMS, a.MIMEType, a.Bytes, a.SHA256, id)
	return err
}

// InsertAssetShared inserts an asset outside a caller-provided transaction, reusing the
// same convergence rule: a logical-key collision returns the existing row.
func InsertAssetShared(ctx context.Context, d *DB, a domain.Asset) (domain.Asset, bool, error) {
	var out domain.Asset
	var created bool
	err := d.Tx(ctx, func(tx *sql.Tx) error {
		var ierr error
		out, created, ierr = InsertAsset(ctx, tx, a)
		return ierr
	})
	return out, created, err
}

// SetAssetState changes only the availability state.
func SetAssetState(ctx context.Context, tx DBTX, id domain.AssetID, state domain.AssetState) error {
	_, err := tx.ExecContext(ctx, `UPDATE assets SET state = ? WHERE id = ?`, state, id)
	return err
}

// SetAssetRecoverability updates whether the bytes can be rebuilt from source.
func SetAssetRecoverability(ctx context.Context, tx DBTX, id domain.AssetID, r domain.Recoverability) error {
	_, err := tx.ExecContext(ctx, `UPDATE assets SET recoverability = ? WHERE id = ?`, r, id)
	return err
}

// ListAssets pages assets for the admin library view.
func (d *DB) ListAssets(ctx context.Context, limit, offset int) ([]domain.Asset, int, error) {
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM assets`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT `+assetCols+` FROM assets ORDER BY created_at DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.Asset{}
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// -- local locations ---------------------------------------------------------

const localLocationCols = `id, asset_id, storage_kind, root_ref, relative_path,
	COALESCE(staging_lease_id,''), bytes, sha256, health_state, availability, available_until,
	COALESCE(retain_policy_id,''), created_at`

func scanLocalLocation(row interface{ Scan(...any) error }) (domain.LocalLocation, error) {
	var l domain.LocalLocation
	var created int64
	var until sql.NullInt64
	err := row.Scan(&l.ID, &l.AssetID, &l.StorageKind, &l.RootRef, &l.RelativePath,
		&l.StagingLeaseID, &l.Bytes, &l.SHA256, &l.HealthState, &l.Availability, &until,
		&l.RetainPolicyID, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	l.CreatedAt, l.AvailableUntil = MS(created), MSFromNull(until)
	return l, nil
}

// InsertLocalLocation publishes a verified file location.
func InsertLocalLocation(ctx context.Context, tx DBTX, l domain.LocalLocation) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO local_locations (id, asset_id, storage_kind, root_ref, relative_path,
		 staging_lease_id, bytes, sha256, health_state, availability, available_until,
		 retain_policy_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		l.ID, l.AssetID, l.StorageKind, l.RootRef, l.RelativePath, nullIfEmpty(l.StagingLeaseID),
		l.Bytes, l.SHA256, orHealth(l.HealthState), orAvail(l.Availability),
		NullMS(l.AvailableUntil), nullIfEmpty(l.RetainPolicyID), NowMS())
	return err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func orHealth(h domain.LocationHealth) string {
	if h == "" {
		return string(domain.HealthHealthy)
	}
	return string(h)
}

func orAvail(a domain.LocationAvailability) string {
	if a == "" {
		return string(domain.AvailActive)
	}
	return string(a)
}

// LocalLocationByID fetches a location including its relative path.
func (d *DB) LocalLocationByID(ctx context.Context, id domain.LocationID) (domain.LocalLocation, error) {
	return scanLocalLocation(d.SQL.QueryRowContext(ctx,
		`SELECT `+localLocationCols+` FROM local_locations WHERE id = ?`, id))
}

// HealthyLocalLocation finds a live, healthy location of the given storage kind for
// an asset. For ephemeral locations the TTL must still be in the future.
func (d *DB) HealthyLocalLocation(ctx context.Context, assetID domain.AssetID, kind domain.StorageKind, now time.Time) (domain.LocalLocation, error) {
	return scanLocalLocation(d.SQL.QueryRowContext(ctx, `SELECT `+localLocationCols+` FROM local_locations
		WHERE asset_id = ? AND storage_kind = ? AND availability = 'active' AND health_state = 'healthy'
		  AND (available_until IS NULL OR available_until > ?)
		ORDER BY created_at DESC LIMIT 1`, assetID, kind, ToMS(now)))
}

// ActiveEphemeralLocations lists every still-live ephemeral location, for the janitor.
func (d *DB) ActiveEphemeralLocations(ctx context.Context) ([]domain.LocalLocation, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+localLocationCols+` FROM local_locations
		WHERE storage_kind = 'ephemeral' AND availability IN ('active','expired')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.LocalLocation{}
	for rows.Next() {
		l, err := scanLocalLocation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// ExpireLocalLocation flips an ephemeral location to expired (grants closed).
func ExpireLocalLocation(ctx context.Context, tx DBTX, id domain.LocationID) error {
	_, err := tx.ExecContext(ctx, `UPDATE local_locations SET availability = 'expired' WHERE id = ?`, id)
	return err
}

// RemoveLocalLocation marks a location removed after its bytes were deleted.
func RemoveLocalLocation(ctx context.Context, tx DBTX, id domain.LocationID) error {
	_, err := tx.ExecContext(ctx, `UPDATE local_locations SET availability = 'removed' WHERE id = ?`, id)
	return err
}

// SetLocalLocationHealth updates a location's health state.
func (d *DB) SetLocalLocationHealth(ctx context.Context, id domain.LocationID, h domain.LocationHealth) error {
	_, err := d.SQL.ExecContext(ctx, `UPDATE local_locations SET health_state = ? WHERE id = ?`, h, id)
	return err
}

// TouchLocalLocationAccess records a download for retention accounting.
func (d *DB) TouchLocalLocationAccess(ctx context.Context, id domain.LocationID) error {
	_, err := d.SQL.ExecContext(ctx, `UPDATE local_locations SET last_accessed_at = ? WHERE id = ?`, NowMS(), id)
	return err
}

// LiveGrantsForLocation counts unexpired, unrevoked grants still pointing at a
// location. The janitor refuses to delete bytes while this is non-zero.
func (d *DB) LiveGrantsForLocation(ctx context.Context, id domain.LocationID, now time.Time) (int, error) {
	var n int
	err := d.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM download_grants
		WHERE location_id = ? AND revoked_at IS NULL AND expires_at > ?`, id, ToMS(now)).Scan(&n)
	return n, err
}

// ActiveTransferLeases counts undinished download leases (bounded by active_until)
// for a location.
func (d *DB) ActiveTransferLeases(ctx context.Context, id domain.LocationID, now time.Time) (int, error) {
	var n int
	err := d.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM download_leases
		WHERE local_location_id = ? AND transfer_finished_at IS NULL AND active_until > ?`,
		id, ToMS(now)).Scan(&n)
	return n, err
}

// LocalLocationUsage sums active bytes by storage kind.
func (d *DB) LocalLocationUsage(ctx context.Context, kind domain.StorageKind) (count int, bytes int64, err error) {
	err = d.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(bytes),0) FROM local_locations
		WHERE storage_kind = ? AND availability = 'active'`, kind).Scan(&count, &bytes)
	return
}

// CountActiveJobsTx counts non-terminal jobs inside a transaction (capacity check).
func CountActiveJobsTx(ctx context.Context, tx DBTX) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM acquisition_jobs
		WHERE state IN ('queued','paused','waiting_rate_limit','retry_wait','running','verifying','publishing','uncertain')`).Scan(&n)
	return n, err
}

// HealthyLocalLocationAny finds a live, healthy location of the given kind for an
// asset (library locations have no TTL).
func (d *DB) HealthyLocalLocationAny(ctx context.Context, assetID domain.AssetID, kind domain.StorageKind, now time.Time) (domain.LocalLocation, error) {
	if kind == domain.StorageEphemeral {
		return scanLocalLocation(d.SQL.QueryRowContext(ctx, `SELECT `+localLocationCols+` FROM local_locations
			WHERE asset_id = ? AND storage_kind = 'ephemeral' AND availability = 'active'
			  AND health_state = 'healthy' AND available_until > ?
			ORDER BY created_at DESC LIMIT 1`, assetID, ToMS(now)))
	}
	return scanLocalLocation(d.SQL.QueryRowContext(ctx, `SELECT `+localLocationCols+` FROM local_locations
		WHERE asset_id = ? AND storage_kind = 'library' AND availability = 'active' AND health_state = 'healthy'
		ORDER BY created_at DESC LIMIT 1`, assetID))
}

// LatestAssetFor returns the newest asset for a track+profile pair.
func (d *DB) LatestAssetFor(ctx context.Context, trackID domain.TrackID, profile domain.ProfileID) (domain.Asset, error) {
	return scanAsset(d.SQL.QueryRowContext(ctx, `SELECT `+assetCols+` FROM assets
		WHERE track_id = ? AND profile_id = ? ORDER BY created_at DESC LIMIT 1`, trackID, profile))
}

// RefreshEphemeralLocation re-activates a location whose path already exists, which is
// what makes re-publishing an asset idempotent: the path is derived from the asset id,
// so a retry after a failed publish or a re-preparation after cleanup targets the same
// file and must update the row rather than collide.
func RefreshEphemeralLocation(ctx context.Context, tx DBTX, rootRef, rel string, bytes int64, sha256hex string, until time.Time) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE local_locations
		SET bytes = ?, sha256 = ?, health_state = 'healthy', availability = 'active',
		    available_until = ?, staging_lease_id = NULL
		WHERE root_ref = ? AND relative_path = ?`,
		bytes, sha256hex, ToMS(until), rootRef, rel)
	return err
}

// ActiveRelativePaths returns the relative paths of every non-removed local location,
// so the janitor can tell referenced bytes from orphans.
func (d *DB) ActiveRelativePaths(ctx context.Context) (map[string]bool, error) {
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT root_ref, relative_path FROM local_locations WHERE availability <> 'removed'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var root, rel string
		if err := rows.Scan(&root, &rel); err != nil {
			return nil, err
		}
		out[rel] = true
	}
	return out, rows.Err()
}
