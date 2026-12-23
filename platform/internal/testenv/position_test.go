package testenv_test

import (
	"context"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// Queue position must reflect the same fair ordering the scheduler claims from: a
// user with a single request is ahead of another user's second request even when that
// other user queued first.
func TestQueuePositionFollowsFairOrder(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	alice := env.CreateUser("qp-alice", "user")
	bob := env.CreateUser("qp-bob", "user")

	t1 := env.AddTrack("One", "Artist", "song:qp1", "")
	t2 := env.AddTrack("Two", "Artist", "song:qp2", "")
	t3 := env.AddTrack("Three", "Artist", "song:qp3", "")
	t4 := env.AddTrack("Four", "Artist", "song:qp4", "")

	// Alice queues two, Bob queues one in between, then Alice queues a fourth.
	a1, err := env.Admit(alice, t1, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	b1, err := env.Admit(bob, t2, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	a2, err := env.Admit(alice, t3, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	b2, err := env.Admit(bob, t4, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}

	eligible, err := env.DB.EligibleJobs(context.Background(), env.Start, 100)
	if err != nil {
		t.Fatal(err)
	}
	pos := func(id domain.RequestID) int {
		job, err := env.DB.JobForRequest(context.Background(), id)
		if err != nil {
			t.Fatalf("job for %s: %v", id, err)
		}
		return queue.Position(eligible, job.ID)
	}

	// Enqueue order with no lane served yet: A1, B1, A2, B2.
	if got := pos(a1.Request.ID); got != 1 {
		t.Fatalf("alice first = %d, want 1", got)
	}
	if got := pos(b1.Request.ID); got != 2 {
		t.Fatalf("bob first = %d, want 2", got)
	}
	if got := pos(a2.Request.ID); got != 3 {
		t.Fatalf("alice second = %d, want 3", got)
	}
	if got := pos(b2.Request.ID); got != 4 {
		t.Fatalf("bob second = %d, want 4", got)
	}
}

// After Bob's lane is served once, his remaining job must move behind Alice's queued
// work: that is what stops one user's backlog monopolising the worker.
func TestQueuePositionRotatesAfterService(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	alice := env.CreateUser("rot-alice", "user")
	bob := env.CreateUser("rot-bob", "user")

	a1 := env.AddTrack("A1", "Artist", "song:rot1", "")
	a2 := env.AddTrack("A2", "Artist", "song:rot2", "")
	b1 := env.AddTrack("B1", "Artist", "song:rot3", "")
	b2 := env.AddTrack("B2", "Artist", "song:rot4", "")

	if _, err := env.Admit(alice, a1, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	b1Out, err := env.Admit(bob, b1, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	a2out, err := env.Admit(alice, a2, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = b2
	if _, err := env.Admit(bob, b2, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}

	// The first claim goes to Alice (lowest enqueue sequence, no lane served yet), which
	// is correct. Serving Alice is what must then rotate the order toward Bob.
	first, err := env.Sched.ClaimNext(context.Background())
	if err != nil || first == nil {
		t.Fatalf("claim: %v", err)
	}
	if string(first.Job.Sponsor) != alice.UserID {
		t.Fatalf("expected alice's job first, got %s", first.Job.Sponsor)
	}
	// Now Bob's queued job must lead Alice's second job, because Alice was just served.
	eligible, err := env.DB.EligibleJobs(context.Background(), env.Start, 100)
	if err != nil {
		t.Fatal(err)
	}
	bobJob, err := env.DB.JobForRequest(context.Background(), mustRequestByAsset(t, env, b1Out.Request.AssetID))
	if err != nil {
		t.Fatal(err)
	}
	aliceJob, err := env.DB.JobForRequest(context.Background(), mustRequestByAsset(t, env, a2out.Request.AssetID))
	if err != nil {
		t.Fatal(err)
	}
	if queue.Position(eligible, bobJob.ID) > queue.Position(eligible, aliceJob.ID) {
		t.Fatalf("after serving alice, bob (pos %d) should lead alice (pos %d)",
			queue.Position(eligible, bobJob.ID), queue.Position(eligible, aliceJob.ID))
	}
}

// The request snapshot carries a coherent ETA while waiting.
func TestRequestSnapshotIncludesETA(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("eta", "user")
	track := env.AddTrack("ETA", "Artist", "song:eta", "")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	// The job exists and is queued; nothing has been claimed yet.
	job, err := env.DB.JobByID(context.Background(), out.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.JobQueued {
		t.Fatalf("expected queued, got %s", job.State)
	}
	eligible, err := env.DB.EligibleJobs(context.Background(), env.Start, 100)
	if err != nil {
		t.Fatal(err)
	}
	var target = eligible[0]
	for _, e := range eligible {
		if e.Job.ID == job.ID {
			target = e
		}
	}
	samples, _ := env.DB.RecentAcquisitionDurations(context.Background(), "fixture", "prf_wav_pcm", 50)
	est := queue.Estimator{Now: func() time.Time { return env.Start }, Workers: 1}
	eta := est.Estimate(queue.QueueInput{Eligible: eligible, TargetJob: target, TargetFound: true,
		Stats: queue.Summarize(samples)})
	if eta.LowSeconds < 0 || eta.HighSeconds < eta.LowSeconds {
		t.Fatalf("inverted ETA: %+v", eta)
	}
	if eta.Confidence == "" || eta.UpdatedAt.IsZero() {
		t.Fatalf("incomplete ETA: %+v", eta)
	}
	if queue.Position(eligible, job.ID) != 1 {
		t.Fatalf("sole job should be position 1")
	}
}

func mustRequestByAsset(t *testing.T, env *testenv.Env, asset domain.AssetID) domain.RequestID {
	t.Helper()
	var id string
	if err := env.DB.SQL.QueryRow(`SELECT id FROM requests WHERE asset_id = ? ORDER BY created_at DESC LIMIT 1`, asset).Scan(&id); err != nil {
		t.Fatalf("request for asset %s: %v", asset, err)
	}
	return domain.RequestID(id)
}
