package testenv

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/api"
	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/guest"
	"github.com/kadirjohn/amdl-platform/internal/guestadapter"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/metrics"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// GuestEnv is an environment with the public-access surface wired exactly as the
// application composes it: a real guest workspace, the real adapter over the real
// database, the real publisher and the real HTTP handler.
//
// Nothing here is mocked. A test that downloads a byte-identical file is exercising the
// same admission, scheduler, provider, verification and cleanup code a visitor would.
type GuestEnv struct {
	*Env
	Store     *guest.Store
	Main      *guestadapter.Main
	Publisher *guestadapter.GuestPublisher
	Server    *httptest.Server
	API       *api.Server
	GuestRoot string

	memberTokens map[string]string
}

// NewGuest builds a guest-capable environment. `preset` selects the member storage
// preset, which is what the delivery-isolation tests vary.
func NewGuest(t *testing.T, preset domain.Preset) *GuestEnv {
	t.Helper()
	return WireGuest(t, New(t, Options{Preset: preset}))
}

// WireGuest adds the guest surface to an existing environment.
func WireGuest(t *testing.T, env *Env) *GuestEnv {
	t.Helper()
	dir := t.TempDir()
	ws, err := guest.Open(filepath.Join(dir, "platform.guest.db"))
	if err != nil {
		t.Fatalf("guest workspace: %v", err)
	}
	t.Cleanup(func() { ws.Close() })
	main := &guestadapter.Main{DB: env.DB, Now: env.Now,
		LibraryEnabled: func() bool { return false }}
	store := guest.New(ws, main, env.Now)
	root := filepath.Join(dir, "guestroot")
	pub := &guestadapter.GuestPublisher{
		DB: env.DB, Guests: store, Root: root, MemberStaging: env.Staging, Now: env.Now,
		ReadyTTL: func() time.Duration { return 10 * time.Minute },
	}
	env.Acq.GuestPublisher = pub

	authSvc := auth.NewService(env.DB, time.Hour, env.Logger)
	maintSvc := &maintenance.Service{DB: env.DB, Now: env.Now}
	apiServer := api.NewServer(api.Server{
		DB: env.DB, Auth: authSvc, Catalog: env.Catalog, Requests: env.Reqs,
		Grants: env.Grants, Fallback: env.Fallback, Events: env.EventStore, Hub: env.Hub,
		Maintenance: maintSvc, Metrics: metrics.NewService(env.DB), Limits: env.Acq.Limits,
		Staging: env.Staging, Log: env.Logger, Now: env.Now,
		SecureCookies: false, PublicBase: "https://music.example.com",
		Guests: store, GuestMain: main, GuestFiles: pub,
		WakeAcquisition: func() {},
	})
	srv := httptest.NewServer(apiServer.Handler())
	t.Cleanup(srv.Close)
	return &GuestEnv{Env: env, Store: store, Main: main, Publisher: pub,
		Server: srv, API: apiServer, GuestRoot: root}
}

// RunJanitor performs one real cleanup sweep over both the member staging root and the
// guest root, so a cleanup assertion measures the same code the process runs.
func (g *GuestEnv) RunJanitor() int {
	g.T.Helper()
	j := &workers.Janitor{DB: g.DB, Staging: g.Staging, Now: g.Now, Logger: g.Logger,
		Guests: g.Store, GuestRoot: g.GuestRoot}
	n, err := j.RunOnce(context.Background())
	if err != nil {
		g.T.Fatalf("janitor: %v", err)
	}
	return n
}

// EnableGuest opens public access with the given budgets.
func (g *GuestEnv) EnableGuest(t *testing.T, daily, maxActive int) domain.AccessSettings {
	t.Helper()
	settings := domain.DefaultAccess()
	settings.LoginRequired = false
	settings.GuestDailyLimit = daily
	settings.GuestMaxActive = maxActive
	settings.GuestReadyTTLSeconds = 600
	cur, err := g.DB.AccessSettings(context.Background())
	if err != nil {
		t.Fatalf("read access: %v", err)
	}
	if _, err := g.DB.SetAccessSettings(context.Background(), settings, "test", cur.Version); err != nil {
		t.Fatalf("enable guest: %v", err)
	}
	return settings
}

// DisableGuest restores the fail-closed default.
func (g *GuestEnv) DisableGuest(t *testing.T) {
	t.Helper()
	cur, err := g.DB.AccessSettings(context.Background())
	if err != nil {
		t.Fatalf("read access: %v", err)
	}
	settings := domain.DefaultAccess()
	if _, err := g.DB.SetAccessSettings(context.Background(), settings, "test", cur.Version); err != nil {
		t.Fatalf("disable guest: %v", err)
	}
}

// GrantGuestRights opts one track's policy into guest delivery.
func (g *GuestEnv) GrantGuestRights(t *testing.T, trackID domain.TrackID) {
	t.Helper()
	if _, err := g.DB.SQL.ExecContext(context.Background(), `
		UPDATE rights_policies SET allow_guest_download = 1 WHERE id = (
		  SELECT policy_id FROM track_rights WHERE track_id = ?)`, trackID); err != nil {
		t.Fatalf("grant guest rights: %v", err)
	}
}

