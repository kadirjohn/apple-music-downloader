package db

import (
	"context"
	"testing"
)

// seedCatalog inserts the minimum rows a request needs: a user, track, source
// mapping, rights policy and profile. Shared by the db tests that need FK targets.
func seedCatalog(t *testing.T, d *DB) {
	t.Helper()
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.SQL.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO users (id, username, username_normalized, password_hash, role_id, status, created_at, updated_at)
	      VALUES ('usr_owner','owner','owner','x','rol_owner','enabled',0,0)`)
	exec(`INSERT INTO tracks (id, title, artist, created_at, updated_at) VALUES ('trk_a','T','A',0,0)`)
	exec(`INSERT INTO source_mappings (id, track_id, source_id, source_kind, external_id, created_at)
	      VALUES ('src_a','trk_a','fixture','fixture','t1',0)`)
	exec(`INSERT INTO rights_policies (id, scope_key, version, status, allowed_web, allowed_telegram, created_at)
	      VALUES ('rts_a','scope_a',1,'approved',1,1,0)`)
	exec(`INSERT INTO track_rights (track_id, policy_id, approved_source_mapping_id, updated_at)
	      VALUES ('trk_a','rts_a','src_a',0)`)
}

// seedAsset inserts an asset row directly (FK targets assumed present).
func seedAsset(t *testing.T, d *DB, trackID, assetID string) {
	t.Helper()
	ctx := context.Background()
	seedCatalog(t, d)
	if _, err := d.SQL.ExecContext(ctx, `
		INSERT INTO assets (id, logical_key, track_id, profile_id, source_mapping_id, rights_policy_id, created_at)
		VALUES (?, ?, ?, 'prf_aac_web', 'src_a', 'rts_a', 0)`, assetID, "key_"+assetID, trackID); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
}
