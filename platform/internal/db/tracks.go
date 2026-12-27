package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

const trackCols = `id, title, artist, album, artwork_url, release_date, disc_number, track_number, duration_ms, isrc, status, created_at, updated_at`

func scanTrack(row interface{ Scan(...any) error }) (domain.Track, error) {
	var t domain.Track
	var created, updated int64
	err := row.Scan(&t.ID, &t.Title, &t.Artist, &t.Album, &t.ArtworkURL, &t.ReleaseDate, &t.DiscNumber,
		&t.TrackNumber, &t.DurationMS, &t.ISRC, &t.Status, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.CreatedAt, t.UpdatedAt = MS(created), MS(updated)
	return t, nil
}

// CreateTrack inserts a canonical track.
func CreateTrack(ctx context.Context, tx DBTX, t domain.Track) error {
	now := NowMS()
	if t.Status == "" {
		t.Status = "active"
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO tracks (id, title, artist, album, artwork_url, release_date, disc_number, track_number,
		 duration_ms, isrc, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Title, t.Artist, t.Album, t.ArtworkURL, t.ReleaseDate, t.DiscNumber, t.TrackNumber,
		t.DurationMS, t.ISRC, t.Status, now, now)
	return err
}

// UpdateTrackFields applies an admin metadata edit.
func (d *DB) UpdateTrackFields(ctx context.Context, t domain.Track) error {
	res, err := d.SQL.ExecContext(ctx, `
		UPDATE tracks SET title = ?, artist = ?, album = ?, release_date = ?, disc_number = ?,
		 track_number = ?, duration_ms = ?, isrc = ?, status = ?, updated_at = ?
		WHERE id = ?`,
		t.Title, t.Artist, t.Album, t.ReleaseDate, t.DiscNumber, t.TrackNumber,
		t.DurationMS, t.ISRC, t.Status, NowMS(), t.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TrackByID fetches one track.
func (d *DB) TrackByID(ctx context.Context, id domain.TrackID) (domain.Track, error) {
	return scanTrack(d.SQL.QueryRowContext(ctx, `SELECT `+trackCols+` FROM tracks WHERE id = ?`, id))
}

// TracksByIDs fetches several tracks, preserving no particular order.
func (d *DB) TracksByIDs(ctx context.Context, ids []domain.TrackID) (map[domain.TrackID]domain.Track, error) {
	out := make(map[domain.TrackID]domain.Track, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+trackCols+` FROM tracks WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		out[t.ID] = t
	}
	return out, rows.Err()
}

// ListTracks pages the managed catalog.
func (d *DB) ListTracks(ctx context.Context, limit, offset int) ([]domain.Track, int, error) {
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM tracks`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT `+trackCols+` FROM tracks ORDER BY artist, title, id LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.Track{}
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

// -- source mappings ---------------------------------------------------------

const mappingCols = `id, track_id, source_id, source_kind, external_id, storefront_scope,
	canonical_url, source_revision, metadata_checked_at`

func scanMapping(row interface{ Scan(...any) error }) (domain.SourceMapping, error) {
	var m domain.SourceMapping
	var checked sql.NullInt64
	err := row.Scan(&m.ID, &m.TrackID, &m.SourceID, &m.SourceKind, &m.ExternalID,
		&m.StorefrontScope, &m.CanonicalURL, &m.SourceRevision, &checked)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	if err != nil {
		return m, err
	}
	m.MetadataCheckedAt = MSFromNull(checked)
	return m, nil
}

// CreateSourceMapping inserts a mapping; a duplicate identity returns the existing
// mapping instead of failing, so re-importing a link is idempotent.
func (d *DB) CreateSourceMapping(ctx context.Context, m domain.SourceMapping) (domain.SourceMapping, bool, error) {
	now := NowMS()
	_, err := d.SQL.ExecContext(ctx, `
		INSERT INTO source_mappings (id, track_id, source_id, source_kind, external_id,
		 storefront_scope, canonical_url, source_revision, metadata_checked_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.TrackID, m.SourceID, m.SourceKind, m.ExternalID,
		m.StorefrontScope, m.CanonicalURL, m.SourceRevision, NullMS(m.MetadataCheckedAt), now)
	if err != nil {
		if IsUniqueViolation(err) {
			existing, getErr := d.SourceMappingByExternal(ctx, m.SourceID, m.SourceKind, m.ExternalID, m.StorefrontScope)
			return existing, false, getErr
		}
		return m, false, err
	}
	return m, true, nil
}

// SourceMappingByExternal resolves a link identity to its mapping.
func (d *DB) SourceMappingByExternal(ctx context.Context, sourceID, kind, externalID, storefront string) (domain.SourceMapping, error) {
	return scanMapping(d.SQL.QueryRowContext(ctx, `SELECT `+mappingCols+` FROM source_mappings
		WHERE source_id = ? AND source_kind = ? AND external_id = ? AND storefront_scope = ?`,
		sourceID, kind, externalID, storefront))
}

// SourceMappingByID fetches one mapping.
func (d *DB) SourceMappingByID(ctx context.Context, id domain.SourceMappingID) (domain.SourceMapping, error) {
	return scanMapping(d.SQL.QueryRowContext(ctx, `SELECT `+mappingCols+` FROM source_mappings WHERE id = ?`, id))
}

// MappingsForTrack lists all source mappings of a track.
func (d *DB) MappingsForTrack(ctx context.Context, id domain.TrackID) ([]domain.SourceMapping, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+mappingCols+` FROM source_mappings WHERE track_id = ? ORDER BY created_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.SourceMapping{}
	for rows.Next() {
		m, err := scanMapping(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// -- tags --------------------------------------------------------------------

// TagWithPrimary lists hashtags for a track.
func (d *DB) TagsForTrack(ctx context.Context, id domain.TrackID) ([]TagRow, error) {
	rows, err := d.SQL.QueryContext(ctx, `
		SELECT t.id, t.label, t.normalized_slug, t.origin, tt.is_primary
		FROM track_tags tt JOIN tags t ON t.id = tt.tag_id
		WHERE tt.track_id = ? ORDER BY tt.is_primary DESC, t.normalized_slug`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TagRow{}
	for rows.Next() {
		var tr TagRow
		var primary int
		if err := rows.Scan(&tr.ID, &tr.Label, &tr.Slug, &tr.Origin, &primary); err != nil {
			return nil, err
		}
		tr.Primary = primary == 1
		out = append(out, tr)
	}
	return out, rows.Err()
}

// TagRow is one tag attached to a track.
type TagRow struct {
	ID      domain.TagID
	Label   string
	Slug    string
	Origin  string
	Primary bool
}

// UpsertTag inserts a tag by slug, returning it whether or not it existed.
func UpsertTag(ctx context.Context, tx DBTX, id domain.TagID, label, slug, origin string) (domain.TagID, error) {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO tags (id, label, normalized_slug, origin, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(normalized_slug) DO NOTHING`, id, label, slug, origin, NowMS())
	if err != nil {
		return "", err
	}
	var got string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM tags WHERE normalized_slug = ?`, slug).Scan(&got); err != nil {
		return "", err
	}
	return domain.TagID(got), nil
}

// SetPrimaryTag atomically replaces the primary tag of a track, keeping the previous
// slug as a searchable alias so old links keep resolving.
func SetPrimaryTag(ctx context.Context, tx DBTX, trackID domain.TrackID, tagID domain.TagID) error {
	if _, err := tx.ExecContext(ctx, `UPDATE track_tags SET is_primary = 0 WHERE track_id = ?`, trackID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO track_tags (track_id, tag_id, is_primary) VALUES (?, ?, 1)
		ON CONFLICT(track_id, tag_id) DO UPDATE SET is_primary = 1`, trackID, tagID)
	return err
}

// AddTrackTag attaches a secondary tag.
func AddTrackTag(ctx context.Context, tx DBTX, trackID domain.TrackID, tagID domain.TagID) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO track_tags (track_id, tag_id, is_primary) VALUES (?, ?, 0)
		ON CONFLICT(track_id, tag_id) DO NOTHING`, trackID, tagID)
	return err
}

// RemoveTrackTag detaches a tag.
func (d *DB) RemoveTrackTag(ctx context.Context, trackID domain.TrackID, tagID domain.TagID) error {
	_, err := d.SQL.ExecContext(ctx, `DELETE FROM track_tags WHERE track_id = ? AND tag_id = ?`, trackID, tagID)
	return err
}

// TrackIDByTagSlug resolves a hashtag to a track.
func (d *DB) TrackIDByTagSlug(ctx context.Context, slug string) (domain.TrackID, error) {
	var id string
	err := d.SQL.QueryRowContext(ctx, `
		SELECT tt.track_id FROM track_tags tt JOIN tags t ON t.id = tt.tag_id
		WHERE t.normalized_slug = ?`, slug).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return domain.TrackID(id), err
}

// -- track rights ------------------------------------------------------------

// TrackRights is a track's currently approved rights policy and source mapping.
type TrackRights struct {
	TrackID               domain.TrackID
	PolicyID              domain.RightsPolicyID
	ApprovedSourceMapping domain.SourceMappingID
}

// RightsForTrack returns the approved rights binding for a track.
func (d *DB) RightsForTrack(ctx context.Context, id domain.TrackID) (TrackRights, error) {
	var r TrackRights
	err := d.SQL.QueryRowContext(ctx, `
		SELECT track_id, policy_id, approved_source_mapping_id FROM track_rights WHERE track_id = ?`, id).
		Scan(&r.TrackID, &r.PolicyID, &r.ApprovedSourceMapping)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// UpsertTrackRights binds a track to an approved policy and source mapping.
func UpsertTrackRights(ctx context.Context, tx DBTX, r TrackRights) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO track_rights (track_id, policy_id, approved_source_mapping_id, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(track_id) DO UPDATE SET
			policy_id = excluded.policy_id,
			approved_source_mapping_id = excluded.approved_source_mapping_id,
			updated_at = excluded.updated_at`, r.TrackID, r.PolicyID, r.ApprovedSourceMapping, NowMS())
	return err
}

// -- rights policies ---------------------------------------------------------

const policyCols = `id, scope_key, version, status, source_authorization_ref,
	distribution_authorization_ref, allowed_web, allowed_telegram, allow_remote_retention,
	allow_local_library_retention, allow_guest_download, expires_at, reviewed_by, reviewed_at`

func scanPolicy(row interface{ Scan(...any) error }) (domain.RightsPolicy, error) {
	var p domain.RightsPolicy
	var web, tg, remote, lib, guest int
	var expires, reviewed sql.NullInt64
	var reviewedBy string
	err := row.Scan(&p.ID, &p.ScopeKey, &p.Version, &p.Status, &p.SourceAuthorizationRef,
		&p.DistributionAuthorizationRef, &web, &tg, &remote, &lib, &guest, &expires, &reviewedBy, &reviewed)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	p.AllowedWeb, p.AllowedTelegram = web == 1, tg == 1
	p.AllowRemoteRetention, p.AllowLocalLibraryRetention = remote == 1, lib == 1
	p.AllowGuestDownload = guest == 1
	p.ExpiresAt, p.ReviewedAt = MSFromNull(expires), MSFromNull(reviewed)
	p.ReviewedBy = reviewedBy
	return p, nil
}

// CreateRightsPolicy inserts a new policy version.
// ReviseRightsPolicy inserts a new policy version and makes it the governing one.
//
// Rights are versioned for history, but consumers — guest visibility, member eligibility,
// delivery — reach a policy through `track_rights.policy_id`, not through the highest
// version number. Inserting a revision without repointing those rows meant an edited
// policy changed nothing: the screen said "saved" and the catalog served the old answer.
// Both statements run in one transaction so no track is ever left pointing at the old
// version after a successful save.
func (d *DB) ReviseRightsPolicy(ctx context.Context, priorID domain.RightsPolicyID, next domain.RightsPolicy) error {
	return d.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO rights_policies (id, scope_key, version, status, source_authorization_ref,
			 distribution_authorization_ref, allowed_web, allowed_telegram, allow_remote_retention,
			 allow_local_library_retention, allow_guest_download, notes, expires_at, reviewed_by,
			 reviewed_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?)`,
			next.ID, next.ScopeKey, next.Version, next.Status, next.SourceAuthorizationRef,
			next.DistributionAuthorizationRef, boolInt(next.AllowedWeb), boolInt(next.AllowedTelegram),
			boolInt(next.AllowRemoteRetention), boolInt(next.AllowLocalLibraryRetention),
			boolInt(next.AllowGuestDownload),
			NullMS(next.ExpiresAt), next.ReviewedBy, NullMS(next.ReviewedAt), NowMS(),
		); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx,
			`UPDATE track_rights SET policy_id = ? WHERE policy_id = ?`, next.ID, priorID)
		return err
	})
}

func (d *DB) CreateRightsPolicy(ctx context.Context, p domain.RightsPolicy) error {
	_, err := d.SQL.ExecContext(ctx, `
		INSERT INTO rights_policies (id, scope_key, version, status, source_authorization_ref,
		 distribution_authorization_ref, allowed_web, allowed_telegram, allow_remote_retention,
		 allow_local_library_retention, allow_guest_download, notes, expires_at, reviewed_by,
		 reviewed_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?)`,
		p.ID, p.ScopeKey, p.Version, p.Status, p.SourceAuthorizationRef,
		p.DistributionAuthorizationRef, boolInt(p.AllowedWeb), boolInt(p.AllowedTelegram),
		boolInt(p.AllowRemoteRetention), boolInt(p.AllowLocalLibraryRetention),
		boolInt(p.AllowGuestDownload),
		NullMS(p.ExpiresAt), p.ReviewedBy, NullMS(p.ReviewedAt), NowMS())
	return err
}

// RightsPolicyByID fetches one policy version.
func (d *DB) RightsPolicyByID(ctx context.Context, id domain.RightsPolicyID) (domain.RightsPolicy, error) {
	return scanPolicy(d.SQL.QueryRowContext(ctx, `SELECT `+policyCols+` FROM rights_policies WHERE id = ?`, id))
}

// LatestPolicyForScope returns the highest-version policy for a scope key, regardless
// of status.
func (d *DB) LatestPolicyForScope(ctx context.Context, scopeKey string) (domain.RightsPolicy, error) {
	return scanPolicy(d.SQL.QueryRowContext(ctx, `SELECT `+policyCols+` FROM rights_policies
		WHERE scope_key = ? ORDER BY version DESC LIMIT 1`, scopeKey))
}

// SetPolicyStatus transitions a policy version (review approve / revoke / expire).
func (d *DB) SetPolicyStatus(ctx context.Context, tx DBTX, id domain.RightsPolicyID, status domain.RightsStatus, reviewedBy string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE rights_policies SET status = ?, reviewed_by = ?, reviewed_at = ? WHERE id = ?`,
		status, reviewedBy, NowMS(), id)
	return err
}

// ListRightsPolicies pages rights policies.
//
// This lists the rows themselves rather than "the newest version per scope": the live
// policy for a track is whichever one `track_rights.policy_id` points at, not the highest
// version number, so filtering by MAX(version) would hide the row that actually decides an
// answer and show an orphan that nothing references.
func (d *DB) ListRightsPolicies(ctx context.Context, limit, offset int) ([]domain.RightsPolicy, int, error) {
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM rights_policies`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+policyCols+` FROM rights_policies
		ORDER BY created_at DESC, scope_key LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.RightsPolicy{}
	for rows.Next() {
		p, err := scanPolicy(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, p)
	}
	return out, total, rows.Err()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// -- transaction-scoped lookups used by request admission ---------------------

// TrackByIDInTx fetches a track inside a transaction.
func TrackByIDInTx(ctx context.Context, tx DBTX, id domain.TrackID) (domain.Track, error) {
	return scanTrack(tx.QueryRowContext(ctx, `SELECT `+trackCols+` FROM tracks WHERE id = ?`, id))
}

// RightsForTrackTx returns the approved rights binding inside a transaction.
func RightsForTrackTx(ctx context.Context, tx DBTX, id domain.TrackID) (TrackRights, error) {
	var r TrackRights
	err := tx.QueryRowContext(ctx, `
		SELECT track_id, policy_id, approved_source_mapping_id FROM track_rights WHERE track_id = ?`, id).
		Scan(&r.TrackID, &r.PolicyID, &r.ApprovedSourceMapping)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// RightsPolicyByIDTx fetches a policy version inside a transaction.
func RightsPolicyByIDTx(ctx context.Context, tx DBTX, id domain.RightsPolicyID) (domain.RightsPolicy, error) {
	return scanPolicy(tx.QueryRowContext(ctx, `SELECT `+policyCols+` FROM rights_policies WHERE id = ?`, id))
}

// SourceMappingByIDTx fetches a mapping inside a transaction.
func SourceMappingByIDTx(ctx context.Context, tx DBTX, id domain.SourceMappingID) (domain.SourceMapping, error) {
	return scanMapping(tx.QueryRowContext(ctx, `SELECT `+mappingCols+` FROM source_mappings WHERE id = ?`, id))
}

// -- quality profiles --------------------------------------------------------

const profileCols = `id, code, source_id, display_name, expected_codec, expected_container, quality_json, version, enabled`

func scanProfile(row interface{ Scan(...any) error }) (domain.QualityProfile, error) {
	var p domain.QualityProfile
	var enabled int
	err := row.Scan(&p.ID, &p.Code, &p.SourceID, &p.DisplayName, &p.ExpectedCodec, &p.ExpectedContainer,
		&p.QualityJSON, &p.Version, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	p.Enabled = enabled == 1
	return p, nil
}

// ProfileByIDTx fetches a quality profile inside a transaction.
func ProfileByIDTx(ctx context.Context, tx DBTX, id domain.ProfileID) (domain.QualityProfile, error) {
	return scanProfile(tx.QueryRowContext(ctx, `SELECT `+profileCols+` FROM quality_profiles WHERE id = ?`, id))
}

// ProfileByID fetches a quality profile.
func (d *DB) ProfileByID(ctx context.Context, id domain.ProfileID) (domain.QualityProfile, error) {
	return scanProfile(d.SQL.QueryRowContext(ctx, `SELECT `+profileCols+` FROM quality_profiles WHERE id = ?`, id))
}

// ListProfiles lists quality profiles for the catalog API.
func (d *DB) ListProfiles(ctx context.Context) ([]domain.QualityProfile, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+profileCols+` FROM quality_profiles ORDER BY display_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.QualityProfile{}
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListEnabledProfilesForSource returns generic profiles and profiles whose
// allowlist contains sourceID. Apple Music therefore never selects the existing
// WAV profile, while fixture, upload and licensed-remote tracks keep using it.
func (d *DB) ListEnabledProfilesForSource(ctx context.Context, sourceID string) ([]domain.QualityProfile, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+profileCols+` FROM quality_profiles
		WHERE enabled = 1 ORDER BY display_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.QualityProfile{}
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		if p.SupportsSource(sourceID) {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// -- delivery policies & storage policy --------------------------------------

// DeliveryPolicy is an admin-managed preset row.
type DeliveryPolicy struct {
	ID            string
	Name          string
	Preset        domain.Preset
	Capabilities  []domain.DeliveryMode
	AllowFallback bool
	Version       int64
	Enabled       bool
}

// DeliveryPolicyByIDTx fetches a delivery policy inside a transaction.
func DeliveryPolicyByIDTx(ctx context.Context, tx DBTX, id string) (DeliveryPolicy, error) {
	var p DeliveryPolicy
	var capsJSON string
	var allowFallback, enabled int
	err := tx.QueryRowContext(ctx, `
		SELECT id, name, mode_preset, ordered_capabilities_json, allow_fallback, version, enabled
		FROM delivery_policies WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.Preset, &capsJSON, &allowFallback, &p.Version, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	p.AllowFallback, p.Enabled = allowFallback == 1, enabled == 1
	_ = jsonUnmarshalModes(capsJSON, &p.Capabilities)
	return p, nil
}

// StoragePolicyRow is the singleton admin storage policy.
// StoragePolicyRow is the singleton storage policy. Its JSON tags are the API
// contract: the admin storage page reads `preset`, `capabilities` and `version`, and a
// Go field name here silently blanks the preset selection in the UI.
type StoragePolicyRow struct {
	Preset               domain.Preset         `json:"preset"`
	Capabilities         []domain.DeliveryMode `json:"capabilities"`
	AllowFallback        bool                  `json:"allow_fallback"`
	ConsentRequired      bool                  `json:"fallback_consent_required"`
	EphemeralTTLSec      int64                 `json:"ephemeral_ttl_seconds"`
	GrantTTLSec          int64                 `json:"grant_ttl_seconds"`
	LibraryEnabled       bool                  `json:"library_enabled"`
	LibraryRetentionDays int64                 `json:"library_retention_days"`
	Version              int64                 `json:"version"`
	UpdatedBy            string                `json:"updated_by"`
	UpdatedAt            time.Time             `json:"updated_at"`
}

// StoragePolicy returns the current storage policy.
func (d *DB) StoragePolicy(ctx context.Context) (StoragePolicyRow, error) {
	var p StoragePolicyRow
	var capsJSON string
	var fallback, consent, lib int
	var updated int64
	err := d.SQL.QueryRowContext(ctx, `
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

// SetStoragePolicy writes the policy with CAS on expectedVersion.
func (d *DB) SetStoragePolicy(ctx context.Context, p StoragePolicyRow, expectedVersion int64) (int64, error) {
	caps, err := jsonMarshalModes(p.Capabilities)
	if err != nil {
		return 0, err
	}
	var newVersion int64
	err = d.Tx(ctx, func(tx *sql.Tx) error {
		var current int64
		if err := tx.QueryRowContext(ctx, `SELECT version FROM storage_policy WHERE singleton_id = 1`).Scan(&current); err != nil {
			return err
		}
		if expectedVersion > 0 && expectedVersion != current {
			return ErrStaleVersion
		}
		newVersion = current + 1
		_, err := tx.ExecContext(ctx, `
			UPDATE storage_policy SET preset = ?, ordered_capabilities_json = ?, allow_fallback = ?,
			  fallback_consent_required = ?, ephemeral_ttl_seconds = ?, grant_ttl_seconds = ?,
			  library_enabled = ?, library_retention_days = ?, version = ?, updated_by = ?, updated_at = ?
			WHERE singleton_id = 1`,
			string(p.Preset), mustJSON(caps), boolInt(p.AllowFallback), boolInt(p.ConsentRequired),
			p.EphemeralTTLSec, p.GrantTTLSec, boolInt(p.LibraryEnabled), p.LibraryRetentionDays,
			newVersion, p.UpdatedBy, NowMS())
		return err
	})
	return newVersion, err
}

func mustJSON(s string) string {
	if s == "" {
		return "[]"
	}
	return s
}

// UpdateTrackFieldsInTx applies an admin metadata edit inside a transaction.
func UpdateTrackFieldsInTx(ctx context.Context, tx DBTX, t domain.Track) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE tracks SET title = ?, artist = ?, album = ?, release_date = ?, disc_number = ?,
		 track_number = ?, duration_ms = ?, isrc = ?, status = ?, updated_at = ?
		WHERE id = ?`,
		t.Title, t.Artist, t.Album, t.ReleaseDate, t.DiscNumber, t.TrackNumber,
		t.DurationMS, t.ISRC, t.Status, NowMS(), t.ID)
	return err
}
