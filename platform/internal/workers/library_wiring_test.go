package workers_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// A library publisher must be handed the staging store it copies from. Without it every
// placement fails at publish time with "publisher has no staging store configured", the
// job lands in retry_wait and no request in that mode can ever be fulfilled — which is
// exactly what production did while the publication tests passed, because they wired
// the field by hand instead of going through the composition root.
func TestLibraryPublisherRequiresStaging(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetLocalLibrary, LibraryEnabled: true, Seconds: 0.2})
	libRoot := t.TempDir()
	lib, err := workers.NewLibraryPublisher(env.DB, libRoot, 64<<20, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	// Deliberately mis-wired, as the application was.
	env.UseLibraryPublisher(t, lib)
	lib.Staging = nil

	track := env.AddTrack("No Staging", "Artist", "song:nostaging", "")
	user := env.CreateUser("nostage", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	var n int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM local_locations WHERE storage_kind = 'library'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("a library publisher without staging must not record a location, got %d", n)
	}
}

// The application composition root must wire both halves of the library feature: the
// publisher needs staging, and the grant service needs a store rooted at the library so
// it can serve the bytes. A library file that cannot be downloaded is not a feature.
func TestLibraryFileIsDownloadable(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetLocalLibrary, LibraryEnabled: true, Seconds: 0.2})
	libRoot := t.TempDir()
	lib, err := workers.NewLibraryPublisher(env.DB, libRoot, 64<<20, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	env.UseLibraryPublisher(t, lib)

	track := env.AddTrack("Servable", "Artist", "song:servable", "")
	user := env.CreateUser("servable", "user")
	admitted, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	loc := mustLibraryLocation(t, env)
	if env.Grants.Library == nil {
		t.Fatal("grant service has no library store; library files would be unreadable")
	}

	// Issuing the grant exercises the rights and location revalidation; Prepare is what
	// actually opens the file, and it fails with ErrLocationExpired if the root is wrong.
	sess := env.CreateSessionFor(t, user)
	grant, err := env.Grants.Issue(context.Background(),
		delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, admitted.Request.ID)
	if err != nil {
		t.Fatalf("issue grant: %v", err)
	}
	serving, err := env.Grants.Prepare(context.Background(), grant.Token, string(sess))
	if err != nil {
		t.Fatalf("prepare grant: %v", err)
	}
	// Serve through the same path the API uses; partialFile is intentionally opaque.
	rec := httptest.NewRecorder()
	env.Grants.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloads/x", nil), serving)
	if rec.Code != http.StatusOK {
		t.Fatalf("serve library file: status %d", rec.Code)
	}
	if int64(rec.Body.Len()) != loc.Bytes {
		t.Fatalf("served %d bytes, library record has %d", rec.Body.Len(), loc.Bytes)
	}
	if _, err := os.Stat(libRoot + "/" + loc.RelativePath); err != nil {
		t.Fatalf("library file missing on disk: %v", err)
	}
}
