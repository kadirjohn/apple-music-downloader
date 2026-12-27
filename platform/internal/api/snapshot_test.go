package api

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/queue"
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

// A member watching a running job must be told it is being prepared, and how big the
// file is once known: the stored request state stays `queued` while a worker holds it.
func TestRequestSnapshotReportsLivePreparationAndSize(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "snap3.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	seedSnapshotFixture(t, d)
	for _, q := range []string{
		`UPDATE requests SET state = 'queued' WHERE id = 'req_snap'`,
		`UPDATE assets SET bytes = 4096 WHERE id = 'ast_snap'`,
		`INSERT INTO acquisition_jobs (id,asset_id,sponsor_user_id,enqueue_seq,state,next_attempt_at,created_at,updated_at)
		 VALUES ('job_snap','ast_snap','usr_snap',1,'running',0,0,0)`,
		`INSERT INTO job_requests (job_id,request_id,attached_at) VALUES ('job_snap','req_snap',0)`,
	} {
		if _, err := d.SQL.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	req, err := d.RequestByID(ctx, "req_snap")
	if err != nil {
		t.Fatal(err)
	}
	tracker := queue.NewProgressTracker()
	srv := &Server{DB: d, Now: func() time.Time { return time.Now().UTC() }, Progress: tracker}
	httpReq := httptest.NewRequest("GET", "/requests", nil)

	idle := srv.requestSnapshot(httpReq, req)
	if idle["state"] != domain.RequestQueued || idle["progress_stage"] != nil {
		t.Fatalf("without a live worker the stored state stands, got %v", idle)
	}
	if idle["bytes"] != int64(4096) {
		t.Fatalf("known size must be reported, got %v", idle["bytes"])
	}

	tracker.Set("job_snap", 0.4, "decrypting")
	live := srv.requestSnapshot(httpReq, req)
	if live["state"] != domain.RequestProcessing || live["progress"] != 0.4 || live["progress_stage"] != "decrypting" {
		t.Fatalf("live preparation must be reported, got state=%v progress=%v stage=%v",
			live["state"], live["progress"], live["progress_stage"])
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
