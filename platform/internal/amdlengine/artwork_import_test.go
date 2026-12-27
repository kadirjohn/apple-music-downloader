package amdlengine

import (
	"context"
	"testing"
)

func TestImportTrackBackfillsArtworkOmittedByOlderImport(t *testing.T) {
	t.Parallel()
	importer, database := newTestImporter(t, true)
	ctx := context.Background()
	trackID, err := importer.ImportTrack(ctx, "https://music.apple.com/us/song/irresistible/42", "us", "42")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.SQL.ExecContext(ctx, `UPDATE tracks SET artwork_url = '' WHERE id = ?`, trackID); err != nil {
		t.Fatal(err)
	}

	again, err := importer.ImportTrack(ctx, "https://music.apple.com/us/song/irresistible/42", "us", "42")
	if err != nil {
		t.Fatalf("backfill import: %v", err)
	}
	if again != trackID {
		t.Fatalf("backfill changed track identity: %s != %s", again, trackID)
	}
	track, err := database.TrackByID(ctx, trackID)
	if err != nil {
		t.Fatal(err)
	}
	if track.ArtworkURL != "https://is1-ssl.mzstatic.com/art/{w}x{h}bb.jpg" {
		t.Fatalf("artwork was not backfilled: %q", track.ArtworkURL)
	}
}
