package api_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/api"
	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
)

func TestOIDCHTTPFlowEndToEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "oidc-api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	authSvc := auth.NewService(d, 24*time.Hour, nil)
	if ok, err := authSvc.Bootstrap(ctx, "owner", "owner-password-123"); err != nil || !ok {
		t.Fatalf("bootstrap: %v %v", ok, err)
	}

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu         sync.Mutex
		nextClaims map[string]any
		idpSrv     *httptest.Server
	)
	idpMux := http.NewServeMux()
	idpMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 idpSrv.URL,
			"authorization_endpoint": idpSrv.URL + "/oauth2/auth",
			"token_endpoint":         idpSrv.URL + "/oauth2/token",
			"jwks_uri":               idpSrv.URL + "/.well-known/jwks.json",
		})
	})
	idpMux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		eBig := big.NewInt(int64(rsaKey.PublicKey.E))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(rsaKey.PublicKey.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(eBig.Bytes()),
			}},
		})
	})
	idpMux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "amdl" || p != "client-secret-test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		claims := make(map[string]any, len(nextClaims))
		for k, v := range nextClaims {
			claims[k] = v
		}
		mu.Unlock()
		hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": "k1"})
		pay, _ := json.Marshal(claims)
		input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pay)
		sum := sha256.Sum256([]byte(input))
		sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, sum[:])
		if err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "acc",
			"id_token":     input + "." + base64.RawURLEncoding.EncodeToString(sig),
		})
	})
	idpSrv = httptest.NewServer(idpMux)
	t.Cleanup(idpSrv.Close)

	ownerSubFile := filepath.Join(t.TempDir(), "owner_id")
	if err := os.WriteFile(ownerSubFile, []byte("owner-sub-xyz\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var appSrv *httptest.Server
	oidcClient, err := auth.NewOIDCClient(auth.OIDCConfig{
		Issuer:       idpSrv.URL,
		ClientID:     "amdl",
		ClientSecret: "client-secret-test",
		RedirectURL:  "https://music.kadirca.com/auth/oidc/callback",
		Label:        "id.kadirca.com",
		OwnerSubFile: ownerSubFile,
	})
	if err != nil {
		t.Fatal(err)
	}

	store := events.NewStore(d)
	hub := events.NewHub()
	reqSvc := &requests.Service{
		DB: d, QueueCap: 100,
		Defaults:    domain.UserLimits{DailyRequestLimit: 20, MaxActiveRequests: 10, MaxBatchTracks: 25},
		Maintenance: func(context.Context) (domain.MaintenanceMode, error) { return domain.ModeNormal, nil },
	}
	maintSvc := &maintenance.Service{DB: d, Now: func() time.Time { return time.Now().UTC() }}

	srv := api.NewServer(api.Server{
		DB: d, Auth: authSvc, OIDC: oidcClient, Catalog: catalog.NewService(d),
		Requests: reqSvc, Events: store, Hub: hub, Maintenance: maintSvc,
	})
	appSrv = httptest.NewServer(srv.Handler())
	t.Cleanup(appSrv.Close)

	noRedirect := &http.Client{
		Jar: &cookieJar{},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// 1. /api/platform/v1/auth/providers returns public provider metadata without secrets.
	provResp, err := noRedirect.Get(appSrv.URL + "/api/platform/v1/auth/providers")
	if err != nil {
		t.Fatal(err)
	}
	var provBody map[string]any
	if err := json.NewDecoder(provResp.Body).Decode(&provBody); err != nil {
		t.Fatal(err)
	}
	provResp.Body.Close()
	if provBody["oidcEnabled"] != true || provBody["oidcLabel"] != "id.kadirca.com" {
		t.Fatalf("unexpected providers body: %+v", provBody)
	}

	// 2. /api/platform/v1/auth/oidc/start sets tx cookie and redirects 302 with PKCE S256.
	startResp, err := noRedirect.Get(appSrv.URL + "/api/platform/v1/auth/oidc/start?next=/requests")
	if err != nil {
		t.Fatal(err)
	}
	startResp.Body.Close()
	if startResp.StatusCode != http.StatusFound {
		t.Fatalf("start status = %d, want 302", startResp.StatusCode)
	}
	loc, err := url.Parse(startResp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("client_id") != "amdl" {
		t.Fatalf("unexpected redirect location: %s", loc.String())
	}

	// 3. Successful callback issues session cookie and redirects to /requests.
	mu.Lock()
	nextClaims = map[string]any{
		"iss":   idpSrv.URL,
		"sub":   "owner-sub-xyz",
		"aud":   []string{"amdl"},
		"exp":   time.Now().UTC().Add(10 * time.Minute).Unix(),
		"iat":   time.Now().UTC().Unix(),
		"nonce": loc.Query().Get("nonce"),
		"email": "kadir@kadirca.com",
		"name":  "Kadir",
		"role":  "owner",
		"apps":  []string{"start", "amdl"},
	}
	mu.Unlock()

	cbURL := appSrv.URL + "/auth/oidc/callback?state=" + url.QueryEscape(loc.Query().Get("state")) + "&code=auth-code-1"
	cbResp, err := noRedirect.Get(cbURL)
	if err != nil {
		t.Fatal(err)
	}
	cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusFound || cbResp.Header.Get("Location") != "/requests" {
		t.Fatalf("callback status=%d location=%q", cbResp.StatusCode, cbResp.Header.Get("Location"))
	}

	// 4. Resulting session cookie authenticates /api/platform/v1/auth/me as owner.
	meResp, err := noRedirect.Get(appSrv.URL + "/api/platform/v1/auth/me")
	if err != nil {
		t.Fatal(err)
	}
	var meBody struct {
		Authenticated bool `json:"authenticated"`
		User          struct {
			Username string `json:"username"`
			Role     string `json:"role"`
		} `json:"user"`
	}
	if err := json.NewDecoder(meResp.Body).Decode(&meBody); err != nil {
		t.Fatal(err)
	}
	meResp.Body.Close()
	if !meBody.Authenticated || meBody.User.Role != rbac.RoleOwner || meBody.User.Username != "owner" {
		t.Fatalf("unexpected /auth/me after oidc: %+v", meBody)
	}

	// 5. Access denied (user lacks "amdl" app) redirects to /login?error=access_denied.
	anonJar := &http.Client{
		Jar: &cookieJar{},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	s2, err := anonJar.Get(appSrv.URL + "/api/platform/v1/auth/oidc/start")
	if err != nil {
		t.Fatal(err)
	}
	s2.Body.Close()
	loc2, _ := url.Parse(s2.Header.Get("Location"))
	mu.Lock()
	nextClaims = map[string]any{
		"iss":   idpSrv.URL,
		"sub":   "unauth-sub",
		"aud":   []string{"amdl"},
		"exp":   time.Now().UTC().Add(10 * time.Minute).Unix(),
		"iat":   time.Now().UTC().Unix(),
		"nonce": loc2.Query().Get("nonce"),
		"email": "no@example.com",
		"role":  "user",
		"apps":  []string{"start"},
	}
	mu.Unlock()
	cb2, err := anonJar.Get(appSrv.URL + "/auth/oidc/callback?state=" + url.QueryEscape(loc2.Query().Get("state")) + "&code=c2")
	if err != nil {
		t.Fatal(err)
	}
	cb2.Body.Close()
	if cb2.StatusCode != http.StatusFound || cb2.Header.Get("Location") != "/login?error=access_denied" {
		t.Fatalf("denied callback status=%d location=%q", cb2.StatusCode, cb2.Header.Get("Location"))
	}

	// 6. Access log never leaks authorization code or state query params.
	for _, entry := range srv.RecentLogsForTest(50) {
		if strings.Contains(entry.Path, "auth-code-1") || strings.Contains(entry.Path, "state=") {
			t.Fatalf("sensitive query parameter leaked into access log: %s", entry.Path)
		}
	}
}

func TestOIDCStartProviderHintHTTP(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "oidc-hint.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	var idpSrv *httptest.Server
	idpMux := http.NewServeMux()
	idpMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 idpSrv.URL,
			"authorization_endpoint": idpSrv.URL + "/oauth2/auth",
			"token_endpoint":         idpSrv.URL + "/oauth2/token",
			"jwks_uri":               idpSrv.URL + "/.well-known/jwks.json",
		})
	})
	idpSrv = httptest.NewServer(idpMux)
	t.Cleanup(idpSrv.Close)

	oidcClient, err := auth.NewOIDCClient(auth.OIDCConfig{
		Issuer:       idpSrv.URL,
		ClientID:     "amdl",
		ClientSecret: "client-secret-test",
		RedirectURL:  "https://music.kadirca.com/auth/oidc/callback",
		Label:        "id.kadirca.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	app := httptest.NewServer(api.NewServer(api.Server{
		DB:   d,
		Auth: auth.NewService(d, 24*time.Hour, nil),
		OIDC: oidcClient,
	}).Handler())
	t.Cleanup(app.Close)

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	for _, basePath := range []string{"/api/platform/v1/auth/oidc/start", "/auth/oidc/login"} {
		// 1. Plain start omits login_hint.
		resp, err := noRedirect.Get(app.URL + basePath)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("%s plain status = %d, want 302", basePath, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); strings.Contains(loc, "login_hint") {
			t.Fatalf("%s plain unexpectedly set login_hint: %s", basePath, loc)
		}

		// 2. provider=google appends login_hint=provider%3Agoogle.
		resp, err = noRedirect.Get(app.URL + basePath + "?provider=google&next=/requests")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("%s google status = %d, want 302", basePath, resp.StatusCode)
		}
		loc := resp.Header.Get("Location")
		if !strings.Contains(loc, "login_hint=provider%3Agoogle") {
			t.Fatalf("%s google location missing login_hint=provider%%3Agoogle: %s", basePath, loc)
		}
		u, err := url.Parse(loc)
		if err != nil {
			t.Fatal(err)
		}
		if got := u.Query().Get("login_hint"); got != "provider:google" {
			t.Fatalf("%s login_hint = %q, want provider:google", basePath, got)
		}

		// 3. Invalid provider values are silently ignored.
		for _, bad := range []string{"github", "Google", "evil", "google%3Bfoo"} {
			resp, err := noRedirect.Get(app.URL + basePath + "?provider=" + bad)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusFound {
				t.Fatalf("%s provider=%s status = %d, want 302", basePath, bad, resp.StatusCode)
			}
			if loc := resp.Header.Get("Location"); strings.Contains(loc, "login_hint") {
				t.Fatalf("%s provider=%s unexpectedly set login_hint: %s", basePath, bad, loc)
			}
		}
	}
}

