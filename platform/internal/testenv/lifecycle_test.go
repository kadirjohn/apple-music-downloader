package testenv_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"context"
	"database/sql"
	"strings"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// stagingFileCount counts regular files under the staging root.
func stagingFileCount(t *testing.T, root string) int {
	t.Helper()
	n := 0
	err := filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			n++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk staging: %v", err)
	}
	return n
}

// The default Download-Only flow must leave zero media bytes on disk once the
// readiness TTL passes and no grants or transfer leases remain (spec DoD).
func TestEphemeralBytesAreRemovedAfterTTL(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	track := env.AddTrack("Lifecycle", "Artist", "song:life", "")
	user := env.CreateUser("life", "user")

	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	if got := stagingFileCount(t, env.Staging.Root()); got == 0 {
		t.Fatal("expected a staged file while the TTL is live")
	}

	// Move the clock past the TTL and let the janitor run.
	// Advance past the readiness TTL but stay inside the bounded stream lease, which
	// is the window a real transfer is allowed to take.
	past := env.Start.Add(20 * time.Minute)
	env.SetClock(func() time.Time { return past })

	jan := &workers.Janitor{DB: env.DB, Staging: env.Staging, Now: func() time.Time { return past }, Logger: env.Logger}
	removed, err := jan.RunOnce(t.Context())
	if err != nil {
		t.Fatalf("janitor: %v", err)
	}
	if removed != 1 {
		t.Fatalf("expected one removal, got %d", removed)
	}
	if got := stagingFileCount(t, env.Staging.Root()); got != 0 {
		t.Fatalf("staging still holds %d files after cleanup", got)
	}
	loc, err := env.DB.LocalLocationByID(t.Context(), mustLocationID(t, env))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Availability != domain.AvailRemoved {
		t.Fatalf("location availability = %s, want removed", loc.Availability)
	}
	// The request keeps its history even though the bytes are gone.
	got, err := env.DB.RequestByID(t.Context(), out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != out.Request.ID {
		t.Fatal("request history must survive cleanup")
	}
}

// A file is kept while an active download grant or transfer lease still references
// it, even after its TTL passed (T33: a slow second downloader is not cut off).
func TestActiveLeaseKeepsFileAlive(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	track := env.AddTrack("Lease", "Artist", "song:lease", "")
	user := env.CreateUser("lease", "user")

	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()
	locID := mustLocationID(t, env)

	ctx := t.Context()

	// Issue and start the transfer while the file is still within its TTL; the lease,
	// not the TTL, is what must keep the bytes alive afterwards.
	sess := env.CreateSessionFor(t, user)
	grantSvc := env.GrantService()
	g, err := grantSvc.Issue(ctx, delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, mustRequestID(t, env))
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	serving, err := grantSvc.Prepare(ctx, g.Token, string(sess))
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	defer serving.File.Close()

	// Advance past the readiness TTL but stay inside the bounded stream lease, which
	// is the window a real transfer is allowed to take.
	past := env.Start.Add(20 * time.Minute)
	env.SetClock(func() time.Time { return past })

	jan := &workers.Janitor{DB: env.DB, Staging: env.Staging, Now: func() time.Time { return past }, Logger: env.Logger}
	if _, err := jan.RunOnce(ctx); err != nil {
		t.Fatalf("janitor: %v", err)
	}
	if got := stagingFileCount(t, env.Staging.Root()); got == 0 {
		t.Fatal("file must survive while a transfer lease is active")
	}
	_ = locID

	// Once the lease finishes, the next pass removes it.
	grantSvc.Finish(ctx, serving.LeaseID, true, 1)
	if _, err := jan.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got := stagingFileCount(t, env.Staging.Root()); got != 0 {
		t.Fatalf("staging still holds %d files after the lease finished", got)
	}
}

// mustLocationID returns the single live ephemeral location id.
func mustLocationID(t *testing.T, env *testenv.Env) domain.LocationID {
	t.Helper()
	var id string
	if err := env.DB.SQL.QueryRow(`SELECT id FROM local_locations ORDER BY created_at DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("location: %v", err)
	}
	return domain.LocationID(id)
}

// mustRequestID returns the single request id.
func mustRequestID(t *testing.T, env *testenv.Env) domain.RequestID {
	t.Helper()
	var id string
	if err := env.DB.SQL.QueryRow(`SELECT id FROM requests ORDER BY created_at DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("request: %v", err)
	}
	return domain.RequestID(id)
}

var _ = requests.ErrNotOwner

// Re-publishing the same asset must be idempotent: a retry after a failed publish, or
// re-preparation after cleanup, targets the same derived path and must not fail on the
// unique index.
func TestEphemeralRepublishIsIdempotent(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	track := env.AddTrack("Republish", "Artist", "song:republish", "")
	user := env.CreateUser("rep", "user")

	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	// Simulate a retry: the first job is gone, this work is re-published for the same
	// asset. The derived path already exists, so a naive insert would collide.
	asset, err := env.DB.AssetByID(context.Background(), out.Request.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	staged := workers.StagedFile{Rel: "op_re/payload.verified", Bytes: 4, Container: "wav",
		MIME: "audio/wav", SHA256: asset.SHA256}
	if _, err := env.Staging.Write(strings.NewReader("RIFF"), ephemeralWriteOpts(staged.Rel)); err != nil {
		t.Fatal(err)
	}
	pub := env.Ephem
	err = env.DB.Tx(context.Background(), func(tx *sql.Tx) error {
		return pub.Publish(context.Background(), tx, nil, asset, staged)
	})
	if err != nil {
		t.Fatalf("re-publish must not fail: %v", err)
	}
	// Still exactly one active location for the asset.
	var n int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM local_locations
		WHERE asset_id = ? AND availability = 'active'`, asset.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected one active location, got %d", n)
	}
}

func ephemeralWriteOpts(rel string) ephemeral.WriteOptions {
	return ephemeral.WriteOptions{Rel: rel}
}
