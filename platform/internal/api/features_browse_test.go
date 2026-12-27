package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/amdlengine"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

const artTemplate = `https://is1.mzstatic.com/a/{w}x{h}bb.jpg`

type browseEngine struct {
	mu   sync.Mutex
	seen []string
}

func (e *browseEngine) requests() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.seen...)
}

func (e *browseEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	e.seen = append(e.seen, r.URL.RequestURI())
	e.mu.Unlock()
	hit := func(id string) string {
		return `{"id":"` + id + `","url":"https://music.apple.com/us/x/` + id + `","name":"N` + id + `","artwork_url":"` + artTemplate + `"}`
	}
	var body string
	switch {
	case r.URL.Path == "/api/v1/search":
		body = `{"term":"q","storefront":"us","songs":{"items":[` + hit("1") + `]},"albums":{"items":[` + hit("2") + `]},` +
			`"playlists":{"items":[` + hit("pl.abc") + `]},"artists":{"items":[` + hit("4") + `]}}`
	case r.URL.Path == "/api/v1/search/suggestions":
		body = `{"term":"q","storefront":"us","suggestions":["a","b","c","d"]}`
	case r.URL.Path == "/api/v1/albums/404":
		w.WriteHeader(http.StatusNotFound)
		body = `{"error":{"code":"not_found"}}`
	case strings.HasPrefix(r.URL.Path, "/api/v1/albums/"), strings.HasPrefix(r.URL.Path, "/api/v1/playlists/"):
		body = `{"storefront":"us","id":"9","title":"T","track_count":1,"artwork_url":"` + artTemplate + `",` +
			`"resource":{"state":"done"},"tracks":[{"id":"1","url":"u","name":"S","disc_number":1,"track_number":1,"state":"done","artwork_url":"` + artTemplate + `"}]}`
	case strings.HasPrefix(r.URL.Path, "/api/v1/artists/"):
		body = `{"storefront":"us","artist":` + hit("4") + `,"include":"singles","sections":[{"id":"singles","label":"Singles & EPs","count":1}],` +
			`"albums":{"items":[` + hit("2") + `],"next_offset":50}}`
	default:
		w.WriteHeader(http.StatusInternalServerError)
	}
	_, _ = io.WriteString(w, body)
}

