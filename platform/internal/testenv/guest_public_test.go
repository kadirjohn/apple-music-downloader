package testenv

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

const accessPath = "/api/platform/v1/admin/settings/access"

type accessBody struct {
	LoginRequired  bool       `json:"login_required"`
	GuestOpenUntil *time.Time `json:"guest_open_until"`
	Version        int64      `json:"version"`
}

// Opening access for a while stores a deadline computed by the server, an edit that does
// not name a duration keeps it, and zero removes it.
func TestAccessOpensForALimitedTime(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	cookie := SessionCookieValue(t, g, g.CreateUser("admin-timed", "admin"))
	csrf := CSRFFor(t, g, cookie)
	put := func(want int, body map[string]any) accessBody {
		t.Helper()
		rec := adminRequest(t, g, http.MethodPut, accessPath, cookie, body, csrf)
		if rec.Code != want {
			t.Fatalf("PUT %v: got %d %s, want %d", body, rec.Code, rec.Body, want)
		}
		var out accessBody
		if want == http.StatusOK {
			decodeBody(t, rec, &out)
		}
		return out
	}

	opened := put(http.StatusOK, map[string]any{"login_required": false, "guest_open_seconds": 3600, "version": 0})
	if opened.GuestOpenUntil == nil {
		t.Fatal("a timed opening must report when it closes")
	}
	if left := time.Until(*opened.GuestOpenUntil); left < 59*time.Minute || left > time.Hour {
		t.Fatalf("closes in %s, want about an hour", left)
	}
	kept := put(http.StatusOK, map[string]any{"login_required": false, "guest_daily_limit": 5, "version": 1})
	if kept.GuestOpenUntil == nil || !kept.GuestOpenUntil.Equal(*opened.GuestOpenUntil) {
		t.Fatalf("an unrelated edit moved the deadline: %v -> %v", opened.GuestOpenUntil, kept.GuestOpenUntil)
	}
	if unlimited := put(http.StatusOK, map[string]any{"login_required": false, "guest_open_seconds": 0, "version": 2}); unlimited.GuestOpenUntil != nil {
		t.Fatalf("zero must remove the deadline, got %v", unlimited.GuestOpenUntil)
	}
	put(http.StatusBadRequest, map[string]any{"login_required": false, "guest_open_seconds": 5, "version": 3})
}

// Past the deadline everything reads as closed, with nobody having to press anything.
func TestAccessClosesItselfAtTheDeadline(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	if _, err := g.DB.SQL.ExecContext(context.Background(), `
		INSERT INTO settings (key, value_json, version, updated_by, updated_at)
		VALUES ('public_access', '{"login_required":false,"guest_open_until":1000}', 1, 'test', 0)`); err != nil {
		t.Fatal(err)
	}
	client := &GuestClient{t: t, env: g}
	if rec := client.Post("/api/platform/v1/guest/session", nil); rec.Code != http.StatusForbidden {
		t.Fatalf("guest session after the deadline: got %d, want 403", rec.Code)
	}
	var status accessBody
	decodeBody(t, client.Get("/api/platform/v1/status"), &status)
	if !status.LoginRequired {
		t.Fatal("the public status must report login required after the deadline")
	}
}

// Reads that arrive without a cookie mint a session each, so they share the budget of the
// session endpoint. A visitor who already has a session is not affected by it.
func TestCookielessReadsCannotMintSessionsForever(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	g.EnableGuest(t, 20, 2)
	visitor := g.NewGuestClient(t)
	refused := false
	for i := 0; i < 130 && !refused; i++ {
		refused = doRaw(t, g, http.MethodGet, "/api/platform/v1/guest/requests", "", "").Code == http.StatusTooManyRequests
	}
	if !refused {
		t.Fatal("130 cookieless reads were all given a session")
	}
	if rec := doRaw(t, g, http.MethodGet, "/api/platform/v1/guest/requests", visitor.Cookie(), ""); rec.Code != http.StatusOK {
		t.Fatalf("an existing visitor was refused: %d", rec.Code)
	}
}

// A grant is a bearer link. Closing access kills it, and reopening must not revive it.
func TestGrantDiesWithClosedAccess(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Closed Song", "Artist", "song:8901", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	id, _ := client.Admit(string(track), "", "key-closed")
	g.WriteGuestFile(t, id, []byte("RIFFpayload"))
	url, code := client.Grant(id)
	if url == "" {
		t.Fatalf("grant: %d", code)
	}
	g.DisableGuest(t)
	if rec := doRaw(t, g, http.MethodGet, url, "", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("download while closed: got %d, want 403", rec.Code)
	}
	// Nobody presents the old cookie in between, so nothing revokes the grant by itself.
	g.EnableGuest(t, 20, 2)
	if rec := doRaw(t, g, http.MethodGet, url, "", ""); rec.Code != http.StatusGone {
		t.Fatalf("old link after reopening: got %d, want 410", rec.Code)
	}
}

// A job that ends without a file ends the visitor's request too. Left queued, it would show
// "waiting" forever and hold one of the visitor's slots.
func TestGuestRequestFollowsItsJobToFailure(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"failed", "cancelled"} {
		t.Run(state, func(t *testing.T) {
			t.Parallel()
			g := NewGuest(t, domain.PresetDownloadOnly)
			track := g.AddTrack("Failing Song", "Artist", "song:8951", "")
			g.GrantGuestRights(t, track)
			g.EnableGuest(t, 20, 1)
			client := g.NewGuestClient(t)
			id, code := client.Admit(string(track), "", "key-first")
			if id == "" {
				t.Fatalf("admit: %d", code)
			}
			if _, err := g.DB.SQL.ExecContext(context.Background(),
				`UPDATE acquisition_jobs SET state = ?, last_error_code = 'source_not_found'`, state); err != nil {
				t.Fatal(err)
			}
			var got struct {
				State   string `json:"state"`
				Message string `json:"message"`
			}
			decodeBody(t, client.Get("/api/platform/v1/guest/requests/"+id), &got)
			if got.State != "failed" || got.Message != "unavailable" {
				t.Fatalf("got %+v, want failed/unavailable", got)
			}
			if again, code := client.Admit(string(track), "", "key-second"); again == "" {
				t.Fatalf("the failed request still holds the only slot: %d", code)
			}
		})
	}
}
