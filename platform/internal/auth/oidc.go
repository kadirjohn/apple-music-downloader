package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// OIDC-specific sentinel errors.
var (
	ErrOIDCAccessDenied = errors.New("auth: oidc access denied")
	ErrOIDCInvalidState = errors.New("auth: oidc state invalid or expired")
	ErrOIDCTokenInvalid = errors.New("auth: oidc id_token invalid")
	ErrOIDCExchange     = errors.New("auth: oidc token exchange failed")
	ErrOIDCDiscovery    = errors.New("auth: oidc discovery failed")

	// ErrBackchannelUnauthorized covers a missing, malformed, stale or wrong
	// back-channel signature. Callers must not tell the sender which one it was.
	ErrBackchannelUnauthorized = errors.New("auth: oidc backchannel unauthorized")
	// ErrBackchannelInvalid covers an authentic request whose payload is unusable.
	ErrBackchannelInvalid = errors.New("auth: oidc backchannel payload invalid")
)

const (
	oidcTxTTL              = 10 * time.Minute
	oidcTxMaxEntries       = 2048
	oidcDiscoveryTTL       = time.Hour
	oidcJWKSTTL            = 15 * time.Minute
	oidcJWKSMinRefreshWait = 10 * time.Second
	oidcClockSkew          = 60 * time.Second
	oidcMaxResponseBytes   = 1 << 20

	// BackchannelMaxBodyBytes caps a back-channel event body.
	BackchannelMaxBodyBytes = 16 << 10
	// backchannelMaxSkew bounds how far X-OIDC-Timestamp may drift from now, which is
	// also the replay window for a captured request.
	backchannelMaxSkew   = 120 * time.Second
	backchannelSigPrefix = "sha256="
)

// Back-channel event names sent by the IdP.
const (
	BackchannelSessionsRevoked = "sessions_revoked"
	BackchannelConsentRevoked  = "consent_revoked"
	BackchannelUserDisabled    = "user_disabled"
	BackchannelUserEnabled     = "user_enabled"
	BackchannelUserDeleted     = "user_deleted"
	BackchannelRoleChanged     = "role_changed"
	BackchannelAppsChanged     = "apps_changed"
)

// OIDCConfig configures an Authorization Code + PKCE OpenID Connect client.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	Label        string
	OwnerSubFile string
	AppID        string
	HTTPClient   *http.Client
	Now          func() time.Time
}

// OIDCClaims holds the verified identity claims extracted from an ID token.
type OIDCClaims struct {
	Issuer  string
	Subject string
	Email   string
	Name    string
	Role    string
	Apps    []string
}

type oidcDiscovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

type oidcTx struct {
	Nonce        string
	CodeVerifier string
	CookieToken  string
	Next         string
	ExpiresAt    time.Time
}

type jwkKey struct {
	KID string
	Alg string
	Pub crypto.PublicKey
}

// OIDCClient implements OIDC Discovery, PKCE S256, state/nonce transaction tracking,
// token exchange (client_secret_basic), and JWKS ID-token verification using Go stdlib.
type OIDCClient struct {
	issuer       string
	clientID     string
	clientSecret string
	redirectURL  string
	label        string
	ownerSubFile string
	appID        string
	httpClient   *http.Client
	now          func() time.Time

	txMu sync.Mutex
	txs  map[string]oidcTx

	bcMu             sync.Mutex
	bcSeen           map[string]time.Time
	bcLastSubjectSeq map[string]int64

	metaMu          sync.RWMutex
	discovery       *oidcDiscovery
	discoveryExpiry time.Time

	jwksMu          sync.RWMutex
	jwksByKID       map[string]jwkKey
	jwksAll         []jwkKey
	jwksExpiry      time.Time
	jwksLastRefresh time.Time
}

