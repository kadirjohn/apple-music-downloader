package testenv_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// T03: 20 different users requesting the same asset produce exactly ONE acquisition
// job and 20 watchers. The fixture provider must be called once, and only later.
func TestT03_TwentyUsersOneJob(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.2})
	track := env.AddTrack("Night Road", "Demo Artist", "song:42", "")

	const users = 20
	var wg sync.WaitGroup
	errs := make(chan error, users)
	princ := make([]string, users)
	for i := 0; i < users; i++ {
		p := env.CreateUser(fmt.Sprintf("user%02d", i), "user")
		princ[i] = p.UserID
	}
	for i := 0; i < users; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := env.PrincipalByID(princ[i])
			_, err := env.Admit(p, track, "prf_wav_pcm", domain.PrefWebDownload, "")
			if err != nil && !errors.Is(err, requests.ErrActiveLimit) {
				errs <- fmt.Errorf("user %d: %w", i, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("admission: %v", err)
	}

	if got := env.CountJobs(); got != 1 {
		t.Fatalf("expected exactly 1 acquisition job, got %d", got)
	}
	if got := env.CountRequests(track); got != users {
		t.Fatalf("expected %d requests, got %d", users, got)
	}
	if n := env.Prov.OpenCount(); n != 0 {
		t.Fatalf("no provider call should happen during admission, got %d", n)
	}

	env.RunAcquisitionOnce()
	if n := env.Prov.OpenCount(); n != 1 {
		t.Fatalf("exactly one provider open expected, got %d", n)
	}
	// All 20 requests reached ready with an ephemeral location.
	for _, uid := range princ {
		var ready int
		if err := env.DB.SQL.QueryRow(`SELECT COUNT(*) FROM requests WHERE user_id = ? AND state = 'ready'`, uid).Scan(&ready); err != nil {
			t.Fatal(err)
		}
		if ready != 1 {
			t.Fatalf("user %s: %d ready requests", uid, ready)
		}
	}
}

// T02: 50 concurrent submissions with the SAME idempotency key return one request id.
func TestT02_Idempotency(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Idem", "Artist", "song:idem", "")
	// 20 different users sharing one key must each get their own request:
	// idempotency is scoped per user.
	wg := sync.WaitGroup{}
	var perUserErr atomic.Int32
	for i := 0; i < 20; i++ {
		p := env.CreateUser(fmt.Sprintf("idem%d", i), "user")
		wg.Add(1)
		go func(p *rbac.Principal) {
			defer wg.Done()
			if _, err := env.Admit(p, track, "prf_wav_pcm", domain.PrefWebDownload, "shared-key"); err != nil {
				perUserErr.Add(1)
			}
		}(p)
	}
	wg.Wait()
	if perUserErr.Load() != 0 {
		t.Fatalf("%d per-user admissions failed", perUserErr.Load())
	}
	if got := env.CountRequests(track); got != 20 {
		t.Fatalf("idempotency must be per user, got %d requests", got)
	}

	// Single user, 50 concurrent identical submissions with one key: one request.
	p := env.CreateUser("solo", "user")
	before := env.CountRequests(track)
	var outIDs sync.Map
	var failures atomic.Int32
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := env.Admit(p, track, "prf_wav_pcm", domain.PrefWebDownload, "fixed-key-1")
			if err != nil {
				failures.Add(1)
				return
			}
			outIDs.Store(out.Request.ID, struct{}{})
		}()
	}
	wg.Wait()
	if failures.Load() != 0 {
		t.Fatalf("%d admissions failed", failures.Load())
	}
	if gained := env.CountRequests(track) - before; gained != 1 {
		t.Fatalf("expected exactly one new request row, gained %d", gained)
	}
	count := 0
	outIDs.Range(func(k, _ any) bool { count++; return true })
	if count != 1 {
		t.Fatalf("expected one request id for one idempotency key, got %d", count)
	}

}

// E2E scenario 1: first request acquires once; a second user is served from the
// existing location with zero further provider calls.
func TestScenario1_FirstRequestThenCacheHit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly, Seconds: 0.1})
	track := env.AddTrack("Cache Hit", "Artist", "song:c1", "")
	alice := env.CreateUser("alice", "user")
	bob := env.CreateUser("bob", "user")

	first, err := env.Admit(alice, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if first.Request.ResolutionKind != domain.ResolutionNewAcquisition {
		t.Fatalf("resolution: %s", first.Request.ResolutionKind)
	}
	if !first.Request.FirstRequestForUser {
		t.Fatal("first request must be flagged")
	}
	env.RunAcquisitionOnce()

	after := env.Prov.OpenCount()
	second, err := env.Admit(bob, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if second.Request.ResolutionKind != domain.ResolutionLocalEphemHit {
		t.Fatalf("expected ephemeral hit, got %s", second.Request.ResolutionKind)
	}
	if !second.Request.FirstRequestForUser {
		t.Fatal("bob's first request must still be flagged first_request_for_user")
	}
	if second.Request.State != domain.RequestReady {
		t.Fatalf("cache hit should be ready immediately, got %s", second.Request.State)
	}
	if got := env.Prov.OpenCount(); got != after {
		t.Fatalf("cache hit must not call the provider: %d -> %d", after, got)
	}
	if got := env.CountJobs(); got != 1 {
		t.Fatalf("cache hit must not create a second job, got %d", got)
	}
}

// Cancellation only affects the cancelling user; the shared job continues (T09).
func TestT09_CancelOneUserKeepsJob(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Shared", "Artist", "song:shared", "")
	alice := env.CreateUser("alice", "user")
	bob := env.CreateUser("bob", "user")

	a, err := env.Admit(alice, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := env.Admit(bob, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if b.Request.ResolutionKind != domain.ResolutionJoinedInflight {
		t.Fatalf("bob should join, got %s", b.Request.ResolutionKind)
	}
	res, err := env.Reqs.Cancel(context.Background(), domain.UserID(alice.UserID), a.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res.JobCancelled {
		t.Fatal("job must continue while bob waits")
	}
	if res.NewSponsor != domain.UserID(bob.UserID) {
		t.Fatalf("sponsorship should move to bob, got %s", res.NewSponsor)
	}
	// Bob must not be able to cancel Alice's now-cancelled request.
	if _, err := env.Reqs.Cancel(context.Background(), domain.UserID(bob.UserID), a.Request.ID); !errors.Is(err, requests.ErrNotOwner) {
		t.Fatalf("cross-user cancel must be refused, got %v", err)
	}
	// Last watcher cancel stops the job.
	if _, err := env.Reqs.Cancel(context.Background(), domain.UserID(bob.UserID), b.Request.ID); err != nil {
		t.Fatal(err)
	}
	job, err := env.DB.JobByID(context.Background(), b.Job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.JobCancelled {
		t.Fatalf("last watcher cancel should cancel the queued job, got %s", job.State)
	}
}
