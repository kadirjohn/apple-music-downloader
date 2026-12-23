package workers_test

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/storage/objectstore"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// stageBytes writes a payload under the staging root and returns its StagedFile.
func stageBytes(t *testing.T, env *testenv.Env, rel string, payload []byte, container string) workers.StagedFile {
	t.Helper()
	res, err := env.Staging.Write(newBytes(payload), ephemeral.WriteOptions{Rel: rel})
	if err != nil {
		t.Fatal(err)
	}
	return workers.StagedFile{Rel: rel, Bytes: res.Bytes, SHA256: res.SHA256,
		Container: container, MIME: "audio/wav"}
}

// The ephemeral publisher records a live location with a TTL and leaves the bytes
// readable at the recorded path.
func TestEphemeralPublisherPublishesWithTTL(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	track := env.AddTrack("Pub", "Artist", "song:pub", "")
	user := env.CreateUser("pub", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	asset, err := env.DB.AssetByID(context.Background(), out.Request.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	staged := stageBytes(t, env, "op_pub/payload.verified", []byte("RIFF....WAVEfmt "), "wav")
	pub := &workers.EphemeralPublisher{DB: env.DB, Staging: env.Staging,
		TTL: 15 * time.Minute, RootRef: "staging", Now: func() time.Time { return env.Start }}
	if err := env.DB.Tx(context.Background(), func(tx *sql.Tx) error {
		return pub.Publish(context.Background(), tx, nil, asset, staged)
	}); err != nil {
		t.Fatalf("publish: %v", err)
	}

	var rel string
	var until int64
	if err := env.DB.SQL.QueryRow(`SELECT relative_path, available_until FROM local_locations WHERE asset_id = ?`,
		asset.ID).Scan(&rel, &until); err != nil {
		t.Fatal(err)
	}
	if want := env.Start.Add(15 * time.Minute).UnixMilli(); until != want {
		t.Fatalf("available_until = %d, want %d", until, want)
	}
	// The published bytes are readable and match the digest.
	f, err := env.Staging.Open(rel)
	if err != nil {
		t.Fatalf("published path not readable: %v", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != staged.Bytes {
		t.Fatalf("size %d, want %d", st.Size(), staged.Bytes)
	}
	// Publish is idempotent for the same asset.
	if err := env.DB.Tx(context.Background(), func(tx *sql.Tx) error {
		return pub.Publish(context.Background(), tx, nil, asset, staged)
	}); err != nil {
		t.Fatalf("republish: %v", err)
	}
	var n int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM local_locations WHERE asset_id = ? AND availability = 'active'`,
		asset.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected one active location after republish, got %d", n)
	}
}

// The library publisher writes under the private root with an opaque name and records
// the digest, so a local-library hit can be served without the provider.
func TestLibraryPublisherWritesOpaquePath(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	track := env.AddTrack("LibPub", "Artist", "song:libpub", "")
	user := env.CreateUser("libpub", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	asset, err := env.DB.AssetByID(context.Background(), out.Request.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	lib, err := workers.NewLibraryPublisher(env.DB, root, 64<<20, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	lib.Staging = env.Staging
	lib.Now = func() time.Time { return env.Start }

	payload := []byte("RIFF....WAVEfmt library-bytes")
	staged := stageBytes(t, env, "op_lib/payload.verified", payload, "wav")
	if err := env.DB.Tx(context.Background(), func(tx *sql.Tx) error {
		return lib.Publish(context.Background(), tx, nil, asset, staged)
	}); err != nil {
		t.Fatalf("library publish: %v", err)
	}

	var rel, digest string
	if err := env.DB.SQL.QueryRow(`SELECT relative_path, sha256 FROM local_locations
		WHERE asset_id = ? AND storage_kind = 'library'`, asset.ID).Scan(&rel, &digest); err != nil {
		t.Fatal(err)
	}
	if digest != staged.SHA256 {
		t.Fatalf("recorded digest %s, want %s", digest, staged.SHA256)
	}
	// The path is derived from the asset id, never from user metadata.
	if filepath.Base(rel) != string(asset.ID)+".wav" {
		t.Fatalf("library path not opaque: %s", rel)
	}
	got, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatalf("library file missing: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatal("library bytes differ from the staged payload")
	}
	// No temp file is left beside the published one.
	if _, err := os.Stat(filepath.Join(root, rel) + ".part"); err == nil {
		t.Fatal("a .part file was left behind")
	}
}

// The remote publisher records an object location only after the store confirms the
// object at the expected size.
func TestRemotePublisherRecordsVerifiedObject(t *testing.T) {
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
	track := env.AddTrack("RemPub", "Artist", "song:rempub", "")
	user := env.CreateUser("rempub", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	asset, err := env.DB.AssetByID(context.Background(), out.Request.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	pub := &workers.RemotePublisher{DB: env.DB, Staging: env.Staging, Store: store,
		BackendID: "s3_primary", BucketRef: "media", Now: func() time.Time { return env.Start }}
	staged := stageBytes(t, env, "op_rem/payload.verified", []byte("RIFF....WAVE remote"), "wav")
	if err := env.DB.Tx(context.Background(), func(tx *sql.Tx) error {
		return pub.Publish(context.Background(), tx, nil, asset, staged)
	}); err != nil {
		t.Fatalf("remote publish: %v", err)
	}
	mem.mu.Lock()
	n := len(mem.objs)
	mem.mu.Unlock()
	if n != 1 {
		t.Fatalf("expected one object, got %d", n)
	}
	var key string
	var bytes int64
	if err := env.DB.SQL.QueryRow(`SELECT object_key, bytes FROM object_locations WHERE asset_id = ?`,
		asset.ID).Scan(&key, &bytes); err != nil {
		t.Fatal(err)
	}
	if bytes != staged.Bytes {
		t.Fatalf("recorded bytes %d, want %d", bytes, staged.Bytes)
	}
	// The backend is registered so the location's foreign key resolves.
	var backends int
	if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM storage_backends WHERE id = 's3_primary'`).Scan(&backends); err != nil {
		t.Fatal(err)
	}
	if backends != 1 {
		t.Fatalf("expected the backend row, got %d", backends)
	}
}

func newBytes(b []byte) io.Reader { return bytes.NewReader(b) }
