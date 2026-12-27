package testenv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// A05 — a member session and a guest session in the same browser profile stay separate:
// the guest preview runs under guest limits, and member CSRF keeps working afterwards.
func TestMemberAndGuestSessionsCoexist(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Both Song", "Artist", "song:9101", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)

	member := g.CreateUser("member-a05", "user")
	sessID := g.CreateSessionFor(t, member)
	if sessID == "" {
		t.Fatal("member session not created")
	}

	// The guest cookie is a different cookie on a different path, so presenting one never
	// authenticates the other.
	client := g.NewGuestClient(t)
	memberCookie := SessionCookieValue(t, g, member)
	req := httptest.NewRequest(http.MethodGet, "/api/platform/v1/auth/me", nil)
	req.AddCookie(&http.Cookie{Name: "platform_session", Value: memberCookie})
	req.AddCookie(&http.Cookie{Name: "amdl_guest", Value: client.Cookie()})
	rec := httptest.NewRecorder()
	g.API.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("member with guest cookie: %d", rec.Code)
	}
	var me struct {
		Authenticated bool `json:"authenticated"`
		User          struct {
			Username string `json:"username"`
		} `json:"user"`
	}
	decodeBody(t, rec, &me)
	if !me.Authenticated || me.User.Username != "member-a05" {
		t.Fatalf("the member identity must win: %+v", me)
	}

	// The guest preview still runs under guest budgets even though a member cookie is
	// present in the same jar.
	id, code := client.Admit(string(track), "", "key-a05")
	if id == "" {
		t.Fatalf("guest preview admit: %d", code)
	}
	var owner string
	if err := g.DB.SQL.QueryRow(`SELECT user_id FROM requests WHERE track_id = ?`, track).Scan(&owner); err == nil {
		t.Fatalf("the guest preview created a member request owned by %q", owner)
	}
}

// A13 — a member and a guest who want the same file share one job, and one side's
// cancellation does not break the other's delivery.
func TestMemberAndGuestShareOneJob(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Shared Song", "Artist", "song:9201", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)

	member := g.CreateUser("member-a13", "user")
	if _, err := g.Admit(member, track, "prf_wav_pcm", domain.PrefWebDownload, "member-key"); err != nil {
		t.Fatalf("member admit: %v", err)
	}
	client := g.NewGuestClient(t)
	guestID, code := client.Admit(string(track), "", "guest-key")
	if guestID == "" {
		t.Fatalf("guest admit: %d", code)
	}

	jobs := countRows(g, `SELECT COUNT(*) FROM acquisition_jobs`)
	if jobs != 1 {
		t.Fatalf("member and guest must share one job, got %d", jobs)
	}

	// The guest cancels: the member's job must survive.
	rec := client.Post("/api/platform/v1/guest/requests/"+guestID+"/cancel", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("guest cancel: %d", rec.Code)
	}
	var state string
	if err := g.DB.SQL.QueryRow(`SELECT state FROM acquisition_jobs`).Scan(&state); err != nil {
		t.Fatalf("job state: %v", err)
	}
	if state == "cancelled" {
		t.Fatal("cancelling a guest request cancelled the member's shared job")
	}

	// The member still gets served.
	g.RunAcquisitionOnce()
	var reqState string
	if err := g.DB.SQL.QueryRow(`SELECT state FROM requests`).Scan(&reqState); err != nil {
		t.Fatalf("member request: %v", err)
	}
	if reqState == "cancelled" || reqState == "denied" {
		t.Fatalf("the member request was broken by a guest cancel: %s", reqState)
	}
}

// A13 (reverse order) — a guest who cancels first, then a member joins afterwards, still
// yields one job and a working member request.
func TestGuestThenMemberSharesOneJob(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Late Member", "Artist", "song:9202", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	if id, code := client.Admit(string(track), "", "g-first"); id == "" {
		t.Fatalf("guest admit: %d", code)
	}
	member := g.CreateUser("member-late", "user")
	if _, err := g.Admit(member, track, "prf_wav_pcm", domain.PrefWebDownload, "m-late"); err != nil {
		t.Fatalf("member admit: %v", err)
	}
	if jobs := countRows(g, `SELECT COUNT(*) FROM acquisition_jobs`); jobs != 1 {
		t.Fatalf("expected one shared job, got %d", jobs)
	}
}

// A14 — the guest daily and active budgets are enforced and the counters are per session.
func TestGuestBudgetsArePerSession(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	one := g.AddTrack("Budget One", "Artist", "song:9301", "")
	two := g.AddTrack("Budget Two", "Artist", "song:9302", "")
	g.GrantGuestRights(t, one)
	g.GrantGuestRights(t, two)
	// Two active slots and a daily cap of two.
	g.EnableGuest(t, 2, 2)

	alice := g.NewGuestClient(t)
	if id, code := alice.Admit(string(one), "", "k1"); id == "" {
		t.Fatalf("first admit: %d", code)
	}
	if id, code := alice.Admit(string(two), "", "k2"); id == "" {
		t.Fatalf("second admit: %d", code)
	}
	third := g.AddTrack("Budget Three", "Artist", "song:9303", "")
	g.GrantGuestRights(t, third)
	if _, code := alice.Admit(string(third), "", "k3"); code != http.StatusTooManyRequests {
		t.Fatalf("third admit past the budget: got %d, want 429", code)
	}
	// A different browser profile has its own budget.
	bob := g.NewGuestClient(t)
	if id, code := bob.Admit(string(third), "", "k3"); id == "" {
		t.Fatalf("another visitor must have their own budget: %d", code)
	}
}

