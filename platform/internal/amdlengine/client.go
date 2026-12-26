// Package amdlengine integrates the platform with an operator-configured AMDL
// engine over its HTTP API. Apple protocol, account and DRM state stay in AMDL.
package amdlengine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// ID is the existing source-mapping identity used by catalog and guest lookup.
	ID = "apple_music"
	// SourceKind marks bytes that can be fetched again from Apple Music.
	SourceKind = "apple_music"
	// ALACProfileID is installed by migration 007 for this provider.
	ALACProfileID = "prf_alac_lossless"
)

// Client is a bounded HTTP client for the engine's public API.
type Client struct {
	base string
	http *http.Client
}

// NewClient validates an operator-supplied engine origin. Request paths never
// influence the host, and credentials in the URL are rejected.
func NewClient(rawURL string, httpClient *http.Client) (*Client, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, fmt.Errorf("amdlengine: invalid engine URL")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{base: u.Scheme + "://" + u.Host, http: httpClient}, nil
}

// APIError is an engine error envelope. Details retains structured results for
// submit handling; upstream messages are not forwarded to users.
type APIError struct {
	Status  int
	Code    string
	Details json.RawMessage
}

func (e *APIError) Error() string {
	return fmt.Sprintf("amdlengine: %s (HTTP %d)", e.Code, e.Status)
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body, out any, expected ...int) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	endpoint := c.base + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return err
	}
	want := http.StatusOK
	if len(expected) > 0 {
		want = expected[0]
	}
	if resp.StatusCode != want {
		var envelope struct {
			Error struct {
				Code    string          `json:"code"`
				Details json.RawMessage `json:"details"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &envelope)
		code := envelope.Error.Code
		if code == "" {
			code = http.StatusText(resp.StatusCode)
		}
		return &APIError{Status: resp.StatusCode, Code: code, Details: envelope.Error.Details}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("amdlengine: decode %s: %w", path, err)
	}
	return nil
}

// WrapperStatus is the engine's account/readiness projection.
type WrapperStatus struct {
	Ready          bool     `json:"ready"`
	LoggedIn       bool     `json:"logged_in"`
	Regions        []string `json:"regions"`
	LoginSupported bool     `json:"login_supported"`
}

func (c *Client) WrapperStatus(ctx context.Context) (WrapperStatus, error) {
	var out WrapperStatus
	err := c.do(ctx, http.MethodGet, "/api/v1/wrapper/status", nil, nil, &out)
	return out, err
}

// ResourceRef names an engine library record.
type ResourceRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// ResourceMark is the lookup projection of a record and its active run.
type ResourceMark struct {
	Kind        string `json:"kind"`
	ID          string `json:"id"`
	State       string `json:"state"`
	ActiveJobID string `json:"active_job_id,omitempty"`
	SongState   string `json:"song_state,omitempty"`
}

// Lookup is the authoritative catalog metadata used for local import.
type Lookup struct {
	Type        string        `json:"type"`
	Storefront  string        `json:"storefront"`
	ID          string        `json:"id"`
	TrackID     string        `json:"track_id,omitempty"`
	Title       string        `json:"title"`
	ArtistName  string        `json:"artist_name"`
	AlbumName   string        `json:"album_name"`
	AlbumID     string        `json:"album_id"`
	ArtworkURL  string        `json:"artwork_url"`
	ReleaseDate string        `json:"release_date"`
	DurationMS  int64         `json:"duration_ms"`
	Resource    *ResourceMark `json:"resource,omitempty"`
}

func (c *Client) Lookup(ctx context.Context, rawURL string) (Lookup, error) {
	var out Lookup
	err := c.do(ctx, http.MethodPost, "/api/v1/lookup", nil, map[string]string{"url": rawURL}, &out)
	return out, err
}

// AlbumTrack is the catalog position of one song.
type AlbumTrack struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ArtistName  string `json:"artist_name"`
	DiscNumber  int    `json:"disc_number"`
	TrackNumber int    `json:"track_number"`
	DurationMS  int64  `json:"duration_ms"`
}

// Album is the engine's album catalog response.
type Album struct {
	ID     string       `json:"id"`
	Tracks []AlbumTrack `json:"tracks"`
}

func (c *Client) Album(ctx context.Context, albumID, storefront string) (Album, error) {
	query := url.Values{}
	if storefront != "" {
		query.Set("storefront", storefront)
	}
	var out Album
	err := c.do(ctx, http.MethodGet, "/api/v1/albums/"+url.PathEscape(albumID), query, nil, &out)
	return out, err
}

// Job is the subset of an engine run needed by the provider.
type Job struct {
	ID       string       `json:"id"`
	Status   string       `json:"status"`
	Error    string       `json:"error,omitempty"`
	Resource *ResourceRef `json:"resource,omitempty"`
}

// SubmitError is a stable per-URL failure code.
type SubmitError struct {
	Code string `json:"code"`
}

// SubmitResult is one URL's submission outcome.
type SubmitResult struct {
	URL           string       `json:"url"`
	Status        string       `json:"status"`
	Resource      *ResourceRef `json:"resource,omitempty"`
	Job           *Job         `json:"job,omitempty"`
	ExistingJobID string       `json:"existing_job_id,omitempty"`
	Error         *SubmitError `json:"error,omitempty"`
}

// BatchSubmitResponse is the engine's batch submission response.
type BatchSubmitResponse struct {
	Accepted int            `json:"accepted"`
	Rejected int            `json:"rejected"`
	Results  []SubmitResult `json:"results"`
}

// Submit queues a URL. A 422 no_urls_accepted response still carries structured
// per-URL results and is decoded so duplicate_active can be adopted.
func (c *Client) Submit(ctx context.Context, rawURL string) (BatchSubmitResponse, error) {
	body := map[string]any{
		"urls": []string{rawURL},
		"overrides": map[string]any{
			"quality_priority": []string{"alac", "aac"},
			"lossless_format":  "alac",
		},
	}
	var out BatchSubmitResponse
	err := c.do(ctx, http.MethodPost, "/api/v1/downloads", nil, body, &out, http.StatusAccepted)
	if apiErr, ok := err.(*APIError); ok && apiErr.Status == http.StatusUnprocessableEntity && len(apiErr.Details) > 0 {
		var detailed BatchSubmitResponse
		if json.Unmarshal(apiErr.Details, &detailed) == nil && len(detailed.Results) > 0 {
			return detailed, nil
		}
	}
	return out, err
}

// ItemProgress is the engine's per-stage progress breakdown for one track.
type ItemProgress struct {
	Download float64 `json:"download"`
	Decrypt  float64 `json:"decrypt"`
	Resolved bool    `json:"resolved"`
	Remuxed  bool    `json:"remuxed"`
	Verified bool    `json:"verified"`
	Tagged   bool    `json:"tagged"`
}

// JobItem is the finished-file and live-progress projection of one track.
type JobItem struct {
	AdamID     string       `json:"adam_id"`
	Status     string       `json:"status"`
	Progress   ItemProgress `json:"progress"`
	OutputPath string       `json:"output_path,omitempty"`
	Error      string       `json:"error,omitempty"`
}

// JobDetail is one run and its track items.
type JobDetail struct {
	Job   Job       `json:"job"`
	Items []JobItem `json:"items"`
}

func (c *Client) Job(ctx context.Context, jobID string) (JobDetail, error) {
	var out JobDetail
	err := c.do(ctx, http.MethodGet, "/api/v1/downloads/"+url.PathEscape(jobID), nil, nil, &out)
	return out, err
}

// LibraryFile is one stored quality slot.
type LibraryFile struct {
	Slot       string `json:"slot"`
	AudioState string `json:"audio_state"`
	Codec      string `json:"codec"`
	FileSize   int64  `json:"file_size"`
	Path       string `json:"path"`
}

// LibraryTrack is one song and its stored files.
type LibraryTrack struct {
	SongID string        `json:"song_id"`
	Files  []LibraryFile `json:"files"`
}

// LibraryRecord is the engine's record-of-download view.
type LibraryRecord struct {
	ID     string         `json:"id"`
	Tracks []LibraryTrack `json:"tracks"`
}

func recordPath(kind, id string) (string, error) {
	var plural string
	switch kind {
	case "album", "albums":
		plural = "albums"
	case "playlist", "playlists":
		plural = "playlists"
	default:
		return "", fmt.Errorf("amdlengine: unsupported record kind %q", kind)
	}
	if id == "" {
		return "", fmt.Errorf("amdlengine: empty record id")
	}
	return "/api/v1/library/" + plural + "/" + url.PathEscape(id), nil
}

func (c *Client) LibraryRecord(ctx context.Context, kind, id string) (LibraryRecord, error) {
	path, err := recordPath(kind, id)
	if err != nil {
		return LibraryRecord{}, err
	}
	var out LibraryRecord
	err = c.do(ctx, http.MethodGet, path, nil, nil, &out)
	return out, err
}

// ResetResponse is the run created by a record reset.
type ResetResponse struct {
	Job *Job `json:"job"`
}

// Reset re-arms one song's finished or missing slots. It never selects other
// songs in the record and never deletes the previous file before replacement.
func (c *Client) Reset(ctx context.Context, kind, id, songID string) (ResetResponse, error) {
	path, err := recordPath(kind, id)
	if err != nil {
		return ResetResponse{}, err
	}
	body := map[string]any{
		"what":   "audio",
		"songs":  []string{songID},
		"states": []string{"done", "missing", "failed", "given_up"},
	}
	var out ResetResponse
	err = c.do(ctx, http.MethodPost, path+"/reset", nil, body, &out)
	return out, err
}
