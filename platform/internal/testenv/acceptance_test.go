package testenv_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/providers"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// T04: two tracks that share a title but have distinct source ids are separate
// tracks and separate assets — identity comes from the source mapping, never the name.
func TestT04_SameTitleDistinctSourceIDs(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("t04", "user")

	a := env.AddTrack("Night Road", "Demo Artist", "song:9001", "")
	b := env.AddTrack("Night Road", "Demo Artist", "song:9002", "")
	if a == b {
		t.Fatal("distinct source ids must produce distinct track ids")
	}
	ra, err := env.Admit(user, a, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := env.Admit(user, b, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if ra.Request.AssetID == rb.Request.AssetID {
		t.Fatal("distinct tracks must not share an asset")
	}
	if got := env.CountJobs(); got != 2 {
		t.Fatalf("expected two acquisition jobs, got %d", got)
	}
}

// T05: differing slug and tracking query on an Apple URL resolve to the same mapping,
// and the album path id never overrides the `i` track id.
func TestT05_CanonicalURLMapping(t *testing.T) {
	t.Parallel()
	linkA, err := catalog.ParseAppleURL("https://music.apple.com/us/album/example-title/123456789?i=987654321")
	if err != nil {
		t.Fatal(err)
	}
	linkB, err := catalog.ParseAppleURL("https://music.apple.com/us/album/other-slug-name/123456789?i=987654321&utm_source=x")
	if err != nil {
		t.Fatal(err)
	}
	if linkA.TrackID != "987654321" || linkB.TrackID != "987654321" {
		t.Fatalf("track id must come from `i`: %s / %s", linkA.TrackID, linkB.TrackID)
	}
	if catalog.FormatAppleExternalID(linkA) != catalog.FormatAppleExternalID(linkB) {
		t.Fatal("slug/tracking variants must map to one external id")
	}
	// The album id stays available separately and is not confused with the track.
	if linkA.AlbumID != "123456789" {
		t.Fatalf("album id lost: %q", linkA.AlbumID)
	}
}

// T06: the same track in two quality profiles produces two distinct assets.
func TestT06_SameTitleDifferentProfile(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Profiles", "Artist", "song:prof", "")
	userA := env.CreateUser("pa", "user")
	userB := env.CreateUser("pb", "user")

	// Enable a second, satisfiable-quality profile at a different container so the
	// logical key differs by profile id alone.
	if _, err := env.DB.SQL.Exec(`UPDATE quality_profiles SET enabled = 1 WHERE code IN ('wav-pcm-v1','aac-web-v1')`); err != nil {
		t.Fatal(err)
	}
	ra, err := env.Admit(userA, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := env.Admit(userB, track, "prf_aac_web", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if ra.Request.AssetID == rb.Request.AssetID {
		t.Fatal("different profiles must not share an asset")
	}
}

// T08: hashtag collisions and Turkish input produce unique slugs that remain
// searchable, with the original display metadata preserved.
func TestT08_TagCollisionAndUnicode(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	// Two tracks whose artist+title normalise to the same slug base.
	t1 := env.AddTrack("Gece Yolu", "Demo Sanatçı", "song:tag1", "")
	t2 := env.AddTrack("Gece Yolu", "Demo Sanatçı", "song:tag2", "")

	slug1 := mustPrimaryTag(t, env, t1)
	slug2 := mustPrimaryTag(t, env, t2)
	if slug1 == slug2 {
		t.Fatalf("primary tags must be unique per track: %q", slug1)
	}
	// Both resolve back to their own track.
	id1, err := env.DB.TrackIDByTagSlug(context.Background(), slug1)
	if err != nil || id1 != t1 {
		t.Fatalf("slug1 resolves to %v (%v)", id1, err)
	}
	id2, err := env.DB.TrackIDByTagSlug(context.Background(), slug2)
	if err != nil || id2 != t2 {
		t.Fatalf("slug2 resolves to %v (%v)", id2, err)
	}
	// Turkish display metadata is preserved for the user.
	track, err := env.DB.TrackByID(context.Background(), t1)
	if err != nil {
		t.Fatal(err)
	}
	if track.Artist != "Demo Sanatçı" || track.Title != "Gece Yolu" {
		t.Fatalf("display metadata altered: %+v", track)
	}
}

// T11: one user's large batch must not starve other users (deterministic lane
// round-robin), and each track keeps its own job.
func TestT11_FairRoundRobinAcrossUsers(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	alice := env.CreateUser("alice", "user")
	bob := env.CreateUser("bob", "user")
	cem := env.CreateUser("cem", "user")

	var aliceTracks []domain.TrackID
	for i := 0; i < 5; i++ {
		id := env.AddTrack(fmt.Sprintf("A%d", i), "Alice Artist", fmt.Sprintf("song:a%d", i), "")
		aliceTracks = append(aliceTracks, id)
		if _, err := env.Admit(alice, id, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
			t.Fatal(err)
		}
	}
	b1 := env.AddTrack("B1", "Bob Artist", "song:b1", "")
	b2 := env.AddTrack("B2", "Bob Artist", "song:b2", "")
	for _, id := range []domain.TrackID{b1, b2} {
		if _, err := env.Admit(bob, id, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
			t.Fatal(err)
		}
	}
	c1 := env.AddTrack("C1", "Cem Artist", "song:c1", "")
	if _, err := env.Admit(cem, c1, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}

	order := env.ClaimOrder(t, 8)
	// First three services must touch three different users.
	seen := map[domain.UserID]bool{}
	for _, j := range order[:3] {
		if seen[j.Sponsor] {
			t.Fatalf("fair order repeated a user within the first three: %v", order[:3])
		}
		seen[j.Sponsor] = true
	}
	// Alice's backlog must not have consumed all eight slots up front.
	aliceCount := 0
	for _, j := range order[:3] {
		if string(j.Sponsor) == alice.UserID {
			aliceCount++
		}
	}
	if aliceCount != 1 {
		t.Fatalf("alice took %d of the first 3 slots", aliceCount)
	}
}

// T12: a job delayed by a rate limit must not block other eligible work.
func TestT12_DelayedJobDoesNotBlockQueue(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("delayed", "user")
	slow := env.AddTrack("Delayed", "Artist", "song:slow", "")
	fast := env.AddTrack("Ready", "Artist", "song:fast", "")

	slowOut, err := env.Admit(user, slow, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	// Push the first job's next attempt into the future.
	if _, err := env.DB.SQL.Exec(`UPDATE acquisition_jobs SET next_attempt_at = ? WHERE id = ?`,
		env.Start.Add(time.Hour).UnixMilli(), slowOut.Job.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Admit(user, fast, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	claimed, err := env.Sched.ClaimNext(context.Background())
	if err != nil || claimed == nil {
		t.Fatalf("eligible job must be claimable: %v", err)
	}
	if claimed.Job.Job.AssetID == slowOut.Request.AssetID {
		t.Fatal("the not-yet-due job was claimed first")
	}
}

// T13: a provider Retry-After (seconds) is applied verbatim as the next attempt time.
func TestT13_ProviderRetryAfterHonoured(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("t13", "user")
	track := env.AddTrack("Ratelimited", "Artist", "song:rl", "")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	// First provider call returns 429 with a 30s retry.
	env.Prov.SetFailNext(func() *providers.ProviderError {
		return &providers.ProviderError{Code: errorsx.RateLimited, HTTPStatus: 429,
			Retryable: true, RetryAfter: 30 * time.Second, Scope: errorsx.ScopeProvider}
	})
	env.RunAcquisitionOnce()

	job, err := env.DB.JobByID(context.Background(), out.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.JobRetryWait && job.State != domain.JobWaitingRateLimit {
		t.Fatalf("expected a scheduled retry, got %s", job.State)
	}
	if delta := job.NextAttemptAt.Sub(env.Start); delta < 30*time.Second {
		t.Fatalf("retry_after not honoured: next attempt in %s", delta)
	}
	// The request stays in the queue rather than failing.
	req, _ := env.DB.RequestByID(context.Background(), out.Request.ID)
	if req.State.Terminal() {
		t.Fatalf("request must remain active during cooldown, got %s", req.State)
	}
}

// T15: auth failures pause the provider scope and surface a review state.
func TestT15_ProviderAuthFailurePauses(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("t15", "user")
	track := env.AddTrack("AuthFail", "Artist", "song:auth", "")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.Prov.SetFailNext(func() *providers.ProviderError {
		return &providers.ProviderError{Code: errorsx.AuthRequired, HTTPStatus: 401, Scope: errorsx.ScopeProvider}
	})
	env.RunAcquisitionOnce()

	job, err := env.DB.JobByID(context.Background(), out.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.JobFailed {
		t.Fatalf("auth failure must stop the job, got %s", job.State)
	}
	req, _ := env.DB.RequestByID(context.Background(), out.Request.ID)
	if req.State != domain.RequestNeedsReview {
		t.Fatalf("user-visible state should ask for review, got %s", req.State)
	}
}

// T17: a cache hit and a joined request must not consume extra provider budget.
func TestT17_CacheHitDoesNotSpendProviderBudget(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Budget", "Artist", "song:budget", "")
	alice := env.CreateUser("budget-a", "user")
	bob := env.CreateUser("budget-b", "user")

	if _, err := env.Admit(alice, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	used, _, err := env.DB.BudgetUsage(context.Background(), "fixture", 24*time.Hour, env.Start, 1000)
	if err != nil {
		t.Fatal(err)
	}
	afterFirst := used
	if afterFirst == 0 {
		t.Fatal("expected one reserved operation for the first acquisition")
	}

	// Two more users hit the cache; no new reservations may appear.
	if _, err := env.Admit(bob, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()
	used, _, err = env.DB.BudgetUsage(context.Background(), "fixture", 24*time.Hour, env.Start, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if used != afterFirst {
		t.Fatalf("cache hit spent provider budget: %d -> %d", afterFirst, used)
	}
	if env.Prov.OpenCount() != 1 {
		t.Fatalf("expected exactly one provider open, got %d", env.Prov.OpenCount())
	}
}

// T18: concurrent claims can never exceed the rolling budget.
func TestT18_BudgetIsAtomic(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := context.Background()
	const budget = 3
	var wg sync.WaitGroup
	var mu sync.Mutex
	granted := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := env.DB.ReserveBudget(ctx, "atomic-scope", fmt.Sprintf("op_%d", i), budget, 24*time.Hour, env.Start)
			if err == nil {
				mu.Lock()
				granted++
				mu.Unlock()
				return
			}
			var exhausted *db.BudgetExhaustedError
			if !errors.As(err, &exhausted) {
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if granted != budget {
		t.Fatalf("budget exceeded or under-used: granted %d of %d", granted, budget)
	}
}

// T19: an expired lease is recovered exactly once and the job is fenced by
// generation, so a stale worker cannot commit afterwards.
func TestT19_LeaseExpiryFencesStaleWorker(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("t19", "user")
	track := env.AddTrack("Lease", "Artist", "song:t19", "")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := env.Sched.ClaimNext(context.Background())
	if err != nil || claim == nil {
		t.Fatalf("claim: %v", err)
	}
	// Pretend the worker died: expire the lease in the past.
	if _, err := env.DB.SQL.Exec(`UPDATE acquisition_jobs SET lease_expires_at = ? WHERE id = ?`,
		env.Start.Add(-time.Minute).UnixMilli(), claim.Job.Job.ID); err != nil {
		t.Fatal(err)
	}
	recovered, err := env.Sched.Recover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if recovered != 1 {
		t.Fatalf("expected one recovery, got %d", recovered)
	}
	// The stale worker (old token/generation) must not be able to transition.
	ok, err := env.Sched.Release(context.Background(), claim, domain.JobReady, env.Start, "", domain.JobRunning)
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("a stale lease must not be able to commit a terminal state")
	}
	_ = out
}

// A paused job is not claimable until resumed.
func TestPausedJobIsNotClaimed(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("pause", "user")
	track := env.AddTrack("Paused", "Artist", "song:pause", "")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.DB.SetJobPaused(context.Background(), out.Job.ID, true, "operator"); err != nil {
		t.Fatal(err)
	}
	claim, err := env.Sched.ClaimNext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if claim != nil {
		t.Fatal("a paused job must not be claimed")
	}
	if err := env.DB.SetJobPaused(context.Background(), out.Job.ID, false, ""); err != nil {
		t.Fatal(err)
	}
	claim, err = env.Sched.ClaimNext(context.Background())
	if err != nil || claim == nil {
		t.Fatalf("resumed job must be claimable: %v", err)
	}
}

// mustPrimaryTag returns a track's primary hashtag slug.
func mustPrimaryTag(t *testing.T, env *testenv.Env, id domain.TrackID) string {
	t.Helper()
	tags, err := env.DB.TagsForTrack(context.Background(), id)
	if err != nil {
		t.Fatalf("tags: %v", err)
	}
	for _, tag := range tags {
		if tag.Primary {
			return tag.Slug
		}
	}
	t.Fatalf("track %s has no primary tag", id)
	return ""
}

// Request admission must reject a track whose rights policy is not approved (T-ish
// rights gate) and never create an asset for it.
func TestRightsGateBlocksUnapprovedPolicy(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("rights", "user")
	track := env.AddTrack("Gated", "Artist", "song:gated", "")
	if _, err := env.DB.SQL.Exec(`UPDATE rights_policies SET status = 'pending'
		WHERE id IN (SELECT policy_id FROM track_rights WHERE track_id = ?)`, track); err != nil {
		t.Fatal(err)
	}
	_, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if !errors.Is(err, requests.ErrRightsDenied) {
		t.Fatalf("expected rights denial, got %v", err)
	}
	if got := env.CountJobs(); got != 0 {
		t.Fatalf("no job may exist for a denied track, got %d", got)
	}
}

// The ETA estimator must produce a consistent, forward-moving range from the same
// ordering the scheduler uses.
func TestETAIsConsistentWithFairOrder(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	est := queue.Estimator{Now: func() time.Time { return at }, Workers: 1, DeliveryBuffer: time.Second}
	mk := func(id string, seq int64) db.EligibleJob {
		return db.EligibleJob{Job: domain.AcquisitionJob{ID: domain.JobID(id), EnqueueSeq: seq}}
	}
	jobs := []db.EligibleJob{mk("a", 1), mk("b", 2), mk("c", 3)}
	stats := queue.Summarize([]time.Duration{10 * time.Second, 20 * time.Second, 30 * time.Second})

	first := est.Estimate(queue.QueueInput{Eligible: jobs, TargetJob: jobs[0], TargetFound: true, Stats: stats})
	third := est.Estimate(queue.QueueInput{Eligible: jobs, TargetJob: jobs[2], TargetFound: true, Stats: stats})
	if third.LowSeconds < first.LowSeconds || third.HighSeconds < first.HighSeconds {
		t.Fatalf("later job must not get an earlier ETA: first=%+v third=%+v", first, third)
	}
	if first.LowSeconds > first.HighSeconds {
		t.Fatalf("eta range inverted: %+v", first)
	}
	if queue.Position(jobs, "c") != 3 {
		t.Fatalf("position mismatch: %d", queue.Position(jobs, "c"))
	}
}
