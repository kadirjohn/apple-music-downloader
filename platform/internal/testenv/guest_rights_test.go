package testenv

import (
	"context"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// Revising a rights policy has to change the answer.
//
// Rights are versioned: an edit inserts a new row. But every consumer — guest visibility,
// member eligibility, delivery — reaches a policy through `track_rights.policy_id`, not
// through the highest version number. Saving a revision without repointing those rows made
// the edit completely inert: the admin screen reported success, the list showed the new
// value, and the public catalog kept serving the old one. These tests assert the *effect*
// on a visitor's search, because the stored row alone is what looked correct.

func TestGuestRevokingARightHidesTheTrack(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Revocable Song", "Artist", "song:9821", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)

	if got := client.Search("Revocable"); got.Count == 0 {
		t.Fatal("the track should be visible before the right is withdrawn")
	}

	policy := g.PolicyForTrack(t, track)
	g.ReviseGuestRight(t, policy, false)

	if got := client.Search("Revocable"); got.Count != 0 {
		t.Fatalf("after withdrawing guest access the track must disappear; got %d results", got.Count)
	}
}

func TestGuestGrantingARightRevealsTheTrack(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Hidden Song", "Artist", "song:9822", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)
	client := g.NewGuestClient(t)

	g.ReviseGuestRight(t, g.PolicyForTrack(t, track), false)
	if got := client.Search("Hidden"); got.Count != 0 {
		t.Fatalf("precondition: track should be hidden, got %d results", got.Count)
	}

	// Granting again must be just as effective as withdrawing. A revision creates a new
	// row and repoints the track, so re-read the policy the track now points at rather
	// than reusing the superseded id.
	g.ReviseGuestRight(t, g.PolicyForTrack(t, track), true)
	if got := client.Search("Hidden"); got.Count == 0 {
		t.Fatal("granting guest access must make the track searchable again")
	}
}

// The member path must be untouched by a guest-only revision: widening or narrowing what
// visitors may download is not a statement about members.
func TestGuestRightRevisionLeavesMemberAccessIntact(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Member Song", "Artist", "song:9823", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)

	g.ReviseGuestRight(t, g.PolicyForTrack(t, track), false)

	member := g.CreateUser("member-off-guest", "user")
	if _, err := g.Admit(member, track, "prf_wav_pcm", domain.PrefWebDownload, "member-still-works"); err != nil {
		t.Fatalf("member admission must still work after guest access was withdrawn: %v", err)
	}
	g.RunAcquisitionOnce()

	var state string
	if err := g.DB.SQL.QueryRow(`SELECT state FROM acquisition_jobs LIMIT 1`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "ready" {
		t.Fatalf("member job state %q, want ready", state)
	}
	_ = context.Background()
}
