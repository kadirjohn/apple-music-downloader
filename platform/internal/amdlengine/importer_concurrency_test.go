package amdlengine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// Concurrent first imports of one unseen song all passed the pre-transaction
// lookup, then raced inside a deferred transaction: the losers read before the
// winner committed and SQLite refused their write upgrade with SQLITE_BUSY,
// which surfaced as HTTP 500. Every caller must instead get the same track.
func TestImportTrackConcurrentFirstImportsShareOneTrack(t *testing.T) {
	t.Parallel()
	const callers = 6
	var arrived sync.WaitGroup
	arrived.Add(callers)
	release := make(chan struct{})
	go func() {
		arrived.Wait()
		close(release)
	}()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/lookup":
			_, _ = w.Write([]byte(`{"type":"song","id":"42","title":"Irresistable","artist_name":"Blair St. Clair","album_name":"Call My Life","album_id":"album1","artwork_url":"https://is1-ssl.mzstatic.com/art/{w}x{h}bb.jpg","release_date":"2018-06-29","duration_ms":189312}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/albums/album1":
			// Hold every caller here so all of them reach the transaction together.
			arrived.Done()
			select {
			case <-release:
			case <-time.After(10 * time.Second):
				t.Error("callers never all reached the album read")
			}
			_, _ = w.Write([]byte(`{"id":"album1","tracks":[{"id":"42","disc_number":1,"track_number":2}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	database, _, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "platform.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	importer := NewImporter(database, client, false)

	ctx := context.Background()
	results := make([]domain.TrackID, callers)
	errs := make([]error, callers)
	var done sync.WaitGroup
	for n := 0; n < callers; n++ {
		done.Add(1)
		go func(n int) {
			defer done.Done()
			results[n], errs[n] = importer.ImportTrack(ctx, "https://music.apple.com/us/song/irresistible/42", "us", "42")
		}(n)
	}
	done.Wait()

	for n, err := range errs {
		if err != nil {
			t.Errorf("caller %d: %v", n, err)
		}
	}
	for n := 1; n < callers; n++ {
		if results[n] != results[0] {
			t.Errorf("caller %d got track %s, caller 0 got %s", n, results[n], results[0])
		}
	}
	var tracks, mappings, policies int
	for table, target := range map[string]*int{"tracks": &tracks, "source_mappings": &mappings, "rights_policies": &policies} {
		if err := database.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(target); err != nil {
			t.Fatal(err)
		}
	}
	if tracks != 1 || mappings != 1 || policies != 1 {
		t.Fatalf("concurrent import duplicated rows: tracks=%d mappings=%d policies=%d", tracks, mappings, policies)
	}
}
