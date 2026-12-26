package guestadapter

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/guest"
	"github.com/kadirjohn/amdl-platform/internal/ids"
)

type importerFunc func(ctx context.Context, rawURL, storefront, trackID string) (domain.TrackID, error)

func (f importerFunc) ImportTrack(ctx context.Context, rawURL, storefront, trackID string) (domain.TrackID, error) {
	return f(ctx, rawURL, storefront, trackID)
}

func TestGuestSearchImportsUnknownAppleLinkOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	database, _, err := db.Open(ctx, filepath.Join(t.TempDir(), "guest-import.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	trackID := domain.TrackID(ids.New(ids.Track))
	var imports atomic.Int64
	main := &Main{DB: database}
	main.Importer = importerFunc(func(ctx context.Context, rawURL, storefront, externalTrackID string) (domain.TrackID, error) {
		imports.Add(1)
		if rawURL != "https://music.apple.com/us/song/irresistible/42" || storefront != "us" || externalTrackID != "42" {
			t.Errorf("unexpected import input: %q %q %q", rawURL, storefront, externalTrackID)
		}
		if err := db.CreateTrack(ctx, database.SQL, domain.Track{
			ID: trackID, Title: "Imported", Artist: "Artist", Album: "Album", ArtworkURL: "https://is1-ssl.mzstatic.com/art/{w}x{h}bb.jpg", Status: "active",
		}); err != nil {
			return "", err
		}
		mapping, _, err := database.CreateSourceMapping(ctx, domain.SourceMapping{
			ID: domain.SourceMappingID(ids.New(ids.SourceMapping)), TrackID: trackID,
			SourceID: "apple_music", SourceKind: "apple_music", ExternalID: "song:42",
			StorefrontScope: "us", CanonicalURL: rawURL, SourceRevision: "rev1",
		})
		if err != nil {
			return "", err
		}
		policy := domain.RightsPolicy{
			ID: domain.RightsPolicyID(ids.New(ids.RightsPolicy)), ScopeKey: "guest-import-test",
			Version: 1, Status: domain.RightsApproved, AllowedWeb: true, AllowGuestDownload: true,
		}
		if err := database.CreateRightsPolicy(ctx, policy); err != nil {
			return "", err
		}
		if err := database.Tx(ctx, func(tx *sql.Tx) error {
			return db.UpsertTrackRights(ctx, tx, db.TrackRights{
				TrackID: trackID, PolicyID: policy.ID, ApprovedSourceMapping: mapping.ID,
			})
		}); err != nil {
			return "", err
		}
		return trackID, nil
	})

	for attempt := 0; attempt < 2; attempt++ {
		results, kind, err := main.SearchTracks(ctx, "https://music.apple.com/us/song/irresistible/42", 25)
		if err != nil {
			t.Fatalf("SearchTracks: %v", err)
		}
		if kind != guest.KindURL || len(results) != 1 || !results[0].Eligible || results[0].ProfileID != "prf_alac_lossless" {
			t.Fatalf("unexpected results: kind=%s %+v", kind, results)
		}
		if !results[0].HasArtwork || guest.ToPublic(results[0]).ArtworkURL != "/api/platform/v1/guest/tracks/"+string(trackID)+"/artwork" {
			t.Fatalf("unexpected artwork projection: %+v", guest.ToPublic(results[0]))
		}
	}
	if imports.Load() != 1 {
		t.Fatalf("importer called %d times, want 1", imports.Load())
	}

	_, err = main.AdmitGuest(ctx, guest.GuestAdmission{TrackID: trackID, ProfileID: "prf_wav_pcm"})
	if !errors.Is(err, guest.ErrProfileDisabled) {
		t.Fatalf("cross-source profile admission error = %v, want ErrProfileDisabled", err)
	}
}
