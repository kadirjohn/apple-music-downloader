package auth_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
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

	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

type fakeOIDCIdP struct {
	t            *testing.T
	srv          *httptest.Server
	clientID     string
	clientSecret string
	redirectURL  string

	mu            sync.Mutex
	rsaKey        *rsa.PrivateKey
	kid           string
	jwksKeys      []map[string]any
	jwksHits      int
	lastVerifier  string
	lastChallenge string
	nextClaims    map[string]any
	signFunc      func(claims map[string]any) string
}

func newFakeOIDCIdP(t *testing.T, clientID, clientSecret, redirectURL string) *fakeOIDCIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	idp := &fakeOIDCIdP{
		t:            t,
		clientID:     clientID,
		clientSecret: clientSecret,
		redirectURL:  redirectURL,
		rsaKey:       key,
		kid:          "key-1",
		jwksKeys:     []map[string]any{rsaPublicJWK(&key.PublicKey, "key-1")},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 idp.srv.URL,
			"authorization_endpoint": idp.srv.URL + "/oauth2/auth",
			"token_endpoint":         idp.srv.URL + "/oauth2/token",
			"jwks_uri":               idp.srv.URL + "/.well-known/jwks.json",
		})
	})
	mux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		idp.mu.Lock()
		idp.jwksHits++
		keys := append([]map[string]any(nil), idp.jwksKeys...)
		idp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	})
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != idp.clientID || pass != idp.clientSecret {
			http.Error(w, "invalid_client", http.StatusUnauthorized)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad_form", http.StatusBadRequest)
			return
		}
		if r.FormValue("grant_type") != "authorization_code" || r.FormValue("redirect_uri") != idp.redirectURL {
			http.Error(w, "invalid_grant", http.StatusBadRequest)
			return
		}
		verifier := r.FormValue("code_verifier")
		idp.mu.Lock()
		idp.lastVerifier = verifier
		challenge := idp.lastChallenge
		claims := make(map[string]any, len(idp.nextClaims))
		for k, v := range idp.nextClaims {
			claims[k] = v
		}
		signFn := idp.signFunc
		idp.mu.Unlock()

		if challenge != "" {
			sum := sha256.Sum256([]byte(verifier))
			got := base64.RawURLEncoding.EncodeToString(sum[:])
			if got != challenge {
				http.Error(w, "pkce_mismatch", http.StatusBadRequest)
				return
			}
		}
		var idToken string
		if signFn != nil {
			idToken = signFn(claims)
		} else {
			idToken = idp.signRS256(claims)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "tok_access",
			"token_type":   "bearer",
			"id_token":     idToken,
		})
	})

	idp.srv = httptest.NewServer(mux)
	t.Cleanup(idp.srv.Close)
	return idp
}

func rsaPublicJWK(pub *rsa.PublicKey, kid string) map[string]any {
	eBig := big.NewInt(int64(pub.E))
	return map[string]any{
		"kty": "RSA",
		"kid": kid,
		"use": "sig",
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(eBig.Bytes()),
	}
}

func ecPublicJWK(pub *ecdsa.PublicKey, kid string) map[string]any {
	coordBytes := (pub.Curve.Params().BitSize + 7) / 8
	x := make([]byte, coordBytes)
	y := make([]byte, coordBytes)
	pub.X.FillBytes(x)
	pub.Y.FillBytes(y)
	return map[string]any{
		"kty": "EC",
		"crv": "P-256",
		"kid": kid,
		"use": "sig",
		"alg": "ES256",
		"x":   base64.RawURLEncoding.EncodeToString(x),
		"y":   base64.RawURLEncoding.EncodeToString(y),
	}
}

func (idp *fakeOIDCIdP) signRS256(claims map[string]any) string {
	idp.mu.Lock()
	key := idp.rsaKey
	kid := idp.kid
	idp.mu.Unlock()
	return signRS256WithKey(idp.t, key, kid, claims)
}

