package workers_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// T35: when the local library is enabled, a verified track is persisted under the
// private root and a subsequent request is served as a local-library hit without any
// provider call.
func TestT35_LocalLibraryPersistsAndServesHits(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetLocalLibrary, LibraryEnabled: true})
	libRoot := t.TempDir()
	lib, err := workers.NewLibraryPublisher(env.DB, libRoot, 64<<20, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	lib.Staging = env.Staging
	env.UseLibraryPublisher(t, lib)

	track := env.AddTrack("Library Track", "Artist", "song:lib", "")
	alice := env.CreateUser("lib-a", "user")
	bob := env.CreateUser("lib-b", "user")

	first, err := env.Admit(alice, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	// The file exists in the library root with the recorded digest.
	loc := mustLibraryLocation(t, env)
	if loc.StorageKind != domain.StorageLibrary {
		t.Fatalf("expected library location, got %s", loc.StorageKind)
	}
	full := filepath.Join(libRoot, loc.RelativePath)
	data, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("library file missing: %v", err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != loc.SHA256 {
		t.Fatal("library file digest does not match the record")
	}
	if int64(len(data)) != loc.Bytes {
		t.Fatalf("size mismatch: file=%d record=%d", len(data), loc.Bytes)
	}

	// A second user is a pure cache hit: zero further provider calls.
	before := env.Prov.OpenCount()
	second, err := env.Admit(bob, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if second.Request.ResolutionKind != domain.ResolutionLocalLibraryHit {
		t.Fatalf("expected local_library_hit, got %s", second.Request.ResolutionKind)
	}
	if env.Prov.OpenCount() != before {
		t.Fatal("library hit must not call the provider")
	}
	if got := env.CountJobs(); got != 1 {
		t.Fatalf("library hit must not create a second job, got %d", got)
	}
	_ = first
}

// Library is opt-in: with it disabled, nothing is written under a library root.
func TestLibraryDisabledWritesNothing(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	libRoot := t.TempDir()
	track := env.AddTrack("NoLib", "Artist", "song:nolib", "")
	user := env.CreateUser("nolib", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	entries, err := os.ReadDir(libRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("disabled library must stay empty, found %d entries", len(entries))
	}
	var n int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM local_locations WHERE storage_kind = 'library'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("no library location rows may exist when disabled, got %d", n)
	}
}

// Library quota is enforced before writing: an oversized file is refused.
func TestLibraryQuotaEnforced(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetLocalLibrary, LibraryEnabled: true, Seconds: 1})
	// A 1s stereo 44.1k WAV is ~176 KB; cap the library well below that.
	lib, err := workers.NewLibraryPublisher(env.DB, t.TempDir(), 1024, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	lib.Staging = env.Staging
	env.UseLibraryPublisher(t, lib)
	track := env.AddTrack("Quota", "Artist", "song:quota", "")
	user := env.CreateUser("quota", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	var n int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM local_locations WHERE storage_kind = 'library'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a file above the library quota must not be stored, got %d", n)
	}
}

func mustLibraryLocation(t *testing.T, env *testenv.Env) domain.LocalLocation {
	t.Helper()
	var id string
	if err := env.DB.SQL.QueryRow(`SELECT id FROM local_locations WHERE storage_kind = 'library' ORDER BY created_at DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("library location: %v", err)
	}
	loc, err := env.DB.LocalLocationByID(context.Background(), domain.LocationID(id))
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

var _ = io.EOF
