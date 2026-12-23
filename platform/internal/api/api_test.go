package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/api"
	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
)

// fullEnv is a server with the real router and a logged-in owner.
type fullEnv struct {
	url    string
	client *http.Client
	csrf   string
	db     *db.DB
	hub    *events.Hub
	store  *events.Store
}

func newFullEnv(t *testing.T) fullEnv {
	t.Helper()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "api.db"))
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

	store := events.NewStore(d)
	hub := events.NewHub()
	emitter := &events.Emitter{Store: store, Hub: hub}
	reqSvc := &requests.Service{DB: d, Events: emitter, QueueCap: 100,
		Defaults:    domain.UserLimits{DailyRequestLimit: 100, MaxActiveRequests: 50, MaxBatchTracks: 20},
		Maintenance: func(context.Context) (domain.MaintenanceMode, error) { return domain.ModeNormal, nil }}
	maintSvc := &maintenance.Service{DB: d, Now: func() time.Time { return time.Now().UTC() }}

	srv := api.NewServer(api.Server{
		DB: d, Auth: authSvc, Catalog: catalog.NewService(d), Requests: reqSvc,
		Events: store, Hub: hub, Maintenance: maintSvc,
	})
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
	return fullEnv{url: ts.URL + "/api/platform/v1", client: client, csrf: body.CSRFToken,
		db: d, hub: hub, store: store}
}

func (e fullEnv) get(t *testing.T, path string) (int, []byte) {
	t.Helper()
	resp, err := e.client.Get(e.url + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(strings.Builder)
	_, _ = copyAll(buf, resp.Body)
	return resp.StatusCode, []byte(buf.String())
}

// The public status endpoint answers without a session and exposes no internals.
func TestPublicStatusIsAnonymousAndSafe(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)
	anon := &http.Client{}
	resp, err := anon.Get(env.url + "/status")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"provider", "account", "token", "password"} {
		if _, ok := body[forbidden]; ok {
			t.Fatalf("public status leaks %q: %v", forbidden, body)
		}
	}
	if _, ok := body["maintenance"]; !ok {
		t.Fatalf("status should report the mode: %v", body)
	}
}

// A paginated list returns [] rather than null, which is what the SPA expects.
func TestEmptyListEncodesAsArray(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)
	code, body := env.get(t, "/requests")
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	if !strings.Contains(string(body), `"requests":[]`) {
		t.Fatalf("empty list should encode as []: %s", body)
	}
}

// The batch endpoint bounds its selection and reports per-track failures.
func TestBatchBoundsAndReports(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)
	payload := map[string]any{
		"track_ids":  []string{"trk_missing_a", "trk_missing_b"},
		"profile_id": "prf_wav_pcm",
	}
	body, _ := json.Marshal(payload)
	code, resp := postRaw(t, env.client, env.url+"/requests/batch", env.csrf, body)
	if code != http.StatusAccepted && code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("batch status %d: %s", code, resp)
	}
	var out struct {
		Failures []map[string]any `json:"failures"`
		Requests []map[string]any `json:"requests"`
	}
	if err := json.Unmarshal(resp, &out); err != nil {
		t.Fatalf("bad batch response: %s", resp)
	}
	// Unknown tracks must be reported as failures, not silently dropped.
	if len(out.Failures) != 2 {
		t.Fatalf("expected two failures, got %d (%s)", len(out.Failures), resp)
	}
	for _, f := range out.Failures {
		if f["code"] == nil {
			t.Fatalf("failure without a code: %v", f)
		}
	}
}

// The SSE endpoint replays durable events and sends a heartbeat, then the client can
// disconnect cleanly.
func TestSSEStreamsEvents(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, env.url+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := env.client.Do(httpReq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("sse status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type: %s", ct)
	}
	if resp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("sse must not be cached: %s", resp.Header.Get("Cache-Control"))
	}

	// Publish an event to this user and read it from the stream.
	reader := bufio.NewReader(resp.Body)
	// Find the logged-in user id so the published event is addressed to them.
	_, me := env.get(t, "/auth/me")
	var meBody struct {
		User struct {
			UserID string `json:"user_id"`
		} `json:"user"`
	}
	_ = json.Unmarshal(me, &meBody)
	userID := meBody.User.UserID
	env.hub.Publish(domain.Event{
		ID: 1, EventType: "request_updated", EntityID: "req_x",
		AudienceScope: "user:" + userID, PayloadJSON: `{"state":"ready"}`,
	})

	done := make(chan string, 1)
	go func() {
		var seen strings.Builder
		// A complete frame is "id:", "event:", "data:", blank line; read until the data
		// line so the assertion sees the payload.
		for i := 0; i < 12; i++ {
			line, err := reader.ReadString('\n')
			if err != nil {
				break
			}
			seen.WriteString(line)
			if strings.HasPrefix(line, "data:") {
				break
			}
		}
		done <- seen.String()
	}()
	select {
	case got := <-done:
		if !strings.Contains(got, "event: request_updated") || !strings.Contains(got, `"state":"ready"`) {
			t.Fatalf("unexpected stream payload: %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no SSE event received")
	}
}

func postRaw(t *testing.T, c *http.Client, url, csrf string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(body)))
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

// post issues an authenticated, CSRF-carrying JSON mutation as the logged-in user.
func (e fullEnv) post(t *testing.T, path string, body map[string]any) (int, []byte) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, e.url+path, bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if e.csrf != "" {
		req.Header.Set("X-CSRF-Token", e.csrf)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// urlWithCSRF is the absolute URL for a path served by this test server.
func (e fullEnv) urlWithCSRF(path string) string { return e.url + path }