// NewOIDCClient validates cfg and returns a ready OIDC client. Discovery and JWKS
// are fetched lazily so platform startup never fails if the IdP is briefly unreachable.
func NewOIDCClient(cfg OIDCConfig) (*OIDCClient, error) {
	issuer := strings.TrimRight(strings.TrimSpace(cfg.Issuer), "/")
	u, err := url.Parse(issuer)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("oidc: issuer must be an absolute http(s) URL")
	}
	if strings.TrimSpace(cfg.ClientID) == "" {
		return nil, errors.New("oidc: client_id is required")
	}
	if strings.TrimSpace(cfg.ClientSecret) == "" {
		return nil, errors.New("oidc: client_secret is required")
	}
	ru, err := url.Parse(strings.TrimSpace(cfg.RedirectURL))
	if err != nil || ru.Host == "" || (ru.Scheme != "http" && ru.Scheme != "https") {
		return nil, errors.New("oidc: redirect_url must be an absolute http(s) URL")
	}
	label := strings.TrimSpace(cfg.Label)
	if label == "" {
		label = u.Host
	}
	appID := strings.ToLower(strings.TrimSpace(cfg.AppID))
	if appID == "" {
		appID = strings.ToLower(strings.TrimSpace(cfg.ClientID))
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &OIDCClient{
		issuer:       issuer,
		clientID:     strings.TrimSpace(cfg.ClientID),
		clientSecret: cfg.ClientSecret,
		redirectURL:  strings.TrimSpace(cfg.RedirectURL),
		label:        label,
		ownerSubFile: strings.TrimSpace(cfg.OwnerSubFile),
		appID:        appID,
		httpClient:   hc,
		now:          nowFn,
		txs:              make(map[string]oidcTx),
		bcSeen:           make(map[string]time.Time),
		bcLastSubjectSeq: make(map[string]int64),
		jwksByKID:        make(map[string]jwkKey),
	}, nil
}

// Label returns the human-readable IdP name for the login UI.
func (c *OIDCClient) Label() string { return c.label }

// Issuer returns the canonical configured OIDC issuer URL.
func (c *OIDCClient) Issuer() string { return c.issuer }

// AppID returns the expected app identifier in the `apps` claim.
func (c *OIDCClient) AppID() string { return c.appID }

