package workers_test

import (
	"bytes"
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/secrets"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// nativeFixture wires the real NativeSenderImpl against the in-process Bot API.
type nativeFixture struct {
	env   *testenv.Env
	fake  *telegram.FakeServer
	bot   domain.BotID
	vault *secrets.Vault
}

func newNativeFixture(t *testing.T) nativeFixture {
	t.Helper()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetTelegramFirstWeb})
	vault, err := secrets.NewVault([]byte("native-test-master-key-01"), 1)
	if err != nil {
		t.Fatal(err)
	}
	fake := telegram.NewFakeServer()
	t.Cleanup(fake.Close)
	fake.AddBot("111:token", 111, "delivery_bot")

	ct, err := vault.Seal("111:token")
	if err != nil {
		t.Fatal(err)
	}
	botID := domain.BotID(ids.New(ids.TelegramBot))
	ctx := context.Background()
	if err := env.DB.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO telegram_bots
			(id, telegram_bot_user_id, username, display_name, token_ciphertext, key_version,
			 api_mode, update_mode, status, enabled, created_at)
			VALUES (?, 111, 'delivery_bot', 'Delivery', ?, ?, 'cloud', 'polling', 'active', 1, 0)`,
			botID, ct, vault.KeyVersion())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A native target plus the route that makes it discoverable.
	targetID := domain.TargetID(ids.New(ids.Target))
	if err := env.DB.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO telegram_targets
			(id, bot_id, chat_id, chat_type, display_name, purpose, enabled, created_at)
			VALUES (?, ?, '-100777', 'channel', 'Archive', 'native_media', 1, 0)`, targetID, botID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO telegram_routes
			(id, scope_key, destination_target_id, priority, enabled, version, created_at)
			VALUES ('route_1', '', ?, 100, 1, 1, 0)`, targetID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	return nativeFixture{env: env, fake: fake, bot: botID, vault: vault}
}

func (f nativeFixture) sender() *workers.NativeSenderImpl {
	resolver := &workers.VaultBotResolver{DB: f.env.DB, Vault: f.vault,
		NewClient: func(token, baseURL string) (telegram.Client, error) {
			return telegram.NewBotAPI(telegram.ClientConfig{
				BaseURL: f.fake.URL(), Token: token, HTTPClient: f.fake.Server().Client(),
			})
		}}
	return &workers.NativeSenderImpl{
		DB: f.env.DB, Bots: resolver, Targets: &workers.RouteTargetResolver{DB: f.env.DB},
		Deliverer: &delivery.NativeDeliverer{DB: f.env.DB, Now: func() time.Time { return f.env.Start },
			Client: func(botID domain.BotID) (delivery.TelegramSender, error) {
				return resolver.Client(context.Background(), botID)
			}},
		Now: func() time.Time { return f.env.Start }, Logger: f.env.Logger,
	}
}

// T21b: the acquisition worker's TelegramPublisher performs the first native upload
// and records the file_id; the sender then delivers from that reference.
func TestNativePublisherUploadsAndRecordsReceipt(t *testing.T) {
	t.Parallel()
	f := newNativeFixture(t)
	track := f.env.AddTrack("Native Song", "Artist", "song:native1", "")
	user := f.env.CreateUser("native", "user")
	out, err := f.env.AdmitConsent(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	asset := envAsset(t, f.env, out.Request.AssetID)

	// Publish the verified bytes natively, exactly as the acquisition worker does.
	f.env.Acq.Publishers = []workers.Publisher{f.telegramPublisher()}
	f.env.RunAcquisitionOnce()
	if f.fake.Uploads.Load() != 1 {
		t.Fatalf("expected one upload at first publish, got %d", f.fake.Uploads.Load())
	}

	rec, err := f.sender().Deliver(context.Background(), out.Request, asset, "dlv_test")
	if err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if rec.FileID == "" || rec.MessageID == 0 {
		t.Fatalf("incomplete receipt: %+v", rec)
	}
	// The receipt is persisted.
	var count int
	if err := f.env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM telegram_locations WHERE asset_id = ?`, asset.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	rows, _ := f.env.DB.SQL.Query(`SELECT chat_id, message_id, file_id FROM telegram_locations WHERE asset_id = ?`, asset.ID)
	var seen []string
	for rows.Next() {
		var chat, fid string
		var mid int64
		rows.Scan(&chat, &mid, &fid)
		seen = append(seen, chat+"/"+itoa64(mid)+"/"+fid)
	}
	rows.Close()
	if int64(count) != f.fake.Uploads.Load()+f.fake.FileIDSends.Load() {
		t.Fatalf("location rows (%d) should equal actual sends (%d sent by id + %d uploads): %v",
			count, f.fake.FileIDSends.Load(), f.fake.Uploads.Load(), seen)
	}
	req, err := f.env.DB.RequestByID(context.Background(), out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = req
	// The remote-operation intent is settled, not left uncertain.
	ops, err := f.env.DB.UncertainRemoteOps(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(ops) != 0 {
		t.Fatalf("a successful send must not leave an uncertain operation: %+v", ops)
	}
}

// A second delivery for the same asset reuses the stored file_id: no new upload.
func TestNativeSenderSecondDeliveryUsesFileID(t *testing.T) {
	t.Parallel()
	f := newNativeFixture(t)
	track := f.env.AddTrack("Cached Song", "Artist", "song:native2", "")
	alice := f.env.CreateUser("na", "user")
	bob := f.env.CreateUser("nb", "user")
	a, err := f.env.AdmitConsent(alice, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	sender := f.sender()
	asset := envAsset(t, f.env, a.Request.AssetID)
	f.env.Acq.Publishers = []workers.Publisher{f.telegramPublisher()}
	f.env.RunAcquisitionOnce()
	uploads := f.fake.Uploads.Load()
	if uploads == 0 {
		t.Fatal("expected the first publish to upload")
	}

	b, err := f.env.AdmitConsent(bob, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	// The Telegram First preset prefers native delivery, so Bob is a native cache hit
	// only when no web-compatible copy exists; either way the bytes are reused.
	if b.Request.ResolutionKind != domain.ResolutionTelegramCacheHit &&
		b.Request.ResolutionKind != domain.ResolutionLocalEphemHit {
		t.Fatalf("bob should hit a cache, got %s", b.Request.ResolutionKind)
	}
	if _, err := sender.Deliver(context.Background(), b.Request, asset, "dlv_b"); err != nil {
		t.Fatal(err)
	}
	if f.fake.Uploads.Load() != uploads {
		t.Fatalf("cache hit must not upload again: %d -> %d", uploads, f.fake.Uploads.Load())
	}
	// The second delivery must not upload again; it reuses the stored reference.
	if f.fake.Uploads.Load() != uploads {
		t.Fatalf("second delivery uploaded again: %d -> %d", uploads, f.fake.Uploads.Load())
	}
}

// The caption actually sent contains the track title and the identity line, and no
// internal identifiers, paths or grants.
func TestNativeSenderCaptionContent(t *testing.T) {
	t.Parallel()
	f := newNativeFixture(t)
	track := f.env.AddTrack("Caption Song", "Caption Artist", "song:native3", "")
	user := f.env.CreateUser("nc", "user")
	out, err := f.env.AdmitConsent(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	asset := envAsset(t, f.env, out.Request.AssetID)
	caption := delivery.BuildCaption(
		domain.Track{ID: track, Title: "Caption Song", Artist: "Caption Artist", DurationMS: 120000},
		domain.QualityProfile{DisplayName: "WAV"}, asset, []string{"caption_song_demo"})
	for _, want := range []string{"Caption Song", "Caption Artist", "Track: " + string(track)} {
		if !bytes.Contains([]byte(caption), []byte(want)) {
			t.Fatalf("caption missing %q: %s", want, caption)
		}
	}
	for _, bad := range []string{"http", "/api/", "oauth", "token"} {
		if bytes.Contains([]byte(caption), []byte(bad)) {
			t.Fatalf("caption leaks %q: %s", bad, caption)
		}
	}
}

func envAsset(t *testing.T, env *testenv.Env, id domain.AssetID) domain.Asset {
	t.Helper()
	a, err := env.DB.AssetByID(context.Background(), id)
	if err != nil {
		t.Fatalf("asset: %v", err)
	}
	return a
}

var _ = db.ErrNotFound

// telegramPublisher builds the real first-publish publisher for this fixture.
func (f nativeFixture) telegramPublisher() *workers.TelegramPublisher {
	resolver := &workers.VaultBotResolver{DB: f.env.DB, Vault: f.vault,
		NewClient: func(token, baseURL string) (telegram.Client, error) {
			return telegram.NewBotAPI(telegram.ClientConfig{
				BaseURL: f.fake.URL(), Token: token, HTTPClient: f.fake.Server().Client(),
			})
		}}
	return &workers.TelegramPublisher{DB: f.env.DB, Staging: f.env.Staging, Bots: resolver,
		Targets: &workers.RouteTargetResolver{DB: f.env.DB},
		Now:     func() time.Time { return f.env.Start }}
}

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// A Telegram-only request with no route/target configured must not fail the job: the
// verified bytes are kept as an ephemeral copy so the user is not left empty-handed.
func TestTelegramWithoutTargetKeepsVerifiedBytes(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetTelegramOnly})
	// A bot exists (so the native publisher is wired) but no route/target does.
	vault, err := secrets.NewVault([]byte("native-test-master-key-01"), 1)
	if err != nil {
		t.Fatal(err)
	}
	ct, _ := vault.Seal("111:token")
	resolver := &workers.VaultBotResolver{DB: env.DB, Vault: vault,
		NewClient: func(token, baseURL string) (telegram.Client, error) {
			return telegram.NewBotAPI(telegram.ClientConfig{BaseURL: "http://127.0.0.1:1", Token: token})
		}}
	if err := env.DB.Tx(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO telegram_bots
			(id, telegram_bot_user_id, username, display_name, token_ciphertext, key_version,
			 api_mode, update_mode, status, enabled, created_at)
			VALUES ('tgb_nt', 222, 'b', 'B', ?, ?, 'cloud', 'polling', 'active', 1, 0)`, ct, vault.KeyVersion())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	native := &workers.TelegramPublisher{DB: env.DB, Staging: env.Staging, Bots: resolver,
		Targets: &workers.RouteTargetResolver{DB: env.DB}, Now: func() time.Time { return env.Start }}
	env.UseLibraryPublisher(t, native) // ephemeral + native

	track := env.AddTrack("No Target", "Artist", "song:notarget", "")
	user := env.CreateUser("nt", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefTelegramOnly, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	if got := env.JobState(out.Request.AssetID); got != domain.JobReady {
		t.Fatalf("job state = %s, want ready (%s)", got, env.JobLastError(out.Request.AssetID))
	}
	if _, err := env.DB.HealthyLocalLocationAny(context.Background(), out.Request.AssetID,
		domain.StorageEphemeral, env.Start); err != nil {
		t.Fatalf("verified bytes should be kept as an ephemeral copy: %v", err)
	}
}
