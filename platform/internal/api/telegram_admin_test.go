package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/kadirjohn/amdl-platform/internal/secrets"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

type tgEnv struct {
	url    string
	client *http.Client
	csrf   string
}

// newTGEnv builds a server with one logged-in owner and a fake Bot API wired to the
// onboarding endpoints.
func newTGEnv(t *testing.T, fake *telegram.FakeServer) tgEnv {
	t.Helper()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	vault, err := secrets.NewVault([]byte("test-master-key-0123456789"), 1)
	if err != nil {
		t.Fatal(err)
	}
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
		ID: domain.UserID(ids.New(ids.User)), Username: "owner",
		UsernameNormalized: "owner", PasswordHash: hash, RoleID: roleID, Status: "enabled",
	}); err != nil {
		t.Fatal(err)
	}

	srv := api.NewServer(api.Server{DB: d, Auth: authSvc, Catalog: catalog.NewService(d),
		Requests: &requests.Service{DB: d}})
	srv.WithTelegram(telegram.NewStore(d), vault, func(token, _ string) (telegram.Client, error) {
		return telegram.NewBotAPI(telegram.ClientConfig{BaseURL: fake.URL(), Token: token,
			HTTPClient: fake.Server().Client()})
	}, "")

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// Log in to get a session cookie and the CSRF token.
	jar := &cookieJar{}
	client := &http.Client{Jar: jar}
	login := postJSON(t, client, ts.URL+"/api/platform/v1/auth/login", "", map[string]string{
		"username": "owner", "password": "owner-password-123",
	})
	var body struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(login, &body); err != nil || body.CSRFToken == "" {
		t.Fatalf("login failed: %s", login)
	}
	return tgEnv{url: ts.URL + "/api/platform/v1", client: client, csrf: body.CSRFToken}
}

// A valid token is verified with getMe and stored; the response never echoes it.
func TestBotOnboardingStoresWithoutLeakingToken(t *testing.T) {
	t.Parallel()
	fake := telegram.NewFakeServer()
	defer fake.Close()
	fake.AddBot("111:secret-token-value", 111, "demo_bot")
	env := newTGEnv(t, fake)

	resp := postJSON(t, env.client, env.base()+"/admin/telegram/bots", env.csrf, map[string]string{
		"token": "111:secret-token-value", "display_name": "Demo",
	})
	text := string(resp)
	if strings.Contains(text, "secret-token-value") {
		t.Fatal("response leaked the bot token")
	}
	var bot struct {
		BotID    string `json:"bot_id"`
		Username string `json:"username"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.Unmarshal(resp, &bot); err != nil {
		t.Fatalf("bad response: %s", text)
	}
	if bot.BotID == "" || bot.Username != "demo_bot" || !bot.Enabled {
		t.Fatalf("unexpected bot: %+v", bot)
	}
}

// Rotating to a token that belongs to a different bot must be refused, because a
// file_id is scoped to the bot that received it.
func TestRotateTokenRejectsDifferentBot(t *testing.T) {
	t.Parallel()
	fake := telegram.NewFakeServer()
	defer fake.Close()
	fake.AddBot("111:token-a", 111, "bot_a")
	fake.AddBot("222:token-b", 222, "bot_b")
	env := newTGEnv(t, fake)

	resp := postJSON(t, env.client, env.base()+"/admin/telegram/bots", env.csrf, map[string]string{
		"token": "111:token-a",
	})
	var created struct {
		BotID string `json:"bot_id"`
	}
	if err := json.Unmarshal(resp, &created); err != nil || created.BotID == "" {
		t.Fatalf("create failed: %s", resp)
	}

	code, body := postJSONStatus(t, env.client, env.base()+"/admin/telegram/bots/"+created.BotID+"/rotate-token",
		env.csrf, map[string]string{"token": "222:token-b"})
	if code != http.StatusConflict {
		t.Fatalf("expected 409 for a different bot, got %d: %s", code, body)
	}
	if !strings.Contains(string(body), "bot_mismatch") {
		t.Fatalf("expected a bot_mismatch code, got %s", body)
	}

	// Rotating with a refreshed token for the SAME bot id succeeds. Telegram issues
	// one token per bot; the fake models that by accepting a second credential for the
	// same numeric id.
	fake.AddBot("111:token-a-refreshed", 111, "bot_a")
	code, body = postJSONStatus(t, env.client, env.base()+"/admin/telegram/bots/"+created.BotID+"/rotate-token",
		env.csrf, map[string]string{"token": "111:token-a-refreshed"})
	if code != http.StatusOK {
		t.Fatalf("same-bot rotation failed: %d %s", code, body)
	}
}

// An invalid token never creates a bot.
func TestInvalidTokenRejected(t *testing.T) {
	t.Parallel()
	fake := telegram.NewFakeServer()
	defer fake.Close()
	// No bot registered for this token, so the fake answers 401.
	env := newTGEnv(t, fake)

	code, body := postJSONStatus(t, env.client, env.base()+"/admin/telegram/bots", env.csrf,
		map[string]string{"token": "999:does-not-exist"})
	if code == http.StatusCreated {
		t.Fatalf("invalid token must not create a bot: %s", body)
	}
}

// A CSRF-less mutation is refused even for an authenticated owner.
func TestTelegramMutationRequiresCSRF(t *testing.T) {
	t.Parallel()
	fake := telegram.NewFakeServer()
	defer fake.Close()
	env := newTGEnv(t, fake)

	code, _ := postJSONStatus(t, env.client, env.base()+"/admin/telegram/bots", "", map[string]string{
		"token": "111:x",
	})
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", code)
	}
}

// -- helpers -----------------------------------------------------------------

func (e tgEnv) base() string { return e.url }

func postJSON(t *testing.T, c *http.Client, url, csrf string, body map[string]string) []byte {
	t.Helper()
	_, resp := postJSONStatus(t, c, url, csrf, body)
	return resp
}

func postJSONStatus(t *testing.T, c *http.Client, url, csrf string, body map[string]string) (int, []byte) {
	t.Helper()
	payload, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	buf := new(strings.Builder)
	if _, err := copyAll(buf, res.Body); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, []byte(buf.String())
}

func copyAll(dst *strings.Builder, src interface{ Read([]byte) (int, error) }) (int64, error) {
	buf := make([]byte, 4096)
	var n int64
	for {
		read, err := src.Read(buf)
		if read > 0 {
			dst.Write(buf[:read])
			n += int64(read)
		}
		if err != nil {
			if err.Error() == "EOF" {
				return n, nil
			}
			return n, err
		}
	}
}

// cookieJar is a minimal http.CookieJar so the session cookie survives across calls.
type cookieJar struct{ cookies []*http.Cookie }

func (j *cookieJar) SetCookies(_ *url.URL, cs []*http.Cookie) { j.cookies = append(j.cookies, cs...) }
func (j *cookieJar) Cookies(_ *url.URL) []*http.Cookie        { return j.cookies }

var _ = context.Background