// OwnerSub reads the configured owner subject file dynamically so bootstrapping the
// owner on the IdP takes effect without restarting amdl-platform. Missing or empty
// files return "" (disabling automatic owner elevation).
func (c *OIDCClient) OwnerSub() string {
	if c.ownerSubFile == "" {
		return ""
	}
	data, err := os.ReadFile(c.ownerSubFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// BackchannelEvent is a verified, validated IdP back-channel event.
type BackchannelEvent struct {
	EventID     string   `json:"event_id"`
	OccurredAt  int64    `json:"occurred_at"`
	Event       string   `json:"event"`
	Issuer      string   `json:"issuer"`
	Subject     string   `json:"subject"`
	Role        string   `json:"role"`
	State       string   `json:"state"`
	AllowedApps []string `json:"allowed_apps"`
}

const backchannelReplayTTL = 5 * time.Minute

func backchannelOrdersBySubject(ev string) bool {
	return ev == BackchannelRoleChanged || ev == BackchannelUserDisabled || ev == BackchannelUserEnabled || ev == BackchannelAppsChanged
}

// CheckBackchannelFreshness reports whether ev is a duplicate event_id (replayed)
// or older than a previously applied state/role event for the same subject (stale).
func (c *OIDCClient) CheckBackchannelFreshness(ev BackchannelEvent) (replayed, stale bool) {
	now := c.now()
	c.bcMu.Lock()
	defer c.bcMu.Unlock()
	for id, exp := range c.bcSeen {
		if !exp.After(now) {
			delete(c.bcSeen, id)
		}
	}
	if ev.EventID != "" {
		if _, seen := c.bcSeen[ev.EventID]; seen {
			return true, false
		}
	}
	if ev.OccurredAt > 0 && backchannelOrdersBySubject(ev.Event) {
		if last := c.bcLastSubjectSeq[ev.Subject]; last > 0 && ev.OccurredAt <= last {
			return false, true
		}
	}
	return false, false
}

// MarkBackchannelApplied records ev's ID and monotonic timestamp after successful application.
func (c *OIDCClient) MarkBackchannelApplied(ev BackchannelEvent) {
	now := c.now()
	c.bcMu.Lock()
	defer c.bcMu.Unlock()
	if ev.EventID != "" {
		if len(c.bcSeen) >= 2048 {
			for id, exp := range c.bcSeen {
				if !exp.After(now) {
					delete(c.bcSeen, id)
				}
			}
		}
		c.bcSeen[ev.EventID] = now.Add(backchannelReplayTTL)
	}
	if ev.OccurredAt > 0 && backchannelOrdersBySubject(ev.Event) {
		if ev.OccurredAt > c.bcLastSubjectSeq[ev.Subject] {
			c.bcLastSubjectSeq[ev.Subject] = ev.OccurredAt
		}
	}
}

func knownBackchannelEvent(ev string) bool {
	switch ev {
	case BackchannelSessionsRevoked, BackchannelConsentRevoked, BackchannelUserDisabled,
		BackchannelUserEnabled, BackchannelUserDeleted, BackchannelRoleChanged, BackchannelAppsChanged:
		return true
	default:
		return false
	}
}

// VerifyBackchannel authenticates an IdP back-channel request and decodes its event.
//
// The signature is HMAC-SHA256 keyed with the client secret over
// timestampHeader + "." + body, sent as "sha256=<64 lowercase hex>". The timestamp is
// Unix seconds and must be within ±120s of now. Authentication failures return
// ErrBackchannelUnauthorized; an authentic but unusable payload (bad JSON, foreign
// issuer, empty subject, unknown event) returns ErrBackchannelInvalid. The returned
// event carries the canonical issuer and a trimmed subject.
func (c *OIDCClient) VerifyBackchannel(timestampHeader, signatureHeader string, body []byte) (BackchannelEvent, error) {
	ts, err := strconv.ParseInt(timestampHeader, 10, 64)
	if err != nil || timestampHeader == "" || timestampHeader[0] == '+' || timestampHeader[0] == '-' {
		return BackchannelEvent{}, ErrBackchannelUnauthorized
	}
	now := c.now().Unix()
	if diff := now - ts; diff > int64(backchannelMaxSkew/time.Second) || diff < -int64(backchannelMaxSkew/time.Second) {
		return BackchannelEvent{}, ErrBackchannelUnauthorized
	}
	got, ok := strings.CutPrefix(signatureHeader, backchannelSigPrefix)
	if !ok || len(got) != sha256.Size*2 {
		return BackchannelEvent{}, ErrBackchannelUnauthorized
	}
	mac := hmac.New(sha256.New, []byte(c.clientSecret))
	mac.Write([]byte(timestampHeader))
	mac.Write([]byte("."))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	// Comparing the lowercase hex forms also rejects uppercase signatures.
	if !hmac.Equal([]byte(got), []byte(want)) {
		return BackchannelEvent{}, ErrBackchannelUnauthorized
	}

	var ev BackchannelEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return BackchannelEvent{}, ErrBackchannelInvalid
	}
	if strings.TrimRight(ev.Issuer, "/") != c.issuer {
		return BackchannelEvent{}, ErrBackchannelInvalid
	}
	ev.Subject = strings.TrimSpace(ev.Subject)
	if ev.Subject == "" || !knownBackchannelEvent(ev.Event) {
		return BackchannelEvent{}, ErrBackchannelInvalid
	}
	ev.Issuer = c.issuer
	return ev, nil
}

// SafeNextPath returns next when it is a safe relative path on this origin, else "/".
func SafeNextPath(next string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") {
		return "/"
	}
	if strings.HasPrefix(next, "//") || strings.HasPrefix(next, `/\`) {
		return "/"
	}
	for _, r := range next {
		if r < 0x20 || r == 0x7f {
			return "/"
		}
	}
	return next
}

// StartAuth generates state, nonce, PKCE S256 verifier, and a browser-binding cookie
// token, stores the transaction with a 10-minute TTL, and returns the IdP redirect URL.
func (c *OIDCClient) StartAuth(ctx context.Context, nextPath string) (authURL, cookieToken string, err error) {
	return c.StartAuthWithProvider(ctx, nextPath, "")
}

// StartAuthWithProvider starts an OIDC login transaction with an optional IdP provider hint.
// Only allowlisted provider values (currently "google") emit login_hint; any other value is ignored.
func (c *OIDCClient) StartAuthWithProvider(ctx context.Context, nextPath, provider string) (authURL, cookieToken string, err error) {
	disc, err := c.getDiscovery(ctx)
	if err != nil {
		return "", "", err
	}
	state, err := randomURLToken(32)
	if err != nil {
		return "", "", err
	}
	nonce, err := randomURLToken(32)
	if err != nil {
		return "", "", err
	}
	verifier, err := randomURLToken(32)
	if err != nil {
		return "", "", err
	}
	cookieToken, err = randomURLToken(32)
	if err != nil {
		return "", "", err
	}

	now := c.now()
	c.storeTx(state, oidcTx{
		Nonce:        nonce,
		CodeVerifier: verifier,
		CookieToken:  cookieToken,
		Next:         SafeNextPath(nextPath),
		ExpiresAt:    now.Add(oidcTxTTL),
	}, now)

	challenge := pkceS256(verifier)
	u, err := url.Parse(disc.AuthorizationEndpoint)
	if err != nil {
		return "", "", fmt.Errorf("%w: bad authorization_endpoint", ErrOIDCDiscovery)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", c.clientID)
	q.Set("redirect_uri", c.redirectURL)
	q.Set("scope", "openid profile email")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	if strings.TrimSpace(provider) == "google" {
		q.Set("login_hint", "provider:google")
	}
	u.RawQuery = q.Encode()

	return u.String(), cookieToken, nil
}

// CompleteAuth validates the callback state + browser cookie token, exchanges the code
// with PKCE verifier using client_secret_basic, and verifies the ID token.
func (c *OIDCClient) CompleteAuth(ctx context.Context, state, code, cookieToken string) (OIDCClaims, string, error) {
	if state == "" || code == "" || cookieToken == "" {
		return OIDCClaims{}, "", ErrOIDCInvalidState
	}
	tx, ok := c.consumeTx(state, c.now())
	if !ok {
		return OIDCClaims{}, "", ErrOIDCInvalidState
	}
	if subtle.ConstantTimeCompare([]byte(tx.CookieToken), []byte(cookieToken)) != 1 {
		return OIDCClaims{}, "", ErrOIDCInvalidState
	}
	disc, err := c.getDiscovery(ctx)
	if err != nil {
		return OIDCClaims{}, "", err
	}
	idToken, err := c.exchangeCode(ctx, disc.TokenEndpoint, code, tx.CodeVerifier)
	if err != nil {
		return OIDCClaims{}, "", err
	}
	claims, err := c.VerifyIDToken(ctx, idToken, tx.Nonce)
	if err != nil {
		return OIDCClaims{}, "", err
	}
	return claims, tx.Next, nil
}

func (c *OIDCClient) storeTx(state string, tx oidcTx, now time.Time) {
	c.txMu.Lock()
	defer c.txMu.Unlock()
	if len(c.txs) >= oidcTxMaxEntries {
		for k, v := range c.txs {
			if now.After(v.ExpiresAt) {
				delete(c.txs, k)
			}
		}
		// If still over cap under flood, evict oldest entries.
		for len(c.txs) >= oidcTxMaxEntries {
			var oldestKey string
			var oldestTime time.Time
			for k, v := range c.txs {
				if oldestKey == "" || v.ExpiresAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = v.ExpiresAt
				}
			}
			delete(c.txs, oldestKey)
		}
	}
	c.txs[state] = tx
}

func (c *OIDCClient) consumeTx(state string, now time.Time) (oidcTx, bool) {
	c.txMu.Lock()
	defer c.txMu.Unlock()
	tx, ok := c.txs[state]
	if !ok {
		return oidcTx{}, false
	}
	delete(c.txs, state)
	if now.After(tx.ExpiresAt) {
		return oidcTx{}, false
	}
	return tx, true
}

func (c *OIDCClient) getDiscovery(ctx context.Context) (*oidcDiscovery, error) {
	now := c.now()
	c.metaMu.RLock()
	if c.discovery != nil && now.Before(c.discoveryExpiry) {
		d := c.discovery
		c.metaMu.RUnlock()
		return d, nil
	}
	c.metaMu.RUnlock()

	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if c.discovery != nil && now.Before(c.discoveryExpiry) {
		return c.discovery, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCDiscovery, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrOIDCDiscovery, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d", ErrOIDCDiscovery, resp.StatusCode)
	}
	var doc oidcDiscovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, oidcMaxResponseBytes)).Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: decode: %v", ErrOIDCDiscovery, err)
	}
	if strings.TrimRight(doc.Issuer, "/") != c.issuer {
		return nil, fmt.Errorf("%w: issuer mismatch", ErrOIDCDiscovery)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return nil, fmt.Errorf("%w: missing required endpoints", ErrOIDCDiscovery)
	}
	c.discovery = &doc
	c.discoveryExpiry = now.Add(oidcDiscoveryTTL)
	return c.discovery, nil
}

func (c *OIDCClient) exchangeCode(ctx context.Context, tokenEndpoint, code, verifier string) (string, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", c.redirectURL)
	form.Set("code_verifier", verifier)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOIDCExchange, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	// RFC 6749 §2.3.1: client_secret_basic uses URL-encoded credentials in Basic Auth.
	basicCreds := url.QueryEscape(c.clientID) + ":" + url.QueryEscape(c.clientSecret)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(basicCreds)))

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOIDCExchange, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: status %d", ErrOIDCExchange, resp.StatusCode)
	}
	var body struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, oidcMaxResponseBytes)).Decode(&body); err != nil {
		return "", fmt.Errorf("%w: decode: %v", ErrOIDCExchange, err)
	}
	if strings.TrimSpace(body.IDToken) == "" {
		return "", fmt.Errorf("%w: missing id_token", ErrOIDCExchange)
	}
	return body.IDToken, nil
}

type jwtHeader struct {
	Alg string `json:"alg"`
	KID string `json:"kid"`
	Typ string `json:"typ"`
}

type jwtAudience []string

func (a *jwtAudience) UnmarshalJSON(data []byte) error {
	var single string
	if err := json.Unmarshal(data, &single); err == nil {
		*a = []string{single}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err == nil {
		*a = many
		return nil
	}
	return errors.New("invalid aud claim")
}

type idTokenPayload struct {
	Iss   string      `json:"iss"`
	Sub   string      `json:"sub"`
	Aud   jwtAudience `json:"aud"`
	Azp   string      `json:"azp"`
	Exp   *int64      `json:"exp"`
	Nbf   *int64      `json:"nbf"`
	Iat   *int64      `json:"iat"`
	Nonce string      `json:"nonce"`
	Email string      `json:"email"`
	Name  string      `json:"name"`
	Role  string      `json:"role"`
	Apps  []string    `json:"apps"`
}

// VerifyIDToken validates the JWT signature against the issuer's JWKS and enforces
// standard OIDC claim invariants (iss, aud/azp, exp, nbf, iat, sub, nonce).
func (c *OIDCClient) VerifyIDToken(ctx context.Context, rawToken, expectedNonce string) (OIDCClaims, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return OIDCClaims{}, fmt.Errorf("%w: malformed jwt", ErrOIDCTokenInvalid)
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: header encoding", ErrOIDCTokenInvalid)
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: header json", ErrOIDCTokenInvalid)
	}
	if !isAllowedJWTAlg(hdr.Alg) {
		return OIDCClaims{}, fmt.Errorf("%w: unsupported alg %q", ErrOIDCTokenInvalid, hdr.Alg)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: payload encoding", ErrOIDCTokenInvalid)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: signature encoding", ErrOIDCTokenInvalid)
	}

	keys, err := c.resolveSigningKeys(ctx, hdr.KID)
	if err != nil {
		return OIDCClaims{}, err
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	verified := false
	for _, k := range keys {
		if k.Alg != "" && k.Alg != hdr.Alg {
			continue
		}
		if verifyJWTSignature(hdr.Alg, k.Pub, signingInput, sigBytes) == nil {
			verified = true
			break
		}
	}
	if !verified {
		return OIDCClaims{}, fmt.Errorf("%w: signature verification failed", ErrOIDCTokenInvalid)
	}

	var payload idTokenPayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: payload json", ErrOIDCTokenInvalid)
	}
	if strings.TrimRight(payload.Iss, "/") != c.issuer {
		return OIDCClaims{}, fmt.Errorf("%w: issuer mismatch", ErrOIDCTokenInvalid)
	}
	if strings.TrimSpace(payload.Sub) == "" {
		return OIDCClaims{}, fmt.Errorf("%w: missing sub", ErrOIDCTokenInvalid)
	}
	if !audContains(payload.Aud, c.clientID) {
		return OIDCClaims{}, fmt.Errorf("%w: audience mismatch", ErrOIDCTokenInvalid)
	}
	if len(payload.Aud) > 1 && payload.Azp != "" && payload.Azp != c.clientID {
		return OIDCClaims{}, fmt.Errorf("%w: azp mismatch", ErrOIDCTokenInvalid)
	}

	now := c.now()
	if payload.Exp == nil {
		return OIDCClaims{}, fmt.Errorf("%w: missing exp", ErrOIDCTokenInvalid)
	}
	if now.After(time.Unix(*payload.Exp, 0).Add(oidcClockSkew)) {
		return OIDCClaims{}, fmt.Errorf("%w: token expired", ErrOIDCTokenInvalid)
	}
	if payload.Nbf != nil && now.Add(oidcClockSkew).Before(time.Unix(*payload.Nbf, 0)) {
		return OIDCClaims{}, fmt.Errorf("%w: token not yet valid", ErrOIDCTokenInvalid)
	}
	if payload.Iat != nil && time.Unix(*payload.Iat, 0).After(now.Add(5*time.Minute)) {
		return OIDCClaims{}, fmt.Errorf("%w: token iat in future", ErrOIDCTokenInvalid)
	}
	if expectedNonce != "" {
		if payload.Nonce == "" || subtle.ConstantTimeCompare([]byte(payload.Nonce), []byte(expectedNonce)) != 1 {
			return OIDCClaims{}, fmt.Errorf("%w: nonce mismatch", ErrOIDCTokenInvalid)
		}
	}

	return OIDCClaims{
		Issuer:  c.issuer,
		Subject: strings.TrimSpace(payload.Sub),
		Email:   strings.TrimSpace(payload.Email),
		Name:    strings.TrimSpace(payload.Name),
		Role:    strings.TrimSpace(payload.Role),
		Apps:    payload.Apps,
	}, nil
}

func (c *OIDCClient) resolveSigningKeys(ctx context.Context, kid string) ([]jwkKey, error) {
	now := c.now()
	c.jwksMu.RLock()
	valid := now.Before(c.jwksExpiry) && len(c.jwksAll) > 0
	if valid {
		if kid != "" {
			if k, ok := c.jwksByKID[kid]; ok {
				c.jwksMu.RUnlock()
				return []jwkKey{k}, nil
			}
		} else {
			out := append([]jwkKey(nil), c.jwksAll...)
			c.jwksMu.RUnlock()
			return out, nil
		}
	}
	c.jwksMu.RUnlock()

	// Refresh JWKS (either cache expired/empty, or unknown kid for key rotation).
	if err := c.refreshJWKS(ctx, kid != ""); err != nil {
		return nil, err
	}

	c.jwksMu.RLock()
	defer c.jwksMu.RUnlock()
	if kid != "" {
		if k, ok := c.jwksByKID[kid]; ok {
			return []jwkKey{k}, nil
		}
		return nil, fmt.Errorf("%w: unknown kid", ErrOIDCTokenInvalid)
	}
	if len(c.jwksAll) == 0 {
		return nil, fmt.Errorf("%w: empty jwks", ErrOIDCTokenInvalid)
	}
	return append([]jwkKey(nil), c.jwksAll...), nil
}

func (c *OIDCClient) refreshJWKS(ctx context.Context, forceOnUnknownKID bool) error {
	c.jwksMu.Lock()
	defer c.jwksMu.Unlock()

	now := c.now()
	if now.Before(c.jwksExpiry) && len(c.jwksAll) > 0 {
		if !forceOnUnknownKID {
			return nil
		}
		// Rate-limit forced refreshes so unknown-kid spam cannot hammer the IdP.
		if !c.jwksLastRefresh.IsZero() && now.Sub(c.jwksLastRefresh) < oidcJWKSMinRefreshWait {
			return nil
		}
	}

	disc, err := c.getDiscovery(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, disc.JWKSURI, nil)
	if err != nil {
		return fmt.Errorf("%w: jwks request: %v", ErrOIDCTokenInvalid, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: jwks fetch: %v", ErrOIDCTokenInvalid, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: jwks status %d", ErrOIDCTokenInvalid, resp.StatusCode)
	}
	var doc struct {
		Keys []rawJWK `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, oidcMaxResponseBytes)).Decode(&doc); err != nil {
		return fmt.Errorf("%w: jwks decode: %v", ErrOIDCTokenInvalid, err)
	}

	byKID := make(map[string]jwkKey, len(doc.Keys))
	all := make([]jwkKey, 0, len(doc.Keys))
	for _, raw := range doc.Keys {
		if raw.Use != "" && raw.Use != "sig" {
			continue
		}
		pub, err := parseJWKPublicKey(raw)
		if err != nil {
			continue
		}
		k := jwkKey{KID: raw.KID, Alg: raw.Alg, Pub: pub}
		all = append(all, k)
		if raw.KID != "" {
			byKID[raw.KID] = k
		}
	}
	if len(all) == 0 {
		return fmt.Errorf("%w: no usable signing keys in jwks", ErrOIDCTokenInvalid)
	}
	c.jwksByKID = byKID
	c.jwksAll = all
	c.jwksLastRefresh = now
	c.jwksExpiry = now.Add(oidcJWKSTTL)
	return nil
}

