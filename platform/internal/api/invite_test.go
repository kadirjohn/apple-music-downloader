package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
)

// Invite acceptance is the only way a non-owner account can exist, so it is the front
// door of the whole permission model. It previously returned 500 for every invite:
// `invites.consumed_by` references `users`, and the invite was stamped as consumed
// before the account it points at had been created.
func TestInviteAcceptCreatesUsableAccount(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)

	code, body := env.post(t, "/admin/invites", map[string]any{"role": "user", "ttl_hours": 24})
	if code != http.StatusCreated {
		t.Fatalf("create invite: %d %s", code, body)
	}
	var inv struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &inv); err != nil || inv.Token == "" {
		t.Fatalf("invite response: %s", body)
	}

	accept := func() int {
		payload, _ := json.Marshal(map[string]string{
			"token": inv.Token, "username": "ada", "password": "ada-password-123",
		})
		req, err := http.NewRequest(http.MethodPost, env.urlWithCSRF("/auth/invite/accept"), bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		// A brand-new user has no session and therefore no CSRF token; the endpoint is
		// intentionally reachable without one because the invite token is the authorizer.
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 500 {
			t.Fatalf("accept returned %d: %s", resp.StatusCode, raw)
		}
		return resp.StatusCode
	}

	if got := accept(); got != http.StatusCreated {
		t.Fatalf("accept invite: %d", got)
	}

	// The new account can log in and holds the role the invite granted.
	loginCode, loginBody := env.post(t, "/auth/login", map[string]any{
		"username": "ada", "password": "ada-password-123",
	})
	if loginCode != http.StatusOK {
		t.Fatalf("login as invited user: %d %s", loginCode, loginBody)
	}
	var me struct {
		User struct {
			Role string `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(loginBody, &me); err != nil {
		t.Fatalf("login response: %s", loginBody)
	}
	if me.User.Role != "user" {
		t.Fatalf("invited account role = %q, want user", me.User.Role)
	}

	// Single use: a second redemption must be refused, not create another account.
	if got := accept(); got == http.StatusCreated {
		t.Fatal("an invite must not be redeemable twice")
	}
}

// A failed signup (username already taken) must leave the invite usable rather than
// burning it, because both happen inside one transaction.
func TestInviteStaysValidWhenSignupFails(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)

	code, body := env.post(t, "/admin/invites", map[string]any{"role": "user", "ttl_hours": 24})
	if code != http.StatusCreated {
		t.Fatalf("create invite: %d %s", code, body)
	}
	var inv struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(body, &inv)

	// "owner" already exists, so this attempt must fail without consuming the invite.
	code, _ = env.post(t, "/auth/invite/accept", map[string]any{
		"token": inv.Token, "username": "owner", "password": "another-password-1",
	})
	if code == http.StatusCreated {
		t.Fatal("an existing username must not be accepted")
	}

	// The same token still works for a free username.
	code, body = env.post(t, "/auth/invite/accept", map[string]any{
		"token": inv.Token, "username": "grace", "password": "grace-password-123",
	})
	if code != http.StatusCreated {
		t.Fatalf("invite was burned by a failed signup: %d %s", code, body)
	}
}

// The signup screen must be able to tell an invitee what they are accepting before they
// type anything, without revealing anything a stranger could use. Previewing must also
// leave the invite redeemable.
func TestInvitePreviewDescribesWithoutConsuming(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)

	code, body := env.post(t, "/admin/invites", map[string]any{"role": "moderator", "ttl_hours": 24})
	if code != http.StatusCreated {
		t.Fatalf("create invite: %d %s", code, body)
	}
	var inv struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &inv); err != nil || inv.Token == "" {
		t.Fatalf("invite response: %s", body)
	}

	resp, err := http.Get(env.url + "/auth/invite?token=" + inv.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("preview: %d %s", resp.StatusCode, raw)
	}
	var preview map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&preview); err != nil {
		t.Fatal(err)
	}
	if preview["role"] != "moderator" {
		t.Fatalf("preview must report the granted role, got %v", preview["role"])
	}
	for _, leak := range []string{"token", "invite_id", "consumed_by", "created_by", "note"} {
		if _, ok := preview[leak]; ok {
			t.Fatalf("preview leaks %q: %v", leak, preview)
		}
	}

	// Previewing is not redeeming: the same token must still create an account.
	payload, _ := json.Marshal(map[string]string{
		"token": inv.Token, "username": "prev", "password": "prev-password-123",
	})
	accept, err := http.Post(env.url+"/auth/invite/accept", "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer accept.Body.Close()
	if accept.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(accept.Body)
		t.Fatalf("a previewed invite must still be redeemable: %d %s", accept.StatusCode, raw)
	}
}

// A bad or expired token is rejected by preview instead of rendering a signup form that
// would fail on submit.
func TestInvitePreviewRejectsUnknownToken(t *testing.T) {
	t.Parallel()
	env := newFullEnv(t)
	for _, token := range []string{"", "not-a-real-token"} {
		resp, err := http.Get(env.url + "/auth/invite?token=" + token)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("token %q: expected 400, got %d", token, resp.StatusCode)
		}
	}
}
