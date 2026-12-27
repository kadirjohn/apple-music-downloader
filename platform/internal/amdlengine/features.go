package amdlengine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// CatalogSong is one song hit from the engine's live Apple Music catalog search.
type CatalogSong struct {
	ID                 string   `json:"id"`
	Type               string   `json:"type"`
	Name               string   `json:"name"`
	URL                string   `json:"url"`
	ArtworkURL         string   `json:"artwork_url,omitempty"`
	ArtistName         string   `json:"artist_name,omitempty"`
	AlbumName          string   `json:"album_name,omitempty"`
	AlbumID            string   `json:"album_id,omitempty"`
	ArtistID           string   `json:"artist_id,omitempty"`
	Genre              string   `json:"genre,omitempty"`
	TrackCount         int      `json:"track_count,omitempty"`
	ReleaseKind        string   `json:"release_kind,omitempty"`
	LyricSnippet       string   `json:"lyric_snippet,omitempty"`
	ReleaseDate        string   `json:"release_date,omitempty"`
	DurationMS         int64    `json:"duration_ms,omitempty"`
	ContentRating      string   `json:"content_rating,omitempty"`
	AppleDigitalMaster bool     `json:"apple_digital_master,omitempty"`
	AudioTraits        []string `json:"audio_traits,omitempty"`
}

// CatalogHit is an album, playlist or artist hit: upstream uses one hit shape
// for every type.
type CatalogHit = CatalogSong

// CatalogSearchGroup is a paged hit group returned by GET /api/v1/search.
type CatalogSearchGroup struct {
	Items      []CatalogSong `json:"items"`
	NextOffset int           `json:"next_offset,omitempty"`
}

// CatalogSearchResponse is GET /api/v1/search without music videos.
type CatalogSearchResponse struct {
	Term       string              `json:"term"`
	Storefront string              `json:"storefront"`
	Songs      *CatalogSearchGroup `json:"songs,omitempty"`
	Albums     *CatalogSearchGroup `json:"albums,omitempty"`
	Playlists  *CatalogSearchGroup `json:"playlists,omitempty"`
	Artists    *CatalogSearchGroup `json:"artists,omitempty"`
}

// SuggestionsResponse is returned by GET /api/v1/search/suggestions.
type SuggestionsResponse struct {
	Term        string   `json:"term"`
	Storefront  string   `json:"storefront"`
	Suggestions []string `json:"suggestions"`
}

// SearchCatalog queries the live Apple Music catalog for songs, albums,
// playlists and artists. limit applies to each group.
func (c *Client) SearchCatalog(ctx context.Context, term, storefront string, limit int) (CatalogSearchResponse, error) {
	if limit <= 0 || limit > 25 {
		limit = 12
	}
	q := url.Values{}
	q.Set("term", term)
	q.Set("types", "songs,albums,playlists,artists")
	q.Set("limit", strconv.Itoa(limit))
	if strings.TrimSpace(storefront) != "" {
		q.Set("storefront", strings.TrimSpace(storefront))
	}
	var out CatalogSearchResponse
	err := c.do(ctx, http.MethodGet, "/api/v1/search", q, nil, &out)
	return out, err
}

// CatalogTrack is one song of an album or playlist.
type CatalogTrack struct {
	ID                 string   `json:"id"`
	Kind               string   `json:"kind,omitempty"`
	URL                string   `json:"url"`
	DiscNumber         int      `json:"disc_number"`
	TrackNumber        int      `json:"track_number"`
	Name               string   `json:"name"`
	ArtistName         string   `json:"artist_name,omitempty"`
	AlbumName          string   `json:"album_name,omitempty"`
	ArtworkURL         string   `json:"artwork_url,omitempty"`
	DurationMS         int64    `json:"duration_ms,omitempty"`
	ContentRating      string   `json:"content_rating,omitempty"`
	AppleDigitalMaster bool     `json:"apple_digital_master,omitempty"`
	AudioTraits        []string `json:"audio_traits,omitempty"`
}

// CatalogAlbum is GET /api/v1/albums/{id}; playlists answer in the same shape.
// The engine's library state fields are deliberately not decoded.
type CatalogAlbum struct {
	Storefront         string         `json:"storefront"`
	ID                 string         `json:"id"`
	URL                string         `json:"url"`
	Title              string         `json:"title"`
	ArtistName         string         `json:"artist_name,omitempty"`
	ArtistID           string         `json:"artist_id,omitempty"`
	ArtworkURL         string         `json:"artwork_url,omitempty"`
	ReleaseDate        string         `json:"release_date,omitempty"`
	Genre              string         `json:"genre,omitempty"`
	TrackCount         int            `json:"track_count"`
	DiscCount          int            `json:"disc_count,omitempty"`
	ContentRating      string         `json:"content_rating,omitempty"`
	AppleDigitalMaster bool           `json:"apple_digital_master,omitempty"`
	AudioTraits        []string       `json:"audio_traits,omitempty"`
	Tracks             []CatalogTrack `json:"tracks"`
}

