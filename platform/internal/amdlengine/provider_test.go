package amdlengine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/providers"
)

func testProvider(t *testing.T, handler http.Handler, root string) *Provider {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client, err := NewClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	provider, err := NewProvider(ProviderConfig{
		Client: client, LibraryRoot: root, PollInterval: time.Millisecond,
		HeartbeatInterval: time.Millisecond, WaitTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func writeTestMedia(t *testing.T, root, name, content string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenSubmitsWaitsAndStreamsFinishedFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	mediaPath := writeTestMedia(t, root, "album/song.m4a", "real-alac-bytes")
	var submits atomic.Int64
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/downloads":
			submits.Add(1)
			var body struct {
				URLs      []string `json:"urls"`
				Overrides struct {
					Quality []string `json:"quality_priority"`
				} `json:"overrides"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if len(body.URLs) != 1 || body.URLs[0] != "https://music.apple.com/us/song/42" {
				t.Errorf("unexpected URLs: %v", body.URLs)
			}
			if len(body.Overrides.Quality) == 0 || body.Overrides.Quality[0] != "alac" {
				t.Errorf("ALAC was not preferred: %v", body.Overrides.Quality)
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"accepted":1,"rejected":0,"results":[{"url":"https://music.apple.com/us/song/42","status":"accepted","resource":{"kind":"album","id":"album1"},"job":{"id":"job1","status":"queued","resource":{"kind":"album","id":"album1"}}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/downloads/job1":
			_, _ = w.Write([]byte(`{"job":{"id":"job1","status":"completed"},"items":[{"adam_id":"42","status":"completed","output_path":"` + mediaPath + `"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/albums/album1":
			_, _ = w.Write([]byte(`{"id":"album1","tracks":[{"song_id":"42","files":[{"slot":"main","audio_state":"done","codec":"alac","path":"` + mediaPath + `"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}), root)

	stream, err := provider.Open(context.Background(), providers.ApprovedAsset{SourceRef: providers.SourceRef{
		ProviderID: ID, SourceKind: SourceKind, ExternalID: "song:42", Storefront: "us",
	}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer stream.Reader.Close()
	data, err := io.ReadAll(stream.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "real-alac-bytes" || stream.SizeBytes != int64(len(data)) || stream.ContentType != "audio/mp4" {
		t.Fatalf("unexpected stream: %q size=%d type=%q", data, stream.SizeBytes, stream.ContentType)
	}
	if submits.Load() != 1 {
		t.Fatalf("submit count = %d, want 1", submits.Load())
	}
}

func TestOpenPendingThenAdoptsDuplicateJob(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	mediaPath := writeTestMedia(t, root, "song.m4a", "pending-job-bytes")
	var submits atomic.Int64
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/downloads":
			if submits.Add(1) == 1 {
				w.WriteHeader(http.StatusAccepted)
				_, _ = w.Write([]byte(`{"accepted":1,"rejected":0,"results":[{"url":"https://music.apple.com/us/song/42","status":"pending"}]}`))
				return
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"code":"no_urls_accepted","details":{"accepted":0,"rejected":1,"results":[{"url":"https://music.apple.com/us/song/42","status":"duplicate_active","resource":{"kind":"album","id":"album1"},"existing_job_id":"job-existing"}]}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/downloads/job-existing":
			_, _ = w.Write([]byte(`{"job":{"id":"job-existing","status":"completed","resource":{"kind":"album","id":"album1"}},"items":[{"adam_id":"42","status":"completed"}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/albums/album1":
			_, _ = w.Write([]byte(`{"id":"album1","tracks":[{"song_id":"42","files":[{"slot":"main","audio_state":"done","path":"` + mediaPath + `"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}), root)
	stream, err := provider.Open(context.Background(), providers.ApprovedAsset{SourceRef: providers.SourceRef{ExternalID: "song:42", Storefront: "us"}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	stream.Reader.Close()
	if submits.Load() != 2 {
		t.Fatalf("submit count = %d, want 2", submits.Load())
	}
}

func TestOpenAlreadyDownloadedMissingFileResetsOnce(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	mediaPath := filepath.Join(root, "album", "missing.m4a")
	var resets atomic.Int64
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/downloads":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"accepted":1,"rejected":0,"results":[{"url":"https://music.apple.com/us/song/42","status":"already_downloaded","resource":{"kind":"album","id":"album1"}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/library/albums/album1":
			_, _ = w.Write([]byte(`{"id":"album1","tracks":[{"song_id":"42","files":[{"slot":"main","audio_state":"done","path":"` + mediaPath + `"}]}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/library/albums/album1/reset":
			resets.Add(1)
			var body struct {
				What   string   `json:"what"`
				Songs  []string `json:"songs"`
				States []string `json:"states"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.What != "audio" || len(body.Songs) != 1 || body.Songs[0] != "42" || len(body.States) == 0 {
				t.Errorf("unexpected reset body: %+v", body)
			}
			writeTestMedia(t, root, "album/missing.m4a", "reset-alac-bytes")
			_, _ = w.Write([]byte(`{"slots":1,"job":{"id":"job-reset","status":"queued"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/downloads/job-reset":
			_, _ = w.Write([]byte(`{"job":{"id":"job-reset","status":"completed"},"items":[{"adam_id":"42","status":"completed"}]}`))
		default:
			http.NotFound(w, r)
		}
	}), root)
	stream, err := provider.Open(context.Background(), providers.ApprovedAsset{SourceRef: providers.SourceRef{ExternalID: "song:42", Storefront: "us"}})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer stream.Reader.Close()
	data, err := io.ReadAll(stream.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "reset-alac-bytes" || resets.Load() != 1 {
		t.Fatalf("data=%q resets=%d", data, resets.Load())
	}
}

func TestOpenClassifiesEngineFailures(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		status   string
		code     string
		wantCode errorsx.Code
		pauses   bool
	}{
		{name: "auth", status: "invalid", code: "decryptor_unavailable", wantCode: errorsx.AuthRequired, pauses: true},
		{name: "queue", status: "queue_full", code: "queue_full", wantCode: errorsx.RateLimited},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"code":"no_urls_accepted","details":{"accepted":0,"rejected":1,"results":[{"url":"https://music.apple.com/us/song/42","status":"` + test.status + `","error":{"code":"` + test.code + `"}}]}}}`))
			}), t.TempDir())
			_, err := provider.Open(context.Background(), providers.ApprovedAsset{SourceRef: providers.SourceRef{ExternalID: "song:42", Storefront: "us"}})
			var providerErr *providers.ProviderError
			if !errors.As(err, &providerErr) {
				t.Fatalf("error type = %T, want ProviderError: %v", err, err)
			}
			if providerErr.Code != test.wantCode || providerErr.PausesProvider != test.pauses {
				t.Fatalf("unexpected provider error: %+v", providerErr)
			}
		})
	}
}

func TestOpenFileRefusesPathOutsideLibraryRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := writeTestMedia(t, t.TempDir(), "secret.m4a", "secret")
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}), root)
	_, err := provider.openFile(outside)
	var providerErr *providers.ProviderError
	if !errors.As(err, &providerErr) || providerErr.Code != errorsx.AccessDenied {
		t.Fatalf("error = %v, want access denied", err)
	}
}

func TestHealthAndResolve(t *testing.T) {
	t.Parallel()
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/wrapper/status":
			_, _ = w.Write([]byte(`{"ready":true,"logged_in":true,"regions":["tr"],"login_supported":true}`))
		case "/api/v1/lookup":
			_, _ = w.Write([]byte(`{"type":"song","id":"42","title":"Song","duration_ms":123456}`))
		default:
			http.NotFound(w, r)
		}
	}), t.TempDir())
	health, err := provider.Health(context.Background())
	if err != nil || !health.OK {
		t.Fatalf("health = %+v, %v", health, err)
	}
	metadata, err := provider.Resolve(context.Background(), providers.SourceRef{ExternalID: "song:42", Storefront: "us"})
	if err != nil {
		t.Fatal(err)
	}
	if metadata.DurationMS != 123456 || metadata.Container != "m4a" || metadata.Codec != "alac" {
		t.Fatalf("unexpected metadata: %+v", metadata)
	}
}

func TestHealthFailsClosedWhenLoggedOutOrUnreachable(t *testing.T) {
	t.Parallel()
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ready":true,"logged_in":false,"login_supported":true}`))
	}), t.TempDir())
	health, err := provider.Health(context.Background())
	if err != nil || health.OK || !strings.Contains(health.Detail, "login") {
		t.Fatalf("health = %+v, %v", health, err)
	}
	client, err := NewClient("http://127.0.0.1:1", &http.Client{Timeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	provider.client = client
	health, err = provider.Health(context.Background())
	if err != nil || health.OK || health.Detail != "unreachable" {
		t.Fatalf("unreachable health = %+v, %v", health, err)
	}
}
