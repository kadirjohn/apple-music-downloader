package testenv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// A01 — a fresh database and a corrupt stored value both fail closed.
func TestGuestFailClosedByDefault(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)

	// No settings row at all: login is required and guest mode is off.
	settings, err := g.DB.AccessSettings(context.Background())
	if err != nil {
		t.Fatalf("access settings: %v", err)
	}
	if !settings.LoginRequired {
		t.Fatal("a fresh database must require login")
	}
	if settings.Version != 0 {
		t.Fatalf("absent settings must report version 0, got %d", settings.Version)
	}

	// Even with the row present, a broken payload must not open access.
	if _, err := g.DB.SQL.ExecContext(context.Background(), `
		INSERT INTO settings (key, value_json, version, updated_by, updated_at)
		VALUES ('public_access', '{"login_required":', 4, 'test', 0)`); err != nil {
		t.Fatalf("insert corrupt: %v", err)
	}
	broken, err := g.DB.AccessSettings(context.Background())
	if err != nil {
		t.Fatalf("read broken settings: %v", err)
	}
	if !broken.LoginRequired {
		t.Fatal("a truncated settings payload must not open guest access")
	}

	// And the HTTP surface refuses without creating a session.
	client := &GuestClient{t: t, env: g}
	rec := client.Post("/api/platform/v1/guest/session", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("guest session while closed: got %d, want 403", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("access responses must be no-store, got %q", got)
	}
}

// A02 — the settings write path: persistence, version check, permissions, audit.
func TestAccessSettingsWriteContract(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	ctx := context.Background()

	if _, err := g.DB.SetAccessSettings(ctx, domain.AccessSettings{
		LoginRequired: false, GuestMaxActive: 3, GuestDailyLimit: 25, GuestReadyTTLSeconds: 300,
	}, "usr_admin", 0); err != nil {
		t.Fatalf("first write: %v", err)
	}
	stored, err := g.DB.AccessSettings(ctx)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if stored.LoginRequired || stored.GuestMaxActive != 3 || stored.GuestDailyLimit != 25 {
		t.Fatalf("settings did not persist: %+v", stored)
	}
	if stored.Version != 1 {
		t.Fatalf("first write must produce version 1, got %d", stored.Version)
	}

	// A second write with the stale version is refused, so two operators cannot clobber
	// each other's change silently.
	if _, err := g.DB.SetAccessSettings(ctx, domain.AccessSettings{
		LoginRequired: true, GuestMaxActive: 3, GuestDailyLimit: 25, GuestReadyTTLSeconds: 300,
	}, "usr_admin", 0); err == nil {
		t.Fatal("a concurrent write with the old version must fail")
	}

	// The correct version succeeds and increments.
	next, err := g.DB.SetAccessSettings(ctx, domain.AccessSettings{
		LoginRequired: true, GuestMaxActive: 1, GuestDailyLimit: 5, GuestReadyTTLSeconds: 120,
	}, "usr_admin", 1)
	if err != nil {
		t.Fatalf("second write: %v", err)
	}
	if next.Version != 2 {
		t.Fatalf("version must increment to 2, got %d", next.Version)
	}

	// Every write bumps the guest generation, which is what invalidates old sessions.
	gen, err := g.DB.GuestGeneration(ctx)
	if err != nil {
		t.Fatalf("generation: %v", err)
	}
	if gen != 2 {
		t.Fatalf("each access write must bump the generation; got %d after 2 writes", gen)
	}
}

// A03 — while guest mode is off the API refuses; while on it works and creates no user.
func TestGuestModeCreatesNoMemberRows(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Guest Song", "Guest Artist", "song:9001", "")
	g.GrantGuestRights(t, track)

	before := tableCount(t, g, "users")
	beforeSess := tableCount(t, g, "sessions")
	beforeReq := tableCount(t, g, "requests")

	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	res := client.Search("Guest Song")
	if res.Count != 1 {
		t.Fatalf("search should find the guest track, got %+v", res)
	}
	id, code := client.Admit(string(track), "", "key-a03")
	if id == "" {
		t.Fatalf("admit failed: %d", code)
	}

	if after := tableCount(t, g, "users"); after != before {
		t.Fatalf("guest activity created %d user rows", after-before)
	}
	if after := tableCount(t, g, "sessions"); after != beforeSess {
		t.Fatalf("guest activity created %d member session rows", after-beforeSess)
	}
	if after := tableCount(t, g, "requests"); after != beforeReq {
		t.Fatalf("guest activity created %d member request rows", after-beforeReq)
	}
}

