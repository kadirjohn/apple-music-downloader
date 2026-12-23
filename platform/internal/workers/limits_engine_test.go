package workers_test

import (
	"context"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/providers"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

func claimFor(t *testing.T, env *testenv.Env, user domain.UserID) *queue.Claim {
	t.Helper()
	c, err := env.Sched.ClaimNext(context.Background())
	if err != nil || c == nil {
		t.Fatalf("claim: %v", err)
	}
	return c
}

// A provider cooldown defers the operation with the remaining wait, and does not
// consume budget for work that never started.
func TestLimitEngineCooldownDefers(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Cooldown", "Artist", "song:cd", "")
	user := env.CreateUser("cd", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	eng := workers.NewLimitEngine(env.DB, env.Logger, "fixture")
	eng.Now = func() time.Time { return env.Start }

	// A provider failure writes a cooldown.
	claim := claimFor(t, env, domain.UserID(user.UserID))
	_ = claim
	eng.RecordFailure(context.Background(), &queue.Claim{}, &providers.ProviderError{
		Code: errorsx.RateLimited, HTTPStatus: 429, Retryable: true,
		RetryAfter: 45 * time.Second, Scope: errorsx.ScopeProvider,
	})

	ok, wait, reason, err := eng.Admit(context.Background(), &queue.Claim{}, "ast_x", "op_cd")
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("an active cooldown must defer the operation")
	}
	if reason != "provider_cooldown" {
		t.Fatalf("reason = %s, want provider_cooldown", reason)
	}
	if wait <= 0 || wait > 45*time.Second {
		t.Fatalf("wait = %s, want within the cooldown", wait)
	}
	used, _, _ := env.DB.BudgetUsage(context.Background(), "fixture", 24*time.Hour, env.Start, 100)
	if used != 0 {
		t.Fatalf("a deferred operation must not consume budget, used=%d", used)
	}
}

// Pausing the provider blocks admission until it is resumed.
func TestLimitEnginePauseAndResume(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	eng := workers.NewLimitEngine(env.DB, env.Logger, "fixture")
	eng.Now = func() time.Time { return env.Start }

	if err := eng.Pause(context.Background(), "operator_pause"); err != nil {
		t.Fatal(err)
	}
	ok, _, reason, err := eng.Admit(context.Background(), &queue.Claim{}, "ast", "op_p")
	if err != nil {
		t.Fatal(err)
	}
	if ok || reason != "provider_paused:operator_pause" {
		t.Fatalf("paused provider admitted: ok=%v reason=%s", ok, reason)
	}
	if err := eng.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	ok, _, reason, err = eng.Admit(context.Background(), &queue.Claim{}, "ast", "op_r")
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatalf("resumed provider must admit, reason=%s", reason)
	}
}

// The rolling budget stops admission once exhausted and reports when it frees up.
func TestLimitEngineBudgetExhausted(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	eng := workers.NewLimitEngine(env.DB, env.Logger, "fixture")
	eng.Now = func() time.Time { return env.Start }
	// Set the budget on the seeded default policy, which is what the engine falls back
	// to when the scope has no row of its own.
	if _, err := env.DB.SQL.Exec(`UPDATE limit_policies SET daily_budget = 2 WHERE id = 'lpl_default_provider'`); err != nil {
		t.Fatal(err)
	}

	for i, op := range []string{"op_1", "op_2"} {
		ok, _, reason, err := eng.Admit(context.Background(), &queue.Claim{}, "ast", op)
		if err != nil || !ok {
			t.Fatalf("admission %d failed: ok=%v reason=%s err=%v", i, ok, reason, err)
		}
		if err := eng.CommitOperation(context.Background(), op); err != nil {
			t.Fatal(err)
		}
	}
	ok, wait, reason, err := eng.Admit(context.Background(), &queue.Claim{}, "ast", "op_3")
	if err != nil {
		t.Fatal(err)
	}
	if ok || reason != "daily_budget" {
		t.Fatalf("exhausted budget admitted: ok=%v reason=%s", ok, reason)
	}
	if wait <= 0 {
		t.Fatalf("exhausted budget should report when it frees up, got %s", wait)
	}
}

// A reservation whose call never started is returned to the budget.
func TestLimitEngineReleaseReturnsUnit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	eng := workers.NewLimitEngine(env.DB, env.Logger, "fixture")
	eng.Now = func() time.Time { return env.Start }
	if _, err := env.DB.SQL.Exec(`UPDATE limit_policies SET daily_budget = 1 WHERE id = 'lpl_default_provider'`); err != nil {
		t.Fatal(err)
	}

	if ok, _, _, _ := eng.Admit(context.Background(), &queue.Claim{}, "ast", "op_x"); !ok {
		t.Fatal("first admission should succeed")
	}
	// Abandoned before the call: release it.
	eng.ReleaseOperation(context.Background(), "op_x")
	if ok, _, reason, _ := eng.Admit(context.Background(), &queue.Claim{}, "ast", "op_y"); !ok {
		t.Fatalf("a released unit must be reusable, reason=%s", reason)
	}
}

// A provider pause must be visible to the request owner as `waiting` with a reason,
// not a bare `queued` that explains nothing.
func TestProviderPauseSurfacesWaitingState(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Paused Provider", "Artist", "song:pp", "")
	user := env.CreateUser("pp", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	eng := workers.NewLimitEngine(env.DB, env.Logger, "fixture")
	eng.Now = func() time.Time { return env.Start }
	if err := eng.Pause(context.Background(), "operator_pause"); err != nil {
		t.Fatal(err)
	}
	env.Acq.Limits = eng
	env.RunAcquisitionOnce()

	var state string
	if err := env.DB.SQL.QueryRow(`SELECT state FROM requests LIMIT 1`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(domain.RequestWaiting) {
		t.Fatalf("request state = %s, want waiting", state)
	}
}
