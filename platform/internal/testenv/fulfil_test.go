package testenv_test

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// A web download settles its request, so finished downloads stop using up the member's open
// requests. Looking at the file, or taking a part of it, does not.
func TestWebDownloadFulfilsItsRequest(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := t.Context()
	track := env.AddTrack("Taken", "Artist", "song:taken", "")
	user := env.CreateUser("taken", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()
	sess := env.CreateSessionFor(t, user)

	fetch := func(method, byteRange string) int {
		t.Helper()
		g, err := env.Grants.Issue(ctx, delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, out.Request.ID)
		if err != nil {
			t.Fatalf("grant: %v", err)
		}
		serving, err := env.Grants.Prepare(ctx, g.Token, string(sess))
		if err != nil {
			t.Fatalf("prepare: %v", err)
		}
		req := httptest.NewRequest(method, "/downloads/x", nil)
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		rec := httptest.NewRecorder()
		env.Grants.ServeHTTP(rec, req, serving)
		return rec.Code
	}
	state := func() domain.RequestState {
		t.Helper()
		req, err := env.DB.RequestByID(ctx, out.Request.ID)
		if err != nil {
			t.Fatal(err)
		}
		return req.State
	}

	fetch(http.MethodHead, "")
	if code := fetch(http.MethodGet, "bytes=0-9"); code != http.StatusPartialContent {
		t.Fatalf("range status %d", code)
	}
	if got := state(); got != domain.RequestReady {
		t.Fatalf("a look at the file settled the request: %s", got)
	}

	_, ch, cancel := env.Hub.Subscribe("user:" + user.UserID)
	defer cancel()
	if code := fetch(http.MethodGet, ""); code != http.StatusOK {
		t.Fatalf("download status %d", code)
	}
	if got := state(); got != domain.RequestFulfilled {
		t.Fatalf("state after a whole download = %s, want fulfilled", got)
	}
	if n, err := env.DB.CountActiveRequestsForUser(ctx, domain.UserID(user.UserID)); err != nil || n != 0 {
		t.Fatalf("open requests after the download = %d (%v), want 0", n, err)
	}
	select {
	case ev := <-ch:
		if ev.EntityID != string(out.Request.ID) || ev.ID == 0 {
			t.Fatalf("unexpected event %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("open pages were not told that the request was fulfilled")
	}

	// The file is still there until its deadline, and can be taken again.
	if code := fetch(http.MethodGet, ""); code != http.StatusOK {
		t.Fatalf("second download status %d", code)
	}
}

// A page asks for its file the moment it is ready, which is when the server is busiest
// writing. Losing that race to another writer must not cost the member the download.
func TestGrantSurvivesConcurrentWriters(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	ctx := t.Context()
	track := env.AddTrack("Busy", "Artist", "song:busy", "")
	user := env.CreateUser("busy", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()
	sess := env.CreateSessionFor(t, user)

	const askers, each = 6, 15
	errs := make(chan error, askers*each)
	var wg sync.WaitGroup
	for range askers {
		wg.Go(func() {
			for range each {
				g, err := env.Grants.Issue(ctx, delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, out.Request.ID)
				if err == nil {
					var serving *delivery.Serving
					if serving, err = env.Grants.Prepare(ctx, g.Token, string(sess)); err == nil {
						serving.File.Close()
						err = env.Grants.Fulfil(ctx, serving.GrantID)
					}
				}
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	failed := 0
	for err := range errs {
		if err != nil {
			failed++
			t.Log(err)
		}
	}
	if failed > 0 {
		t.Fatalf("%d of %d downloads failed", failed, askers*each)
	}
}
