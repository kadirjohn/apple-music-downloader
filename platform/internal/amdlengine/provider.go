package amdlengine

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/providers"
)

var songIDPattern = regexp.MustCompile(`^[0-9]{1,20}$`)

// ProviderConfig configures the HTTP provider and its shared-filesystem root.
type ProviderConfig struct {
	Client            *Client
	LibraryRoot       string
	PollInterval      time.Duration
	HeartbeatInterval time.Duration
	WaitTimeout       time.Duration
	Now               func() time.Time
}

// Provider implements providers.Provider using an existing AMDL engine.
type Provider struct {
	client            *Client
	libraryRoot       string
	pollInterval      time.Duration
	heartbeatInterval time.Duration
	waitTimeout       time.Duration
	now               func() time.Time
}

// NewProvider validates the shared library root. Engine output paths are accepted
// only beneath this root, after symlink resolution.
func NewProvider(cfg ProviderConfig) (*Provider, error) {
	if cfg.Client == nil || strings.TrimSpace(cfg.LibraryRoot) == "" {
		return nil, providers.ErrNotConfigured
	}
	root, err := filepath.Abs(cfg.LibraryRoot)
	if err != nil {
		return nil, err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("amdlengine: library root: %w", err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("amdlengine: library root is not a directory")
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 500 * time.Millisecond
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 15 * time.Second
	}
	if cfg.WaitTimeout <= 0 {
		cfg.WaitTimeout = 10 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Provider{
		client: cfg.Client, libraryRoot: root, pollInterval: cfg.PollInterval,
		heartbeatInterval: cfg.HeartbeatInterval, waitTimeout: cfg.WaitTimeout, now: cfg.Now,
	}, nil
}

// ID implements providers.Provider.
func (p *Provider) ID() string { return ID }

// Health reports engine readiness without exposing account details.
func (p *Provider) Health(ctx context.Context) (providers.Health, error) {
	h := providers.Health{CheckedAt: p.now()}
	status, err := p.client.WrapperStatus(ctx)
	if err != nil {
		h.Detail = "unreachable"
		return h, nil
	}
	if !status.Ready || !status.LoggedIn {
		h.Detail = "login_required"
		return h, nil
	}
	h.OK = true
	return h, nil
}

// Resolve reads authoritative catalog metadata without creating a download job.
func (p *Provider) Resolve(ctx context.Context, ref providers.SourceRef) (providers.SourceMetadata, error) {
	_, rawURL, err := songURL(ref)
	if err != nil {
		return providers.SourceMetadata{}, err
	}
	lookup, err := p.client.Lookup(ctx, rawURL)
	if err != nil {
		return providers.SourceMetadata{}, classifyError(err)
	}
	return providers.SourceMetadata{
		SizeBytes: -1, MIMEType: "audio/mp4", Codec: "alac", Container: "m4a",
		DurationMS: lookup.DurationMS,
	}, nil
}

// Open submits or adopts an engine run, waits in the acquisition worker, then
// streams the finished track from the operator-approved shared library root.
func (p *Provider) Open(ctx context.Context, asset providers.ApprovedAsset) (providers.MediaStream, error) {
	songID, rawURL, err := songURL(asset.SourceRef)
	if err != nil {
		return providers.MediaStream{}, err
	}
	waitCtx, cancel := context.WithTimeout(ctx, p.waitTimeout)
	defer cancel()
	resource, jobID, err := p.ensureJob(waitCtx, rawURL)
	if err != nil {
		return providers.MediaStream{}, err
	}
	if jobID != "" {
		if err := p.waitJob(waitCtx, jobID, songID); err != nil {
			return providers.MediaStream{}, err
		}
	}
	return p.openTrack(waitCtx, resource, songID, true)
}

func songURL(ref providers.SourceRef) (string, string, error) {
	id := strings.TrimPrefix(strings.TrimSpace(ref.ExternalID), "song:")
	if id == strings.TrimSpace(ref.ExternalID) || !songIDPattern.MatchString(id) {
		return "", "", &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: 404, Detail: "invalid Apple song id"}
	}
	storefront := strings.ToLower(strings.TrimSpace(ref.Storefront))
	if len(storefront) != 2 || storefront < "aa" || storefront > "zz" {
		return "", "", &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: 404, Detail: "invalid storefront"}
	}
	for _, r := range storefront {
		if r < 'a' || r > 'z' {
			return "", "", &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: 404, Detail: "invalid storefront"}
		}
	}
	u := url.URL{Scheme: "https", Host: "music.apple.com", Path: "/" + storefront + "/song/" + id}
	return id, u.String(), nil
}

