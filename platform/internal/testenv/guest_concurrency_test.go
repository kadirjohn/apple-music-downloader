package testenv

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// Two audiences, one acquisition.
//
// Member admission and guest admission share a job when they name the same asset key, so
// one provider call and one verification serve both. The risk that sharing creates is
// that the publish step serves whichever audience happened to sponsor the job and
// silently skips the other: the skipped side then waits out its own TTL for a file that
// was already fetched. These tests drive the real worker and read both sides' bytes, so
// "ready" on a screen is never the evidence — the file is.

// collectBoth runs one acquisition with a member and a visitor both waiting, then proves
// each side can obtain a grant and read the same non-empty content.
func collectBoth(t *testing.T, guestFirst bool) {
	t.Helper()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Shared Recording", "Artist", "song:9811", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)

	member := g.CreateUser("shared-member", "user")
	session := g.CreateSessionFor(t, member)
	client := g.NewGuestClient(t)

	var guestID string
	var memberID domain.RequestID
	submitGuest := func() {
		id, code := client.Admit(string(track), "prf_wav_pcm", "shared-guest")
		if id == "" {
			t.Fatalf("guest admit: %d", code)
		}
		guestID = id
	}
	submitMember := func() {
		outcome, err := g.Admit(member, track, "prf_wav_pcm", domain.PrefWebDownload, "shared-member")
		if err != nil {
			t.Fatalf("member admit: %v", err)
		}
		memberID = outcome.Request.ID
	}
	if guestFirst {
		submitGuest()
		submitMember()
	} else {
		submitMember()
		submitGuest()
	}

	// One job is the point of sharing: the second audience must not trigger a second
	// provider call.
	if jobs := g.CountJobs(); jobs != 1 {
		t.Fatalf("shared asset produced %d jobs, want 1", jobs)
	}
	g.RunAcquisitionOnce()

	// The visitor's own grant, over the real HTTP surface.
	guestURL, guestStatus := client.Grant(guestID)
	if guestStatus != http.StatusOK {
		t.Fatalf("guest grant after shared acquisition: %d", guestStatus)
	}
	guestResp := client.Get(guestURL)
	if guestResp.Code != http.StatusOK || guestResp.Body.Len() == 0 {
		t.Fatalf("guest download: %d, %d bytes", guestResp.Code, guestResp.Body.Len())
	}

	// The member's grant, through the same service the UI calls.
	ctx := context.Background()
	grant, err := g.GrantService().Issue(ctx, delivery.Principal{
		UserID: member.UserID, SessionID: string(session)}, memberID)
	if err != nil {
		t.Fatalf("member grant after shared acquisition: %v", err)
	}
	serving, err := g.GrantService().Prepare(ctx, grant.Token, string(session))
	if err != nil {
		t.Fatalf("member prepare: %v", err)
	}
	rec := httptest.NewRecorder()
	g.GrantService().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil), serving)
	if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
		t.Fatalf("member download: %d, %d bytes", rec.Code, rec.Body.Len())
	}

	// The claim is not "both were told they are ready" but "both hold the same file".
	if !bytes.Equal(guestResp.Body.Bytes(), rec.Body.Bytes()) {
		t.Fatalf("audiences read different bytes: guest %d, member %d",
			guestResp.Body.Len(), rec.Body.Len())
	}
}

func TestMemberAndGuestSharingOneJobBothCollect(t *testing.T) {
	t.Parallel()
	t.Run("member submits first", func(t *testing.T) { collectBoth(t, false) })
	t.Run("guest submits first", func(t *testing.T) { collectBoth(t, true) })
}

// A guest who is the only requester must still never reach a member publisher: the bytes
// belong in the guest root whether or not anyone else shares the job.
func TestGuestOnlyJobWritesNoMemberLocation(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Solo Visitor", "Artist", "song:9812", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)

	client := g.NewGuestClient(t)
	id, code := client.Admit(string(track), "prf_wav_pcm", "solo-visitor")
	if id == "" {
		t.Fatalf("guest admit: %d", code)
	}
	g.RunAcquisitionOnce()

	var locations int
	if err := g.DB.SQL.QueryRow(`SELECT COUNT(*) FROM local_locations`).Scan(&locations); err != nil {
		t.Fatal(err)
	}
	if locations != 0 {
		t.Fatalf("a guest-only job wrote %d member locations, want 0", locations)
	}
	url, status := client.Grant(id)
	if status != http.StatusOK {
		t.Fatalf("guest grant: %d", status)
	}
	if resp := client.Get(url); resp.Code != http.StatusOK || resp.Body.Len() == 0 {
		t.Fatalf("guest download: %d, %d bytes", resp.Code, resp.Body.Len())
	}
}

// A visitor's position is what the scheduler says, not that number plus one. The old
// off-by-one told the only person in an empty queue that they were second.
func TestGuestQueuePositionMatchesSchedulerOrder(t *testing.T) {
	t.Parallel()
	g := NewGuest(t, domain.PresetDownloadOnly)
	track := g.AddTrack("Position Recording", "Artist", "song:9813", "")
	g.GrantGuestRights(t, track)
	g.EnableGuest(t, 20, 2)

	client := g.NewGuestClient(t)
	id, code := client.Admit(string(track), "prf_wav_pcm", "position")
	if id == "" {
		t.Fatalf("guest admit: %d", code)
	}
	resp := client.Get("/api/platform/v1/guest/requests/" + id)
	if resp.Code != http.StatusOK {
		t.Fatalf("guest request: %d", resp.Code)
	}
	var out struct {
		Position int `json:"queue_position"`
	}
	decodeBody(t, resp, &out)
	if out.Position != 1 {
		t.Errorf("only request in an empty queue reports position %d, want 1", out.Position)
	}
}