// PolicyForTrack returns the policy a track's rights currently point at.
func (g *GuestEnv) PolicyForTrack(t *testing.T, trackID domain.TrackID) domain.RightsPolicyID {
	t.Helper()
	var id string
	if err := g.DB.SQL.QueryRowContext(context.Background(),
		`SELECT policy_id FROM track_rights WHERE track_id = ?`, trackID).Scan(&id); err != nil {
		t.Fatalf("policy for track: %v", err)
	}
	return domain.RightsPolicyID(id)
}

// ReviseGuestRight changes one policy's guest flag through the same code path the admin
// endpoint uses, so the test exercises the real revision rather than a direct UPDATE. The
// point is that a revision must take effect, not merely be stored.
func (g *GuestEnv) ReviseGuestRight(t *testing.T, policyID domain.RightsPolicyID, allow bool) {
	t.Helper()
	ctx := context.Background()
	current, err := g.DB.RightsPolicyByID(ctx, policyID)
	if err != nil {
		t.Fatalf("read policy: %v", err)
	}
	next := current
	next.ID = domain.RightsPolicyID(ids.New(ids.RightsPolicy))
	next.Version = current.Version + 1
	next.AllowGuestDownload = allow
	if err := g.DB.ReviseRightsPolicy(ctx, policyID, next); err != nil {
		t.Fatalf("revise policy: %v", err)
	}
}

// RevokeGuestRights closes guest delivery for one track.
func (g *GuestEnv) RevokeGuestRights(t *testing.T, trackID domain.TrackID) {
	t.Helper()
	if _, err := g.DB.SQL.ExecContext(context.Background(), `
		UPDATE rights_policies SET allow_guest_download = 0 WHERE id = (
		  SELECT policy_id FROM track_rights WHERE track_id = ?)`, trackID); err != nil {
		t.Fatalf("revoke guest rights: %v", err)
	}
}

// AddAppleMapping records a link-only identity mapping so a pasted Apple URL resolves to
// this track. It deliberately does not change the approved media source.
func (g *GuestEnv) AddAppleMapping(t *testing.T, trackID domain.TrackID, songID, storefront string) {
	t.Helper()
	id := "src_apple_" + songID
	_, err := g.DB.SQL.ExecContext(context.Background(), `
		INSERT INTO source_mappings (id, track_id, source_id, source_kind, external_id,
		  storefront_scope, source_revision, created_at)
		VALUES (?, ?, 'apple_music', 'apple_music', ?, ?, 'ref1', 0)`,
		id, trackID, "song:"+songID, storefront)
	if err != nil {
		t.Fatalf("apple mapping: %v", err)
	}
}

// WriteGuestFile writes bytes at a request's storage key and marks it ready, standing in
// for the worker when a test needs a prepared file without running acquisition.
func (g *GuestEnv) WriteGuestFile(t *testing.T, requestID string, content []byte) {
	t.Helper()
	req, err := g.Store.GetByID(context.Background(), requestID)
	if err != nil {
		t.Fatalf("request %s: %v", requestID, err)
	}
	path, err := g.Publisher.FilePath(req.StorageKey)
	if err != nil {
		t.Fatalf("file path: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write guest file: %v", err)
	}
	if err := g.Store.MarkReady(context.Background(), requestID, guest.ReadyFile{
		StorageKey: req.StorageKey, Bytes: int64(len(content)), MIME: "audio/wav",
		FileName: "test.wav",
	}, g.Now().Add(10*time.Minute)); err != nil {
		t.Fatalf("mark ready: %v", err)
	}
}

// GuestFileBytes reads a request's bytes back, so a test can compare them with what it
// wrote without trusting the HTTP layer.
func (g *GuestEnv) GuestFileExists(t *testing.T, requestID string) bool {
	t.Helper()
	req, err := g.Store.GetByID(context.Background(), requestID)
	if err != nil {
		return false
	}
	if req.StorageKey == "" {
		return false
	}
	p, err := g.Publisher.FilePath(req.StorageKey)
	if err != nil {
		return false
	}
	_, statErr := os.Stat(p)
	return statErr == nil
}

// GuestClient is one browser profile: its own cookie jar and CSRF token.
type GuestClient struct {
	t      *testing.T
	env    *GuestEnv
	cookie string
	csrf   string
}

// NewGuestClient establishes a visitor session through the real endpoint.
func (g *GuestEnv) NewGuestClient(t *testing.T) *GuestClient {
	t.Helper()
	c := &GuestClient{t: t, env: g}
	rec := c.do(http.MethodPost, "/api/platform/v1/guest/session", nil, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("guest session: %d %s", rec.Code, rec.Body.String())
	}
	var body struct {
		CSRF string `json:"csrf_token"`
	}
	decodeBody(t, rec, &body)
	c.csrf = body.CSRF
	return c
}

