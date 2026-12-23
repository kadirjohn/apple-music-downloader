package workers_test

import (
	"context"
	"crypto/sha256"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// Remote Web publishes verified bytes into the approved object store and keeps nothing
// on the host. The whole point of that mode is that a user can still download the file,
// so this walks the real chain — publish, request, grant, stream — and compares the
// bytes the user receives with the bytes the provider produced.
func TestRemoteWebDeliversByteIdenticalFile(t *testing.T) {
	t.Parallel()
	s3, srv := testenv.NewFakeS3()
	defer srv.Close()

	env := testenv.New(t, testenv.Options{Preset: domain.PresetRemoteWebHybrid, Seconds: 0.5})
	env.UseRemoteStore(t, srv.URL)

	track := env.AddTrack("Remote Song", "Artist", "song:remote", "")
	user := env.CreateUser("remote", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	// The bytes really went to the store, and nothing local was kept.
	var objects int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM object_locations`).Scan(&objects); err != nil {
		t.Fatal(err)
	}
	if objects != 1 {
		t.Fatalf("expected one object location, got %d", objects)
	}
	var local int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM local_locations WHERE availability = 'active'`).Scan(&local); err != nil {
		t.Fatal(err)
	}
	if local != 0 {
		t.Fatalf("remote web must not retain local bytes, found %d active locations", local)
	}

	var key string
	if err := env.DB.SQL.QueryRow(`SELECT object_key FROM object_locations`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	stored, ok := s3.Get(key)
	if !ok || len(stored) == 0 {
		t.Fatalf("object %q missing from the store", key)
	}
	wantSum := sha256.Sum256(stored)

	// A real user download through the grant service.
	sess := env.CreateSessionFor(t, user)
	grant, err := env.Grants.Issue(context.Background(),
		delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, out.Request.ID)
	if err != nil {
		t.Fatalf("issue remote grant: %v", err)
	}
	serving, err := env.Grants.Prepare(context.Background(), grant.Token, string(sess))
	if err != nil {
		t.Fatalf("prepare remote grant: %v", err)
	}
	rec := httptest.NewRecorder()
	env.Grants.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloads/x", nil), serving)
	if rec.Code != http.StatusOK {
		t.Fatalf("serve remote object: status %d", rec.Code)
	}
	got := rec.Body.Bytes()
	if len(got) != len(stored) {
		t.Fatalf("served %d bytes, store holds %d", len(got), len(stored))
	}
	if gotSum := sha256.Sum256(got); gotSum != wantSum {
		t.Fatal("downloaded bytes differ from the stored object")
	}
	// Sanity: the payload is the agreed container, not an error page.
	if len(got) < 44 || string(got[0:4]) != "RIFF" {
		t.Fatalf("expected a RIFF payload, got %q", string(got[:min(12, len(got))]))
	}
}

// A ranged request must be answered by the store, not by pulling the whole object and
// slicing it here: a media player seeks, and refetching everything per seek would make
// remote delivery unusable on a metered link.
func TestRemoteWebHonoursRangeAtTheStore(t *testing.T) {
	t.Parallel()
	s3, srv := testenv.NewFakeS3()
	defer srv.Close()

	env := testenv.New(t, testenv.Options{Preset: domain.PresetRemoteWebHybrid, Seconds: 0.5})
	env.UseRemoteStore(t, srv.URL)

	track := env.AddTrack("Ranged", "Artist", "song:ranged", "")
	user := env.CreateUser("ranged", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	var key string
	if err := env.DB.SQL.QueryRow(`SELECT object_key FROM object_locations`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	stored, _ := s3.Get(key)

	sess := env.CreateSessionFor(t, user)
	grant, err := env.Grants.Issue(context.Background(),
		delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	serving, err := env.Grants.Prepare(context.Background(), grant.Token, string(sess))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/downloads/x", nil)
	req.Header.Set("Range", "bytes=100-199")
	rec := httptest.NewRecorder()
	env.Grants.ServeHTTP(rec, req, serving)

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206, got %d", rec.Code)
	}
	if s3.RangedReports() == 0 {
		t.Fatal("the store never served a ranged GET; the whole object was refetched")
	}
	got := rec.Body.Bytes()
	if len(got) != 100 {
		t.Fatalf("expected 100 bytes, got %d", len(got))
	}
	if string(got) != string(stored[100:200]) {
		t.Fatal("ranged bytes do not match the stored object")
	}
}

// Without a configured store a remote asset must not advertise a download it cannot
// serve, and the grant must fail closed rather than panic on a nil store.
func TestRemoteWebWithoutStoreFailsClosed(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetRemoteWebHybrid, Seconds: 0.2})
	env.UseRemoteStore(t, "http://127.0.0.1:1") // unreachable on purpose
	env.Grants.Objects = nil

	track := env.AddTrack("No Store", "Artist", "song:nostore", "")
	user := env.CreateUser("nostore", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	sess := env.CreateSessionFor(t, user)
	if _, err := env.Grants.Issue(context.Background(),
		delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, out.Request.ID); err == nil {
		t.Fatal("a grant must not be issued without an object store")
	}
}