func TestOIDCBackchannelHTTP(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "oidc-bc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	authSvc := auth.NewService(d, 24*time.Hour, nil)
	if ok, err := authSvc.Bootstrap(ctx, "owner", "owner-password-123"); err != nil || !ok {
		t.Fatalf("bootstrap: %v %v", ok, err)
	}

	const issuer = "https://id.kadirca.com"
	const secret = "client-secret-bc"
	const ownerSub = "owner-sub-xyz"
	ownerSubFile := filepath.Join(t.TempDir(), "owner_id")
	if err := os.WriteFile(ownerSubFile, []byte(ownerSub+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	oidcClient, err := auth.NewOIDCClient(auth.OIDCConfig{
		Issuer: issuer, ClientID: "amdl", ClientSecret: secret,
		RedirectURL: "https://music.kadirca.com/auth/oidc/callback", OwnerSubFile: ownerSubFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(api.NewServer(api.Server{DB: d, Auth: authSvc, OIDC: oidcClient}).Handler())
	t.Cleanup(app.Close)
	noOIDC := httptest.NewServer(api.NewServer(api.Server{DB: d, Auth: authSvc}).Handler())
	t.Cleanup(noOIDC.Close)

	login := func(sub, role string) (userID, token string) {
		t.Helper()
		res, err := authSvc.LoginWithOIDC(ctx, auth.OIDCClaims{
			Issuer: issuer, Subject: sub, Email: sub + "@example.com", Name: sub, Role: role, Apps: []string{"amdl"},
		}, "amdl", ownerSub)
		if err != nil {
			t.Fatalf("login %s: %v", sub, err)
		}
		return res.Principal.UserID, res.SessionToken
	}
	type sendOpts struct {
		base      string
		ts        string
		sig       string
		rawBody   []byte
		cookie    string
		skipSign  bool
		badSecret bool
	}
	send := func(payload map[string]any, o sendOpts) (*http.Response, map[string]any) {
		t.Helper()
		body := o.rawBody
		if body == nil {
			body, _ = json.Marshal(payload)
		}
		ts := o.ts
		if ts == "" {
			ts = strconv.FormatInt(time.Now().Unix(), 10)
		}
		sig := o.sig
		if sig == "" && !o.skipSign {
			key := secret
			if o.badSecret {
				key = "wrong"
			}
			mac := hmac.New(sha256.New, []byte(key))
			mac.Write([]byte(ts + "."))
			mac.Write(body)
			sig = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		base := o.base
		if base == "" {
			base = app.URL
		}
		req, _ := http.NewRequest(http.MethodPost, base+"/auth/oidc/backchannel", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-OIDC-Timestamp", ts)
		if sig != "" {
			req.Header.Set("X-OIDC-Signature", sig)
		}
		if o.cookie != "" {
			req.AddCookie(&http.Cookie{Name: api.SessionCookie, Value: o.cookie})
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp, out
	}
	ev := func(event, sub string, extra map[string]any) map[string]any {
		m := map[string]any{"event": event, "issuer": issuer, "subject": sub, "role": "user", "state": "active", "allowed_apps": []string{"start", "amdl"}}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	authenticated := func(token string) bool {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, app.URL+"/api/platform/v1/auth/me", nil)
		req.AddCookie(&http.Cookie{Name: api.SessionCookie, Value: token})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body struct {
			Authenticated bool `json:"authenticated"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return body.Authenticated
	}
	status := func(id string) (string, string) {
		t.Helper()
		u, err := d.UserByID(ctx, domain.UserID(id))
		if err != nil {
			t.Fatal(err)
		}
		role, _ := d.RoleName(ctx, u.RoleID)
		return u.Status, role
	}

	friendID, friendTok := login("sub-friend", "user")

	// OIDC disabled -> 404.
	if resp, _ := send(ev("sessions_revoked", "sub-friend", nil), sendOpts{base: noOIDC.URL}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("no oidc status = %d", resp.StatusCode)
	}

	// Signature failures -> 401, nothing changes.
	stale := strconv.FormatInt(time.Now().Add(-5*time.Minute).Unix(), 10)
	for name, o := range map[string]sendOpts{
		"missing":      {skipSign: true},
		"wrong secret": {badSecret: true},
		"malformed":    {sig: "sha256=zz"},
		"replay":       {ts: stale},
	} {
		resp, body := send(ev("sessions_revoked", "sub-friend", nil), o)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d", name, resp.StatusCode)
		}
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: cache-control = %q", name, resp.Header.Get("Cache-Control"))
		}
		if strings.Contains(strings.ToLower(toJSON(body)), "signature") || strings.Contains(strings.ToLower(toJSON(body)), "timestamp") {
			t.Fatalf("%s: error body leaks detail: %v", name, body)
		}
	}
	if !authenticated(friendTok) {
		t.Fatal("session revoked by an unauthenticated request")
	}

	// Payload validation -> 400.
	if resp, _ := send(ev("sessions_revoked", "sub-friend", map[string]any{"issuer": "https://evil.example"}), sendOpts{}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("issuer mismatch status = %d", resp.StatusCode)
	}
	if resp, _ := send(ev("password_changed", "sub-friend", nil), sendOpts{}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown event status = %d", resp.StatusCode)
	}
	if resp, _ := send(nil, sendOpts{rawBody: []byte("{not json")}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad json status = %d", resp.StatusCode)
	}
	big := append([]byte(`{"event":"sessions_revoked","pad":"`), bytes.Repeat([]byte("a"), 17<<10)...)
	big = append(big, []byte(`"}`)...)
	if resp, _ := send(nil, sendOpts{rawBody: big}); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d", resp.StatusCode)
	}

	// Unknown subject -> 200 matched:false.
	if resp, body := send(ev("user_disabled", "nobody", nil), sendOpts{}); resp.StatusCode != http.StatusOK || body["status"] != "ok" || body["matched"] != false {
		t.Fatalf("unknown subject: %d %v", resp.StatusCode, body)
	}

	// sessions_revoked, sent with a stray session cookie and no CSRF header: CSRF must
	// not intercept the server-to-server call, and the session dies.
	resp, body := send(ev("sessions_revoked", "sub-friend", nil), sendOpts{cookie: friendTok})
	if resp.StatusCode != http.StatusOK || body["matched"] != true {
		t.Fatalf("sessions_revoked: %d %v", resp.StatusCode, body)
	}
	if authenticated(friendTok) {
		t.Fatal("session still valid after sessions_revoked")
	}

	// user_disabled revokes active sessions without overwriting local status;
	// user_enabled is a no-op that never overrides local admin status.
	_, friendTok = login("sub-friend", "user")
	if resp, _ := send(ev("user_disabled", "sub-friend", map[string]any{"state": "inactive"}), sendOpts{}); resp.StatusCode != http.StatusOK {
		t.Fatalf("user_disabled status = %d", resp.StatusCode)
	}
	if st, _ := status(friendID); st != "enabled" || authenticated(friendTok) {
		t.Fatalf("user_disabled: status=%q still_auth=%v", st, authenticated(friendTok))
	}
	if resp, _ := send(ev("user_enabled", "sub-friend", nil), sendOpts{}); resp.StatusCode != http.StatusOK {
		t.Fatalf("user_enabled status = %d", resp.StatusCode)
	}
	if st, _ := status(friendID); st != "enabled" {
		t.Fatalf("user_enabled: status=%q", st)
	}

	// apps_changed without amdl revokes.
	_, friendTok = login("sub-friend", "user")
	send(ev("apps_changed", "sub-friend", map[string]any{"allowed_apps": []string{"start", "amdl"}}), sendOpts{})
	if !authenticated(friendTok) {
		t.Fatal("apps_changed with amdl revoked the session")
	}
	send(ev("apps_changed", "sub-friend", map[string]any{"allowed_apps": []string{"start"}}), sendOpts{})
	if authenticated(friendTok) {
		t.Fatal("apps_changed without amdl kept the session")
	}

	// role_changed: admin applied + revoke; duplicate event_id and older occurred_at are ignored.
	_, friendTok = login("sub-friend", "user")
	send(ev("role_changed", "sub-friend", map[string]any{"role": "admin", "event_id": "evt-1", "occurred_at": int64(2000)}), sendOpts{})
	if _, role := status(friendID); role != rbac.RoleAdmin || authenticated(friendTok) {
		t.Fatalf("role_changed admin: role=%q", role)
	}
	// Stale out-of-order role_changed (occurred_at=1000 < 2000) must not overwrite admin.
	if resp, body := send(ev("role_changed", "sub-friend", map[string]any{"role": "user", "event_id": "evt-old", "occurred_at": int64(1000)}), sendOpts{}); resp.StatusCode != http.StatusOK || body["stale"] != true {
		t.Fatalf("stale role_changed: %d %v", resp.StatusCode, body)
	}
	if _, role := status(friendID); role != rbac.RoleAdmin {
		t.Fatalf("stale role_changed overwrote role to %q", role)
	}
	// Duplicate event_id replay must be ignored.
	if resp, body := send(ev("role_changed", "sub-friend", map[string]any{"role": "admin", "event_id": "evt-1", "occurred_at": int64(2000)}), sendOpts{}); resp.StatusCode != http.StatusOK || body["replayed"] != true {
		t.Fatalf("replayed role_changed: %d %v", resp.StatusCode, body)
	}
	// Newer occurred_at succeeds; "owner" is clamped to user.
	send(ev("role_changed", "sub-friend", map[string]any{"role": "owner", "event_id": "evt-2", "occurred_at": int64(3000)}), sendOpts{})
	if _, role := status(friendID); role != rbac.RoleUser {
		t.Fatalf("role_changed owner clamp: role=%q", role)
	}

	// Owner protection.
	ownerID, ownerTok := login(ownerSub, "owner")
	for _, e := range []map[string]any{
		ev("user_disabled", ownerSub, nil),
		ev("user_deleted", ownerSub, nil),
		ev("role_changed", ownerSub, map[string]any{"role": "user"}),
		ev("apps_changed", ownerSub, map[string]any{"allowed_apps": []string{}}),
	} {
		if resp, body := send(e, sendOpts{}); resp.StatusCode != http.StatusOK || body["matched"] != true {
			t.Fatalf("owner %v: %d %v", e["event"], resp.StatusCode, body)
		}
		if st, role := status(ownerID); st != "enabled" || role != rbac.RoleOwner || !authenticated(ownerTok) {
			t.Fatalf("owner %v mutated: status=%q role=%q", e["event"], st, role)
		}
	}
	send(ev("sessions_revoked", ownerSub, nil), sendOpts{})
	if authenticated(ownerTok) {
		t.Fatal("owner session survived sessions_revoked")
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
