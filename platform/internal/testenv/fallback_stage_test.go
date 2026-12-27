package testenv_test

import (
	"context"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// T28: when verified bytes already exist for the asset, a fallback reuses them and
// makes no further provider call — the expensive work is never repeated.
func TestT28_FallbackReusesExistingStage(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetTelegramFirstWeb})
	track := env.AddTrack("Reuse", "Artist", "song:reuse", "")
	user := env.CreateUser("reuse", "user")

	out, err := env.AdmitConsent(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Request.FallbackAllowed {
		t.Fatal("test requires recorded fallback consent")
	}
	env.RunAcquisitionOnce()
	opens := env.Prov.OpenCount()

	// A web-compatible location now exists, so fallback must simply reuse it.
	fb := &delivery.FallbackService{DB: env.DB, Now: func() time.Time { return env.Start }}
	res, err := fb.Apply(context.Background(), delivery.Fallback{
		Request: out.Request, Reason: delivery.FallbackTargetForbidden, ConsentAllowed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Ready {
		t.Fatalf("expected a ready fallback reusing the existing file, got %+v", res)
	}
	if env.Prov.OpenCount() != opens {
		t.Fatalf("fallback must not call the provider again: %d -> %d", opens, env.Prov.OpenCount())
	}
	// The request keeps its identity and becomes downloadable.
	req, err := env.DB.RequestByID(context.Background(), out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != domain.RequestReady {
		t.Fatalf("request state = %s, want ready", req.State)
	}
	if n := env.CountRequests(track); n != 1 {
		t.Fatalf("fallback created %d requests", n)
	}
}

// T29: with no local file but the user's consent recorded, the fallback asks the
// acquisition layer for exactly one new job rather than failing.
func TestT29_FallbackQueuesOneAcquisition(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetTelegramFirstWeb})
	track := env.AddTrack("Queue One", "Artist", "song:q1", "")
	user := env.CreateUser("q1", "user")

	out, err := env.AdmitConsent(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	// No bytes exist yet: remove any location the admission may have created.
	env.RunAcquisitionOnce()
	if _, err := env.DB.SQL.Exec(`UPDATE local_locations SET availability = 'removed'`); err != nil {
		t.Fatal(err)
	}

	var asked int
	fb := &delivery.FallbackService{DB: env.DB, Now: func() time.Time { return env.Start },
		PrepareWeb: func(context.Context, domain.Request) (bool, error) {
			asked++
			return true, nil // a job was queued
		}}
	res, err := fb.Apply(context.Background(), delivery.Fallback{
		Request: out.Request, Reason: delivery.FallbackFileUnavailable, ConsentAllowed: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Fatalf("expected exactly one acquisition request, got %d", asked)
	}
	if !res.NeedsAcquisition || res.Ready {
		t.Fatalf("expected a queued acquisition, got %+v", res)
	}
}
