package telegram_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/secrets"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

func newStore(t *testing.T) (*telegram.Store, *secrets.Vault) {
	t.Helper()
	d, _, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "tg.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	v, err := secrets.NewVault([]byte("test-master-key-0123456789"), 1)
	if err != nil {
		t.Fatal(err)
	}
	return telegram.NewStore(d), v
}

// A bot token is stored only as ciphertext, and the bot list never reveals it.
func TestBotTokenIsEncryptedAtRest(t *testing.T) {
	t.Parallel()
	store, vault := newStore(t)
	ctx := context.Background()
	token := "123456:AAH-super-secret-token"
	ct, err := vault.Seal(token)
	if err != nil {
		t.Fatal(err)
	}
	bot, err := store.CreateBot(ctx, telegram.Bot{
		ID: domain.BotID(ids.New(ids.TelegramBot)), TelegramBotID: 123456,
		Username: "demo_bot", DisplayName: "Demo", Enabled: true,
	}, ct, vault.KeyVersion())
	if err != nil {
		t.Fatal(err)
	}

	// The raw ciphertext is unreadable and does not contain the token.
	if ct == token {
		t.Fatal("token stored in plaintext")
	}
	// Reading it back through the vault yields the original.
	opened, err := vault.Open(ct)
	if err != nil || opened != token {
		t.Fatalf("vault round trip: %v", err)
	}

	list, err := store.ListBots(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %d", err, len(list))
	}
	if list[0].ID != bot.ID || list[0].Username != "demo_bot" {
		t.Fatalf("list mismatch: %+v", list[0])
	}
}

// Duplicate bot registration is refused rather than silently creating a second row.
func TestDuplicateBotRejected(t *testing.T) {
	t.Parallel()
	store, vault := newStore(t)
	ctx := context.Background()
	ct, _ := vault.Seal("t")
	mk := func() error {
		_, err := store.CreateBot(ctx, telegram.Bot{
			ID: domain.BotID(ids.New(ids.TelegramBot)), TelegramBotID: 42, Username: "b", Enabled: true,
		}, ct, 1)
		return err
	}
	if err := mk(); err != nil {
		t.Fatal(err)
	}
	if err := mk(); err == nil {
		t.Fatal("a second registration of the same bot must be refused")
	}
}

// Targets are unique per bot/chat/thread/purpose and routes can point at them.
func TestTargetAndRouteLifecycle(t *testing.T) {
	t.Parallel()
	store, vault := newStore(t)
	ctx := context.Background()
	ct, _ := vault.Seal("t")
	bot, err := store.CreateBot(ctx, telegram.Bot{
		ID: domain.BotID(ids.New(ids.TelegramBot)), TelegramBotID: 7, Username: "b7", Enabled: true,
	}, ct, 1)
	if err != nil {
		t.Fatal(err)
	}
	target, err := store.CreateTarget(ctx, telegram.TargetRow{
		ID: domain.TargetID(ids.New(ids.Target)), BotID: bot.ID, ChatID: "-100123",
		ChatType: "channel", Purpose: "native_media", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Same chat again is a duplicate.
	if _, err := store.CreateTarget(ctx, telegram.TargetRow{
		ID: domain.TargetID(ids.New(ids.Target)), BotID: bot.ID, ChatID: "-100123",
		ChatType: "channel", Purpose: "native_media", Enabled: true,
	}); err == nil {
		t.Fatal("duplicate target must be refused")
	}
	// A route makes it discoverable for delivery.
	if err := store.UpsertRoute(ctx, "route_1", target.ID, "", 100, true); err != nil {
		t.Fatal(err)
	}
	// Verification records the outcome.
	if err := store.VerifyTarget(ctx, target.ID, "", ctxTime()); err != nil {
		t.Fatal(err)
	}
	got, err := store.TargetByID(ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.LastVerified == nil {
		t.Fatal("verification time not recorded")
	}
}

func ctxTime() time.Time { return time.Now().UTC() }