// ensureJob submits idempotently until the engine names a run or reports that
// the record is already complete. Pending resolution and queue waiting are
// retried inside the worker, never in an HTTP admission handler.
func (p *Provider) ensureJob(ctx context.Context, rawURL string) (*ResourceRef, string, error) {
	var resource *ResourceRef
	lastBeat := p.now()
	for {
		batch, err := p.client.Submit(ctx, rawURL)
		if err != nil {
			return nil, "", classifyError(err)
		}
		if len(batch.Results) == 0 {
			return nil, "", &providers.ProviderError{Code: errorsx.Internal, Detail: "empty submit response"}
		}
		result := batch.Results[0]
		if result.Resource != nil {
			resource = result.Resource
		}
		if result.Job != nil && result.Job.Resource != nil {
			resource = result.Job.Resource
		}
		switch result.Status {
		case "accepted":
			if result.Job != nil && result.Job.ID != "" {
				return resource, result.Job.ID, nil
			}
		case "pending":
			// The resolver has not created the record yet; submit again shortly.
		case "duplicate_active":
			jobID := result.ExistingJobID
			if jobID == "" && result.Job != nil {
				jobID = result.Job.ID
			}
			if jobID == "" {
				return nil, "", &providers.ProviderError{Code: errorsx.Internal, Detail: "duplicate without job id"}
			}
			return resource, jobID, nil
		case "already_downloaded":
			return resource, "", nil
		case "queue_full":
			return nil, "", classifyAPI(503, "queue_full")
		case "invalid":
			code := "invalid_url"
			if result.Error != nil && result.Error.Code != "" {
				code = result.Error.Code
			}
			return nil, "", classifyAPI(422, code)
		case "error":
			code := "store_error"
			if result.Error != nil && result.Error.Code != "" {
				code = result.Error.Code
			}
			return nil, "", classifyAPI(500, code)
		default:
			return nil, "", &providers.ProviderError{Code: errorsx.Internal, Detail: "unknown submit status"}
		}
		if err := p.waitTurn(ctx, &lastBeat); err != nil {
			return nil, "", err
		}
	}
}

func (p *Provider) waitJob(ctx context.Context, jobID, songID string) error {
	lastBeat := p.now()
	for {
		detail, err := p.client.Job(ctx, jobID)
		if err != nil {
			return classifyError(err)
		}
		switch detail.Job.Status {
		case "completed":
			for _, item := range detail.Items {
				if item.AdamID != songID {
					continue
				}
				switch item.Status {
				case "completed", "skipped_existing":
					return nil
				case "failed", "cancelled", "unavailable":
					return &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: 404, Detail: "track " + item.Status}
				}
			}
			// Some engine versions omit items after finalization; the library
			// record remains authoritative for the finished path.
			return nil
		case "failed":
			return &providers.ProviderError{Code: errorsx.Transient, Retryable: true, Detail: "engine job failed"}
		case "cancelled":
			return &providers.ProviderError{Code: errorsx.Internal, Detail: "engine job cancelled"}
		case "queued":
			providers.ReportProgress(ctx, 0.04, "resolving")
		case "running":
			pct, stage := jobItemProgress(detail.Items, songID)
			providers.ReportProgress(ctx, pct, stage)
		default:
			return &providers.ProviderError{Code: errorsx.Internal, Detail: "unknown job status"}
		}
		if err := p.waitTurn(ctx, &lastBeat); err != nil {
			return err
		}
	}
}

func jobItemProgress(items []JobItem, songID string) (float64, string) {
	for _, item := range items {
		if item.AdamID != songID {
			continue
		}
		pr := item.Progress
		if pr.Tagged {
			return 0.94, "packaging"
		}
		if pr.Verified {
			return 0.91, "packaging"
		}
		if pr.Remuxed {
			return 0.88, "packaging"
		}
		if pr.Decrypt > 0 || item.Status == "decrypting" {
			d := pr.Decrypt
			if d > 1 {
				d = 1
			}
			return 0.70 + 0.16*d, "decrypting"
		}
		if pr.Download > 0 || item.Status == "downloading" {
			d := pr.Download
			if d > 1 {
				d = 1
			}
			return 0.08 + 0.62*d, "downloading"
		}
		if pr.Resolved {
			return 0.07, "resolving"
		}
	}
	return 0.05, "resolving"
}