func signRS256WithKey(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid})
	payJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatalf("sign: %v", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func signES256WithKey(t *testing.T, key *ecdsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "ES256", "typ": "JWT", "kid": kid})
	payJSON, _ := json.Marshal(claims)
	input := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, sum[:])
	if err != nil {
		t.Fatalf("ec sign: %v", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return input + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func openAuthTestDB(t *testing.T) *db.DB {
	t.Helper()
	d, _, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestOIDCStartCompleteAndPKCE(t *testing.T) {
	t.Parallel()
	const redirectURL = "https://music.kadirca.com/auth/oidc/callback"
	idp := newFakeOIDCIdP(t, "amdl", "super-secret-value", redirectURL)

	now := time.Date(2026, 12, 26, 19, 0, 0, 0, time.UTC)
	client, err := auth.NewOIDCClient(auth.OIDCConfig{
		Issuer:       idp.srv.URL,
		ClientID:     "amdl",
		ClientSecret: "super-secret-value",
		RedirectURL:  redirectURL,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	authURL, cookieTok, err := client.StartAuth(context.Background(), "/requests")
	if err != nil {
		t.Fatalf("StartAuth: %v", err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("client_id") != "amdl" || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected auth params: %v", q)
	}
	if q.Get("scope") != "openid profile email" {
		t.Fatalf("scope = %q", q.Get("scope"))
	}
	state := q.Get("state")
	nonce := q.Get("nonce")
	challenge := q.Get("code_challenge")
	if state == "" || nonce == "" || challenge == "" {
		t.Fatalf("missing state/nonce/challenge")
	}

	idp.mu.Lock()
	idp.lastChallenge = challenge
	idp.nextClaims = map[string]any{
		"iss":   idp.srv.URL,
		"sub":   "sub-friend-1",
		"aud":   []string{"amdl"},
		"exp":   now.Add(10 * time.Minute).Unix(),
		"iat":   now.Unix(),
		"nonce": nonce,
		"email": "friend@example.com",
		"name":  "Friend Name",
		"role":  "user",
		"apps":  []string{"amdl"},
	}
	idp.mu.Unlock()

	// Wrong browser cookie must fail, and single-use consumption invalidates state.
	// Start a fresh flow for mismatch check first.
	authURL2, _, err := client.StartAuth(context.Background(), "/")
	if err != nil {
		t.Fatal(err)
	}
	u2, _ := url.Parse(authURL2)
	if _, _, err := client.CompleteAuth(context.Background(), u2.Query().Get("state"), "code-1", "wrong-cookie"); !errors.Is(err, auth.ErrOIDCInvalidState) {
		t.Fatalf("wrong cookie err = %v, want ErrOIDCInvalidState", err)
	}

	// Valid completion verifies PKCE challenge on IdP and ID token locally.
	claims, next, err := client.CompleteAuth(context.Background(), state, "code-ok", cookieTok)
	if err != nil {
		t.Fatalf("CompleteAuth: %v", err)
	}
	if next != "/requests" {
		t.Fatalf("next = %q, want /requests", next)
	}
	if claims.Subject != "sub-friend-1" || claims.Email != "friend@example.com" || claims.Role != "user" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Replaying the same state must fail (single-use).
	if _, _, err := client.CompleteAuth(context.Background(), state, "code-ok", cookieTok); !errors.Is(err, auth.ErrOIDCInvalidState) {
		t.Fatalf("replay err = %v, want ErrOIDCInvalidState", err)
	}

	// Expired transaction must fail.
	authURL3, cookie3, err := client.StartAuth(context.Background(), "/")
	if err != nil {
		t.Fatal(err)
	}
	u3, _ := url.Parse(authURL3)
	now = now.Add(15 * time.Minute)
	if _, _, err := client.CompleteAuth(context.Background(), u3.Query().Get("state"), "code-late", cookie3); !errors.Is(err, auth.ErrOIDCInvalidState) {
		t.Fatalf("expired tx err = %v, want ErrOIDCInvalidState", err)
	}
}

func TestOIDCJWKSValidationAndRotation(t *testing.T) {
	t.Parallel()
	idp := newFakeOIDCIdP(t, "amdl", "secret", "https://music.kadirca.com/auth/oidc/callback")
	now := time.Date(2026, 12, 26, 19, 0, 0, 0, time.UTC)
	client, err := auth.NewOIDCClient(auth.OIDCConfig{
		Issuer:       idp.srv.URL,
		ClientID:     "amdl",
		ClientSecret: "secret",
		RedirectURL:  "https://music.kadirca.com/auth/oidc/callback",
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	baseClaims := func() map[string]any {
		return map[string]any{
			"iss":   idp.srv.URL,
			"sub":   "sub-1",
			"aud":   "amdl",
			"exp":   now.Add(5 * time.Minute).Unix(),
			"iat":   now.Unix(),
			"nonce": "nonce-123",
		}
	}

	// 1. Valid RS256 token.
	tok := idp.signRS256(baseClaims())
	if _, err := client.VerifyIDToken(context.Background(), tok, "nonce-123"); err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}

	// 2. Tampered signature rejected.
	parts := strings.Split(tok, ".")
	tampered := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString([]byte("forged-signature"))
	if _, err := client.VerifyIDToken(context.Background(), tampered, "nonce-123"); !errors.Is(err, auth.ErrOIDCTokenInvalid) {
		t.Fatalf("tampered sig err = %v", err)
	}

	// 3. alg: none rejected.
	noneHdr, _ := json.Marshal(map[string]any{"alg": "none", "typ": "JWT"})
	pay, _ := json.Marshal(baseClaims())
	noneTok := base64.RawURLEncoding.EncodeToString(noneHdr) + "." + base64.RawURLEncoding.EncodeToString(pay) + "."
	if _, err := client.VerifyIDToken(context.Background(), noneTok, "nonce-123"); !errors.Is(err, auth.ErrOIDCTokenInvalid) {
		t.Fatalf("alg none err = %v", err)
	}

	// 4. Wrong issuer, wrong audience, wrong nonce, expired token all rejected.
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"wrong_iss", func(c map[string]any) { c["iss"] = "https://evil.example" }},
		{"wrong_aud", func(c map[string]any) { c["aud"] = []string{"start"} }},
		{"wrong_nonce", func(c map[string]any) { c["nonce"] = "other-nonce" }},
		{"expired", func(c map[string]any) { c["exp"] = now.Add(-5 * time.Minute).Unix() }},
	}
	for _, tc := range cases {
		c := baseClaims()
		tc.mutate(c)
		if _, err := client.VerifyIDToken(context.Background(), idp.signRS256(c), "nonce-123"); !errors.Is(err, auth.ErrOIDCTokenInvalid) {
			t.Fatalf("%s: err = %v, want ErrOIDCTokenInvalid", tc.name, err)
		}
	}

	// 5. Key rotation: unknown kid triggers automatic JWKS refresh and verifies ES256 key.
	now = now.Add(30 * time.Second)
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idp.mu.Lock()
	idp.jwksKeys = append(idp.jwksKeys, ecPublicJWK(&ecKey.PublicKey, "ec-key-2"))
	idp.mu.Unlock()

	ecTok := signES256WithKey(t, ecKey, "ec-key-2", baseClaims())
	if _, err := client.VerifyIDToken(context.Background(), ecTok, "nonce-123"); err != nil {
		t.Fatalf("rotated ES256 key verification failed: %v", err)
	}
}

func TestLoginWithOIDCOwnerClampingProvisioningAndFallback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := openAuthTestDB(t)
	svc := auth.NewService(d, 24*time.Hour, nil)
	svc.SetDefaultLimits(domain.UserLimits{DailyRequestLimit: 15, MaxActiveRequests: 4, MaxBatchTracks: 12})

	// Bootstrap local owner account.
	if ok, err := svc.Bootstrap(ctx, "kadir", "LocalOwnerPass123!"); err != nil || !ok {
		t.Fatalf("bootstrap: ok=%v err=%v", ok, err)
	}
	bootstrapOwner, err := d.UserByNormalizedUsername(ctx, "kadir")
	if err != nil {
		t.Fatal(err)
	}

	const issuer = "https://id.kadirca.com"
	const ownerSub = "uuid-real-owner-1"

	// 1. App-scope enforcement: missing "amdl" in apps (and not verified owner) is rejected.
	if _, err := svc.LoginWithOIDC(ctx, auth.OIDCClaims{
		Issuer: issuer, Subject: "sub-start-only", Email: "onlystart@example.com",
		Name: "Start Only", Role: "user", Apps: []string{"start"},
	}, "amdl", ownerSub); !errors.Is(err, auth.ErrOIDCAccessDenied) {
		t.Fatalf("non-amdl user err = %v, want ErrOIDCAccessDenied", err)
	}

	// 2. Spoofed owner with empty owner_sub file MUST NOT become owner!
	spoofRes, err := svc.LoginWithOIDC(ctx, auth.OIDCClaims{
		Issuer: issuer, Subject: "sub-spoof-empty", Email: "spoof1@example.com",
		Name: "Spoof One", Role: "owner", Apps: []string{"amdl"},
	}, "amdl", "")
	if err != nil {
		t.Fatalf("spoof empty owner_sub: %v", err)
	}
	if spoofRes.Principal.Role != rbac.RoleUser {
		t.Fatalf("spoofed owner got role %q, want %q", spoofRes.Principal.Role, rbac.RoleUser)
	}

	// 3. Spoofed owner with mismatched owner_sub MUST NOT become owner!
	spoof2Res, err := svc.LoginWithOIDC(ctx, auth.OIDCClaims{
		Issuer: issuer, Subject: "sub-spoof-mismatch", Email: "spoof2@example.com",
		Name: "Spoof Two", Role: "owner", Apps: []string{"amdl"},
	}, "amdl", ownerSub)
	if err != nil {
		t.Fatalf("spoof mismatch owner_sub: %v", err)
	}
	if spoof2Res.Principal.Role != rbac.RoleUser {
		t.Fatalf("mismatched owner got role %q, want %q", spoof2Res.Principal.Role, rbac.RoleUser)
	}

	// 4. Verified owner (role == owner AND sub == ownerSub) links to existing bootstrap owner row!
	ownerRes, err := svc.LoginWithOIDC(ctx, auth.OIDCClaims{
		Issuer: issuer, Subject: ownerSub, Email: "owner@kadirca.com",
		Name: "Kadir", Role: "owner", Apps: []string{"start", "amdl"},
	}, "amdl", ownerSub)
	if err != nil {
		t.Fatalf("verified owner login: %v", err)
	}
	if ownerRes.Principal.UserID != string(bootstrapOwner.ID) {
		t.Fatalf("owner UserID = %q, want bootstrap owner %q", ownerRes.Principal.UserID, bootstrapOwner.ID)
	}
	if ownerRes.Principal.Role != rbac.RoleOwner {
		t.Fatalf("owner role = %q, want owner", ownerRes.Principal.Role)
	}

	// 5. Emergency local owner password login STILL works after OIDC linking!
	localRes, err := svc.Login(ctx, "kadir", "LocalOwnerPass123!", "127.0.0.1")
	if err != nil {
		t.Fatalf("local owner login fallback failed: %v", err)
	}
	if localRes.Principal.UserID != string(bootstrapOwner.ID) || localRes.Principal.Role != rbac.RoleOwner {
		t.Fatalf("unexpected local owner principal: %+v", localRes.Principal)
	}

	// 6. Auto-provisioned friend gets default limits, sanitized unique username, and cannot use local password login.
	friendRes, err := svc.LoginWithOIDC(ctx, auth.OIDCClaims{
		Issuer: issuer, Subject: "sub-friend-a", Email: "ali.yilmaz@example.com",
		Name: "Ali Yılmaz", Role: "user", Apps: []string{"amdl"},
	}, "amdl", ownerSub)
	if err != nil {
		t.Fatalf("friend login: %v", err)
	}
	if friendRes.Principal.Role != rbac.RoleUser || friendRes.Principal.Username != "ali.yilmaz" {
		t.Fatalf("unexpected friend principal: %+v", friendRes.Principal)
	}
	limits, err := d.LimitsForUser(ctx, domain.UserID(friendRes.Principal.UserID), domain.UserLimits{})
	if err != nil {
		t.Fatal(err)
	}
	if limits.DailyRequestLimit != 15 || limits.MaxActiveRequests != 4 || limits.MaxBatchTracks != 12 {
		t.Fatalf("unexpected friend limits: %+v", limits)
	}
	// Username collision for a second user with same email local part produces unique username.
	friend2Res, err := svc.LoginWithOIDC(ctx, auth.OIDCClaims{
		Issuer: issuer, Subject: "sub-friend-b", Email: "ali.yilmaz@other.example",
		Name: "Ali Other", Role: "user", Apps: []string{"amdl"},
	}, "amdl", ownerSub)
	if err != nil {
		t.Fatalf("friend2 login: %v", err)
	}
	if friend2Res.Principal.Username != "ali.yilmaz-2" {
		t.Fatalf("collision username = %q, want ali.yilmaz-2", friend2Res.Principal.Username)
	}
	// Local password login for OIDC-only user must always fail.
	if _, err := svc.Login(ctx, friendRes.Principal.Username, "!oidc-only!", "127.0.0.1"); !errors.Is(err, auth.ErrBadCredentials) {
		t.Fatalf("oidc-only local login err = %v, want ErrBadCredentials", err)
	}

	// 7. Admin role mapping (never owner).
	adminRes, err := svc.LoginWithOIDC(ctx, auth.OIDCClaims{
		Issuer: issuer, Subject: "sub-admin-1", Email: "mod@kadirca.com",
		Name: "Mod", Role: "admin", Apps: []string{"amdl"},
	}, "amdl", ownerSub)
	if err != nil {
		t.Fatalf("admin login: %v", err)
	}
	if adminRes.Principal.Role != rbac.RoleAdmin {
		t.Fatalf("admin role = %q, want admin", adminRes.Principal.Role)
	}

	// 8. Suspended user in amdl cannot log in via OIDC.
	userRoleID, _ := d.RoleIDByName(ctx, rbac.RoleUser)
	if err := d.UpdateUserRoleStatus(ctx, domain.UserID(friendRes.Principal.UserID), userRoleID, "suspended"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.LoginWithOIDC(ctx, auth.OIDCClaims{
		Issuer: issuer, Subject: "sub-friend-a", Email: "ali.yilmaz@example.com",
		Name: "Ali Yılmaz", Role: "user", Apps: []string{"amdl"},
	}, "amdl", ownerSub); !errors.Is(err, auth.ErrSuspended) {
		t.Fatalf("suspended oidc login err = %v, want ErrSuspended", err)
	}

	// 9. OwnerSubFile dynamic reading handles missing/empty/updated files cleanly.
	subFile := filepath.Join(t.TempDir(), "owner_id")
	c, err := auth.NewOIDCClient(auth.OIDCConfig{
		Issuer: "https://id.kadirca.com", ClientID: "amdl", ClientSecret: "sec",
		RedirectURL: "https://music.kadirca.com/auth/oidc/callback", OwnerSubFile: subFile,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.OwnerSub(); got != "" {
		t.Fatalf("missing file OwnerSub = %q, want empty", got)
	}
	if err := os.WriteFile(subFile, []byte("  uuid-dyn-owner \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := c.OwnerSub(); got != "uuid-dyn-owner" {
		t.Fatalf("updated file OwnerSub = %q, want uuid-dyn-owner", got)
	}
}
