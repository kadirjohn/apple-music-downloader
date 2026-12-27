package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

func seedNative(t *testing.T) (*db.DB, *telegram.FakeServer) {
	t.Helper()
	d, _, err := db.Open(context.Background(), t.TempDir()+"/t.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	ctx := context.Background()
	mustExec := func(q string, args ...any) {
		if _, err := d.SQL.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO users (id, username, username_normalized, password_hash, role_id, status, created_at, updated_at) VALUES ('usr_1','u','u','x','rol_user','enabled',0,0)`)
	mustExec(`INSERT INTO tracks (id,title,artist,album,duration_ms,created_at,updated_at) VALUES ('trk_1','Night Road','Demo Artist','Test Sessions',184000,0,0)`)
	mustExec(`INSERT INTO source_mappings (id,track_id,source_id,source_kind,external_id,created_at) VALUES ('src_1','trk_1','fixture','fixture','x',0)`)
	mustExec(`INSERT INTO rights_policies (id,scope_key,version,status,allowed_web,allowed_telegram,created_at) VALUES ('rts_1','s',1,'approved',1,1,0)`)
	mustExec(`INSERT INTO assets (id,logical_key,track_id,profile_id,source_mapping_id,rights_policy_id,state,container,mime_type,bytes,created_at) VALUES ('ast_1','k','trk_1','prf_wav_pcm','src_1','rts_1','ready','wav','audio/wav',100,0)`)
	mustExec(`INSERT INTO requests (id,user_id,track_id,asset_id,rights_policy_id,destination_kind,delivery_policy_id,delivery_policy_version,delivery_preference,state,resolution_kind,created_at,updated_at) VALUES ('req_1','usr_1','trk_1','ast_1','rts_1','telegram','dlp','1','telegram_first','delivering','telegram_cache_hit',0,0)`)
	mustExec(`INSERT INTO telegram_bots (id,telegram_bot_user_id,username,display_name,token_ciphertext,key_version,status,enabled,created_at) VALUES ('tgb_1','111','bot_a','Bot A','ct',1,'active',1,0)`)
	mustExec(`INSERT INTO telegram_bots (id,telegram_bot_user_id,username,display_name,token_ciphertext,key_version,status,enabled,created_at) VALUES ('tgb_2','222','bot_b','Bot B','ct',1,'active',1,0)`)

	f := telegram.NewFakeServer()
	t.Cleanup(f.Close)
	f.AddBot("tokenA", 111, "bot_a")
	f.AddBot("tokenB", 222, "bot_b")
	return d, f
}

func TestCacheHitNoUpload(t *testing.T) {
	t.Parallel()
	d, f := seedNative(t)
	ctx := context.Background()
	ca := f.NewFakeClient("tokenA")
	// First publish: upload.
	rec, err := ca.SendDocument(ctx, telegram.Target{ChatID: "-100"}, telegram.DocumentInput{
		Filename: "a.wav", ContentType: "audio/wav", Reader: memFile{bytes.NewReader([]byte("bytes"))}, SizeBytes: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(`INSERT INTO telegram_locations (id,asset_id,bot_id,chat_id,message_id,media_kind,file_id,file_unique_id,health_state,last_verified_at,created_at)
		VALUES ('tgl_1','ast_1','tgb_1','-100',?, 'document', ?, 'u', 'healthy', ?, 0)`, rec.MessageID, rec.FileID, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	before := f.Uploads.Load()
	deliverer := &NativeDeliverer{DB: d, Client: func(b domain.BotID) (TelegramSender, error) { return ca, nil }}
	out, err := deliverer.Deliver(ctx, DeliverRequest{
		Asset: domain.Asset{ID: "ast_1"}, BotID: "tgb_1", Target: telegram.Target{ChatID: "-100"},
		Caption: "Night Road",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.UsedCacheHit || out.Kind != domain.DeliverySucceeded {
		t.Fatalf("expected cache hit, got %+v", out)
	}
	if f.Uploads.Load() != before {
		t.Fatalf("cache hit must not upload: %d -> %d", before, f.Uploads.Load())
	}
	if f.FileIDSends.Load() != 1 {
		t.Fatalf("expected one file_id send, got %d", f.FileIDSends.Load())
	}
}

func TestCrossBotFileIDRejectedAndMarked(t *testing.T) {
	t.Parallel()
	d, f := seedNative(t)
	ctx := context.Background()
	ca := f.NewFakeClient("tokenA")
	cb := f.NewFakeClient("tokenB")
	rec, err := ca.SendDocument(ctx, telegram.Target{ChatID: "-100"}, telegram.DocumentInput{
		Filename: "a.wav", Reader: memFile{bytes.NewReader([]byte("x"))}, SizeBytes: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Location belongs to bot A; bot B must not use it (query filters by bot, so we
	// simulate a misrouted reference by storing it under bot B).
	if _, err := d.SQL.Exec(`INSERT INTO telegram_locations (id,asset_id,bot_id,chat_id,message_id,media_kind,file_id,file_unique_id,health_state,last_verified_at,created_at)
		VALUES ('tgl_2','ast_1','tgb_2','-100',?, 'document', ?, 'u2','healthy', ?, 0)`, rec.MessageID, rec.FileID, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	deliverer := &NativeDeliverer{DB: d, Client: func(domain.BotID) (TelegramSender, error) { return cb, nil }}
	out, err := deliverer.Deliver(ctx, DeliverRequest{Asset: domain.Asset{ID: "ast_1"}, BotID: "tgb_2", Target: telegram.Target{ChatID: "-100"}})
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind == domain.DeliverySucceeded {
		t.Fatalf("wrong-bot send must not succeed: %+v", out)
	}
	// The unusable location must be marked so it is not retried forever.
	var health string
	_ = d.SQL.QueryRow(`SELECT health_state FROM telegram_locations WHERE id='tgl_2'`).Scan(&health)
	if health != string(domain.HealthMissing) {
		t.Fatalf("stale reference not marked missing: %s", health)
	}
}

func TestCaptionStaysWithinLimitAndKeepsIdentity(t *testing.T) {
	t.Parallel()
	tr := domain.Track{ID: "trk_demo_001", Title: strings.Repeat("Çok Uzun Başlık ", 40), Artist: "Demo Artist", Album: "Test Sessions", DurationMS: 184000}
	caption := BuildCaption(tr, domain.QualityProfile{DisplayName: "WAV"}, domain.Asset{Container: "wav"},
		[]string{"#night_road_demo", "#instrumental", "#2026", "#extra"})
	if len([]rune(caption)) > CaptionLimit {
		t.Fatalf("caption exceeds limit: %d", len([]rune(caption)))
	}
	if !strings.Contains(caption, "Track: trk_demo_001") {
		t.Fatal("identity line must survive trimming")
	}
	if strings.Contains(caption, "http") || strings.Contains(caption, "/api") {
		t.Fatal("caption must not contain URLs or paths")
	}
}

func memFileClose() {}

type memFile struct{ *bytes.Reader }

func (memFile) Close() error { return nil }

var _ = sql.ErrNoRows
var _ = memFileClose
