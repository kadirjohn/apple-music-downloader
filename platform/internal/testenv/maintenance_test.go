package testenv_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// T40: with ingestion paused, a new acquisition waits but an already-ready file is
// still delivered. This is the difference between "stop ingesting" and "stop serving".
func TestT40_IngestPausedStillDeliversReadyAssets(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Ready Track", "Artist", "song:maint1", "")
	alice := env.CreateUser("m-alice", "user")
	bob := env.CreateUser("m-bob", "user")

	// Alice gets a file prepared before maintenance begins.
	if _, err := env.Admit(alice, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	// Pause ingestion.
	env.SetMaintenance(t, domain.ModeIngestPaused)

	// A cache hit for Bob still succeeds (no new work needed).
	out, err := env.Admit(bob, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatalf("cache hit must work while ingestion is paused: %v", err)
	}
	if out.Request.ResolutionKind != domain.ResolutionLocalEphemHit {
		t.Fatalf("expected cache hit, got %s", out.Request.ResolutionKind)
	}

	// A brand-new track cannot start acquisition while paused.
	fresh := env.AddTrack("Fresh Track", "Artist", "song:maint2", "")
	blocked, err := env.Admit(bob, fresh, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err == nil {
		// The request may be recorded but must not progress: no job may run.
		env.RunAcquisitionOnce()
		if env.JobState(blocked.Request.AssetID) != domain.JobQueued {
			t.Fatalf("job progressed during ingest pause: %s", env.JobState(blocked.Request.AssetID))
		}
	} else if !errors.Is(err, requests.ErrMaintenance) {
		t.Fatalf("unexpected error: %v", err)
	}
}

// read_only refuses new requests entirely.
func TestReadOnlyRefusesNewRequests(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("ReadOnly", "Artist", "song:ro", "")
	user := env.CreateUser("ro", "user")
	env.SetMaintenance(t, domain.ModeReadOnly)

	_, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if !errors.Is(err, requests.ErrMaintenance) {
		t.Fatalf("read_only must refuse new requests, got %v", err)
	}
	if got := env.CountJobs(); got != 0 {
		t.Fatalf("no job may be created in read_only, got %d", got)
	}
}

// full_maintenance stops the worker from claiming anything.
func TestFullMaintenanceStopsWorker(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("FullMaint", "Artist", "song:fm", "")
	user := env.CreateUser("fm", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.SetMaintenance(t, domain.ModeFullMaintenance)

	didWork, err := env.Acq.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if didWork {
		t.Fatal("the acquisition worker must not claim jobs during full maintenance")
	}
	if env.Prov.OpenCount() != 0 {
		t.Fatal("no provider call may happen during full maintenance")
	}

	// Returning to normal lets the queued work proceed to completion.
	env.SetMaintenance(t, domain.ModeNormal)
	env.RunAcquisitionOnce()
	if env.JobState(mustAssetFor(t, env)) != domain.JobReady {
		t.Fatalf("queued job should complete after maintenance: %s", env.JobState(mustAssetFor(t, env)))
	}
}

// T36: switching the storage preset must not disturb files that already exist.
func TestT36_PresetSwitchKeepsExistingLocations(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("PresetSwitch", "Artist", "song:switch", "")
	user := env.CreateUser("switch", "user")

	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	// Switch to Telegram-only, then back: the existing ephemeral location persists and
	// remains downloadable through its grant.
	env.SetPreset(t, domain.PresetTelegramOnly, false)
	env.SetPreset(t, domain.PresetDownloadOnly, false)

	got, err := env.DB.RequestByID(context.Background(), out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = got
	if _, err := env.DB.HealthyLocalLocationAny(context.Background(), out.Request.AssetID,
		domain.StorageEphemeral, env.Now()); err != nil {
		t.Fatalf("existing location must survive a preset switch: %v", err)
	}
}

var _ = workers.ErrNoPublisher

// mustAssetFor returns the single asset id in the environment.
func mustAssetFor(t *testing.T, env *testenv.Env) domain.AssetID {
	t.Helper()
	var id string
	if err := env.DB.SQL.QueryRow(`SELECT id FROM assets ORDER BY created_at DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("asset: %v", err)
	}
	return domain.AssetID(id)
}

// T40b: `ingest_paused` records the request and leaves it queued with a visible
// position; it does not refuse admission the way `read_only` does.
func TestIngestPausedAcceptsAndQueuesNewWork(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Paused New", "Artist", "song:pausednew", "")
	user := env.CreateUser("pn", "user")
	env.SetMaintenance(t, domain.ModeIngestPaused)

	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatalf("ingest_paused must accept the request, got %v", err)
	}
	if out.Request.State != domain.RequestQueued {
		t.Fatalf("request state = %s, want queued", out.Request.State)
	}
	// The worker must not start it.
	did, err := env.Acq.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if did {
		t.Fatal("the worker must not claim work while ingestion is paused")
	}
	if env.Prov.OpenCount() != 0 {
		t.Fatal("no provider call may happen while paused")
	}
	// Resuming lets it complete.
	env.SetMaintenance(t, domain.ModeNormal)
	env.RunAcquisitionOnce()
	if got := env.JobState(out.Request.AssetID); got != domain.JobReady {
		t.Fatalf("job after resume = %s, want ready", got)
	}
}
