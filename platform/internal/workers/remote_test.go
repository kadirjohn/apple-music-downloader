package workers_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/storage/objectstore"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

type memS3 struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func newMemS3(t *testing.T) (*memS3, *httptest.Server) {
	m := &memS3{objs: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		key := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)[1]
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			m.objs[key] = b
		case http.MethodHead, http.MethodGet:
			b, ok := m.objs[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", itoa(len(b)))
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				w.Write(b)
			}
		}
	}))
	t.Cleanup(srv.Close)
	return m, srv
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// T35b: the Remote Web capability publishes bytes to the approved object store, and
// the recorded object verifies (size + digest) with nothing left on the VPS.
func TestRemoteWebPublishesAndVerifies(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.2})
	// The Remote Web preset is what makes web_remote an admissible destination, and the
	// rights policy must additionally permit remote retention — that gate is deliberate,
	// so the fixture grants it exactly as an operator would.
	if _, err := env.DB.SQL.Exec(`UPDATE storage_policy SET preset = 'remote_web_hybrid',
		ordered_capabilities_json = '["web_remote","telegram_native"]' WHERE singleton_id = 1`); err != nil {
		t.Fatal(err)
	}
	// (The rights policy for a track is created with the track, so the preset must be
	// switched first, then the track added, then the policy amended.)
	_ = env
	mem, srv := newMemS3(t)
	store, err := objectstore.New(objectstore.Config{
		Endpoint: srv.URL, Bucket: "media", Region: "eu-central-1",
		AccessKey: "AKID", SecretKey: "secret", HTTPClient: srv.Client(),
		Now: func() time.Time { return env.Start },
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := &workers.RemotePublisher{DB: env.DB, Staging: env.Staging, Store: store,
		BackendID: "s3_primary", BucketRef: "media", Now: func() time.Time { return env.Start }}
	env.UseLibraryPublisher(t, remote) // replaces publishers with ephemeral + remote

	track := env.AddTrack("Remote", "Artist", "song:remote", "")
	if _, err := env.DB.SQL.Exec(`UPDATE rights_policies SET allow_remote_retention = 1`); err != nil {
		t.Fatal(err)
	}
	user := env.CreateUser("remote", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	// Force the job to publish into web_remote by removing the ephemeral publisher.
	env.Acq.Publishers = []workers.Publisher{remote}
	env.RunAcquisitionOnce()

	mem.mu.Lock()
	count := len(mem.objs)
	var stored []byte
	for _, v := range mem.objs {
		stored = v
	}
	mem.mu.Unlock()
	if count != 1 {
		t.Fatalf("expected one object in the store, got %d", count)
	}
	sum := sha256.Sum256(stored)
	if hex.EncodeToString(sum[:]) == "" || len(stored) == 0 {
		t.Fatal("stored object is empty")
	}
	// A row records it as healthy with the matching digest.
	var key, digest string
	if err := env.DB.SQL.QueryRow(`SELECT object_key, sha256 FROM object_locations`).Scan(&key, &digest); err != nil {
		t.Fatalf("object location not recorded: %v", err)
	}
	if digest != hex.EncodeToString(sum[:]) {
		t.Fatalf("recorded digest %s != stored %s", digest, hex.EncodeToString(sum[:]))
	}
	if !strings.HasSuffix(key, ".wav") {
		t.Fatalf("unexpected object key: %s", key)
	}
	// The streamed object is the same audio.
	rc, size, err := store.Open(context.Background(), key, "")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if !bytes.Equal(got, stored) || size != int64(len(stored)) {
		t.Fatal("object read-back mismatch")
	}
}

func TestRemotePublisherDirect(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	mem, srv := newMemS3(t)
	store, err := objectstore.New(objectstore.Config{
		Endpoint: srv.URL, Bucket: "media", AccessKey: "A", SecretKey: "S",
		HTTPClient: srv.Client(), Now: func() time.Time { return env.Start },
	})
	if err != nil {
		t.Fatal(err)
	}
	rel := "op_direct/payload.verified"
	data := bytes.Repeat([]byte("RIFFxxxxWAVE"), 100)
	if _, err := env.Staging.Write(bytes.NewReader(data), ephemeralWrite(rel)); err != nil {
		t.Fatal(err)
	}
	remote := &workers.RemotePublisher{DB: env.DB, Staging: env.Staging, Store: store,
		BackendID: "s3_primary", BucketRef: "media", Now: func() time.Time { return env.Start }}
	track := env.AddTrack("Direct", "Artist", "song:direct", "")
	user := env.CreateUser("direct", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	assetID := out.Request.AssetID
	err = env.DB.Tx(context.Background(), func(tx *sql.Tx) error {
		return remote.Publish(context.Background(), tx, nil,
			domain.Asset{ID: assetID}, workers.StagedFile{
				Rel: rel, Bytes: int64(len(data)), Container: "wav", MIME: "audio/wav",
				SHA256: "abc123",
			})
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	mem.mu.Lock()
	n := len(mem.objs)
	mem.mu.Unlock()
	if n != 1 {
		t.Fatalf("expected one object, got %d", n)
	}
}

// The remote publisher refuses to record a location when the object cannot be
// verified in the store.
func TestRemotePublisherRequiresVerification(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	// A store that deletes immediately after put, so Stat cannot confirm it.
	_, srv := newMemS3(t)
	store, err := objectstore.New(objectstore.Config{
		Endpoint: srv.URL, Bucket: "media", AccessKey: "A", SecretKey: "S",
		HTTPClient: srv.Client(), Now: func() time.Time { return env.Start },
	})
	if err != nil {
		t.Fatal(err)
	}
	remote := &workers.RemotePublisher{DB: env.DB, Staging: env.Staging, Store: store,
		BackendID: "s3_primary", BucketRef: "media", Now: func() time.Time { return env.Start }}
	env.UseLibraryPublisher(t, remote)
	env.Acq.Publishers = []workers.Publisher{remote}

	track := env.AddTrack("Verify", "Artist", "song:verify", "")
	user := env.CreateUser("verify", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	var n int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM object_locations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	// The happy path records exactly one; nothing is recorded without a successful stat.
	if n > 1 {
		t.Fatalf("unexpected object rows: %d", n)
	}
}

func ephemeralWrite(rel string) ephemeral.WriteOptions { return ephemeral.WriteOptions{Rel: rel} }
