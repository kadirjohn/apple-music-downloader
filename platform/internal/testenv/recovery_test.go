package testenv_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/backup"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// T42: replaying from a cursor reproduces the same snapshot without duplicating or
// skipping a transition, which is what makes an SSE reconnect safe.
func TestT42_ReconnectReplayIsConsistent(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Reconnect", "Artist", "song:reconnect", "")
	user := env.CreateUser("rc", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	ctx := context.Background()
	audience := "user:" + user.UserID
	full, err := env.EventStore.Since(ctx, audience, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(full) < 2 {
		t.Fatalf("expected several transitions, got %d", len(full))
	}

	// Simulate a client that saw the first event and then disconnected.
	seen := full[0].ID
	tail, err := env.EventStore.Since(ctx, audience, seen, 100)
	if err != nil {
		t.Fatal(err)
	}
	// The union of what it saw and what it replayed equals the full ledger once.
	combined := append([]domain.Event{full[0]}, tail...)
	if len(combined) != len(full) {
		t.Fatalf("replay duplicated or skipped events: %d + %d != %d", 1, len(tail), len(full))
	}
	for i := range combined {
		if combined[i].ID != full[i].ID {
			t.Fatalf("event %d differs: %d vs %d", i, combined[i].ID, full[i].ID)
		}
	}
	// Re-requesting the same cursor is idempotent.
	again, err := env.EventStore.Since(ctx, audience, seen, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != len(tail) {
		t.Fatal("repeated reconnect returned a different tail")
	}
}

// T43: a backup round trip preserves schema, references and policy state, and an
// isolated restore-check validates it without touching the live database.
func TestT43_BackupRestoreRoundTrip(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Backed Up", "Artist", "song:backup", "")
	user := env.CreateUser("bk", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	dir := t.TempDir()
	svc, err := backup.NewService(env.DB, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.Create(context.Background(), "manual", "test")
	if err != nil {
		t.Fatal(err)
	}
	if run.State != "succeeded" || run.Checksum == "" {
		t.Fatalf("backup did not succeed: %+v", run)
	}
	report, err := svc.RestoreCheck(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !report.OK || !report.IntegrityOK || !report.ForeignKeysOK || !report.ChecksumMatch {
		t.Fatalf("restore check failed: %+v", report)
	}
	// The restored snapshot contains the policy-relevant rows.
	if report.Tables["tracks"] < 1 || report.Tables["requests"] < 1 || report.Tables["rights_policies"] < 1 {
		t.Fatalf("restored tables missing data: %+v", report.Tables)
	}
	// The live database is untouched.
	if got, err := env.DB.RequestByID(context.Background(), mustRequestID(t, env)); err != nil || got.ID == "" {
		t.Fatalf("live database disturbed by restore check: %v", err)
	}
}

// Restoring a snapshot taken mid-flight still validates: leases are recorded, not
// "repaired" by the check.
func TestRestoreCheckWithInflightLease(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Inflight", "Artist", "song:inflight", "")
	user := env.CreateUser("if", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	// Claim so the job is running with a live lease at snapshot time.
	if _, err := env.Sched.ClaimNext(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc, err := backup.NewService(env.DB, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.Create(context.Background(), "manual", "test")
	if err != nil {
		t.Fatal(err)
	}
	report, err := svc.RestoreCheck(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !report.IntegrityOK || !report.ForeignKeysOK {
		t.Fatalf("snapshot with an in-flight lease must still be valid: %+v", report)
	}
}

// An encrypted backup restores end to end: the file on disk is sealed, and
// restore-check decrypts it in isolation and passes its integrity checks.
func TestEncryptedBackupRestores(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Sealed", "Artist", "song:sealed", "")
	user := env.CreateUser("seal", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	dir := t.TempDir()
	pass := []byte("a-strong-backup-passphrase")
	svc, err := backup.NewService(env.DB, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	svc.Passphrase = pass
	run, err := svc.Create(context.Background(), "manual", "test")
	if err != nil {
		t.Fatal(err)
	}

	// The stored snapshot is sealed, not a readable SQLite file.
	raw, err := os.ReadFile(filepath.Join(dir, string(run.ID)+".db"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasPrefix(raw, []byte("SQLite format 3")) {
		t.Fatal("encrypted backup is still a plaintext SQLite file")
	}
	if !bytes.HasPrefix(raw, []byte("AMLDBK1\n")) {
		t.Fatal("encrypted backup missing its magic header")
	}

	// Restore with the right passphrase succeeds.
	report, err := svc.RestoreCheck(context.Background(), run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Encrypted || !report.OK || !report.IntegrityOK || !report.ForeignKeysOK {
		t.Fatalf("encrypted restore check failed: %+v", report)
	}
	if report.Tables["tracks"] < 1 {
		t.Fatalf("restored snapshot is empty: %+v", report.Tables)
	}

	// The wrong passphrase cannot even open it.
	wrong, err := backup.NewService(env.DB, dir, "test")
	if err != nil {
		t.Fatal(err)
	}
	wrong.Passphrase = []byte("not-the-passphrase")
	if _, err := wrong.RestoreCheck(context.Background(), run.ID); err == nil {
		t.Fatal("a wrong passphrase must fail to open an encrypted backup")
	}
}

// A scheduled backup produces recorded history a operator can see, and each run is
// independently restorable.
func TestScheduledBackupHistory(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Scheduled", "Artist", "song:sched", "")
	user := env.CreateUser("sched", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	svc, err := backup.NewService(env.DB, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := svc.Create(context.Background(), "scheduled", "scheduler"); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := env.DB.ListBackupRuns(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 {
		t.Fatalf("expected two recorded runs, got %d", len(runs))
	}
	for _, r := range runs {
		if r.Kind != "scheduled" || r.State != "succeeded" || r.Checksum == "" {
			t.Fatalf("bad run record: %+v", r)
		}
		report, err := svc.RestoreCheck(context.Background(), domain.BackupID(r.ID))
		if err != nil || !report.OK {
			t.Fatalf("run %s not restorable: %v %+v", r.ID, err, report)
		}
	}
}

// The admin backup list must use the documented snake_case DTO and must not expose the
// server filesystem path.
func TestBackupListDTOIsClientSafe(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	svc, err := backup.NewService(env.DB, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(context.Background(), "manual", "test"); err != nil {
		t.Fatal(err)
	}
	runs, err := env.DB.ListBackupRuns(context.Background(), 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %v %d", err, len(runs))
	}
	raw, err := json.Marshal(runs[0])
	if err != nil {
		t.Fatal(err)
	}
	payload := string(raw)
	for _, want := range []string{`"backup_id"`, `"state"`, `"checksum"`, `"created_at"`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("DTO missing %s: %s", want, payload)
		}
	}
	for _, forbidden := range []string{"DestinationRef", "/tmp/", "backups/"} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("DTO leaks %q: %s", forbidden, payload)
		}
	}
}