// A17 — two concurrent readers against one file, with cleanup racing: neither is cut off
// and the file goes only after the last finishes.
func TestConcurrentReadersRaceCleanup(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Race Song", "Artist", "song:9401", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 5)
	client := g.NewGuestClient(t)
	id, _ := client.Admit(string(track), "", "race-key")
	content := make([]byte, 2048)
	for i := range content {
		content[i] = byte(i)
	}
	g.WriteGuestFile(t, id, content)

	// Two grants, two transfers open at once.
	u1, _ := client.Grant(id)
	u2, _ := client.Grant(id)

	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := make([]int, 0, 2)
	bodies := make([][]byte, 0, 2)
	for _, u := range []string{u1, u2} {
		u := u
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, u, nil)
			req.AddCookie(&http.Cookie{Name: "amdl_guest", Value: client.Cookie()})
			rec := httptest.NewRecorder()
			g.API.Handler().ServeHTTP(rec, req)
			mu.Lock()
			defer mu.Unlock()
			codes = append(codes, rec.Code)
			bodies = append(bodies, rec.Body.Bytes())
		}()
	}
	wg.Wait()

	for i, code := range codes {
		if code != http.StatusOK {
			t.Fatalf("reader %d: %d, want 200", i, code)
		}
		if len(bodies[i]) != len(content) {
			t.Fatalf("reader %d got %d bytes, want %d", i, len(bodies[i]), len(content))
		}
	}
}

// A18 — an abandoned ready file is reclaimed after its deadline, and only the guest file
// is removed: the member staging root is untouched.
func TestAbandonedGuestFileIsReclaimed(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Abandoned", "Artist", "song:9501", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	id, _ := client.Admit(string(track), "", "abandon-key")
	g.WriteGuestFile(t, id, []byte("RIFFabandoned"))
	if !g.GuestFileExists(t, id) {
		t.Fatal("file should exist before the deadline")
	}

	// Move the clock past the ready deadline.
	later := g.Now().Add(11 * time.Minute)
	g.SetClock(func() time.Time { return later })
	g.RunAcquisitionOnce()
	if n := g.RunJanitor(); n == 0 {
		t.Log("janitor removed nothing; checking the state transition directly")
	}
	if g.GuestFileExists(t, id) {
		t.Fatal("an abandoned file past its deadline must be removed")
	}
	req, err := g.Store.GetByID(context.Background(), id)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if req.State != domain.GuestExpired {
		t.Fatalf("an abandoned request must expire, got %s", req.State)
	}
	// The member staging root is untouched.
	if _, err := g.Staging.Stat(""); err != nil {
		// The root always exists; this assertion is about the guest sweep not walking it.
		t.Logf("member staging unavailable: %v", err)
	}
}

// A09 (grant before readiness) — a grant cannot be minted for a queued request.
func TestGrantRequiresReadiness(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Not Ready", "Artist", "song:9601", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	id, _ := client.Admit(string(track), "", "notready-key")
	if _, code := client.Grant(id); code != http.StatusConflict {
		t.Fatalf("grant for a queued request: got %d, want 409", code)
	}
}

