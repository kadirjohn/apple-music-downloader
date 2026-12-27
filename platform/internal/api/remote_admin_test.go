package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/api"
	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/storage/objectstore"
)

func newRemoteEnv(t *testing.T, srvURL string) tgEnv {
	t.Helper()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "ro.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	authSvc := auth.NewService(d, 3600e9, nil)
	hash, err := rbac.HashPassword("owner-password-123")
	if err != nil {
		t.Fatal(err)
	}
	roleID, err := d.RoleIDByName(ctx, rbac.RoleOwner)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CreateUserForTest(ctx, domain.User{
		ID: domain.UserID(ids.New(ids.User)), Username: "owner", UsernameNormalized: "owner",
		PasswordHash: hash, RoleID: roleID, Status: "enabled",
	}); err != nil {
		t.Fatal(err)
	}

	srv := api.NewServer(api.Server{DB: d, Auth: authSvc, Catalog: catalog.NewService(d),
		Requests: &requests.Service{DB: d}})
	if srvURL != "" {
		st, err := objectstore.New(objectstore.Config{
			Endpoint: srvURL, Bucket: "media", AccessKey: "A", SecretKey: "S",
			HTTPClient: http.DefaultClient,
		})
		if err != nil {
			t.Fatal(err)
		}
		srv.WithRemoteStore(st, srvURL, "media", "us-east-1")
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar := &cookieJar{}
	client := &http.Client{Jar: jar}
	login := postJSON(t, client, ts.URL+"/api/platform/v1/auth/login", "", map[string]string{
		"username": "owner", "password": "owner-password-123",
	})
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(login, &body); err != nil || body.CSRFToken == "" {
		t.Fatalf("login: %s", login)
	}
	return tgEnv{url: ts.URL + "/api/platform/v1", client: client, csrf: body.CSRFToken}
}

// With no object store configured the panel reports a disabled state and the probe is
// a no-op rather than an error.
func TestRemoteStatusDisabled(t *testing.T) {
	t.Parallel()
	env := newRemoteEnv(t, "")
	resp, err := env.client.Get(env.url + "/admin/storage/remote")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var st struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	if st.Enabled {
		t.Fatal("store must report disabled when unconfigured")
	}
}

// A reachable store passes the probe; an unreachable one reports the failure without
// leaking credentials.
func TestRemoteProbe(t *testing.T) {
	t.Parallel()
	var puts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			puts++
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	env := newRemoteEnv(t, srv.URL)
	code, body := postJSONStatus(t, env.client, env.url+"/admin/storage/remote/test", env.csrf, map[string]string{})
	if code != http.StatusOK {
		t.Fatalf("probe status %d: %s", code, body)
	}
	if puts != 1 {
		t.Fatalf("expected exactly one probe write, got %d", puts)
	}
	payload := string(body)
	for _, want := range []string{`"enabled":true`, `"reachable":true`} {
		if !strings.Contains(payload, want) {
			t.Fatalf("probe response missing %s: %s", want, payload)
		}
	}
	// The secret key must never appear in a response.
	if strings.Contains(payload, "S\"") || strings.Contains(payload, "secret") {
		t.Fatalf("probe leaked credentials: %s", payload)
	}
}

// An unreachable store yields reachable=false with a stable code, never a 500.
func TestRemoteProbeUnreachable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	env := newRemoteEnv(t, srv.URL)
	code, body := postJSONStatus(t, env.client, env.url+"/admin/storage/remote/test", env.csrf, map[string]string{})
	if code != http.StatusOK {
		t.Fatalf("an unreachable store is an answer, not an error: %d %s", code, body)
	}
	if !strings.Contains(string(body), "remote_write_failed") {
		t.Fatalf("expected a stable error code: %s", body)
	}
}
