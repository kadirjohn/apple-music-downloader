package api_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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