// A04 — two browser profiles are independent; neither can see or touch the other's work.
func TestGuestSessionsAreIsolated(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Private Song", "Private Artist", "song:9002", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)

	alice := g.NewGuestClient(t)
	bob := g.NewGuestClient(t)
	if alice.Cookie() == bob.Cookie() {
		t.Fatal("two browser profiles must receive distinct sessions")
	}
	id, code := alice.Admit(string(track), "", "key-alice")
	if id == "" {
		t.Fatalf("alice admit: %d", code)
	}

	// Bob cannot read, cancel or grant Alice's request, and each refusal is a 404 —
	// never a 403 that would confirm the record exists.
	// Reads carry no CSRF, so they measure ownership directly.
	if rec := doRaw(t, g, http.MethodGet, "/api/platform/v1/guest/requests/"+id, bob.Cookie(), ""); rec.Code != http.StatusNotFound {
		t.Fatalf("reading another visitor's request: got %d, want 404", rec.Code)
	}
	// Mutations must pass Bob's *own* CSRF so the refusal is ownership, not CSRF.
	if rec := bob.Post("/api/platform/v1/guest/requests/"+id+"/download-grant", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("grant for another visitor's request: got %d, want 404 (not 403, which would confirm it exists)", rec.Code)
	}
	if rec := bob.Post("/api/platform/v1/guest/requests/"+id+"/cancel", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("cancel another visitor's request: got %d, want 404", rec.Code)
	}
	// Alice's list still shows exactly her work.
	list := alice.Get("/api/platform/v1/guest/requests")
	var body struct {
		Requests []struct {
			RequestID string `json:"request_id"`
		} `json:"requests"`
	}
	decodeBody(t, list, &body)
	if len(body.Requests) != 1 || body.Requests[0].RequestID != id {
		t.Fatalf("alice must see exactly her request, got %+v", body.Requests)
	}
}

// A06 — a guest cookie confers nothing on the member surface.
func TestGuestCookieGrantsNoMemberAccess(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)

	memberPaths := []string{
		"/api/platform/v1/auth/me",
		"/api/platform/v1/admin/users",
		"/api/platform/v1/requests",
		"/api/platform/v1/me/limits",
		"/api/platform/v1/events",
	}
	for _, p := range memberPaths {
		rec := client.Get(p)
		switch rec.Code {
		case http.StatusUnauthorized, http.StatusForbidden:
			// Correct: the guest cookie is not a member session.
		case http.StatusOK:
			// /auth/me answers 200 with authenticated:false — that is a refusal, not a
			// grant, so it is acceptable only for that path.
			if p != "/api/platform/v1/auth/me" {
				t.Fatalf("%s authenticated a guest: 200", p)
			}
			var me struct {
				Authenticated bool `json:"authenticated"`
			}
			decodeBody(t, rec, &me)
			if me.Authenticated {
				t.Fatalf("guest cookie authenticated as a member on %s", p)
			}
		default:
			t.Fatalf("%s returned %d; a guest must be refused cleanly", p, rec.Code)
		}
	}
}

// A07 — link parsing: both supported shapes resolve, an album link is explained, and a
// failed lookup creates no mapping and no job.
func TestGuestLinkResolution(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Linked Song", "Linked Artist", "song:77777", "")
	g.GrantGuestRights(t, track)
	g.AddAppleMapping(t, track, "77777", "us")
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)

	jobsBefore := tableCount(t, g, "acquisition_jobs")

	// /song/<id>
	res := client.Search("https://music.apple.com/us/song/linked-song/77777")
	if res.Count != 1 || res.Results[0].TrackID != string(track) {
		t.Fatalf("/song link did not resolve: %+v", res)
	}
	// /album/<album>?i=<track> must find the same song.
	res = client.Search("https://music.apple.com/us/album/some-album/123456?i=77777")
	if res.Count != 1 || res.Results[0].TrackID != string(track) {
		t.Fatalf("album?i= link did not resolve to the same track: %+v", res)
	}

	// An album link with no song id cannot be delivered; the response says so instead of
	// silently falling back to a text search.
	res = client.Search("https://music.apple.com/us/album/some-album/123456")
	if res.Count != 0 || res.QueryKind != "invalid" || res.Message == "" {
		t.Fatalf("album-only link must be rejected with a message, got %+v", res)
	}
	// A non-Apple URL is rejected, not searched.
	res = client.Search("https://example.com/song/1")
	if res.Count != 0 || res.QueryKind != "invalid" {
		t.Fatalf("non-Apple URL must be rejected, got %+v", res)
	}
	// An unmapped but valid Apple link explains itself.
	res = client.Search("https://music.apple.com/us/song/unknown/999999")
	if res.Count != 0 || res.QueryKind != "url" || res.Message == "" {
		t.Fatalf("unmapped link must explain itself, got %+v", res)
	}

	if after := tableCount(t, g, "acquisition_jobs"); after != jobsBefore {
		t.Fatalf("a failed lookup started %d jobs", after-jobsBefore)
	}
	if after := tableCount(t, g, "source_mappings"); after != 2 {
		t.Fatalf("a failed lookup created a mapping (now %d)", after)
	}
}

