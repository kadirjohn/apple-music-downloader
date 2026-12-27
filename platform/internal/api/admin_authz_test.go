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
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
)

// newRoleEnv builds a server with one account of the given role, already logged in.
func newRoleEnv(t *testing.T, role string) (string, *http.Client, string) {
	t.Helper()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "authz.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	authSvc := auth.NewService(d, 3600e9, nil)
	hash, err := rbac.HashPassword("password-12345")
	if err != nil {
		t.Fatal(err)
	}
	roleID, err := d.RoleIDByName(ctx, role)
	if err != nil {
		t.Fatal(err)
	}
	username := "u_" + role
	if err := d.CreateUserForTest(ctx, domain.User{
		ID: domain.UserID(ids.New(ids.User)), Username: username,
		UsernameNormalized: db.NormalizeUsername(username), PasswordHash: hash,
		RoleID: roleID, Status: "enabled",
	}); err != nil {
		t.Fatal(err)
	}
	srv := api.NewServer(api.Server{DB: d, Auth: authSvc, Catalog: catalog.NewService(d),
		Requests:    &requests.Service{DB: d},
		Maintenance: &maintenance.Service{DB: d}})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	jar := &cookieJar{}
	client := &http.Client{Jar: jar}
	login := postJSON(t, client, ts.URL+"/api/platform/v1/auth/login", "", map[string]string{
		"username": username, "password": "password-12345",
	})
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(login, &body); err != nil || body.CSRFToken == "" {
		t.Fatalf("login: %s", login)
	}
	return ts.URL + "/api/platform/v1", client, body.CSRFToken
}

// A plain user holds no admin permission, so every admin read must be refused — the
// UI hiding a link is not a boundary.
func TestAdminRoutesRefusePlainUser(t *testing.T) {
	t.Parallel()
	base, client, csrf := newRoleEnv(t, rbac.RoleUser)
	paths := []string{
		"/admin/dashboard", "/admin/queue", "/admin/requests", "/admin/users",
		"/admin/tracks", "/admin/rights/policies", "/admin/providers",
		"/admin/storage/policy", "/admin/settings/maintenance", "/admin/backups",
		"/admin/telegram/bots", "/admin/storage/remote",
	}
	for _, p := range paths {
		resp, err := client.Get(base + p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		resp.Body.Close()
		// A route that is only mounted when its service is configured answers 404; every
		// mounted route must refuse.
		if resp.StatusCode == http.StatusNotFound {
			continue
		}
		if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s returned %d for a plain user, want 403/401", p, resp.StatusCode)
		}
	}
	// Mutations are refused too. (Use an existing user id so the refusal is about
	// permission, not a missing row.)
	me, err := client.Get(base + "/auth/me")
	if err != nil {
		t.Fatal(err)
	}
	var meBody struct {
		User struct {
			UserID string `json:"user_id"`
		} `json:"user"`
	}
	_ = json.NewDecoder(me.Body).Decode(&meBody)
	me.Body.Close()
	code, body := putJSONStatus(t, client, base+"/admin/users/"+meBody.User.UserID+"/limits", csrf,
		map[string]string{"daily_request_limit": "9999"})
	if code != http.StatusForbidden && code != http.StatusUnauthorized {
		t.Fatalf("limit override returned %d for a plain user: %s", code, body)
	}
}

// An operator may read the queue and providers but must not manage users, rights or
// storage policy — the role split is enforced server-side, not by the menu.
func TestOperatorCannotManageUsersOrPolicies(t *testing.T) {
	t.Parallel()
	base, client, _ := newRoleEnv(t, rbac.RoleOperator)
	allowed := []string{"/admin/queue", "/admin/providers"}
	for _, p := range allowed {
		resp, err := client.Get(base + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("operator should read %s, got %d", p, resp.StatusCode)
		}
	}
	// Rights review is granted at moderator level and inherited by operator, so it is
	// deliberately readable; user and storage management are not.
	denied := []string{"/admin/users", "/admin/storage/policy"}
	for _, p := range denied {
		resp, err := client.Get(base + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("operator must not read %s, got %d", p, resp.StatusCode)
		}
	}
}

// An admin reaches the operational surface but not owner-only secret rotation.
func TestAdminRoutesRespectRoleBoundaries(t *testing.T) {
	t.Parallel()
	base, client, _ := newRoleEnv(t, rbac.RoleAdmin)
	// Without a metrics service the dashboard answers 503 "not ready" rather than
	// panicking; the permission is what this test is about, so 503 counts as reached.
	// Backups are deliberately owner-only (admin:backup:*), so an admin is refused there.
	for _, p := range []string{"/admin/dashboard", "/admin/users", "/admin/storage/policy"} {
		resp, err := client.Get(base + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("admin should reach %s, got %d", p, resp.StatusCode)
		}
	}
	resp, err := client.Get(base + "/admin/backups")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("backups must be owner-only, admin got %d", resp.StatusCode)
	}
	// Bot token rotation needs admin:secrets:rotate, which only owner holds.
	code, body := postJSONStatus(t, client, base+"/admin/telegram/bots/x/rotate-token", "",
		map[string]string{"token": "t"})
	if code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("rotate-token returned %d for admin: %s", code, body)
	}
}

// An anonymous caller reaches nothing under /admin.
func TestAdminRoutesRequireSession(t *testing.T) {
	t.Parallel()
	base, _, _ := newRoleEnv(t, rbac.RoleUser)
	anon := &http.Client{}
	resp, err := anon.Get(base + "/admin/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous admin read returned %d, want 401", resp.StatusCode)
	}
}

// putJSONStatus issues a PUT with the CSRF header.
func putJSONStatus(t *testing.T, c *http.Client, url, csrf string, body map[string]string) (int, []byte) {
	t.Helper()
	payload, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPut, url, strings.NewReader(string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(strings.Builder)
	_, _ = copyAll(buf, resp.Body)
	return resp.StatusCode, []byte(buf.String())
}
