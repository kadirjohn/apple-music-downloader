package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// AccessSettingsKey is the single `settings` row that owns the public-access decision.
const AccessSettingsKey = "public_access"

// sanitizeAccess enforces the stored JSON contract. Anything missing or out of range
// resolves to the fail-closed default for that field, so a hand-edited or truncated
// row can never turn guest access on: only an explicit `"login_required": false` does.
func sanitizeAccess(in partialAccess) domain.AccessSettings {
	def := domain.DefaultAccess()
	out := def
	if in.LoginRequired != nil {
		out.LoginRequired = *in.LoginRequired
	}
	if in.GuestMaxActive != nil && *in.GuestMaxActive > 0 {
		out.GuestMaxActive = *in.GuestMaxActive
	}
	if in.GuestDailyLimit != nil && *in.GuestDailyLimit > 0 {
		out.GuestDailyLimit = *in.GuestDailyLimit
	}
	if in.GuestReadyTTLSeconds != nil && *in.GuestReadyTTLSeconds > 0 {
		out.GuestReadyTTLSeconds = *in.GuestReadyTTLSeconds
	}
	if !out.LoginRequired && in.GuestOpenUntil != nil {
		if NowMS() >= *in.GuestOpenUntil {
			out.LoginRequired = true
		} else {
			until := MS(*in.GuestOpenUntil)
			out.GuestOpenUntil = &until
		}
	}
	return out
}

// partialAccess distinguishes "absent" from "false": a pointer per field means a row
// that omits `login_required` keeps the fail-closed default rather than reading false.
type partialAccess struct {
	LoginRequired        *bool  `json:"login_required"`
	GuestMaxActive       *int   `json:"guest_max_active"`
	GuestDailyLimit      *int   `json:"guest_daily_limit"`
	GuestReadyTTLSeconds *int   `json:"guest_ready_ttl_seconds"`
	GuestOpenUntil       *int64 `json:"guest_open_until,omitempty"`
}

// AccessSettings reads the current public-access policy. An absent row is not an
// error and never writes: a GET must not have side effects, and a fresh database
// must read as login-required.
func (d *DB) AccessSettings(ctx context.Context) (domain.AccessSettings, error) {
	return accessSettingsTx(ctx, d.SQL)
}

// accessSettingsTx reads inside a transaction so a caller can admit against exactly
// the policy it just read.
func accessSettingsTx(ctx context.Context, q DBTX) (domain.AccessSettings, error) {
	var raw string
	var version int64
	err := q.QueryRowContext(ctx,
		`SELECT value_json, version FROM settings WHERE key = ?`, AccessSettingsKey).Scan(&raw, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.DefaultAccess(), nil
	}
	if err != nil {
		return domain.DefaultAccess(), err
	}
	var in partialAccess
	// Malformed JSON must not open access: fall back to the default with the stored
	// version, so an operator's next PUT still knows what it is replacing.
	if jsonErr := json.Unmarshal([]byte(raw), &in); jsonErr != nil {
		def := domain.DefaultAccess()
		def.Version = version
		return def, nil
	}
	out := sanitizeAccess(in)
	out.Version = version
	return out, nil
}

// AccessSettingsTx is the transaction-scoped reader for admission and delivery checks.
func AccessSettingsTx(ctx context.Context, tx DBTX) (domain.AccessSettings, error) {
	return accessSettingsTx(ctx, tx)
}

