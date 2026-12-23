package objectstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeS3 is a minimal path-style S3 used to exercise signing and the verbs.
type fakeS3 struct {
	mu       sync.Mutex
	objects  map[string][]byte
	lastAuth string
	requests int
}

func newFakeS3() (*fakeS3, *httptest.Server) {
	f := &fakeS3{objects: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	return f, srv
}

func (f *fakeS3) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	f.lastAuth = r.Header.Get("Authorization")
	// Path is /<bucket>/<key...>
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)
	if len(parts) < 2 {
		http.Error(w, "bad", http.StatusBadRequest)
		return
	}
	key := parts[1]
	switch r.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.objects[key] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodHead, http.MethodGet:
		data, ok := f.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", itoa(len(data)))
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusOK)
			w.Write(data)
			return
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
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

func newStore(t *testing.T, srv *httptest.Server) *Store {
	t.Helper()
	s, err := New(Config{
		Endpoint: srv.URL, Bucket: "media", Region: "eu-central-1",
		AccessKey: "AKIDEXAMPLE", SecretKey: "secret",
		HTTPClient: srv.Client(),
		Now:        func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPutStatOpenDelete(t *testing.T) {
	t.Parallel()
	_, srv := newFakeS3()
	defer srv.Close()
	s := newStore(t, srv)
	ctx := context.Background()

	payload := []byte("RIFF....WAVEfmt fake audio bytes")
	key := s.ObjectKey("ast_abc", strings.Repeat("ab", 32), "wav")
	if !strings.HasSuffix(key, "ast_abc.wav") || !strings.HasPrefix(key, "v1/ab/") {
		t.Fatalf("unexpected key shape: %s", key)
	}

	if err := s.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)), "audio/wav"); err != nil {
		t.Fatal(err)
	}
	size, err := s.Stat(ctx, key)
	if err != nil || size != int64(len(payload)) {
		t.Fatalf("stat: %v size=%d", err, size)
	}
	rc, n, err := s.Open(ctx, key, "")
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, _ := io.ReadAll(rc)
	if !bytes.Equal(got, payload) || n != int64(len(payload)) {
		t.Fatalf("open mismatch: %d bytes, content equal=%v", n, bytes.Equal(got, payload))
	}
	if err := s.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	// Deleting a missing object is success.
	if err := s.Delete(ctx, key); err != nil {
		t.Fatalf("idempotent delete: %v", err)
	}
}

func TestRequestsAreSigned(t *testing.T) {
	t.Parallel()
	f, srv := newFakeS3()
	defer srv.Close()
	s := newStore(t, srv)
	if err := s.Put(context.Background(), "v1/aa/x.wav", strings.NewReader("x"), 1, "audio/wav"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	auth := f.lastAuth
	f.mu.Unlock()
	for _, want := range []string{"AWS4-HMAC-SHA256", "Credential=AKIDEXAMPLE/", "/eu-central-1/s3/aws4_request", "SignedHeaders=", "Signature="} {
		if !strings.Contains(auth, want) {
			t.Fatalf("authorization header missing %q: %s", want, auth)
		}
	}
}

func TestUnsafeKeysRejected(t *testing.T) {
	t.Parallel()
	_, srv := newFakeS3()
	defer srv.Close()
	s := newStore(t, srv)
	for _, key := range []string{"", "/etc/passwd", "../escape"} {
		if err := s.Put(context.Background(), key, strings.NewReader("x"), 1, ""); err == nil {
			t.Fatalf("key %q must be rejected", key)
		}
	}
}

func TestNotConfigured(t *testing.T) {
	t.Parallel()
	if _, err := New(Config{}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("expected ErrNotConfigured, got %v", err)
	}
	if _, err := New(Config{Endpoint: "https://s3.example", Bucket: "b"}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("missing credentials must be ErrNotConfigured, got %v", err)
	}
}

func TestLoadCredentials(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := dir + "/creds"
	if err := writeFile(p, "# comment\nAKID:secret\n"); err != nil {
		t.Fatal(err)
	}
	ak, sk, err := LoadCredentials(p)
	if err != nil || ak != "AKID" || sk != "secret" {
		t.Fatalf("got %q %q %v", ak, sk, err)
	}
	if err := writeFile(p, "garbage\n"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadCredentials(p); err == nil {
		t.Fatal("malformed credential file must fail")
	}
}

func writeFile(p, content string) error {
	return os.WriteFile(p, []byte(content), 0o600)
}