// ArtistSection is one non-empty native Apple Music artist shelf.
type ArtistSection struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Count int    `json:"count"`
}

// ArtistDiscography is GET /api/v1/artists/{id}/albums.
type ArtistDiscography struct {
	Storefront string             `json:"storefront"`
	Artist     *CatalogHit        `json:"artist"`
	Include    string             `json:"include,omitempty"`
	Sections   []ArtistSection    `json:"sections,omitempty"`
	Albums     CatalogSearchGroup `json:"albums"`
}

func storefrontQuery(storefront string) url.Values {
	q := url.Values{}
	if sf := strings.TrimSpace(storefront); sf != "" {
		q.Set("storefront", sf)
	}
	return q
}

// GetAlbum reads a catalog album and its tracks.
func (c *Client) GetAlbum(ctx context.Context, albumID, storefront string) (CatalogAlbum, error) {
	var out CatalogAlbum
	err := c.do(ctx, http.MethodGet, "/api/v1/albums/"+url.PathEscape(albumID), storefrontQuery(storefront), nil, &out)
	return out, err
}

// GetPlaylist reads a catalog playlist and its tracks. The engine also serves
// the operator's personal p.* playlists, so callers must pass only pl.* ids.
func (c *Client) GetPlaylist(ctx context.Context, playlistID, storefront string) (CatalogAlbum, error) {
	var out CatalogAlbum
	err := c.do(ctx, http.MethodGet, "/api/v1/playlists/"+url.PathEscape(playlistID), storefrontQuery(storefront), nil, &out)
	return out, err
}

// GetArtistAlbums reads an artist, its native shelves and one page of releases.
func (c *Client) GetArtistAlbums(ctx context.Context, artistID, storefront, include string, limit, offset int) (ArtistDiscography, error) {
	q := storefrontQuery(storefront)
	if include != "" {
		q.Set("include", include)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	var out ArtistDiscography
	err := c.do(ctx, http.MethodGet, "/api/v1/artists/"+url.PathEscape(artistID)+"/albums", q, nil, &out)
	return out, err
}

// SearchSuggestions fetches autocomplete completions from the Apple Music catalog.
func (c *Client) SearchSuggestions(ctx context.Context, term, storefront string, limit int) (SuggestionsResponse, error) {
	if limit <= 0 || limit > 10 {
		limit = 6
	}
	q := url.Values{}
	q.Set("term", term)
	q.Set("limit", strconv.Itoa(limit))
	if strings.TrimSpace(storefront) != "" {
		q.Set("storefront", strings.TrimSpace(storefront))
	}
	var out SuggestionsResponse
	err := c.do(ctx, http.MethodGet, "/api/v1/search/suggestions", q, nil, &out)
	return out, err
}

// RecognizeSignature is one encoded Shazam acoustic fingerprint window.
type RecognizeSignature struct {
	URI      string  `json:"uri"`
	SampleMS int     `json:"sample_ms"`
	StartSec float64 `json:"start_sec,omitempty"`
}

// RecognizeMatch carries Shazam's match metadata.
type RecognizeMatch struct {
	Matched      bool    `json:"matched"`
	Title        string  `json:"title,omitempty"`
	Artist       string  `json:"artist,omitempty"`
	Album        string  `json:"album,omitempty"`
	ISRC         string  `json:"isrc,omitempty"`
	AppleMusicID string  `json:"apple_music_id,omitempty"`
	CoverURL     string  `json:"cover_url,omitempty"`
	ArtworkURL   string  `json:"artwork_url,omitempty"`
	OffsetSec    float64 `json:"offset_sec,omitempty"`
}

// RecognizeResponse is returned by POST /api/v1/recognize.
type RecognizeResponse struct {
	Matched    bool           `json:"matched"`
	Storefront string         `json:"storefront,omitempty"`
	Match      RecognizeMatch `json:"match"`
	Song       *CatalogSong   `json:"song,omitempty"`
	Editions   []CatalogSong  `json:"editions,omitempty"`
}

// RecognizeSignatures sends encoded Shazam signatures to the engine.
func (c *Client) RecognizeSignatures(ctx context.Context, storefront string, sigs []RecognizeSignature) (RecognizeResponse, error) {
	body := map[string]any{
		"signatures": sigs,
	}
	if strings.TrimSpace(storefront) != "" {
		body["storefront"] = strings.TrimSpace(storefront)
	}
	var out RecognizeResponse
	err := c.do(ctx, http.MethodPost, "/api/v1/recognize", nil, body, &out)
	return out, err
}

// ALACRepairConfig is the engine's remote v2 ALAC repair setting.
type ALACRepairConfig struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
}