func (p *Provider) waitTurn(ctx context.Context, lastBeat *time.Time) error {
	timer := time.NewTimer(p.pollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
	}
	if p.now().Sub(*lastBeat) >= p.heartbeatInterval {
		if err := providers.Heartbeat(ctx); err != nil {
			return err
		}
		*lastBeat = p.now()
	}
	return nil
}

// openTrack reads the record rather than reconstructing a path. A file deleted
// outside AMDL can still be marked done, so one targeted reset is allowed.
func (p *Provider) openTrack(ctx context.Context, resource *ResourceRef, songID string, allowReset bool) (providers.MediaStream, error) {
	if resource == nil {
		return providers.MediaStream{}, &providers.ProviderError{Code: errorsx.Internal, Detail: "missing record resource"}
	}
	record, err := p.client.LibraryRecord(ctx, resource.Kind, resource.ID)
	if err != nil {
		return providers.MediaStream{}, classifyError(err)
	}
	for _, track := range record.Tracks {
		if track.SongID != songID {
			continue
		}
		var candidate *LibraryFile
		for i := range track.Files {
			file := &track.Files[i]
			if file.Path == "" {
				continue
			}
			if candidate == nil || file.Slot == "main" {
				candidate = file
			}
			if file.Slot == "main" {
				break
			}
		}
		if candidate != nil {
			stream, openErr := p.openFile(candidate.Path)
			if openErr == nil {
				return stream, nil
			}
			if !errors.Is(openErr, os.ErrNotExist) || !allowReset {
				return providers.MediaStream{}, openErr
			}
		}
		if !allowReset {
			break
		}
		reset, resetErr := p.client.Reset(ctx, resource.Kind, resource.ID, songID)
		if resetErr != nil {
			return providers.MediaStream{}, classifyError(resetErr)
		}
		if reset.Job == nil || reset.Job.ID == "" {
			return providers.MediaStream{}, &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: 404, Detail: "track file unavailable"}
		}
		if err := p.waitJob(ctx, reset.Job.ID, songID); err != nil {
			return providers.MediaStream{}, err
		}
		return p.openTrack(ctx, resource, songID, false)
	}
	return providers.MediaStream{}, &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: 404, Detail: "track file unavailable"}
}

func (p *Provider) openFile(path string) (providers.MediaStream, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return providers.MediaStream{}, err
	}
	rel, err := filepath.Rel(p.libraryRoot, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return providers.MediaStream{}, &providers.ProviderError{Code: errorsx.AccessDenied, HTTPStatus: 403, Detail: "engine path outside library root"}
	}
	file, err := os.Open(resolved)
	if err != nil {
		return providers.MediaStream{}, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return providers.MediaStream{}, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 {
		file.Close()
		return providers.MediaStream{}, &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: 404, Detail: "invalid media file"}
	}
	return providers.MediaStream{Reader: file, SizeBytes: info.Size(), ContentType: contentType(resolved)}, nil
}

func contentType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".flac":
		return "audio/flac"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	default:
		return "audio/mp4"
	}
}

func classifyError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return classifyAPI(apiErr.Status, apiErr.Code)
	}
	return &providers.ProviderError{Code: errorsx.Transient, Retryable: true, Detail: "engine unreachable"}
}

func classifyAPI(status int, code string) *providers.ProviderError {
	switch code {
	case "decryptor_unavailable", "authentication_failed", "session_expired", "reauth_required", "wrapper_unavailable":
		return &providers.ProviderError{Code: errorsx.AuthRequired, HTTPStatus: status, PausesProvider: true, Detail: code}
	case "queue_full", "upstream_rate_limited":
		c := errorsx.ClassifyHTTP(429, nil)
		return &providers.ProviderError{Code: c.Code, HTTPStatus: status, Retryable: true, RetryAfter: c.RetryAfter, Detail: code}
	case "catalog_not_found", "invalid_url", "unsupported_input", "job_not_found":
		return &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: status, Detail: code}
	}
	c := errorsx.ClassifyHTTP(status, nil)
	return &providers.ProviderError{
		Code: c.Code, HTTPStatus: status, Retryable: c.Retryable,
		RetryAfter: c.RetryAfter, PausesProvider: c.PausesProvider, Detail: code,
	}
}

var _ providers.Provider = (*Provider)(nil)