type rawJWK struct {
	Kty string `json:"kty"`
	KID string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func parseJWKPublicKey(k rawJWK) (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		nBytes, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nBytes) == 0 {
			return nil, errors.New("bad rsa n")
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eBytes) == 0 || len(eBytes) > 8 {
			return nil, errors.New("bad rsa e")
		}
		var e int
		for _, b := range eBytes {
			e = (e << 8) | int(b)
		}
		if e < 3 {
			return nil, errors.New("bad rsa exponent")
		}
		n := new(big.Int).SetBytes(nBytes)
		if n.BitLen() < 2048 {
			return nil, errors.New("rsa key too small")
		}
		return &rsa.PublicKey{N: n, E: e}, nil

	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, errors.New("unsupported ec curve")
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil {
			return nil, errors.New("bad ec x")
		}
		yBytes, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil {
			return nil, errors.New("bad ec y")
		}
		x := new(big.Int).SetBytes(xBytes)
		y := new(big.Int).SetBytes(yBytes)
		if !curve.IsOnCurve(x, y) {
			return nil, errors.New("ec point not on curve")
		}
		return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil

	case "OKP":
		if k.Crv != "Ed25519" {
			return nil, errors.New("unsupported okp curve")
		}
		xBytes, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return nil, errors.New("bad ed25519 key")
		}
		return ed25519.PublicKey(xBytes), nil
	default:
		return nil, errors.New("unsupported kty")
	}
}

