package artwork

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

const tinyPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Y9ZrXsAAAAASUVORK5CYII="

func artworkTestDB(t *testing.T, rawURL string) *db.DB {
	t.Helper()
	database, _, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "artwork.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.CreateTrack(context.Background(), database.SQL, domain.Track{
		ID: "trk_art", Title: "Song", Artist: "Artist", ArtworkURL: rawURL, Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	return database
}

func TestFetchFillsTemplateAndVerifiesImage(t *testing.T) {
	t.Parallel()
	png, err := base64.StdEncoding.DecodeString(tinyPNG)
	if err != nil {
		t.Fatal(err)
	}
	var requestedPath atomic.Value
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath.Store(r.URL.Path)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer server.Close()

	service := NewService(artworkTestDB(t, server.URL+"/{w}x{h}bb.jpg"), server.Client())
	service.allowHost = func(host string) bool { return host == "127.0.0.1" }
	image, err := service.Fetch(context.Background(), "trk_art", 0)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got := requestedPath.Load(); got != "/640x640bb.webp" {
		t.Fatalf("request path = %q", got)
	}
	if image.ContentType != "image/png" || string(image.Bytes) != string(png) {
		t.Fatalf("unexpected image: type=%q bytes=%d", image.ContentType, len(image.Bytes))
	}
}

func TestFetchRejectsUnsafeUpstreams(t *testing.T) {
	t.Parallel()
	t.Run("host", func(t *testing.T) {
		service := NewService(artworkTestDB(t, "https://example.com/{w}x{h}bb.jpg"), nil)
		if _, err := service.Fetch(context.Background(), "trk_art", DefaultWidth); !errors.Is(err, ErrUpstream) {
			t.Fatalf("error = %v, want ErrUpstream", err)
		}
	})
	t.Run("width", func(t *testing.T) {
		service := NewService(artworkTestDB(t, "https://is1-ssl.mzstatic.com/{w}x{h}bb.jpg"), nil)
		if _, err := service.Fetch(context.Background(), "trk_art", MinWidth-1); !errors.Is(err, ErrInvalidWidth) {
			t.Fatalf("error = %v, want ErrInvalidWidth", err)
		}
	})
	t.Run("content", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("<html>not an image</html>"))
		}))
		defer server.Close()
		service := NewService(artworkTestDB(t, server.URL+"/cover.jpg"), server.Client())
		service.allowHost = func(host string) bool { return host == "127.0.0.1" }
		if _, err := service.Fetch(context.Background(), "trk_art", DefaultWidth); !errors.Is(err, ErrUpstream) {
			t.Fatalf("error = %v, want ErrUpstream", err)
		}
	})
	t.Run("redirect", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://example.com/stolen", http.StatusFound)
		}))
		defer server.Close()
		service := NewService(artworkTestDB(t, server.URL+"/cover.jpg"), server.Client())
		service.allowHost = func(host string) bool { return host == "127.0.0.1" }
		if _, err := service.Fetch(context.Background(), "trk_art", DefaultWidth); !errors.Is(err, ErrUpstream) {
			t.Fatalf("error = %v, want ErrUpstream", err)
		}
	})
}

func TestRemoteURLKeepsPresignedAddressVerbatim(t *testing.T) {
	t.Parallel()
	service := NewService(nil, nil)
	const signed = "https://is1-ssl.mzstatic.com/art/cover.jpg?token=abc123"
	got, err := service.remoteURL(signed, DefaultWidth)
	if err != nil {
		t.Fatal(err)
	}
	if got != signed {
		t.Fatalf("signed URL changed: %q", got)
	}
}