// GetALACRepairConfig reads the engine's current remote ALAC repair toggle and URL.
func (c *Client) GetALACRepairConfig(ctx context.Context) (ALACRepairConfig, error) {
	var raw struct {
		Config struct {
			Download struct {
				Enabled bool   `json:"alac_repair_remote_enabled"`
				URL     string `json:"alac_repair_remote_url"`
			} `json:"download"`
		} `json:"config"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/config", nil, nil, &raw); err != nil {
		return ALACRepairConfig{}, err
	}
	return ALACRepairConfig{
		Enabled: raw.Config.Download.Enabled,
		URL:     raw.Config.Download.URL,
	}, nil
}

// SetALACRepairConfig updates download.alac_repair_remote_enabled and URL on the engine.
func (c *Client) SetALACRepairConfig(ctx context.Context, enabled bool, repairURL string) (ALACRepairConfig, error) {
	var raw map[string]any
	if err := c.do(ctx, http.MethodGet, "/api/v1/config", nil, nil, &raw); err != nil {
		return ALACRepairConfig{}, err
	}
	cfg, ok := raw["config"].(map[string]any)
	if !ok {
		cfg = raw
	}
	dl, ok := cfg["download"].(map[string]any)
	if !ok {
		dl = map[string]any{}
		cfg["download"] = dl
	}
	dl["alac_repair_remote_enabled"] = enabled
	if strings.TrimSpace(repairURL) != "" {
		dl["alac_repair_remote_url"] = strings.TrimSpace(repairURL)
	}
	var updated struct {
		Config struct {
			Download struct {
				Enabled bool   `json:"alac_repair_remote_enabled"`
				URL     string `json:"alac_repair_remote_url"`
			} `json:"download"`
		} `json:"config"`
	}
	if err := c.do(ctx, http.MethodPut, "/api/v1/config", nil, cfg, &updated); err != nil {
		return ALACRepairConfig{}, err
	}
	return ALACRepairConfig{
		Enabled: updated.Config.Download.Enabled,
		URL:     updated.Config.Download.URL,
	}, nil
}

// ListLibraryAlbums fetches engine library albums (used for Admin ALAC repair & cloud uploads).
func (c *Client) ListLibraryAlbums(ctx context.Context, limit, offset int) (json.RawMessage, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := url.Values{}
	q.Set("limit", strconv.Itoa(limit))
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/api/v1/library/albums", q, nil, &out)
	return out, err
}

// RepairRecordALAC triggers remote v2 lossless ALAC repair on an engine album or playlist.
func (c *Client) RepairRecordALAC(ctx context.Context, kind, id, songID string) (json.RawMessage, error) {
	path, err := recordPath(kind, id)
	if err != nil {
		return nil, err
	}
	var body any
	if strings.TrimSpace(songID) != "" {
		body = map[string]string{"song_id": strings.TrimSpace(songID)}
	}
	var out json.RawMessage
	err = c.do(ctx, http.MethodPost, path+"/repair-alac", nil, body, &out)
	return out, err
}

// EngineAccount is the safe operator-facing view of an engine Apple Music account.
type EngineAccount struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Region       string `json:"region"`
	Enabled      bool   `json:"enabled"`
	AppleLibrary bool   `json:"apple_library"`
	State        string `json:"state"`
	NeedsLogin   bool   `json:"needs_login"`
	Default      bool   `json:"default"`
}

// ListAccounts reads the engine's configured Apple Music accounts without tokens.
func (c *Client) ListAccounts(ctx context.Context) ([]EngineAccount, error) {
	var raw struct {
		Accounts []EngineAccount `json:"accounts"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/accounts", nil, nil, &raw); err != nil {
		return nil, err
	}
	if raw.Accounts == nil {
		return []EngineAccount{}, nil
	}
	return raw.Accounts, nil
}

