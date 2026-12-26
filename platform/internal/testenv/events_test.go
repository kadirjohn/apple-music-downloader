package testenv_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// When an acquisition completes, its watchers receive a request_updated event on the
// live stream — this is what makes the UI update without polling.
func TestAcquisitionPublishesToSubscribers(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Live", "Artist", "song:live", "")
	user := env.CreateUser("live", "user")

	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}

	_, ch, cancel := env.Hub.Subscribe("user:" + user.UserID)
	defer cancel()

	env.RunAcquisitionOnce()

	select {
	case ev := <-ch:
		if ev.EventType != "request_updated" {
			t.Fatalf("unexpected event type %q", ev.EventType)
		}
		if ev.EntityID != string(out.Request.ID) {
			t.Fatalf("event for %s, want %s", ev.EntityID, out.Request.ID)
		}
		if ev.AudienceScope != "user:"+user.UserID {
			t.Fatalf("wrong audience: %s", ev.AudienceScope)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no event published when the acquisition completed")
	}
}

// The live stream skips anything not newer than what it already sent, by ledger id. An event
// published without its id is therefore dropped, and the page only catches up on reconnect.
func TestPublishedEventsCarryTheirLedgerID(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Numbered", "Artist", "song:numbered", "")
	user := env.CreateUser("numbered", "user")
	audience := "user:" + user.UserID

	_, ch, cancel := env.Hub.Subscribe(audience)
	defer cancel()
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	stored, err := env.EventStore.Since(context.Background(), audience, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) < 2 {
		t.Fatalf("expected the creation and its progress in the ledger, got %d", len(stored))
	}
	for _, want := range stored {
		select {
		case got := <-ch:
			if got.ID != want.ID || got.EventType != want.EventType {
				t.Fatalf("live event %d %s, ledger has %d %s", got.ID, got.EventType, want.ID, want.EventType)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("ledger event %d %s never reached the live stream", want.ID, want.EventType)
		}
	}
}

// A user's stream must never carry another user's events.
func TestEventAudienceIsScoped(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Scoped", "Artist", "song:scoped", "")
	alice := env.CreateUser("ea", "user")
	bob := env.CreateUser("eb", "user")

	if _, err := env.Admit(alice, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	_, bobCh, cancelBob := env.Hub.Subscribe("user:" + bob.UserID)
	defer cancelBob()

	env.RunAcquisitionOnce()

	select {
	case ev := <-bobCh:
		t.Fatalf("bob received alice's event: %+v", ev)
	case <-time.After(300 * time.Millisecond):
		// Correct: no cross-user leakage.
	}
}

// Replaying from a cursor returns everything after it, which is how a reconnecting
// client catches up without duplicating state.
func TestEventReplayFromCursor(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Replay", "Artist", "song:replay", "")
	user := env.CreateUser("replay", "user")
	if _, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	ctx := context.Background()
	audience := "user:" + user.UserID
	all, err := env.EventStore.Since(ctx, audience, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		t.Fatal("expected persisted events for the acquisition")
	}
	// Reading after the last id yields nothing new.
	none, err := env.EventStore.Since(ctx, audience, all[len(all)-1].ID, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("cursor replay returned %d already-seen events", len(none))
	}
}

var _ = events.NewHub

// A maintenance transition reaches public subscribers, so banners update live.
func TestMaintenanceChangeIsPublished(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	_, ch, cancel := env.Hub.Subscribe("public")
	defer cancel()

	env.SetMaintenance(t, domain.ModeIngestPaused)

	select {
	case ev := <-ch:
		if ev.EventType != "maintenance_changed" {
			t.Fatalf("unexpected event %q", ev.EventType)
		}
		if !strings.Contains(ev.PayloadJSON, "ingest_paused") {
			t.Fatalf("payload missing the mode: %s", ev.PayloadJSON)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no maintenance_changed event published")
	}
}