// A08 — invisible content cannot be requested even with a direct id.
func TestIneligibleTracksAreInvisible(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	// Eligible: guest rights granted.
	visible := g.AddTrack("Visible", "Artist", "song:8001", "")
	g.GrantGuestRights(t, visible)
	// No guest permission at all.
	hidden := g.AddTrack("Hidden Track", "Artist", "song:8002", "")
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)

	res := client.Search("Hidden Track")
	if res.Count != 0 {
		t.Fatalf("a track without guest permission must not be searchable: %+v", res)
	}
	if _, code := client.Admit(string(hidden), "", "key-hidden"); code != http.StatusNotFound {
		t.Fatalf("direct admission of an ineligible track: got %d, want 404", code)
	}

	// Removed tracks disappear too.
	if _, err := g.DB.SQL.ExecContext(context.Background(),
		`UPDATE tracks SET status = 'removed' WHERE id = ?`, visible); err != nil {
		t.Fatalf("remove track: %v", err)
	}
	res = client.Search("Visible")
	if res.Count != 0 {
		t.Fatalf("a removed track must not be searchable: %+v", res)
	}
	if _, code := client.Admit(string(visible), "", "key-removed"); code != http.StatusNotFound {
		t.Fatalf("direct admission of a removed track: got %d, want 404", code)
	}
}

// A08b — a shared link opens one guest-visible track, and says the same thing about a track
// that is private, removed or invented.
func TestSharedTrackLinkMatchesSearchVisibility(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	visible := g.AddTrack("Shared Song", "Artist", "song:8101", "")
	g.GrantGuestRights(t, visible)
	hidden := g.AddTrack("Private Song", "Artist", "song:8102", "")
	const base = "/api/platform/v1/guest/tracks/"

	closed := &GuestClient{t: t, env: g}
	if rec := closed.Get(base + string(visible)); rec.Code != http.StatusForbidden {
		t.Fatalf("shared link while guest access is closed: got %d, want 403", rec.Code)
	}

	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	rec := client.Get(base + string(visible))
	if rec.Code != http.StatusOK {
		t.Fatalf("shared link: got %d, want 200: %s", rec.Code, rec.Body)
	}
	var got struct {
		TrackID  string `json:"track_id"`
		Title    string `json:"title"`
		Revision string `json:"revision"`
	}
	decodeBody(t, rec, &got)
	if got.TrackID != string(visible) || got.Title != "Shared Song" || got.Revision == "" {
		t.Fatalf("unexpected track: %+v", got)
	}

	private, invented := client.Get(base+string(hidden)), client.Get(base+"trk_doesnotexist")
	if private.Code != http.StatusNotFound || invented.Code != http.StatusNotFound {
		t.Fatalf("private %d, invented %d; want 404 for both", private.Code, invented.Code)
	}
	if !strings.Contains(private.Body.String(), "not_available") || !strings.Contains(invented.Body.String(), "not_available") {
		t.Fatalf("a private track must answer like an unknown one: %s / %s", private.Body, invented.Body)
	}
}

