package telegram_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

// A local Bot API daemon is addressed exactly like the cloud API but on an internal
// base URL. This verifies the client honours that base for every call, which is what
// makes large-file delivery possible without touching cloud limits.
func TestLocalBotAPIBaseIsUsed(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	var sawPath atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		sawPath.Store(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":42,"is_bot":true,"username":"localbot","first_name":"L"}}`))
		case strings.HasSuffix(r.URL.Path, "/getChat"):
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":-100,"type":"channel","title":"Local"}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":7,"chat":{"id":-100},"document":{"file_id":"fid","file_unique_id":"u","file_size":3}}}`))
		}
	}))
	defer srv.Close()

	c, err := telegram.NewBotAPI(telegram.ClientConfig{
		BaseURL: srv.URL, Token: "local-token", HTTPClient: srv.Client(),
		// A local daemon accepts much larger uploads than the cloud API.
		MaxUploadBytes: 1500 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL() != srv.URL {
		t.Fatalf("base URL not honoured: %s", c.BaseURL())
	}
	me, err := c.GetMe(context.Background())
	if err != nil || me.ID != 42 || me.Username != "localbot" {
		t.Fatalf("getMe against local base: %v %+v", err, me)
	}
	// A large upload is permitted in local mode (the cloud clamp must not apply).
	rec, err := c.SendDocument(context.Background(), telegram.Target{ChatID: "-100"},
		telegram.DocumentInput{Filename: "big.flac", Reader: readSeek{bytes.NewReader([]byte("RIFF"))}, SizeBytes: 4})
	if err != nil {
		t.Fatalf("local-mode upload: %v (calls=%d)", err, hits.Load())
	}
	if rec.MessageID == 0 {
		t.Fatal("no receipt")
	}
	if hits.Load() < 2 {
		t.Fatalf("expected getMe and the upload to reach the local base, got %d", hits.Load())
	}
	if !strings.HasPrefix(sawPath.Load().(string), "/botlocal-token/") {
		t.Fatalf("token not in the documented path form: %s", sawPath.Load())
	}
}

// The cloud base clamps uploads to the documented 50 MB ceiling even when a larger
// limit is configured, so a misconfiguration cannot silently produce rejects.
func TestCloudUploadLimitIsClamped(t *testing.T) {
	t.Parallel()
	c, err := telegram.NewBotAPI(telegram.ClientConfig{
		BaseURL: telegram.CloudBaseURL, Token: "t", MaxUploadBytes: 1500 << 20,
		HTTPClient: &http.Client{},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 60 MB must be refused before any network call happens.
	_, err = c.SendDocument(context.Background(), telegram.Target{ChatID: "-1"},
		telegram.DocumentInput{Filename: "big", Reader: readSeek{bytes.NewReader(nil)}, SizeBytes: 60 << 20})
	var te *telegram.Error
	if err == nil {
		t.Fatal("a 60 MB upload to the cloud API must be refused")
	}
	if !errors.As(err, &te) || te.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %v", err)
	}
}

// readSeek adapts a byte slice to the ReadSeekCloser the client expects.
type readSeek struct{ *bytes.Reader }

func (readSeek) Close() error { return nil }
