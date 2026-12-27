package workers_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// stagingFiles counts regular files under the staging root.
func stagingFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return out
}

// The janitor must remove expired bytes and record the location as removed.
func TestJanitorRemovesExpiredLocation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	track := env.AddTrack("Expire", "Artist", "song:expire", "")
	user := env.CreateUser("expire", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()
	if len(stagingFiles(t, env.Staging.Root())) == 0 {
		t.Fatal("expected staged bytes")
	}

	past := env.Start.Add(48 * time.Hour)
	env.SetClock(func() time.Time { return past })
	j := &workers.Janitor{DB: env.DB, Staging: env.Staging, Now: func() time.Time { return past }, Logger: env.Logger}
	n, err := j.RunOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("removed %d, want 1", n)
	}
	if got := stagingFiles(t, env.Staging.Root()); len(got) != 0 {
		t.Fatalf("staging not empty: %v", got)
	}
	var availability string
	if err := env.DB.SQL.QueryRow(`SELECT availability FROM local_locations WHERE asset_id = ?`, out.Request.AssetID).Scan(&availability); err != nil {
		t.Fatal(err)
	}
	if availability != string(domain.AvailRemoved) {
		t.Fatalf("availability = %s, want removed", availability)
	}
}

// If deleting the bytes fails, the location must NOT be recorded as removed — doing so
// would orphan the file on disk with no row tracking it, permanently.
func TestJanitorKeepsRowWhenDeleteFails(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	track := env.AddTrack("Undeletable", "Artist", "song:undeletable", "")
	user := env.CreateUser("und", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	past := env.Start.Add(48 * time.Hour)
	env.SetClock(func() time.Time { return past })

	// Replace the staged file with a non-empty directory so Remove fails.
	var rel string
	if err := env.DB.SQL.QueryRow(`SELECT relative_path FROM local_locations WHERE asset_id = ?`, out.Request.AssetID).Scan(&rel); err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(env.Staging.Root(), rel)
	if err := os.Remove(full); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(full, "blocker"), 0o700); err != nil {
		t.Fatal(err)
	}

	j := &workers.Janitor{DB: env.DB, Staging: env.Staging, Now: func() time.Time { return past }, Logger: env.Logger}
	if _, err := j.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	var availability string
	if err := env.DB.SQL.QueryRow(`SELECT availability FROM local_locations WHERE asset_id = ?`, out.Request.AssetID).Scan(&availability); err != nil {
		t.Fatal(err)
	}
	if availability == string(domain.AvailRemoved) {
		t.Fatal("a location whose bytes survived must not be marked removed (the file becomes untracked)")
	}
}

// Bytes left behind by a crash — with no live location row — must still be reclaimed.
func TestJanitorRemovesOrphanedBytes(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	// Create a file under the staging root that no location row references, as a crash
	// between write and commit would.
	rel := filepath.Join("op_orphan", "payload.verified")
	if _, err := env.Staging.Write(strings.NewReader("RIFF....WAVE"), writeOptsFor(rel)); err != nil {
		t.Fatal(err)
	}
	if len(stagingFiles(t, env.Staging.Root())) == 0 {
		t.Fatal("setup failed")
	}
	// Age the file past the grace window, as a crashed stage would be.
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(filepath.Join(env.Staging.Root(), rel), old, old); err != nil {
		t.Fatal(err)
	}

	past := env.Start.Add(48 * time.Hour)
	j := &workers.Janitor{DB: env.DB, Staging: env.Staging,
		Now: func() time.Time { return past }, Logger: env.Logger, OrphanGrace: time.Hour}
	if _, err := j.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := stagingFiles(t, env.Staging.Root()); len(got) != 0 {
		t.Fatalf("orphaned bytes were not reclaimed: %v", got)
	}
}

func writeOptsFor(rel string) ephemeral.WriteOptions { return ephemeral.WriteOptions{Rel: rel} }
