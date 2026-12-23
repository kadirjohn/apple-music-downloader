// Package seed loads the synthetic demo catalog used by development and tests.
//
// Every track is explicitly authorized (`rights_policies` approved, web and Telegram
// allowed) and sourced from the offline fixture provider. Nothing here contacts Apple
// or any external service; the audio is generated on demand by the fixture provider.
package seed

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/secrets"
)

// demoTrack is one seeded recording.
type demoTrack struct {
	Title      string
	Artist     string
	Album      string
	ExternalID string
	DurationMS int64
	Tags       []string
}

var demoTracks = []demoTrack{
	{"Night Road", "Demo Artist", "Test Sessions", "song:1001", 184000, []string{"instrumental", "2026"}},
	{"Gece Yolu", "Demo Sanatçı", "Demo Kayıtlar", "song:1002", 212000, []string{"turkce", "ambient"}},
	{"İstanbul Şafak", "Demo Sanatçı", "Demo Kayıtlar", "song:1003", 198000, []string{"turkce"}},
	{"Quiet Harbour", "Second Artist", "Coastal", "song:1004", 245000, []string{"instrumental"}},
	{"Paper Lanterns", "Second Artist", "Coastal", "song:1005", 167000, []string{}},
}

// Fixture seeds the demo catalog and returns the number of tracks created. Re-running
// is a no-op because source mapping identity is unique.
func Fixture(ctx context.Context, d *db.DB) (int, error) {
	created := 0
	for _, demo := range demoTracks {
		// Skip tracks already present (idempotent re-seed).
		var existing int
		if err := d.SQL.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM source_mappings WHERE external_id = ?`, demo.ExternalID).Scan(&existing); err != nil {
			return created, err
		}
		if existing > 0 {
			continue
		}
		trackID := domain.TrackID(ids.New(ids.Track))
		mappingID := domain.SourceMappingID(ids.New(ids.SourceMapping))
		policyID := domain.RightsPolicyID(ids.New(ids.RightsPolicy))
		err := d.Tx(ctx, func(tx *sql.Tx) error {
			if err := db.CreateTrack(ctx, tx, domain.Track{
				ID: trackID, Title: demo.Title, Artist: demo.Artist, Album: demo.Album,
				DurationMS: demo.DurationMS,
			}); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO source_mappings (id, track_id, source_id, source_kind, external_id,
				  source_revision, created_at) VALUES (?, ?, 'fixture', 'fixture', ?, 'rev1', ?)`,
				mappingID, trackID, demo.ExternalID, db.NowMS()); err != nil {
				return err
			}
			// Guest permission is granted explicitly on the demo catalogue so the public
			// page has something to serve out of the box. It is a separate column from
			// `allowed_web` on purpose: real policies start closed and an operator opts
			// each one in.
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO rights_policies (id, scope_key, version, status, source_authorization_ref,
				  distribution_authorization_ref, allowed_web, allowed_telegram, allow_local_library_retention,
				  allow_guest_download, reviewed_by, reviewed_at, created_at)
				VALUES (?, ?, 1, 'approved', 'synthetic-fixture',
				  'demo-distribution', 1, 1, 1, 1, 'seed', ?, ?)`,
				policyID, "fixture:"+demo.ExternalID, db.NowMS(), db.NowMS()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO track_rights (track_id, policy_id, approved_source_mapping_id, updated_at)
				VALUES (?, ?, ?, ?)`, trackID, policyID, mappingID, db.NowMS()); err != nil {
				return err
			}
			// A second mapping carrying the Apple Music identity. The *approved source*
			// stays the fixture; this row only lets a pasted music.apple.com link resolve
			// to the same managed track, which is exactly what the guest search does. The
			// external id is derived from the demo's own `song:` fixture id so the link
			// an operator copies matches the record.
			if appleID := strings.TrimPrefix(demo.ExternalID, "song:"); appleID != demo.ExternalID && appleID != "" {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO source_mappings (id, track_id, source_id, source_kind, external_id,
					  storefront_scope, source_revision, created_at)
					VALUES (?, ?, 'apple_music', 'apple_music', ?, 'us', 'apple-ref', ?)`,
					domain.SourceMappingID(ids.New(ids.SourceMapping)), trackID,
					"song:"+appleID, db.NowMS()); err != nil {
					return err
				}
			}
			primary := catalog.SuggestedPrimaryTag(demo.Artist, demo.Title, string(trackID))
			primaryID, err := db.UpsertTag(ctx, tx, domain.TagID(ids.New(ids.Tag)), primary, primary, "auto")
			if err != nil {
				return err
			}
			if err := db.SetPrimaryTag(ctx, tx, trackID, primaryID); err != nil {
				return err
			}
			for _, tag := range demo.Tags {
				slug := catalog.NormalizeTagSlug(tag)
				if slug == "" {
					continue
				}
				tid, err := db.UpsertTag(ctx, tx, domain.TagID(ids.New(ids.Tag)), slug, slug, "manual")
				if err != nil {
					return err
				}
				if err := db.AddTrackTag(ctx, tx, trackID, tid); err != nil {
					return err
				}
			}
			return catalog.EnsureSearchIndexed(ctx, tx, trackID)
		})
		if err != nil {
			return created, fmt.Errorf("seed %s: %w", demo.Title, err)
		}
		created++
	}
	return created, nil
}

// CreateOwner bootstraps the first owner account when the database has no users.
func CreateOwner(ctx context.Context, d *db.DB, username, password string) (bool, error) {
	n, err := d.CountUsers(ctx)
	if err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	if username == "" || password == "" {
		return false, fmt.Errorf("PLATFORM_BOOTSTRAP_OWNER_USER and _PASSWORD are required")
	}
	hash, err := rbac.HashPassword(password)
	if err != nil {
		return false, err
	}
	roleID, err := d.RoleIDByName(ctx, rbac.RoleOwner)
	if err != nil {
		return false, err
	}
	return true, d.Tx(ctx, func(tx *sql.Tx) error {
		return db.CreateUser(ctx, tx, domain.User{
			ID: domain.UserID(ids.New(ids.User)), Username: username,
			UsernameNormalized: db.NormalizeUsername(username), PasswordHash: hash,
			RoleID: roleID, Status: "enabled",
		}, domain.UserLimits{DailyRequestLimit: 200, MaxActiveRequests: 20, MaxBatchTracks: 50})
	})
}

// Ensure secrets stays referenced for future credential seeding.
var _ = secrets.MaskToken