func newBrowseEnv(t *testing.T) (*testenv.GuestEnv, *browseEngine, *http.Client) {
	t.Helper()
	engine := &browseEngine{}
	upstream := httptest.NewServer(engine)
	t.Cleanup(upstream.Close)
	client, err := amdlengine.NewClient(upstream.URL, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	g := testenv.NewGuest(t, domain.PresetDownloadOnly)
	g.EnableGuest(t, 10, 5)
	g.API.Engine = client
	g.API.GuestLinks = true
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return g, engine, &http.Client{Jar: jar}
}

func browseGet(t *testing.T, c *http.Client, url string) (int, string) {
	t.Helper()
	res, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(data)
}

func TestGuestCatalogBrowseResolvesArtwork(t *testing.T) {
	t.Parallel()
	g, engine, c := newBrowseEnv(t)
	base := g.Server.URL + "/api/platform/v1/guest"
	for _, path := range []string{"/albums/9?storefront=tr", "/playlists/pl.u-abc", "/artists/4/albums?include=singles"} {
		status, body := browseGet(t, c, base+path)
		if status != http.StatusOK {
			t.Fatalf("%s: status %d: %s", path, status, body)
		}
		if !strings.Contains(body, "600x600bb.jpg") || strings.Contains(body, "{w}") {
			t.Errorf("%s: artwork not resolved: %s", path, body)
		}
		if strings.Contains(body, `"state"`) || strings.Contains(body, `"resource"`) {
			t.Errorf("%s: engine library state leaked: %s", path, body)
		}
	}
	seen := strings.Join(engine.requests(), " ")
	for _, want := range []string{"/api/v1/albums/9?storefront=tr", "/api/v1/playlists/pl.u-abc", "/api/v1/artists/4/albums?include=singles&limit=50"} {
		if !strings.Contains(seen, want) {
			t.Errorf("engine did not receive %q: %s", want, seen)
		}
	}
	if status, _ := browseGet(t, c, base+"/albums/404"); status != http.StatusNotFound {
		t.Errorf("missing album: status %d, want 404", status)
	}
}

func TestCatalogBrowseRejectsBadInput(t *testing.T) {
	t.Parallel()
	g, engine, c := newBrowseEnv(t)
	member := newFullEnv(t)
	bad := []string{
		"/albums/abc",
		"/albums/123456789012345678901",
		"/albums/9?storefront=usa",
		"/playlists/p.personal",
		"/playlists/pl.",
		"/artists/abc/albums",
		"/artists/4/albums?include=raw",
		"/artists/4/albums?include=music_videos",
	}
	for _, path := range bad {
		if status, body := browseGet(t, c, g.Server.URL+"/api/platform/v1/guest"+path); status != http.StatusBadRequest {
			t.Errorf("guest %s: status %d, want 400: %s", path, status, body)
		}
		if status, body := browseGet(t, member.client, member.url+"/catalog"+path); status != http.StatusBadRequest {
			t.Errorf("member %s: status %d, want 400: %s", path, status, body)
		}
	}
	if seen := engine.requests(); len(seen) != 0 {
		t.Errorf("rejected input reached the engine: %v", seen)
	}
	if status, _ := browseGet(t, &http.Client{}, member.url+"/catalog/albums/9"); status != http.StatusUnauthorized {
		t.Errorf("anonymous member route: status %d, want 401", status)
	}
}

func TestGuestCatalogBrowseClosedWithoutLinks(t *testing.T) {
	t.Parallel()
	g, engine, c := newBrowseEnv(t)
	g.API.GuestLinks = false
	if status, body := browseGet(t, c, g.Server.URL+"/api/platform/v1/guest/albums/9"); status != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503: %s", status, body)
	}
	if seen := engine.requests(); len(seen) != 0 {
		t.Errorf("engine was called: %v", seen)
	}
}

func TestGuestLiveSearchGroupsAndSuggestionCap(t *testing.T) {
	t.Parallel()
	g, engine, c := newBrowseEnv(t)
	base := g.Server.URL + "/api/platform/v1/guest"

	status, body := browseGet(t, c, base+"/suggestions?q=ab")
	var suggest struct{ Suggestions []string }
	if err := json.Unmarshal([]byte(body), &suggest); err != nil || status != http.StatusOK || len(suggest.Suggestions) != 3 {
		t.Fatalf("suggestions: status %d, body %s", status, body)
	}

	sreq, err := http.NewRequest(http.MethodPost, base+"/session", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	sreq.Header.Set("Content-Type", "application/json")
	sreq.Header.Set("X-AMDL-Client", "web")
	res, err := c.Do(sreq)
	if err != nil {
		t.Fatal(err)
	}
	var session struct {
		CSRF string `json:"csrf_token"`
	}
	err = json.NewDecoder(res.Body).Decode(&session)
	res.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/live-search", strings.NewReader(`{"query":"q"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-AMDL-Client", "web")
	req.Header.Set("X-CSRF-Token", session.CSRF)
	res, err = c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]json.RawMessage
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("live search: status %d: %v", res.StatusCode, err)
	}
	for key, id := range map[string]string{"results": "1", "albums": "2", "playlists": "pl.abc", "artists": "4"} {
		if !strings.Contains(string(out[key]), `"apple_id":"`+id+`"`) || !strings.Contains(string(out[key]), "600x600bb.jpg") {
			t.Errorf("%s = %s", key, out[key])
		}
	}
	if seen := strings.Join(engine.requests(), " "); !strings.Contains(seen, "types=songs%2Calbums%2Cplaylists%2Cartists") {
		t.Errorf("search types not requested: %s", seen)
	}
}
