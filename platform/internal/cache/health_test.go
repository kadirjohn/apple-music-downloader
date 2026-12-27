package cache_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/cache"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// A file deleted behind the platform's back is detected and marked missing, so
// delivery stops promising it and the UI can offer to re-prepare.
func TestMissingFileDetected(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Vanishing", "Artist", "song:vanish", "")
	user := env.CreateUser("v", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	loc := mustLiveLocation(t, env)
	// Delete the bytes without telling the database.
	if err := os.Remove(filepath.Join(env.Staging.Root(), loc.RelativePath)); err != nil {
		t.Fatal(err)
	}

	checker := &cache.Checker{DB: env.DB, Staging: env.Staging, Now: env.Now, Logger: env.Logger}
	res, err := checker.CheckLocalLocations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Missing != 1 {
		t.Fatalf("expected one missing location, got %+v", res)
	}
	after, err := env.DB.LocalLocationByID(context.Background(), loc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.HealthState != domain.HealthMissing {
		t.Fatalf("health state = %s, want missing", after.HealthState)
	}
}

// A healthy file stays healthy and is not touched.
func TestHealthyFileStaysHealthy(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Stays", "Artist", "song:stays", "")
	user := env.CreateUser("s", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	checker := &cache.Checker{DB: env.DB, Staging: env.Staging, Now: env.Now, Logger: env.Logger}
	res, err := checker.CheckLocalLocations(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Healthy != 1 || res.Missing != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
}

// A Telegram reference that has not been verified within the window becomes suspect,
// never missing: only a failed send proves it is gone.
func TestStaleTelegramReferenceBecomesSuspect(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	// Seed a bot, a location row and an old verification timestamp.
	if _, err := env.DB.SQL.Exec(`INSERT INTO telegram_bots
		(id, telegram_bot_user_id, username, display_name, token_ciphertext, key_version, status, enabled, created_at)
		VALUES ('tgb_h','1','b','B','ct',1,'active',1,0)`); err != nil {
		t.Fatal(err)
	}
	var assetID string
	if err := env.DB.SQL.QueryRow(`SELECT id FROM assets LIMIT 1`).Scan(&assetID); err != nil {
		// No asset yet: admit one first.
		track := env.AddTrack("Native", "Artist", "song:native", "")
		user := env.CreateUser("n", "user")
		out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
		if err != nil {
			t.Fatal(err)
		}
		assetID = string(out.Request.AssetID)
	}
	old := env.Start.Add(-30 * 24 * time.Hour).UnixMilli()
	if _, err := env.DB.SQL.Exec(`INSERT INTO telegram_locations
		(id, asset_id, bot_id, chat_id, message_id, media_kind, file_id, file_unique_id,
		 health_state, last_verified_at, failures, created_at)
		VALUES ('tgl_h', ?, 'tgb_h', '-100', 1, 'document', 'fid', 'uniq', 'healthy', ?, 0, 0)`,
		assetID, old); err != nil {
		t.Fatal(err)
	}

	checker := &cache.Checker{DB: env.DB, Staging: env.Staging, Now: env.Now, Logger: env.Logger}
	n, err := checker.MarkTelegramSuspect(ctx, 7*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected one stale reference, got %d", n)
	}
	var state string
	if err := env.DB.SQL.QueryRow(`SELECT health_state FROM telegram_locations WHERE id='tgl_h'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(domain.HealthSuspect) {
		t.Fatalf("state = %s, want suspect (never missing without a failed send)", state)
	}
}

func mustLiveLocation(t *testing.T, env *testenv.Env) domain.LocalLocation {
	t.Helper()
	var id string
	if err := env.DB.SQL.QueryRow(`SELECT id FROM local_locations WHERE availability = 'active' ORDER BY created_at DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("location: %v", err)
	}
	loc, err := env.DB.LocalLocationByID(context.Background(), domain.LocationID(id))
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

var _ = workers.ErrNoPublisher
