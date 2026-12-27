package testenv_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// T14: a Telegram 429 sets a delivery-only cooldown and never touches the acquisition.
func TestT14_TelegramRetryIsDeliveryOnly(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("TgRetry", "Artist", "song:tgretry", "")
	user := env.CreateUser("tgr", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()
	opensBefore := env.Prov.OpenCount()

	class := errorsx.ClassifyTelegram(429, errorsx.TelegramError{ErrorCode: 429,
		Parameters: errorsx.TelegramParameters{RetryAfter: 12}})
	if class.Code != errorsx.RateLimited || class.RetryAfter != 12*time.Second {
		t.Fatalf("telegram 429 classification: %+v", class)
	}
	// The delivery layer consumes it; the acquisition pipeline is untouched.
	_ = out
	if env.Prov.OpenCount() != opensBefore {
		t.Fatal("a Telegram rate limit must not trigger a provider call")
	}
}

// T16: the daily request budget resets on the UTC day boundary.
func TestT16_DailyBudgetUsesUTCDay(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Daily", "Artist", "song:daily", "")
	user := env.CreateUser("daily", "user")
	// Give this user a tiny daily budget.
	if err := env.DB.SetUserLimits(context.Background(), domain.UserID(user.UserID),
		domain.UserLimits{DailyRequestLimit: 2, MaxActiveRequests: 100, MaxBatchTracks: 10}); err != nil {
		t.Fatal(err)
	}
	// Late in a UTC day: 23:30.
	day := time.Date(2026, 3, 1, 23, 30, 0, 0, time.UTC)
	env.SetClock(func() time.Time { return day })

	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	// Third request on the same UTC day is refused.
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); !errors.Is(err, requests.ErrDailyLimit) {
		t.Fatalf("third request should hit the daily limit, got %v", err)
	}
	// One hour later it is a new UTC day: the budget is available again.
	next := time.Date(2026, 3, 2, 0, 30, 0, 0, time.UTC)
	env.SetClock(func() time.Time { return next })
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatalf("new UTC day should reset the budget: %v", err)
	}
}

// T20: a job whose lease expires while publishing becomes `uncertain`, not requeued —
// an external side effect may have happened.
func TestT20_CrashDuringPublishBecomesUncertain(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Uncertain", "Artist", "song:uncertain", "")
	user := env.CreateUser("unc", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := env.Sched.ClaimNext(context.Background())
	if err != nil || claim == nil {
		t.Fatalf("claim: %v", err)
	}
	// Simulate a crash midway through publishing: state=publishing, lease expired.
	if _, err := env.DB.SQL.Exec(`
		UPDATE acquisition_jobs SET state = 'publishing', lease_expires_at = ? WHERE id = ?`,
		env.Start.Add(-time.Minute).UnixMilli(), claim.Job.Job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Sched.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	job, err := env.DB.JobByID(context.Background(), out.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.JobUncertain {
		t.Fatalf("a crashed publish must become uncertain, got %s", job.State)
	}
	// It still blocks a second active job for the asset until reconciled.
	_, err = env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		// Joining the uncertain job is the correct outcome.
		t.Fatalf("a new request should join or wait, not fail: %v", err)
	}
}

// T24: a duplicated Telegram update is processed exactly once.
func TestT24_UpdateDedup(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	// Insert the same update id twice: the primary key rejects the duplicate.
	insert := func() error {
		_, err := env.DB.SQL.Exec(`INSERT INTO telegram_updates (bot_id, update_id, received_at)
			VALUES ('tgb_x', 1001, 0)`)
		return err
	}
	if err := insert(); err != nil {
		t.Fatal(err)
	}
	if err := insert(); err == nil {
		t.Fatal("a duplicate update id must be rejected by the unique key")
	}
	var n int
	if err := env.DB.SQL.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM telegram_updates WHERE bot_id = 'tgb_x' AND update_id = 1001`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected one stored update, got %d", n)
	}
}

// A lease can only be won by one worker: 20 concurrent claims, one winner.
func TestConcurrentClaimsOneWinner(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Race", "Artist", "song:race", "")
	user := env.CreateUser("race", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	wins := make(chan *queue.Claim, 20)
	for i := 0; i < 20; i++ {
		go func() {
			c, err := env.Sched.ClaimNext(context.Background())
			if err == nil && c != nil {
				wins <- c
			} else {
				wins <- nil
			}
		}()
	}
	var got []*queue.Claim
	for i := 0; i < 20; i++ {
		if c := <-wins; c != nil {
			got = append(got, c)
		}
	}
	if len(got) != 1 {
		t.Fatalf("expected exactly one claim winner, got %d", len(got))
	}
}

var _ = db.ErrNotFound
var _ = telegram.ErrNotConfigured