// SetAccessSettings writes the policy under a compare-and-swap on `version` and
// returns the stored result. expectedVersion == 0 means "create or replace whatever is
// there" and is only used when no row exists yet; any other value must match or the
// caller gets ErrStaleVersion.
func (d *DB) SetAccessSettings(ctx context.Context, in domain.AccessSettings, actor string, expectedVersion int64) (domain.AccessSettings, error) {
	out := domain.AccessSettings{}
	err := d.Tx(ctx, func(tx *sql.Tx) error {
		now := time.Now().UTC()
		var current int64
		err := tx.QueryRowContext(ctx, `SELECT version FROM settings WHERE key = ?`, AccessSettingsKey).Scan(&current)
		exists := true
		if errors.Is(err, sql.ErrNoRows) {
			exists = false
			current = 0
			err = nil
		}
		if err != nil {
			return err
		}
		if expectedVersion != current {
			return ErrStaleVersion
		}
		next := current + 1
		var openUntil *int64
		if !in.LoginRequired && in.GuestOpenUntil != nil {
			ms := ToMS(*in.GuestOpenUntil)
			openUntil = &ms
		}
		payload, mErr := json.Marshal(partialAccess{
			GuestOpenUntil:       openUntil,
			LoginRequired:        &in.LoginRequired,
			GuestMaxActive:       &in.GuestMaxActive,
			GuestDailyLimit:      &in.GuestDailyLimit,
			GuestReadyTTLSeconds: &in.GuestReadyTTLSeconds,
		})
		if mErr != nil {
			return mErr
		}
		if exists {
			if _, err := tx.ExecContext(ctx, `
				UPDATE settings SET value_json = ?, version = ?, updated_by = ?, updated_at = ?
				WHERE key = ?`, string(payload), next, actor, ToMS(now), AccessSettingsKey); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO settings (key, value_json, version, updated_by, updated_at)
				VALUES (?, ?, ?, ?, ?)`, AccessSettingsKey, string(payload), next, actor, ToMS(now)); err != nil {
				return err
			}
		}
		// The guest session generation is bumped with every access change, so a cookie
		// minted before a close/reopen cycle cannot be replayed after it. It lives in its
		// own settings row so the access payload stays exactly the documented shape.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO settings (key, value_json, version, updated_by, updated_at)
			VALUES ('guest_generation', '0', 1, ?, ?)
			ON CONFLICT(key) DO UPDATE SET version = version + 1, updated_by = excluded.updated_by,
			  updated_at = excluded.updated_at`, actor, ToMS(now)); err != nil {
			return err
		}
		out = in
		out.Version = next
		return nil
	})
	return out, err
}

// GuestGeneration returns the monotonic guest session generation. Every access
// settings write bumps it; sessions carry the generation they were minted under.
func (d *DB) GuestGeneration(ctx context.Context) (int64, error) {
	var v int64
	err := d.SQL.QueryRowContext(ctx, `SELECT version FROM settings WHERE key = 'guest_generation'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return v, err
}

// GuestGenerationTx is the transaction-scoped variant.
func GuestGenerationTx(ctx context.Context, tx DBTX) (int64, error) {
	var v int64
	err := tx.QueryRowContext(ctx, `SELECT version FROM settings WHERE key = 'guest_generation'`).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return v, err
}

// CountGuestEligibleTracks reports how many tracks could actually be served to a
// guest right now: active, web-permitted, guest-permitted and not expired. The admin
// screen shows this next to the toggle so opening access with zero eligible tracks is
// visible before it is saved, not after a visitor fails.
//
// The mapping and profile checks mirror the admission-time eligibility check, so this
// count is the number of tracks a visitor would actually see, not an optimistic upper
// bound.
func (d *DB) CountGuestEligibleTracks(ctx context.Context, now time.Time) (int, error) {
	var n int
	err := d.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM tracks t
		JOIN track_rights tr ON tr.track_id = t.id
		JOIN rights_policies rp ON rp.id = tr.policy_id
		JOIN source_mappings sm ON sm.id = tr.approved_source_mapping_id AND sm.track_id = t.id
		WHERE t.status = 'active' AND rp.status = 'approved' AND rp.allowed_web = 1
		  AND rp.allow_guest_download = 1 AND (rp.expires_at IS NULL OR rp.expires_at > ?)`,
		ToMS(now)).Scan(&n)
	return n, err
}
