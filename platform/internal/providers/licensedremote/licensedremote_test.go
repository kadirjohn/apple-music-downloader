package licensedremote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/providers"
)

// The origin is operator configuration, so a source mapping must not be able to point
// the fetch somewhere else. These are the guards that make that true.
func TestNewRejectsUnsafeOrigins(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		cfg  Config
	}{
		{"empty", Config{}},
		{"plain http to a remote host", Config{BaseURL: "http://files.example.test"}},
		{"private ip", Config{BaseURL: "https://10.0.0.5"}},
		{"loopback ip", Config{BaseURL: "https://127.0.0.1"}},
		{"localhost name", Config{BaseURL: "https://localhost"}},
		{"link-local", Config{BaseURL: "https://169.254.169.254"}},
		{"no scheme", Config{BaseURL: "files.example.test"}},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(tc.cfg); err == nil {
				t.Fatalf("%s: expected rejection", tc.name)
			}
		})
	}
}

func TestNewAcceptsPublicHTTPS(t *testing.T) {
	t.Parallel()
	p, err := New(Config{BaseURL: "https://files.example.test"})
	if err != nil {
		t.Fatalf("public https must be accepted: %v", err)
	}
	if p.ID() != ID {
		t.Fatalf("id = %q", p.ID())
	}
}

// An external id must be a relative key. A host, scheme or traversal would let a source
// mapping redirect the fetch.
func TestObjectURLRejectsEscapes(t *testing.T) {
	t.Parallel()
	p, err := New(Config{BaseURL: "https://files.example.test/audio"})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "/etc/passwd", "../secret", "a/../../b", "https://evil.test/x", "//evil.test/x", "a\\b", "a\x00b"} {
		if _, oerr := p.objectURL(bad); oerr == nil {
			t.Fatalf("external id %q must be rejected", bad)
		}
	}
	got, err := p.objectURL("track-1.wav")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://files.example.test/audio/track-1.wav" {
		t.Fatalf("url = %q", got)
	}
}

// A real round trip: HEAD for metadata, GET for bytes, with the token attached and the
// body streamed rather than buffered.
func TestFetchStreamsAuthorizedBytes(t *testing.T) {
	t.Parallel()
	payload := []byte("RIFF____WAVEfmt audio-bytes")
	var sawAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/audio/song.wav" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		// Declare the real length; a mismatched Content-Length makes net/http truncate the
		// response, which would test the fixture rather than the provider.
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		if r.Method == http.MethodHead {
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	p, err := New(Config{BaseURL: srv.URL + "/audio", Token: "s3cret", AllowPrivate: true, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	meta, err := p.Resolve(context.Background(), providers.SourceRef{ExternalID: "song.wav"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if meta.SizeBytes != int64(len(payload)) || meta.MIMEType != "audio/wav" {
		t.Fatalf("metadata: %+v", meta)
	}
	stream, err := p.Open(context.Background(), providers.ApprovedAsset{SourceRef: providers.SourceRef{ExternalID: "song.wav"}})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer stream.Reader.Close()
	got, _ := io.ReadAll(stream.Reader)
	if string(got) != string(payload) {
		t.Fatalf("bytes = %q", got)
	}
	if sawAuth != "Bearer s3cret" {
		t.Fatalf("authorization header = %q", sawAuth)
	}
}

// A missing object must fail as a classified provider error, not a bare network error.
func TestResolveClassifiesMissingObject(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()
	p, err := New(Config{BaseURL: srv.URL, AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Resolve(context.Background(), providers.SourceRef{ExternalID: "x.wav"})
	var pe *providers.ProviderError
	if !errors.As(err, &pe) {
		t.Fatalf("expected a ProviderError, got %v", err)
	}
	if pe.HTTPStatus != http.StatusNotFound {
		t.Fatalf("status = %d", pe.HTTPStatus)
	}
}

// An object larger than the ceiling must fail mid-stream rather than be truncated into a
// file that only fails verification later.
func TestOpenRejectsOversizeStream(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(big))
	}))
	defer srv.Close()
	p, err := New(Config{BaseURL: srv.URL, AllowPrivate: true, MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := p.Open(context.Background(), providers.ApprovedAsset{SourceRef: providers.SourceRef{ExternalID: "big.wav"}})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer stream.Reader.Close()
	if _, rerr := io.ReadAll(stream.Reader); rerr == nil {
		t.Fatal("an oversize stream must fail while reading")
	}
}
