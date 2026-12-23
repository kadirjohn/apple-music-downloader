package api

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// The request snapshot decides whether the UI shows a download button, so it must
// report every storage family the bytes can actually come from. It once queried only
// the ephemeral staging area, which hid the button for requests prepared into the
// persistent library even though the grant endpoint served them fine.
func TestRequestSnapshotReportsLibraryAvailability(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "snap.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	seedSnapshotFixture(t, d)
	req, err := d.RequestByID(ctx, "req_snap")
	if err != nil {
		t.Fatalf("load request: %v", err)
	}

	if err := db.InsertLocalLocation(ctx, d.SQL, domain.LocalLocation{
		ID: "loc_snap_library", AssetID: req.AssetID, StorageKind: domain.StorageLibrary,
		RootRef: "library", RelativePath: "v1/aa/asset.wav", Bytes: 1024, SHA256: "deadbeef",
		HealthState: domain.HealthHealthy, Availability: domain.AvailActive,
	}); err != nil {
		t.Fatalf("insert library location: %v", err)
	}

	now := time.Now().UTC()
	srv := &Server{DB: d, Now: func() time.Time { return now }}
	dto := srv.requestSnapshot(httptest.NewRequest("GET", "/requests", nil), req)

	if got := dto["active_delivery_mode"]; got != domain.ModeLocalLibrary {
		t.Fatalf("library placement must be reported as downloadable, got %v", got)
	}
	avail, ok := dto["availability"].(map[string]any)
	if !ok {
		t.Fatalf("library placement must expose availability, got %v", dto["availability"])
	}
	if _, ok := avail["grant_endpoint"]; !ok {
		t.Fatalf("availability must name the grant endpoint: %v", avail)
	}
}

// A removed library copy must not advertise a download the grant endpoint would refuse.
func TestRequestSnapshotIgnoresRemovedLibraryLocation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "snap2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	seedSnapshotFixture(t, d)
	req, err := d.RequestByID(ctx, "req_snap")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.InsertLocalLocation(ctx, d.SQL, domain.LocalLocation{
		ID: "loc_snap_removed", AssetID: req.AssetID, StorageKind: domain.StorageLibrary,
		RootRef: "library", RelativePath: "v1/bb/gone.wav", Bytes: 1024, SHA256: "beef",
		HealthState: domain.HealthHealthy, Availability: domain.AvailRemoved,
	}); err != nil {
		t.Fatal(err)
	}
	srv := &Server{DB: d, Now: func() time.Time { return time.Now().UTC() }}
	dto := srv.requestSnapshot(httptest.NewRequest("GET", "/requests", nil), req)
	if _, ok := dto["availability"]; ok {
		t.Fatalf("a removed copy must not be offered: %v", dto["availability"])
	}
}

func seedSnapshotFixture(t *testing.T, d *db.DB) {
	t.Helper()
	stmts := []string{
		`INSERT INTO users (id, username, username_normalized, password_hash, role_id, status, created_at, updated_at)
		 VALUES ('usr_snap','snap','snap','x','rol_user','enabled',0,0)`,
		`INSERT INTO tracks (id,title,artist,created_at,updated_at) VALUES ('trk_snap','Snap','Artist',0,0)`,
		`INSERT INTO source_mappings (id,track_id,source_id,source_kind,external_id,created_at)
		 VALUES ('src_snap','trk_snap','fixture','fixture','x',0)`,
		`INSERT INTO rights_policies (id,scope_key,version,status,allowed_web,allowed_telegram,created_at)
		 VALUES ('rts_snap','s',1,'approved',1,1,0)`,
		`INSERT INTO assets (id,logical_key,track_id,profile_id,source_mapping_id,rights_policy_id,state,created_at)
		 VALUES ('ast_snap','k','trk_snap','prf_wav_pcm','src_snap','rts_snap','ready',0)`,
		`INSERT INTO requests (id,user_id,track_id,asset_id,rights_policy_id,destination_kind,
		 delivery_policy_id,delivery_policy_version,delivery_preference,state,resolution_kind,
		 fallback_allowed,created_at,updated_at)
		 VALUES ('req_snap','usr_snap','trk_snap','ast_snap','rts_snap','web','dlp_download_only',1,
		 'web_download','ready','new_acquisition',1,0,0)`,
	}
	for _, q := range stmts {
		if _, err := d.SQL.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}