func isAllowedJWTAlg(alg string) bool {
	switch alg {
	case "RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "EdDSA":
		return true
	default:
		return false
	}
}

func verifyJWTSignature(alg string, pub crypto.PublicKey, signingInput, sig []byte) error {
	switch alg {
	case "RS256", "RS384", "RS512":
		rsaPub, ok := pub.(*rsa.PublicKey)
		if !ok {
			return errors.New("key type mismatch")
		}
		h, cryptoHash := jwtHash(alg)
		h.Write(signingInput)
		return rsa.VerifyPKCS1v15(rsaPub, cryptoHash, h.Sum(nil), sig)

	case "ES256", "ES384", "ES512":
		ecPub, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return errors.New("key type mismatch")
		}
		expectedCurve, coordBytes := ecAlgParams(alg)
		if ecPub.Curve != expectedCurve || len(sig) != 2*coordBytes {
			return errors.New("ec signature mismatch")
		}
		h, _ := jwtHash(alg)
		h.Write(signingInput)
		r := new(big.Int).SetBytes(sig[:coordBytes])
		s := new(big.Int).SetBytes(sig[coordBytes:])
		if !ecdsa.Verify(ecPub, h.Sum(nil), r, s) {
			return errors.New("invalid ec signature")
		}
		return nil

	case "EdDSA":
		edPub, ok := pub.(ed25519.PublicKey)
		if !ok {
			return errors.New("key type mismatch")
		}
		if !ed25519.Verify(edPub, signingInput, sig) {
			return errors.New("invalid ed25519 signature")
		}
		return nil
	default:
		return errors.New("unsupported alg")
	}
}

func jwtHash(alg string) (hash.Hash, crypto.Hash) {
	switch alg {
	case "RS256", "ES256":
		return sha256.New(), crypto.SHA256
	case "RS384", "ES384":
		return sha512.New384(), crypto.SHA384
	case "RS512", "ES512":
		return sha512.New(), crypto.SHA512
	default:
		return nil, 0
	}
}

func ecAlgParams(alg string) (elliptic.Curve, int) {
	switch alg {
	case "ES256":
		return elliptic.P256(), 32
	case "ES384":
		return elliptic.P384(), 48
	case "ES512":
		return elliptic.P521(), 66
	default:
		return nil, 0
	}
}

func audContains(aud []string, clientID string) bool {
	for _, a := range aud {
		if a == clientID {
			return true
		}
	}
	return false
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func randomURLToken(nBytes int) (string, error) {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