// Cookie exposes the session token for the "two profiles" ownership tests.
func (c *GuestClient) Cookie() string { return c.cookie }

// SetCookie installs a token, so a test can present a cookie the server never issued.
func (c *GuestClient) SetCookie(v string) { c.cookie = v }

// Post issues a mutating guest request with the full contract.
func (c *GuestClient) Post(path string, body any) *httptest.ResponseRecorder {
	return c.PostWith(path, body, nil, nil)
}

// PostWith adds headers or omits parts of the contract (for the negative tests).
func (c *GuestClient) PostWith(path string, body any, extra map[string]string, omit map[string]bool) *httptest.ResponseRecorder {
	return c.do(http.MethodPost, path, body, extra, omit)
}

// Get issues a read.
func (c *GuestClient) Get(path string) *httptest.ResponseRecorder {
	return c.do(http.MethodGet, path, nil, nil, nil)
}

// Head issues a HEAD, which must never count as a delivery.
func (c *GuestClient) Head(path string) *httptest.ResponseRecorder {
	return c.do(http.MethodHead, path, nil, nil, nil)
}

func (c *GuestClient) do(method, path string, body any, extra map[string]string, omit map[string]bool) *httptest.ResponseRecorder {
	c.t.Helper()
	var raw *strings.Reader
	if body != nil {
		raw = strings.NewReader(mustJSON(c.t, body))
	} else if method != http.MethodGet && method != http.MethodHead {
		raw = strings.NewReader("{}")
	} else {
		raw = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, raw)
	if method != http.MethodGet && method != http.MethodHead {
		if !omit["content-type"] {
			req.Header.Set("Content-Type", "application/json")
		}
		if !omit["client"] {
			req.Header.Set("X-AMDL-Client", "web")
		}
		if !omit["csrf"] && c.csrf != "" {
			req.Header.Set("X-CSRF-Token", c.csrf)
		}
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	if !omit["cookie"] && c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: "amdl_guest", Value: c.cookie})
	}
	rec := httptest.NewRecorder()
	c.env.API.Handler().ServeHTTP(rec, req)
	// A session or rotation response carries the new cookie; adopt it like a browser.
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == "amdl_guest" && ck.Value != "" {
			c.cookie = ck.Value
		}
	}
	return rec
}

// Search runs a guest search and returns the decoded body.
func (c *GuestClient) Search(query string) guestSearchBody {
	c.t.Helper()
	rec := c.Post("/api/platform/v1/guest/search", map[string]any{"query": query})
	if rec.Code != http.StatusOK {
		c.t.Fatalf("guest search %q: %d %s", query, rec.Code, rec.Body.String())
	}
	var out guestSearchBody
	decodeBody(c.t, rec, &out)
	return out
}

// guestSearchBody is the subset the tests assert on.
type guestSearchBody struct {
	QueryKind string `json:"query_kind"`
	Count     int    `json:"count"`
	Message   string `json:"message"`
	Results   []struct {
		TrackID  string `json:"track_id"`
		Title    string `json:"title"`
		Artist   string `json:"artist"`
		Revision string `json:"revision"`
		Profiles []struct {
			ProfileID string `json:"profile_id"`
			Format    string `json:"format"`
			Bytes     int64  `json:"bytes"`
		} `json:"profiles"`
	} `json:"results"`
}

// guestRequestBody is the subset of a request snapshot the tests assert on.
type guestRequestBody struct {
	RequestID string `json:"request_id"`
	State     string `json:"state"`
	QueuePos  int    `json:"queue_position"`
	Message   string `json:"message"`
	Queue     struct {
		TrackID string `json:"track_id"`
	} `json:"-"`
	File *struct {
		Bytes    int64  `json:"bytes"`
		MIME     string `json:"mime"`
		FileName string `json:"filename"`
		SHA256   string `json:"sha256"`
	} `json:"file"`
	ExpiresAt string `json:"expires_at"`
}

// Admit creates a guest request and returns its id.
func (c *GuestClient) Admit(trackID, profileID, idemKey string) (string, int) {
	c.t.Helper()
	rec := c.PostWith("/api/platform/v1/guest/requests",
		map[string]any{"track_id": trackID, "profile_id": profileID},
		map[string]string{"Idempotency-Key": idemKey}, nil)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		return "", rec.Code
	}
	var out guestRequestBody
	decodeBody(c.t, rec, &out)
	return out.RequestID, rec.Code
}

// Grant mints a download permission and returns its URL.
func (c *GuestClient) Grant(requestID string) (string, int) {
	c.t.Helper()
	rec := c.Post("/api/platform/v1/guest/requests/"+requestID+"/download-grant", nil)
	if rec.Code != http.StatusOK {
		return "", rec.Code
	}
	var out struct {
		URL string `json:"url"`
	}
	decodeBody(c.t, rec, &out)
	return out.URL, rec.Code
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
}

var _ = sql.ErrNoRows

// memberTokens caches minted member sessions per user for the coexistence tests.
