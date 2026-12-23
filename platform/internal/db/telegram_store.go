package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

const telegramLocationCols = `id, asset_id, bot_id, COALESCE(source_target_id,''), chat_id, message_id,
	media_kind, file_id, file_unique_id, health_state, last_verified_at, failures, created_at`

func scanTelegramLocation(row interface{ Scan(...any) error }) (domain.TelegramLocation, error) {
	var l domain.TelegramLocation
	var verified sql.NullInt64
	var created int64
	err := row.Scan(&l.ID, &l.AssetID, &l.BotID, &l.SourceTargetID, &l.ChatID, &l.MessageID,
		&l.MediaKind, &l.FileID, &l.FileUniqueID, &l.HealthState, &verified, &l.Failures, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	if err != nil {
		return l, err
	}
	l.CreatedAt = MS(created)
	l.LastVerifiedAt = MSFromNull(verified)
	return l, nil
}

// ObjectLocation is a remote object-store reference.
type ObjectLocation struct {
	ID             domain.LocationID
	AssetID        domain.AssetID
	BackendID      string
	BucketRef      string
	ObjectKey      string
	VersionID      string
	Bytes          int64
	SHA256         string
	HealthState    domain.LocationHealth
	LastVerifiedAt *time.Time
	LastErrorCode  string
	CreatedAt      time.Time
}

const objectLocationCols = `id, asset_id, backend_id, bucket_ref, object_key, version_id, bytes,
	sha256, health_state, last_verified_at, last_error_code, created_at`

func scanObjectLocation(row interface{ Scan(...any) error }) (ObjectLocation, error) {
	var o ObjectLocation
	var verified sql.NullInt64
	var created int64
	err := row.Scan(&o.ID, &o.AssetID, &o.BackendID, &o.BucketRef, &o.ObjectKey, &o.VersionID,
		&o.Bytes, &o.SHA256, &o.HealthState, &verified, &o.LastErrorCode, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return o, ErrNotFound
	}
	if err != nil {
		return o, err
	}
	o.CreatedAt = MS(created)
	o.LastVerifiedAt = MSFromNull(verified)
	return o, nil
}

// HealthyTelegramLocationForBot finds a usable native reference for one bot.
func (d *DB) HealthyTelegramLocationForBot(ctx context.Context, assetID domain.AssetID, botID domain.BotID) (domain.TelegramLocation, error) {
	return scanTelegramLocation(d.SQL.QueryRowContext(ctx, `SELECT `+telegramLocationCols+` FROM telegram_locations
		WHERE asset_id = ? AND bot_id = ? AND health_state = 'healthy'
		ORDER BY last_verified_at DESC LIMIT 1`, assetID, botID))
}

// InsertTelegramLocation records a native receipt. Re-sending the same message for the
// same asset (a retry, or a cache hit against an existing reference) refreshes that
// row instead of inserting a duplicate, which the unique index would reject anyway.
func InsertTelegramLocation(ctx context.Context, tx DBTX, l domain.TelegramLocation) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO telegram_locations (id, asset_id, bot_id, source_target_id, chat_id, message_id,
		  media_kind, file_id, file_unique_id, health_state, last_verified_at, failures, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(bot_id, chat_id, message_id) DO UPDATE SET
		  asset_id = excluded.asset_id, media_kind = excluded.media_kind,
		  file_id = excluded.file_id, file_unique_id = excluded.file_unique_id,
		  health_state = excluded.health_state, last_verified_at = excluded.last_verified_at,
		  failures = 0`,
		l.ID, l.AssetID, l.BotID, nullIfEmpty(string(l.SourceTargetID)), l.ChatID, l.MessageID,
		l.MediaKind, l.FileID, l.FileUniqueID, orHealth(l.HealthState), NullMS(l.LastVerifiedAt),
		l.Failures, NowMS())
	return err
}

// SetTelegramLocationHealth updates a native reference's health.
func (d *DB) SetTelegramLocationHealth(ctx context.Context, id domain.TGLocation, h domain.LocationHealth) error {
	_, err := d.SQL.ExecContext(ctx, `UPDATE telegram_locations SET health_state = ? WHERE id = ?`, string(h), id)
	return err
}

// MarkStaleTelegramLocationsSuspect downgrades healthy native references whose last
// successful verification is older than cutoff. It never marks them missing: only a
// failed send proves a reference is unusable.
func (d *DB) MarkStaleTelegramLocationsSuspect(ctx context.Context, cutoff time.Time) (int, error) {
	res, err := d.SQL.ExecContext(ctx, `
		UPDATE telegram_locations SET health_state = 'suspect'
		WHERE health_state = 'healthy'
		  AND (last_verified_at IS NULL OR last_verified_at < ?)`, ToMS(cutoff))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