// CloudTracks lists an account's Apple Music Cloud Library tracks.
func (c *Client) CloudTracks(ctx context.Context, accountID string, uploadedOnly bool) (json.RawMessage, error) {
	q := url.Values{}
	q.Set("account_id", accountID)
	if uploadedOnly {
		q.Set("uploaded_only", "true")
	}
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/api/v1/cloud-library/tracks", q, nil, &out)
	return out, err
}

// CloudEditTracks edits metadata on Cloud Library tracks.
func (c *Client) CloudEditTracks(ctx context.Context, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.doRawJSON(ctx, http.MethodPatch, "/api/v1/cloud-library/tracks", body, &out, http.StatusOK)
	return out, err
}

// CloudDeleteTracks deletes tracks from the Cloud Library.
func (c *Client) CloudDeleteTracks(ctx context.Context, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.doRawJSON(ctx, http.MethodDelete, "/api/v1/cloud-library/tracks", body, &out, http.StatusOK)
	return out, err
}

// CloudUploadFile streams a multipart audio file upload straight to the engine.
func (c *Client) CloudUploadFile(ctx context.Context, contentType string, body io.Reader) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/v1/cloud-library/uploads/file", body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	// File uploads can take longer than the default 30s metadata timeout.
	uploadClient := *c.http
	if uploadClient.Timeout < 5*60*1e9 {
		uploadClient.Timeout = 5 * 60 * 1e9
	}
	resp, err := uploadClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return nil, decodeAPIError(resp.StatusCode, data)
	}
	return json.RawMessage(data), nil
}

// CloudTransferPreview previews a cross-region transfer before running it.
func (c *Client) CloudTransferPreview(ctx context.Context, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.doRawJSON(ctx, http.MethodPost, "/api/v1/cloud-library/transfers/preview", body, &out, http.StatusOK)
	return out, err
}

// CloudStartTransfer starts a cross-region Cloud Library transfer job.
func (c *Client) CloudStartTransfer(ctx context.Context, body json.RawMessage) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.doRawJSON(ctx, http.MethodPost, "/api/v1/cloud-library/transfers", body, &out, http.StatusAccepted)
	return out, err
}

// CloudListJobs lists Cloud Library upload & transfer jobs.
func (c *Client) CloudListJobs(ctx context.Context, accountID, status, kind string, limit, offset int) (json.RawMessage, error) {
	q := url.Values{}
	if accountID != "" {
		q.Set("account_id", accountID)
	}
	if status != "" {
		q.Set("status", status)
	}
	if kind != "" {
		q.Set("kind", kind)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if offset > 0 {
		q.Set("offset", strconv.Itoa(offset))
	}
	var out json.RawMessage
	err := c.do(ctx, http.MethodGet, "/api/v1/cloud-library/jobs", q, nil, &out)
	return out, err
}

// CloudCancelJob cancels an active Cloud Library job.
func (c *Client) CloudCancelJob(ctx context.Context, jobID string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/api/v1/cloud-library/jobs/"+url.PathEscape(jobID)+"/cancel", nil, nil, &out)
	return out, err
}

// CloudRetryJob retries a failed Cloud Library job.
func (c *Client) CloudRetryJob(ctx context.Context, jobID string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.do(ctx, http.MethodPost, "/api/v1/cloud-library/jobs/"+url.PathEscape(jobID)+"/retry", nil, nil, &out, http.StatusAccepted)
	return out, err
}

// CloudDeleteJob deletes a finished Cloud Library job.
func (c *Client) CloudDeleteJob(ctx context.Context, jobID string) error {
	return c.do(ctx, http.MethodDelete, "/api/v1/cloud-library/jobs/"+url.PathEscape(jobID), nil, nil, nil, http.StatusNoContent)
}

func (c *Client) doRawJSON(ctx context.Context, method, path string, body json.RawMessage, out *json.RawMessage, expected int) error {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != expected {
		return decodeAPIError(resp.StatusCode, data)
	}
	if out != nil {
		*out = json.RawMessage(data)
	}
	return nil
}

func decodeAPIError(status int, data []byte) error {
	var envelope struct {
		Error struct {
			Code    string          `json:"code"`
			Message string          `json:"message"`
			Details json.RawMessage `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &envelope)
	code := envelope.Error.Code
	if code == "" {
		code = http.StatusText(status)
	}
	if envelope.Error.Message != "" {
		return &APIError{Status: status, Code: fmt.Sprintf("%s: %s", code, envelope.Error.Message), Details: envelope.Error.Details}
	}
	return &APIError{Status: status, Code: code, Details: envelope.Error.Details}
}
