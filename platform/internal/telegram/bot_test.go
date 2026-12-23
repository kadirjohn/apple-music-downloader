package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
)

// stubLister records what the bot asked for so assertions can check scoping.
type stubLister struct {
	mu       sync.Mutex
	seenUser string
	rows     []RequestSummary
	cancels  []string
}

func (s *stubLister) ListOwnRequests(_ context.Context, userID string, _ []domain.RequestState, _ int) ([]RequestSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seenUser = userID
	return s.rows, nil
}

func (s *stubLister) CancelOwn(_ context.Context, userID, requestID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancels = append(s.cancels, userID+"/"+requestID)
	return nil
}

func testHasher(v string) string {
	sum := sha256.Sum256([]byte("key:" + v))
	return hex.EncodeToString(sum[:])
}

func testSealer(v string) (string, int, error) { return "sealed:" + v, 1, nil }

func newBotEnv(t *testing.T) (*Handler, *FakeServer, *Store, Client, domain.BotID, domain.UserID) {
	t.Helper()
	ctx := context.Background()
	d, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "bot.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	store := NewStore(d)

	f := NewFakeServer()
	t.Cleanup(f.Close)
	f.AddBot("tok", 900, "testbot")

	botID := domain.BotID(ids.New(ids.TelegramBot))
	if _, err := store.CreateBot(ctx, Bot{ID: botID, TelegramBotID: 900, Username: "testbot",
		Status: "active", Enabled: true}, "enc", 1); err != nil {
		t.Fatalf("create bot: %v", err)
	}

	// A real user row: telegram_links has a foreign key to users.
	userID := domain.UserID(ids.New(ids.User))
	roleID, err := d.RoleIDByName(ctx, "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CreateUserForTest(ctx, domain.User{
		ID: userID, Username: "tguser", UsernameNormalized: "tguser",
		PasswordHash: "x", RoleID: roleID, Status: "enabled",
	}); err != nil {
		t.Fatalf("user: %v", err)
	}

	h := &Handler{Store: store, Hasher: testHasher, Sealer: testSealer, BotUsername: "testbot",
		Now: func() time.Time { return time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC) }}
	return h, f, store, f.NewFakeClient("tok"), botID, userID
}

func privateMsg(chatID, userID int64, text string) *Message {
	return &Message{MessageID: 1, Text: text,
		Chat: ChatInfo{ID: chatID, Type: "private"},
		From: &User{ID: userID, FirstName: "Ada"}}
}

// TestLinkFlowBindsIdentity proves the web→Telegram link flow: a token minted by a web
// session is redeemed once by the bot, and a replay is refused.
func TestLinkFlowBindsIdentity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, f, store, c, botID, userID := newBotEnv(t)

	lt, err := store.CreateLinkToken(ctx, userID, botID, "testbot", h.Now())
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if !strings.HasPrefix(lt.DeepLink, "https://t.me/testbot?start=link_") {
		t.Fatalf("deep link: %s", lt.DeepLink)
	}

	// The user follows the deep link: Telegram sends /start link_<token>.
	u := Update{Message: privateMsg(555, 42, "/start link_"+lt.Token)}
	res := h.Handle(ctx, botID, c, u)
	if res.State != "processed" || !strings.Contains(res.Reply, "bağlandı") {
		t.Fatalf("link result: %+v", res)
	}
	if _, err := store.LinkForIdentity(ctx, botID, 42, testHasher); err != nil {
		t.Fatalf("identity not linked: %v", err)
	}

	// Replaying the exact same update must not re-link or duplicate anything.
	again := h.Handle(ctx, botID, c, u)
	if again.State != "processed" {
		t.Fatalf("replay state: %+v", again)
	}

	// A *different* update reusing the same token is refused: the token was consumed.
	h.Now = func() time.Time { return time.Date(2026, 2, 1, 12, 1, 0, 0, time.UTC) }
	res2 := h.Handle(ctx, botID, c, Update{
		UpdateID: 999, Message: privateMsg(556, 43, "/start link_"+lt.Token)})
	if !strings.Contains(res2.Reply, "geçersiz") {
		t.Fatalf("consumed token must be refused, got %q", res2.Reply)
	}
	_ = f
}

// TestLinkTokenExpires proves the TTL is enforced.
func TestLinkTokenExpires(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, store, c, botID, userID := newBotEnv(t)
	lt, err := store.CreateLinkToken(ctx, userID, botID, "testbot", h.Now())
	if err != nil {
		t.Fatal(err)
	}
	later := h.Now().Add(LinkTokenTTL + time.Minute)
	h.Now = func() time.Time { return later }
	res := h.Handle(ctx, botID, c, Update{Message: privateMsg(555, 42, "/link "+lt.Token)})
	if !strings.Contains(res.Reply, "geçersiz") {
		t.Fatalf("expired token: %q", res.Reply)
	}
}

