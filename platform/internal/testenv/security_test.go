package testenv_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// T38: a user must never reach another user's request or download grant.
func TestT38_IDORBlocked(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Private", "Artist", "song:idor", "")
	alice := env.CreateUser("idor-a", "user")
	bob := env.CreateUser("idor-b", "user")

	out, err := env.Admit(alice, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	// Bob cannot cancel Alice's request.
	if _, err := env.Reqs.Cancel(context.Background(), domain.UserID(bob.UserID), out.Request.ID); !errors.Is(err, requests.ErrNotOwner) {
		t.Fatalf("cross-user cancel must be refused, got %v", err)
	}

	// Bob cannot mint a grant for Alice's request, even with his own session.
	aliceSession := env.CreateSessionFor(t, alice)
	bobSession := env.CreateSessionFor(t, bob)
	grantSvc := env.GrantService()
	// Alice can issue for herself...
	if _, err := grantSvc.Issue(context.Background(),
		delivery.Principal{UserID: alice.UserID, SessionID: string(aliceSession)}, out.Request.ID); err != nil {
		t.Fatalf("owner grant failed: %v", err)
	}
	// ...but Bob's principal cannot.
	if _, err := grantSvc.Issue(context.Background(),
		delivery.Principal{UserID: bob.UserID, SessionID: string(bobSession)}, out.Request.ID); !errors.Is(err, delivery.ErrGrantForbidden) {
		t.Fatalf("cross-user grant must be forbidden, got %v", err)
	}

	// A grant token used from a different session is refused.
	g, err := grantSvc.Issue(context.Background(),
		delivery.Principal{UserID: alice.UserID, SessionID: string(aliceSession)}, out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := grantSvc.Prepare(context.Background(), g.Token, string(bobSession)); !errors.Is(err, delivery.ErrGrantForbidden) {
		t.Fatalf("grant used from another session must be refused, got %v", err)
	}
	// The rightful session can use it.
	serving, err := grantSvc.Prepare(context.Background(), g.Token, string(aliceSession))
	if err != nil {
		t.Fatalf("owner session should use its grant: %v", err)
	}
	serving.File.Close()
}

// T39: revoking a rights policy immediately stops new download grants.
func TestT39_RevocationBlocksNewGrants(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Revocable", "Artist", "song:revoke", "")
	user := env.CreateUser("rev", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	// Revoke the policy behind the asset.
	if _, err := env.DB.SQL.Exec(`UPDATE rights_policies SET status = 'revoked'
		WHERE id IN (SELECT rights_policy_id FROM assets WHERE id = ?)`, out.Request.AssetID); err != nil {
		t.Fatal(err)
	}
	sess := env.CreateSessionFor(t, user)
	_, err = env.GrantService().Issue(context.Background(),
		delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, out.Request.ID)
	if !errors.Is(err, delivery.ErrRightsRevoked) {
		t.Fatalf("revoked rights must block a new grant, got %v", err)
	}
}

// An expired grant is refused even though the bytes still exist.
func TestExpiredGrantRefused(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Expiring", "Artist", "song:exp", "")
	user := env.CreateUser("exp", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	sess := env.CreateSessionFor(t, user)
	g, err := env.GrantService().Issue(context.Background(),
		delivery.Principal{UserID: user.UserID, SessionID: string(sess)}, out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Move the clock beyond the grant lifetime.
	later := env.Start.Add(time.Hour)
	env.SetClock(func() time.Time { return later })
	if _, err := env.GrantService().Prepare(context.Background(), g.Token, string(sess)); !errors.Is(err, delivery.ErrGrantExpired) {
		t.Fatalf("expired grant must be refused, got %v", err)
	}
}

// T41: no secret or private path appears in a user-facing error or event payload.
func TestT41_NoSecretsInPayloads(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Secretish", "Artist", "song:secret", "")
	user := env.CreateUser("sec", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	env.RunAcquisitionOnce()

	events, err := env.EventStore.Since(context.Background(), "user:"+user.UserID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	// The staging root, absolute paths and grant tokens must never be in a payload.
	root := env.Staging.Root()
	for _, ev := range events {
		for _, forbidden := range []string{root, "/tmp/", "file_id", "token"} {
			if strings.Contains(ev.PayloadJSON, forbidden) {
				t.Fatalf("event payload leaks %q: %s", forbidden, ev.PayloadJSON)
			}
		}
	}
	_ = out
}