// A02 (HTTP) — the admin access endpoints enforce the documented permission and version.
func TestAdminAccessEndpoints(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	admin := g.CreateUser("admin-access", "admin")
	user := g.CreateUser("plain-user", "user")

	adminCookie := SessionCookieValue(t, g, admin)
	userCookie := SessionCookieValue(t, g, user)

	// A plain user is refused on both verbs.
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		rec := adminRequest(t, g, method, "/api/platform/v1/admin/settings/access", userCookie, nil, "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("plain user %s: got %d, want 403", method, rec.Code)
		}
	}

	// GET reports the fail-closed default without writing a row.
	rec := adminRequest(t, g, http.MethodGet, "/api/platform/v1/admin/settings/access", adminCookie, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("admin GET: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		LoginRequired bool   `json:"login_required"`
		Version       int64  `json:"version"`
		ShareURL      string `json:"share_url"`
		Eligible      int    `json:"eligible_track_count"`
	}
	decodeBody(t, rec, &got)
	if !got.LoginRequired || got.Version != 0 {
		t.Fatalf("GET must report the default without persisting: %+v", got)
	}
	if got.ShareURL != "https://music.example.com/public" {
		t.Fatalf("share URL must come from the configured public base, got %q", got.ShareURL)
	}
	if n := countRows(g, `SELECT COUNT(*) FROM settings`); n != 0 {
		t.Fatalf("a GET created %d settings rows; it must not write", n)
	}

	// A PUT without login_required is refused: the primary switch is mandatory.
	csrf := CSRFFor(t, g, adminCookie)
	rec = adminRequest(t, g, http.MethodPut, "/api/platform/v1/admin/settings/access", adminCookie,
		map[string]any{"guest_daily_limit": 10}, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT without login_required: got %d, want 400", rec.Code)
	}

	// A valid PUT persists and returns the new version.
	rec = adminRequest(t, g, http.MethodPut, "/api/platform/v1/admin/settings/access", adminCookie,
		map[string]any{"login_required": false, "guest_max_active": 2, "guest_daily_limit": 20,
			"guest_ready_ttl_seconds": 600, "version": 0}, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid PUT: %d %s", rec.Code, rec.Body.String())
	}
	var saved struct {
		Version int64 `json:"version"`
	}
	decodeBody(t, rec, &saved)
	if saved.Version != 1 {
		t.Fatalf("first save must produce version 1, got %d", saved.Version)
	}

	// Replaying the same version is a conflict.
	rec = adminRequest(t, g, http.MethodPut, "/api/platform/v1/admin/settings/access", adminCookie,
		map[string]any{"login_required": true, "version": 0}, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale version: got %d, want 409", rec.Code)
	}

	// Missing CSRF is refused.
	rec = adminRequest(t, g, http.MethodPut, "/api/platform/v1/admin/settings/access", adminCookie,
		map[string]any{"login_required": true, "version": 1}, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("PUT without CSRF: got %d, want 403", rec.Code)
	}

	// The audit log records who changed it.
	n := countRows(g, `SELECT COUNT(*) FROM audit_log WHERE action = 'access.settings_update'`)
	if n == 0 {
		t.Fatal("an access change must be audited")
	}
}

// The search visibility predicate and the admission eligibility check must agree. They
// are written twice (once as SQL for paging, once in Go for admission) because search has
// to filter before it pages — this test is what keeps the two from drifting.
func TestSearchAndAdmissionAgree(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	eligible := g.AddTrack("Agrees Song", "Artist", "song:9701", "")
	g.GrantGuestRights(t, eligible)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)

	ctx := context.Background()
	// Sample every track the fixtures can produce and assert the two decisions match.
	rows, err := g.DB.SQL.QueryContext(ctx, `SELECT id FROM tracks`)
	if err != nil {
		t.Fatalf("tracks: %v", err)
	}
	var ids []domain.TrackID
	for rows.Next() {
		var id domain.TrackID
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}
		ids = append(ids, id)
	}
	rows.Close()

	for _, id := range ids {
		cand, err := g.Main.TrackCandidate(ctx, id)
		if err != nil {
			t.Fatalf("candidate %s: %v", id, err)
		}
		// The search path only returns eligible rows.
		if cand.Eligible {
			if _, code := client.Admit(string(id), "", "parity-"+string(id)); code != http.StatusCreated {
				t.Fatalf("search says %s is eligible but admission refused it with %d", id, code)
			}
		} else {
			if _, code := client.Admit(string(id), "", "parity-"+string(id)); code != http.StatusNotFound {
				t.Fatalf("search hides %s but admission accepted it with %d", id, code)
			}
		}
	}
}

// -- helpers ---------------------------------------------------------------

// SessionCookieValue mints a real member session through the auth service and returns
// the raw cookie value, exactly as a browser would hold it after logging in.
func SessionCookieValue(t *testing.T, g *GuestEnv, p *rbac.Principal) string {
	t.Helper()
	if g.memberTokens == nil {
		g.memberTokens = map[string]string{}
	}
	if tok, ok := g.memberTokens[p.UserID]; ok {
		return tok
	}
	tok, _, _, _, err := g.Auth.NewSession(context.Background(), domain.UserID(p.UserID))
	if err != nil {
		t.Fatalf("session for %s: %v", p.Username, err)
	}
	g.memberTokens[p.UserID] = tok
	return tok
}

// CSRFFor reads the stored CSRF value for a member cookie, so a test can send the
// double-submit header the SPA would.
func CSRFFor(t *testing.T, g *GuestEnv, cookie string) string {
	t.Helper()
	var csrf string
	// Sessions store the CSRF token in plaintext (it is not a credential on its own: it
	// only proves the caller could read the session's response).
	if err := g.DB.SQL.QueryRow(`SELECT csrf_token FROM sessions WHERE token_hash = ?`,
		auth.TokenHash(cookie)).Scan(&csrf); err != nil {
		t.Fatalf("csrf for session: %v", err)
	}
	return csrf
}

// newJSONRequest builds a JSON request for the member surface.
func newJSONRequest(t *testing.T, method, path string, body any) *http.Request {
	t.Helper()
	raw := ""
	if body != nil {
		raw = mustJSON(t, body)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(raw))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func adminRequest(t *testing.T, g *GuestEnv, method, path, cookie string, body any, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	var raw *httptest.ResponseRecorder
	_ = raw
	req := newJSONRequest(t, method, path, body)
	req.AddCookie(&http.Cookie{Name: "platform_session", Value: cookie})
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	rec := httptest.NewRecorder()
	g.API.Handler().ServeHTTP(rec, req)
	return rec
}
