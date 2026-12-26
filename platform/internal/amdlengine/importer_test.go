package amdlengine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

func newImportTestEngine(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/lookup":
			_, _ = w.Write([]byte(`{"type":"song","id":"42","title":"Irresistable","artist_name":"Blair St. Clair","album_name":"Call My Life","album_id":"album1","artwork_url":"https://is1-ssl.mzstatic.com/art/{w}x{h}bb.jpg","release_date":"2018-06-29","duration_ms":189312}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/albums/album1":
			if r.URL.Query().Get("storefront") != "" {
				t.Errorf("album read should use the engine default storefront: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"id":"album1","tracks":[{"id":"41","disc_number":1,"track_number":1},{"id":"42","disc_number":1,"track_number":2,"name":"Irresistable","duration_ms":189312}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestImporter(t *testing.T, allowGuest bool) (*Importer, *db.DB) {
	t.Helper()
	srv := newImportTestEngine(t)
	client, err := NewClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	database, _, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "platform.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return NewImporter(database, client, allowGuest), database
}

func TestImportTrackCreatesIdempotentAuthorizedCatalogRow(t *testing.T) {
	t.Parallel()
	importer, database := newTestImporter(t, true)
	ctx := context.Background()
	trackID, err := importer.ImportTrack(ctx, "https://music.apple.com/us/song/irresistible/42", "us", "42")
	if err != nil {
		t.Fatalf("ImportTrack: %v", err)
	}
	track, err := database.TrackByID(ctx, trackID)
	if err != nil {
		t.Fatal(err)
	}
	if track.Title != "Irresistable" || track.Artist != "Blair St. Clair" || track.Album != "Call My Life" ||
		track.ReleaseDate != "2018-06-29" || track.DurationMS != 189312 || track.DiscNumber != 1 || track.TrackNumber != 2 {
		t.Fatalf("unexpected authoritative metadata: %+v", track)
	}
	if track.ISRC != "" {
		t.Fatalf("ISRC was fabricated: %q", track.ISRC)
	}
	if track.ArtworkURL != "https://is1-ssl.mzstatic.com/art/{w}x{h}bb.jpg" {
		t.Fatalf("authoritative artwork was not imported: %q", track.ArtworkURL)
	}
	mapping, err := database.SourceMappingByExternal(ctx, ID, SourceKind, "song:42", "us")
	if err != nil {
		t.Fatal(err)
	}
	if mapping.TrackID != trackID || mapping.CanonicalURL != "https://music.apple.com/us/song/42" || mapping.SourceRevision == "" {
		t.Fatalf("unexpected mapping: %+v", mapping)
	}
	rights, err := database.RightsForTrack(ctx, trackID)
	if err != nil {
		t.Fatal(err)
	}
	if rights.ApprovedSourceMapping != mapping.ID {
		t.Fatalf("rights do not point at approved mapping: %+v", rights)
	}
	policy, err := database.RightsPolicyByID(ctx, rights.PolicyID)
	if err != nil {
		t.Fatal(err)
	}
	if policy.Status != domain.RightsApproved || !policy.AllowedWeb || !policy.AllowGuestDownload || policy.AllowedTelegram {
		t.Fatalf("unexpected rights policy: %+v", policy)
	}

	again, err := importer.ImportTrack(ctx, "https://music.apple.com/us/song/irresistible/42", "us", "42")
	if err != nil {
		t.Fatal(err)
	}
	if again != trackID {
		t.Fatalf("second import id = %s, want %s", again, trackID)
	}
	var tracks, mappings, policies int
	for table, target := range map[string]*int{"tracks": &tracks, "source_mappings": &mappings, "rights_policies": &policies} {
		if err := database.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	if tracks != 1 || mappings != 1 || policies != 1 {
		t.Fatalf("import was not idempotent: tracks=%d mappings=%d policies=%d", tracks, mappings, policies)
	}
}

func TestImportTrackKeepsGuestGrantClosedWhenNotOptedIn(t *testing.T) {
	t.Parallel()
	importer, database := newTestImporter(t, false)
	trackID, err := importer.ImportTrack(context.Background(), "https://music.apple.com/us/song/irresistible/42", "us", "42")
	if err != nil {
		t.Fatal(err)
	}
	rights, err := database.RightsForTrack(context.Background(), trackID)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := database.RightsPolicyByID(context.Background(), rights.PolicyID)
	if err != nil {
		t.Fatal(err)
	}
	if !policy.AllowedWeb || policy.AllowGuestDownload {
		t.Fatalf("guest grant widened without opt-in: %+v", policy)
	}
}

func TestProfilesAreScopedToTheirProvider(t *testing.T) {
	t.Parallel()
	_, database := newTestImporter(t, false)
	ctx := context.Background()
	apple, err := database.ListEnabledProfilesForSource(ctx, ID)
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := database.ListEnabledProfilesForSource(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if len(apple) != 1 || apple[0].ID != ALACProfileID || apple[0].ExpectedContainer != "m4a" {
		t.Fatalf("unexpected Apple profiles: %+v", apple)
	}
	if len(fixture) != 1 || fixture[0].ID != "prf_wav_pcm" || fixture[0].ExpectedContainer != "wav" {
		t.Fatalf("unexpected fixture profiles: %+v", fixture)
	}
}