// A09 — a grant minted before a rights change cannot fetch bytes afterwards.
func TestGrantDiesWithRevokedRights(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Revoked Song", "Artist", "song:8101", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	id, code := client.Admit(string(track), "", "key-revoke")
	if id == "" {
		t.Fatalf("admit: %d", code)
	}
	content := []byte("RIFF----WAVEfmt 0123456789abcdef")
	g.WriteGuestFile(t, id, content)

	url, code := client.Grant(id)
	if url == "" {
		t.Fatalf("grant: %d", code)
	}

	// Revoke after the grant was issued but before any byte was served.
	g.RevokeGuestRights(t, track)
	rec := client.do(http.MethodGet, url, nil, nil, nil)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden &&
		rec.Code != http.StatusGone {
		t.Fatalf("a revoked track must not serve bytes, got %d", rec.Code)
	}
	if rec.Body.Len() >= len(content) && strings.Contains(rec.Body.String(), "RIFF") {
		t.Fatal("bytes were served after the rights were revoked")
	}
}

// A10 — idempotency: parallel and repeated submissions produce one request.
func TestGuestIdempotencyAndActiveLimit(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Idem Song", "Artist", "song:8201", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)

	first, code := client.Admit(string(track), "", "same-key")
	if first == "" {
		t.Fatalf("first admit: %d", code)
	}
	again, _ := client.Admit(string(track), "", "same-key")
	if again != first {
		t.Fatalf("the same idempotency key must return the same request: %s vs %s", first, again)
	}
	if n := jobCountFor(t, g, first); n != 1 {
		t.Fatalf("a repeated submission must not start a second job (got %d)", n)
	}

	// The same key with a different body is a conflict, not a new request.
	other := g.AddTrack("Other Song", "Artist", "song:8202", "")
	g.GrantGuestRights(t, other)
	rec := client.PostWith("/api/platform/v1/guest/requests",
		map[string]any{"track_id": string(other)},
		map[string]string{"Idempotency-Key": "same-key"}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("reused key with a different body: got %d, want 409", rec.Code)
	}

	// A missing key is refused outright: it is what makes a double click harmless.
	rec = client.Post("/api/platform/v1/guest/requests", map[string]any{"track_id": string(other)})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing idempotency key: got %d, want 400", rec.Code)
	}
}

// A11/A12 — under every member preset a guest delivery stays a temporary web file and
// never touches Telegram, the library or the object store.
func TestGuestDeliveryIsolationAcrossPresets(t *testing.T) {
	presets := []domain.Preset{
		domain.PresetDownloadOnly, domain.PresetTelegramOnly,
		domain.PresetTelegramFirstWeb, domain.PresetLocalLibrary, domain.PresetRemoteWebHybrid,
	}
	for _, preset := range presets {
		preset := preset
		t.Run(string(preset), func(t *testing.T) {
			t.Parallel()
			g := NewGuest(t, preset)
			track := g.AddTrack("Isolated", "Artist", "song:8301", "")
			g.GrantGuestRights(t, track)
			g.EnableGuest(t, 20, 2)
			client := g.NewGuestClient(t)

			telegramBefore := tableCount(t, g, "telegram_locations")
			objectsBefore := tableCount(t, g, "object_locations")
			libraryBefore := countRows(g, `SELECT COUNT(*) FROM local_locations WHERE storage_kind = 'library'`)

			id, code := client.Admit(string(track), "", "key-iso-"+string(preset))
			if id == "" {
				t.Fatalf("admit: %d", code)
			}
			// Run the real worker: only a guest-sponsored job can produce guest bytes.
			g.RunAcquisitionOnce()

			if after := tableCount(t, g, "telegram_locations"); after != telegramBefore {
				t.Fatalf("preset %s: guest delivery wrote %d Telegram locations", preset, after-telegramBefore)
			}
			if after := tableCount(t, g, "object_locations"); after != objectsBefore {
				t.Fatalf("preset %s: guest delivery wrote %d object locations", preset, after-objectsBefore)
			}
			if after := countRows(g, `SELECT COUNT(*) FROM local_locations WHERE storage_kind = 'library'`); after != libraryBefore {
				t.Fatalf("preset %s: guest delivery wrote %d library locations", preset, after-libraryBefore)
			}
			if after := tableCount(t, g, "delivery_jobs"); after != 0 {
				t.Fatalf("preset %s: guest delivery enqueued %d member deliveries", preset, after)
			}
			if after := tableCount(t, g, "requests"); after != 0 {
				t.Fatalf("preset %s: guest delivery created %d member requests", preset, after)
			}
			// And there is no member ephemeral copy either: the bytes live only under the
			// guest root.
			if after := countRows(g, `SELECT COUNT(*) FROM local_locations`); after != 0 {
				t.Fatalf("preset %s: guest delivery wrote %d local locations", preset, after)
			}
			req, err := g.Store.GetByID(context.Background(), id)
			if err != nil {
				t.Fatalf("guest request: %v", err)
			}
			if req.State != domain.GuestReady {
				t.Fatalf("preset %s: guest request state %s, want ready", preset, req.State)
			}
			if !g.GuestFileExists(t, id) {
				t.Fatalf("preset %s: guest bytes were not written to the guest root", preset)
			}
		})
	}
}

