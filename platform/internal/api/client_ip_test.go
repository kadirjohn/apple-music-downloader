package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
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
)

const (
	trustedProxyPeer = "10.250.0.3:41000"
	ownerPassword    = "owner-password-123"
)

// newThrottleHandler serves the platform with one owner account and the given
// trusted proxies. Requests are driven in-process so the test controls the
// connection address the server sees.
func newThrottleHandler(t *testing.T, trusted ...string) http.Handler {
	t.Helper()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "throttle.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	hash, err := rbac.HashPassword(ownerPassword)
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
	var prefixes []netip.Prefix
	for _, p := range trusted {
		prefixes = append(prefixes, netip.MustParsePrefix(p))
	}
	srv := api.NewServer(api.Server{
		DB: d, Auth: auth.NewService(d, 3600e9, nil), Catalog: catalog.NewService(d),
		TrustedProxies: prefixes,
	})
	return srv.Handler()
}

// attemptLogin posts one login from peer with the given client-address headers.
func attemptLogin(t *testing.T, h http.Handler, peer, realIP, forwardedFor, password string) int {
	t.Helper()
	body := `{"username":"owner","password":"` + password + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/platform/v1/auth/login", strings.NewReader(body))
	req.RemoteAddr = peer
	req.Header.Set("Content-Type", "application/json")
	if realIP != "" {
		req.Header.Set("X-Real-IP", realIP)
	}
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// exhaustLogin spends the whole failed-attempt budget for one client identity.
func exhaustLogin(t *testing.T, h http.Handler, peer, realIP, forwardedFor string) {
	t.Helper()
	for i := 0; i < 5; i++ {
		if code := attemptLogin(t, h, peer, realIP, forwardedFor, "wrong-password"); code != http.StatusUnauthorized {
			t.Fatalf("bad attempt %d = %d, want 401", i+1, code)
		}
	}
}

// Behind a reverse proxy every connection comes from the proxy. Keying the
// throttle on that address let one visitor's failed logins lock out the owner.
func TestLoginThrottleKeysOnClientBehindTrustedProxy(t *testing.T) {
	t.Parallel()
	h := newThrottleHandler(t, "10.250.0.3/32")
	exhaustLogin(t, h, trustedProxyPeer, "203.0.113.10", "")

	if code := attemptLogin(t, h, trustedProxyPeer, "203.0.113.10", "", ownerPassword); code != http.StatusTooManyRequests {
		t.Fatalf("throttled client = %d, want 429", code)
	}
	if code := attemptLogin(t, h, trustedProxyPeer, "203.0.113.20", "", ownerPassword); code != http.StatusOK {
		t.Fatalf("other client behind the same proxy = %d, want 200", code)
	}
}

// A caller that reaches the server directly must not choose its own throttle key.
func TestLoginThrottleIgnoresClientHeadersFromUntrustedPeer(t *testing.T) {
	t.Parallel()
	h := newThrottleHandler(t, "10.250.0.3/32")
	const direct = "198.51.100.7:50000"
	for i := 0; i < 5; i++ {
		spoof := netip.AddrFrom4([4]byte{192, 0, 2, byte(i + 1)}).String()
		if code := attemptLogin(t, h, direct, spoof, spoof, "wrong-password"); code != http.StatusUnauthorized {
			t.Fatalf("bad attempt %d = %d, want 401", i+1, code)
		}
	}
	if code := attemptLogin(t, h, direct, "192.0.2.99", "192.0.2.99", ownerPassword); code != http.StatusTooManyRequests {
		t.Fatalf("rotating spoofed headers escaped the throttle: %d, want 429", code)
	}
}

// Without X-Real-IP the address the trusted proxy appended (the rightmost
// X-Forwarded-For entry) identifies the client; entries a client prepended do not.
func TestLoginThrottleUsesRightmostForwardedForFromTrustedProxy(t *testing.T) {
	t.Parallel()
	h := newThrottleHandler(t, "10.250.0.3/32")
	exhaustLogin(t, h, trustedProxyPeer, "", "192.0.2.1, 203.0.113.10")

	if code := attemptLogin(t, h, trustedProxyPeer, "", "192.0.2.77, 203.0.113.10", ownerPassword); code != http.StatusTooManyRequests {
		t.Fatalf("forged leading X-Forwarded-For escaped the throttle: %d, want 429", code)
	}
	if code := attemptLogin(t, h, trustedProxyPeer, "", "203.0.113.20", ownerPassword); code != http.StatusOK {
		t.Fatalf("other client behind the same proxy = %d, want 200", code)
	}
}

// A malformed header from the trusted proxy falls back to the connection
// address rather than to the raw header text, which a client could vary freely.
func TestLoginThrottleRejectsMalformedClientHeader(t *testing.T) {
	t.Parallel()
	h := newThrottleHandler(t, "10.250.0.3/32")
	for i := 0; i < 5; i++ {
		garbage := "not-an-ip-" + string(rune('a'+i))
		if code := attemptLogin(t, h, trustedProxyPeer, garbage, garbage, "wrong-password"); code != http.StatusUnauthorized {
			t.Fatalf("bad attempt %d = %d, want 401", i+1, code)
		}
	}
	if code := attemptLogin(t, h, trustedProxyPeer, "not-an-ip-z", "not-an-ip-z", ownerPassword); code != http.StatusTooManyRequests {
		t.Fatalf("malformed headers escaped the throttle: %d, want 429", code)
	}
}