// TestUnlinkedUserCannotSeeHistory proves a chat that never linked gets a prompt, not
// somebody else's data — and that the lister is never even consulted.
func TestUnlinkedUserCannotSeeHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, _, c, botID, _ := newBotEnv(t)
	lister := &stubLister{rows: []RequestSummary{{RequestID: "req_secret", Title: "Private", State: "ready"}}}
	h.Lister = lister

	res := h.Handle(ctx, botID, c, Update{Message: privateMsg(555, 77, "/queue")})
	if strings.Contains(res.Reply, "Private") || strings.Contains(res.Reply, "req_secret") {
		t.Fatalf("leaked data to an unlinked chat: %q", res.Reply)
	}
	if lister.seenUser != "" {
		t.Fatalf("lister must not be called for an unlinked user, got %q", lister.seenUser)
	}
}

// TestLinkedUserSeesOwnRequests proves the bot scopes lookups to the linked user.
func TestLinkedUserSeesOwnRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, store, c, botID, userID := newBotEnv(t)
	if _, err := store.LinkIdentity(ctx, userID, botID, 42, "555", testHasher, testSealer, h.Now()); err != nil {
		t.Fatalf("link: %v", err)
	}
	lister := &stubLister{rows: []RequestSummary{{RequestID: "req_1", Title: "Song", State: "ready"}}}
	h.Lister = lister

	res := h.Handle(ctx, botID, c, Update{Message: privateMsg(555, 42, "/myrequests")})
	if lister.seenUser != string(userID) {
		t.Fatalf("lister saw %q, want %q", lister.seenUser, userID)
	}
	if !strings.Contains(res.Reply, "Song") {
		t.Fatalf("reply: %q", res.Reply)
	}
}

// TestGroupCommandsAreIgnored proves personal history is never answered into a group.
func TestGroupCommandsAreIgnored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, f, store, c, botID, userID := newBotEnv(t)
	if _, err := store.LinkIdentity(ctx, userID, botID, 42, "555", testHasher, testSealer, h.Now()); err != nil {
		t.Fatal(err)
	}
	lister := &stubLister{rows: []RequestSummary{{RequestID: "req_1", Title: "Song", State: "ready"}}}
	h.Lister = lister
	before := f.Messages.Load()

	msg := &Message{MessageID: 1, Text: "/queue",
		Chat: ChatInfo{ID: -1001, Type: "supergroup"}, From: &User{ID: 42}}
	res := h.Handle(ctx, botID, c, Update{Message: msg})
	if res.State != "ignored" {
		t.Fatalf("group command must be ignored, got %+v", res)
	}
	if lister.seenUser != "" {
		t.Fatal("group command must not read personal history")
	}
	if f.Messages.Load() != before {
		t.Fatal("group command must not reply")
	}
}

// TestReplayedUpdateIsIdempotent proves the update ledger de-duplicates by id, which is
// what makes at-least-once polling safe.
func TestReplayedUpdateIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, f, _, c, botID, _ := newBotEnv(t)
	u := Update{UpdateID: 4242, Message: privateMsg(555, 42, "/help")}

	h.Handle(ctx, botID, c, u)
	after1 := f.Messages.Load()
	h.Handle(ctx, botID, c, u)
	after2 := f.Messages.Load()
	if after1 != after2 {
		t.Fatalf("replayed update sent a second message (%d -> %d)", after1, after2)
	}
}

// TestSearchRendersResults checks the catalog bridge and the "no rights" marker.
func TestSearchRendersResults(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, _, c, botID, _ := newBotEnv(t)
	h.Catalog = stubCatalog{rows: []TrackResult{
		{TrackID: "t1", Title: "Song One", Artist: "A", HasRights: true},
		{TrackID: "t2", Title: "Song Two", Artist: "B", HasRights: false},
	}}
	res := h.Handle(ctx, botID, c, Update{Message: privateMsg(555, 42, "/search song")})
	if !strings.Contains(res.Reply, "Song One") || !strings.Contains(res.Reply, "hak yok") {
		t.Fatalf("reply: %q", res.Reply)
	}
}

type stubCatalog struct{ rows []TrackResult }

func (s stubCatalog) SearchTracks(context.Context, string, int) ([]TrackResult, error) {
	return s.rows, nil
}

// SeenUser reports which user the lister was last asked about.
func (s *stubLister) SeenUser() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seenUser
}
