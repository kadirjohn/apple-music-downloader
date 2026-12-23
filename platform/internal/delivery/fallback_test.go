package delivery

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

// T25: a caption with long Unicode text stays within the limit, keeps the identity
// line, and never emits a URL or a path.
func TestT25_CaptionUnicodeAndLength(t *testing.T) {
	t.Parallel()
	tr := domain.Track{
		ID:         "trk_demo_001",
		Title:      strings.Repeat("Gece Yolu Şarkısı 🎵 İstanbul ", 30),
		Artist:     "Demo Sanatçı · Ñoño",
		Album:      strings.Repeat("Uzun Albüm Adı ", 20),
		DurationMS: 184000,
	}
	tags := []string{"#gece_yolu", "#instrumental", "#2026", "#uzun_etiket_bir", "#uzun_etiket_iki"}
	got := BuildCaption(tr, domain.QualityProfile{DisplayName: "WAV"}, domain.Asset{Container: "wav"}, tags)

	if n := len([]rune(got)); n > CaptionLimit {
		t.Fatalf("caption is %d runes, limit is %d", n, CaptionLimit)
	}
	if !strings.Contains(got, "Track: trk_demo_001") {
		t.Fatal("identity line must always survive trimming")
	}
	for _, bad := range []string{"http://", "https://", "/api/", "/run/", "token"} {
		if strings.Contains(got, bad) {
			t.Fatalf("caption leaks %q: %s", bad, got)
		}
	}
}

// T30: a Telegram-only asset whose file is gone and which has no authorized origin is
// reported as unavailable, not silently retried forever.
func TestT30_LostAssetWithoutOriginIsUnavailable(t *testing.T) {
	t.Parallel()
	d, _, err := db.Open(context.Background(), t.TempDir()+"/fb.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	seedFallbackFixture(t, d)

	req := mustRequest(t, d)
	// Mark the asset as having no recoverable source.
	if _, err := d.SQL.Exec(`UPDATE assets SET recoverability = 'location_only' WHERE id = ?`, req.AssetID); err != nil {
		t.Fatal(err)
	}
	// No local location and no native location exist for the asset.
	svc := &FallbackService{DB: d, Now: func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) },
		// The acquisition layer reports that it cannot re-prepare the bytes.
		PrepareWeb: func(context.Context, domain.Request) (bool, error) { return false, nil }}
	out, err := svc.Apply(context.Background(), Fallback{Request: req, Reason: FallbackFileUnavailable, ConsentAllowed: true})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Unavailable {
		t.Fatalf("expected an unavailable outcome, got %+v", out)
	}
	if out.Ready || out.NeedsAcquisition {
		t.Fatalf("nothing should be ready or queued: %+v", out)
	}
}

// T27: a request without recorded consent never falls back, even when asked.
func TestT27_NoConsentNoFallback(t *testing.T) {
	t.Parallel()
	d, _, err := db.Open(context.Background(), t.TempDir()+"/fb2.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	seedFallbackFixture(t, d)
	req := mustRequest(t, d)
	req.FallbackAllowed = false

	svc := &FallbackService{DB: d, Now: time.Now}
	out, err := svc.Apply(context.Background(), Fallback{Request: req, Reason: FallbackRateLimited, ConsentAllowed: false})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Unavailable || out.Ready {
		t.Fatalf("fallback without consent must be refused: %+v", out)
	}
}

// T26: an unusable native reference is demoted so delivery looks elsewhere.
func TestT26_BadNativeRefMarkedAndSkipped(t *testing.T) {
	t.Parallel()
	d, _, err := db.Open(context.Background(), t.TempDir()+"/fb3.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	seedFallbackFixture(t, d)
	if _, err := d.SQL.Exec(`INSERT INTO telegram_bots
		(id, telegram_bot_user_id, username, display_name, token_ciphertext, key_version, status, enabled, created_at)
		VALUES ('tgb_1','1','b','B','ct',1,'active',1,0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SQL.Exec(`INSERT INTO telegram_locations
		(id, asset_id, bot_id, chat_id, message_id, media_kind, file_id, file_unique_id,
		 health_state, failures, created_at)
		VALUES ('tgl_bad','ast_1','tgb_1','-100',1,'document','fid','u','healthy',0,0)`); err != nil {
		t.Fatal(err)
	}
	// Only healthy references are eligible for a cache hit.
	if _, err := d.HealthyTelegramLocationForBot(context.Background(), "ast_1", "tgb_1"); err != nil {
		t.Fatal("fixture reference should start healthy")
	}
	if err := d.SetTelegramLocationHealth(context.Background(), "tgl_bad", domain.HealthMissing); err != nil {
		t.Fatal(err)
	}
	if _, err := d.HealthyTelegramLocationForBot(context.Background(), "ast_1", "tgb_1"); err == nil {
		t.Fatal("a missing reference must not be used for delivery")
	}
}

// -- helpers -----------------------------------------------------------------

func seedFallbackFixture(t *testing.T, d *db.DB) {
	t.Helper()
	stmts := []string{
		`INSERT INTO users (id, username, username_normalized, password_hash, role_id, status, created_at, updated_at)
		 VALUES ('usr_fb','fb','fb','x','rol_user','enabled',0,0)`,
		`INSERT INTO tracks (id,title,artist,created_at,updated_at) VALUES ('trk_1','T','A',0,0)`,
		`INSERT INTO source_mappings (id,track_id,source_id,source_kind,external_id,created_at)
		 VALUES ('src_1','trk_1','fixture','fixture','x',0)`,
		`INSERT INTO rights_policies (id,scope_key,version,status,allowed_web,allowed_telegram,created_at)
		 VALUES ('rts_1','s',1,'approved',1,1,0)`,
		`INSERT INTO assets (id,logical_key,track_id,profile_id,source_mapping_id,rights_policy_id,state,created_at)
		 VALUES ('ast_1','k','trk_1','prf_wav_pcm','src_1','rts_1','pending',0)`,
		`INSERT INTO requests (id,user_id,track_id,asset_id,rights_policy_id,destination_kind,
		 delivery_policy_id,delivery_policy_version,delivery_preference,state,resolution_kind,
		 fallback_allowed,created_at,updated_at)
		 VALUES ('req_1','usr_fb','trk_1','ast_1','rts_1','telegram','dlp','1','telegram_first',
		 'delivering','telegram_cache_hit',1,0,0)`,
	}
	for _, q := range stmts {
		if _, err := d.SQL.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func mustRequest(t *testing.T, d *db.DB) domain.Request {
	t.Helper()
	req, err := d.RequestByID(context.Background(), "req_1")
	if err != nil {
		t.Fatal(err)
	}
	return req
}

var _ = telegram.ErrBotMismatch