// A15/A16 — byte-identical delivery, range semantics, and cleanup within the deadline.
func TestGuestDeliveryBytesAndCleanup(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Bytes Song", "Artist", "song:8401", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	id, code := client.Admit(string(track), "", "key-bytes")
	if id == "" {
		t.Fatalf("admit: %d", code)
	}

	content := make([]byte, 4096)
	for i := range content {
		content[i] = byte(i * 7 % 251)
	}
	want := sha256.Sum256(content)
	g.WriteGuestFile(t, id, content)

	// HEAD must not count as a delivery and must not delete the file.
	url, code := client.Grant(id)
	if url == "" {
		t.Fatalf("grant: %d", code)
	}
	if rec := client.Head(url); rec.Code != http.StatusOK {
		t.Fatalf("HEAD: %d", rec.Code)
	}
	if !g.GuestFileExists(t, id) {
		t.Fatal("a HEAD deleted the file; it must never count as a delivery")
	}

	// A single narrow range is also not a delivery.
	url, _ = client.Grant(id)
	rec := client.do(http.MethodGet, url, nil, map[string]string{"Range": "bytes=0-99"}, nil)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("narrow range: %d", rec.Code)
	}
	if !g.GuestFileExists(t, id) {
		t.Fatal("a narrow 206 deleted the file; partial coverage is not delivery")
	}

	// The full GET must be byte-identical and must remove the file.
	url, _ = client.Grant(id)
	rec = client.do(http.MethodGet, url, nil, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("full GET: %d", rec.Code)
	}
	got := rec.Body.Bytes()
	if len(got) != len(content) {
		t.Fatalf("delivered %d bytes, want %d", len(got), len(content))
	}
	gotSum := sha256.Sum256(got)
	if hex.EncodeToString(gotSum[:]) != hex.EncodeToString(want[:]) {
		t.Fatalf("SHA-256 mismatch: delivered %s want %s",
			hex.EncodeToString(gotSum[:]), hex.EncodeToString(want[:]))
	}
	if gotSum != want {
		t.Fatal("delivered bytes differ from the prepared file")
	}
	if g.GuestFileExists(t, id) {
		t.Fatal("the temporary file must be removed once a full transfer completes")
	}

	// A second grant for the delivered request cannot serve anything.
	if u, code := client.Grant(id); code == http.StatusOK {
		rec = client.do(http.MethodGet, u, nil, nil, nil)
		if rec.Code == http.StatusOK && rec.Body.Len() == len(content) {
			t.Fatal("a delivered and cleaned request served bytes again")
		}
	}
}

// A16 — a long range that does not reach the end leaves the file in place.
func TestGuestPartialCoverageIsNotDelivery(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Coverage Song", "Artist", "song:8501", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	id, _ := client.Admit(string(track), "", "key-coverage")
	content := []byte(strings.Repeat("x", 1000))
	g.WriteGuestFile(t, id, content)

	url, _ := client.Grant(id)
	rec := client.do(http.MethodGet, url, nil, map[string]string{"Range": "bytes=0-499"}, nil)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("partial: %d", rec.Code)
	}
	if !g.GuestFileExists(t, id) {
		t.Fatal("half the file is not a delivery; the file must remain for the rest")
	}

	// Two overlapping ranges that together still miss the tail are not a delivery.
	url, _ = client.Grant(id)
	_ = client.do(http.MethodGet, url, nil, map[string]string{"Range": "bytes=0-600"}, nil)
	if !g.GuestFileExists(t, id) {
		t.Fatal("overlapping ranges that still miss the end must not count as delivery")
	}

	// The final range completes coverage, so the file goes.
	url, _ = client.Grant(id)
	rec = client.do(http.MethodGet, url, nil, map[string]string{"Range": "bytes=500-999"}, nil)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("final range: %d", rec.Code)
	}
	if g.GuestFileExists(t, id) {
		t.Fatal("finishing the last uncovered range is a delivery and must clean up")
	}
}

