package amdl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The client's promise is that it can only reach fixed diagnostic routes and can only
// return an allow-listed shape. A private engine that returns secrets must not leak them
// through the admin panel.
func TestStatusReducesResponseToAllowListedFields(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/health":
			_, _ = w.Write([]byte(`{"status":"ok","api_key":"sk-should-never-leak","cookies":"session=abc"}`))
		case "/api/v1/system":
			_, _ = w.Write([]byte(`{
				"version":"2.9.1","uptime_seconds":1234,
				"queue":{"depth":7},"workers":{"pool":3},
				"accounts":[{"username":"person@example.test","token":"secret"}],
				"config":{"proxy_password":"hunter2"}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.Status(context.Background())
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !st.Reachable || st.BuildVersion != "2.9.1" || st.QueueDepth != 7 || st.WorkerPool != 3 {
		t.Fatalf("unexpected status: %+v", st)
	}
	// The returned struct has no field that could carry the extra data.
	rendered := strings.ToLower(st.BuildVersion + st.Error)
	for _, secret := range []string{"sk-", "secret", "hunter2", "person@example", "session="} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("diagnostics leaked %q", secret)
		}
	}
}

// Only the fixed routes are reachable: the client builds its own paths from a fixed base.
func TestOnlyDiagnosticPathsAreRequested(t *testing.T) {
	t.Parallel()
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "GET /api/v1/") {
			t.Fatalf("unexpected request %q", p)
		}
	}
	if len(paths) == 0 {
		t.Fatal("expected diagnostic requests")
	}
}

// A base URL with a path is reduced to its origin, so a crafted base cannot add routes.
func TestNewReducesBaseToOrigin(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/health" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL + "/evil/prefix")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Status(context.Background()); err != nil {
		t.Fatalf("status: %v", err)
	}
}

func TestNewRejectsInvalidBase(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "not-a-url", "://missing"} {
		if _, err := New(bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
}
