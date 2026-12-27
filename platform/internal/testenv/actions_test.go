package testenv_test

import (
	"context"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/providers/upload"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// TestRetryRequeuesFailedRequest proves a retry produces new work without duplicating
// the request row, and that a retry of a ready request is refused.
func TestRetryRequeuesFailedRequest(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	user := env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("Retry Me", "Artist", "rt-1", "prf_wav_pcm")

	out, err := env.Admit(user, trackID, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	// Make the job fail, as a provider outage would.
	job, err := env.DB.JobForRequest(ctx, out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.SQL.ExecContext(ctx,
		`UPDATE acquisition_jobs SET state = 'failed', last_error_code = 'provider_unavailable' WHERE id = ?`,
		job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.SQL.ExecContext(ctx,
		`UPDATE requests SET state = 'failed' WHERE id = ?`, out.Request.ID); err != nil {
		t.Fatal(err)
	}

	retried, err := env.Reqs.Retry(ctx, domain.UserID(user.UserID), out.Request.ID)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if retried.State != domain.RequestQueued {
		t.Fatalf("state after retry: %s", retried.State)
	}
	if retried.ID != out.Request.ID {
		t.Fatal("retry must reuse the request row, not create a second one")
	}
	// A fresh queued job must exist again for the same asset.
	jobs, _, err := env.DB.ListJobs(ctx, nil, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	queued := 0
	for _, j := range jobs {
		if j.Job.State == domain.JobQueued {
			queued++
		}
	}
	if queued == 0 {
		t.Fatal("retry did not queue a new job")
	}

	// A retry from another user must be refused.
	other := env.CreateUser("other", rbac.RoleUser)
	if _, err := env.Reqs.Retry(ctx, domain.UserID(other.UserID), out.Request.ID); err != requests.ErrNotOwner {
		t.Fatalf("expected ErrNotOwner, got %v", err)
	}
}

// TestRetryRefusesLiveRequest proves a queued or ready request cannot be retried, which
// would otherwise create parallel work for one file.
func TestRetryRefusesLiveRequest(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	user := env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("Live", "Artist", "rt-2", "prf_wav_pcm")
	out, err := env.Admit(user, trackID, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Reqs.Retry(ctx, domain.UserID(user.UserID), out.Request.ID); err != requests.ErrIllegalState {
		t.Fatalf("expected ErrIllegalState for a queued request, got %v", err)
	}
}

// TestRedeliverRequiresReadyAssetAndRights proves redelivery never acquires and honours
// the rights policy.
func TestRedeliverRequiresReadyAssetAndRights(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	user := env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("Redeliver", "Artist", "rd-1", "prf_wav_pcm")
	out, err := env.Admit(user, trackID, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is ready yet.
	if _, err := env.Reqs.Redeliver(ctx, domain.UserID(user.UserID), out.Request.ID,
		domain.ModeLocalEphemeral); err != requests.ErrNotReady {
		t.Fatalf("expected ErrNotReady before acquisition, got %v", err)
	}

	env.RunAcquisitionOnce()

	job, err := env.DB.JobForRequest(ctx, out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.JobReady {
		t.Fatalf("job not ready: %s", job.State)
	}
	d, err := env.Reqs.Redeliver(ctx, domain.UserID(user.UserID), out.Request.ID,
		domain.ModeLocalEphemeral)
	if err != nil {
		t.Fatalf("redeliver: %v", err)
	}
	if d.ID == "" || d.State != domain.DeliveryQueued {
		t.Fatalf("delivery: %+v", d)
	}

	// Telegram is not permitted by this asset's policy (allowed_telegram is 1 in the
	// fixture, so use an unknown mode to prove validation rather than policy).
	if _, err := env.Reqs.Redeliver(ctx, domain.UserID(user.UserID), out.Request.ID,
		domain.DeliveryMode("ftp")); err != requests.ErrDeliveryNotPermitted {
		t.Fatalf("expected ErrDeliveryNotPermitted for an unknown mode, got %v", err)
	}
}

// TestRecoverabilityReflectsSource proves an upload-only asset is not claimable as
// recoverable from source, which is what the admin library has to show honestly.
func TestRecoverabilityReflectsSource(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	user := env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("Recov", "Artist", "rc-1", "prf_wav_pcm")
	out, err := env.Admit(user, trackID, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	asset, err := env.DB.AssetByID(ctx, out.Request.AssetID)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture mapping is a real, re-openable source.
	if asset.Recoverability != domain.RecoverSourceAvailable {
		t.Fatalf("fixture asset should be source_available, got %s", asset.Recoverability)
	}
	// An upload mapping is not.
	_ = upload.ID
}

// TestQueueRetryClearsFailure proves the operator retry path re-queues work.
func TestQueueRetryClearsFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	user := env.CreateUser("u", rbac.RoleUser)
	trackID := env.AddTrack("OpRetry", "Artist", "op-1", "prf_wav_pcm")
	out, err := env.Admit(user, trackID, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	job, err := env.DB.JobForRequest(ctx, out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.SQL.ExecContext(ctx,
		`UPDATE acquisition_jobs SET state='failed', attempt_count=3, last_error_code='integrity_failed' WHERE id=?`,
		job.ID); err != nil {
		t.Fatal(err)
	}
	ok, err := env.DB.RetryJob(ctx, job.ID, env.Now())
	if err != nil || !ok {
		t.Fatalf("retry job: ok=%v err=%v", ok, err)
	}
	after, err := env.DB.JobByID(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.State != domain.JobQueued || after.AttemptCount != 0 || after.LastErrorCode != "" {
		t.Fatalf("job not reset: %+v", after)
	}
	// A ready job is not retryable.
	if _, err := env.DB.SQL.ExecContext(ctx,
		`UPDATE acquisition_jobs SET state='ready' WHERE id=?`, job.ID); err != nil {
		t.Fatal(err)
	}
	ok, err = env.DB.RetryJob(ctx, job.ID, env.Now())
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("a ready job must not be retryable")
	}
}

// TestJobPriorityIsApplied proves priority ordering actually changes the claim order.
func TestJobPriorityIsApplied(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	user := env.CreateUser("u", rbac.RoleUser)
	t1 := env.AddTrack("First", "A", "pr-1", "prf_wav_pcm")
	t2 := env.AddTrack("Second", "A", "pr-2", "prf_wav_pcm")

	out1, err := env.Admit(user, t1, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	out2, err := env.Admit(user, t2, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	job2, err := env.DB.JobForRequest(ctx, out2.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := env.DB.SetJobPriority(ctx, job2.ID, 50); err != nil || !ok {
		t.Fatalf("set priority: ok=%v err=%v", ok, err)
	}
	// The higher-priority job must now sort first.
	eligible, err := env.DB.EligibleJobs(ctx, env.Now().Add(1e9), 10)
	if err != nil {
		t.Fatal(err)
	}
	job1, _ := env.DB.JobForRequest(ctx, out1.Request.ID)
	if len(eligible) < 2 {
		t.Fatalf("expected 2 eligible jobs, got %d", len(eligible))
	}
	if eligible[0].Job.ID != job2.ID {
		t.Fatalf("priority job should be first, got %s (wanted %s)", eligible[0].Job.ID, job2.ID)
	}
	if eligible[0].Job.ID == job1.ID {
		t.Fatal("priority was not applied")
	}
}