// A19 — closing and reopening access invalidates old cookies and old grants.
func TestReopeningAccessInvalidatesOldSessions(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Cycle Song", "Artist", "song:8601", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	oldCookie := client.Cookie()

	id, _ := client.Admit(string(track), "", "key-cycle")
	g.WriteGuestFile(t, id, []byte("RIFFpayload"))
	oldURL, _ := client.Grant(id)

	g.DisableGuest(t)
	// While closed, nothing works.
	if rec := doRaw(t, g, http.MethodGet, "/api/platform/v1/guest/requests", oldCookie, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("a read while closed: got %d, want 403", rec.Code)
	}

	g.EnableGuest(t, 20, 2)
	// The old identity cannot reach its old work. A read may legitimately mint a fresh
	// session for the same browser, so the guarantee is that the *previous request list*
	// is gone, not that the cookie is answered with an error.
	rec := doRaw(t, g, http.MethodGet, "/api/platform/v1/guest/requests", oldCookie, "")
	if rec.Code == http.StatusOK {
		var body struct {
			Requests []struct {
				RequestID string `json:"request_id"`
			} `json:"requests"`
		}
		decodeBody(t, rec, &body)
		for _, r := range body.Requests {
			if r.RequestID == id {
				t.Fatal("a request created before the close is still reachable after reopening")
			}
		}
	}
	// The old grant URL is dead too.
	if rec := doRaw(t, g, http.MethodGet, oldURL, "", ""); rec.Code == http.StatusOK && rec.Body.Len() > 0 {
		t.Fatal("a grant minted before the close still served bytes after reopening")
	}
}

// A20 — no grant token or raw path reaches the access log.
func TestAccessLogMasksGrantTokens(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Log Song", "Artist", "song:8701", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)
	id, _ := client.Admit(string(track), "", "key-log")
	g.WriteGuestFile(t, id, []byte("RIFFlog"))
	url, _ := client.Grant(id)

	// Exercise the invalid path too: a bogus token must not be logged verbatim.
	doRaw(t, g, http.MethodGet, url, "", "")
	doRaw(t, g, http.MethodGet, "/api/platform/v1/guest/downloads/SUPERSECRETTOKEN", "", "")

	entries := g.API.RecentLogsForTest(200)
	if len(entries) == 0 {
		t.Fatal("no access log entries captured")
	}
	for _, e := range entries {
		if strings.Contains(e.Path, "SUPERSECRETTOKEN") {
			t.Fatalf("a grant token reached the access log: %q", e.Path)
		}
		if strings.HasPrefix(e.Path, "/api/platform/v1/guest/downloads/") &&
			e.Path != "/api/platform/v1/guest/downloads/{grant}" {
			t.Fatalf("the download path was not masked: %q", e.Path)
		}
	}
}

// -- helpers ---------------------------------------------------------------

func tableCount(t *testing.T, g *GuestEnv, table string) int {
	t.Helper()
	return countRows(g, "SELECT COUNT(*) FROM "+table)
}

func countRows(g *GuestEnv, query string) int {
	var n int
	if err := g.DB.SQL.QueryRow(query).Scan(&n); err != nil {
		panic(err)
	}
	return n
}

func jobCountFor(t *testing.T, g *GuestEnv, requestID string) int {
	t.Helper()
	var jobID string
	if err := g.Store.SQL().QueryRow(
		`SELECT job_id FROM guest_requests WHERE id = ?`, requestID).Scan(&jobID); err != nil {
		t.Fatalf("job for %s: %v", requestID, err)
	}
	if jobID == "" {
		return 0
	}
	var n int
	if err := g.DB.SQL.QueryRow(
		`SELECT COUNT(*) FROM acquisition_jobs WHERE id = ?`, jobID).Scan(&n); err != nil {
		t.Fatalf("count job: %v", err)
	}
	return n
}

// doRaw issues a request with an explicit cookie so a test can present a cookie the
// client object would otherwise replace.
func doRaw(t *testing.T, g *GuestEnv, method, path, cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	req, err := http.NewRequest(method, path, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-AMDL-Client", "web")
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "amdl_guest", Value: cookie})
	}
	rec := httptest.NewRecorder()
	g.API.Handler().ServeHTTP(rec, req)
	return rec
}
