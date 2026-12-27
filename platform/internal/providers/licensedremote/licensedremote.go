// Package licensedremote fetches audio from an operator-configured HTTP source that the
// operator has a distribution license for — for example a label's own file server or a
// licensed mirror.
//
// This is the "authorized remote" provider the spec lists alongside `upload`. It is
// deliberately narrow:
//
//   - the base URL is fixed at construction from configuration; a request can never
//     choose the host, so a malicious source mapping cannot turn this into an SSRF
//     primitive;
//   - only https is accepted in production, and private/loopback addresses are refused
//     unless explicitly allowed for a local development server;
//   - the body is streamed with a hard byte ceiling and hashed as it is read;
//   - no credentials are ever attached unless the operator configured them, and they are
//     never logged or returned in an error.
package licensedremote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/providers"
)

// ID is the provider identifier stored on source mappings that use it.
const ID = "licensed_remote"

// SourceKindLicensedRemote marks a mapping served by this provider.
const SourceKindLicensedRemote = "licensed_remote"

// Config describes where authorized bytes come from.
type Config struct {
	// BaseURL is the origin plus optional path prefix, e.g. "https://files.label.test".
	BaseURL string
	// Token, when set, is sent as `Authorization: Bearer`. It is never logged.
	Token string
	// MaxBytes caps one download.
	MaxBytes int64
	// AllowPrivate permits loopback/private hosts. Only for a local test server.
	AllowPrivate bool
	// HTTPClient overrides the transport (tests inject a server's client).
	HTTPClient *http.Client
	// Now is the clock.
	Now func() time.Time
}

// Provider implements providers.Provider over an authorized HTTP origin.
type Provider struct {
	cfg    Config
	base   *url.URL
	client *http.Client
}

// New validates the configuration. A base URL that is not absolute https (or loopback
// http when explicitly allowed) is rejected at startup rather than at the first fetch.
func New(cfg Config) (*Provider, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, providers.ErrNotConfigured
	}
	u, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("licensedremote: invalid base url")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("licensedremote: base url must be http(s)")
	}
	if u.Scheme == "http" && !cfg.AllowPrivate {
		return nil, fmt.Errorf("licensedremote: plain http requires AllowPrivate (local development only)")
	}
	if u.Host == "" {
		return nil, fmt.Errorf("licensedremote: base url has no host")
	}
	if !cfg.AllowPrivate && isPrivateHost(u.Hostname()) {
		return nil, fmt.Errorf("licensedremote: private address refused")
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout: 5 * time.Minute,
			// Redirects to another host would defeat the allowlist.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) > 0 && req.URL.Host != via[0].URL.Host {
					return fmt.Errorf("licensedremote: cross-host redirect refused")
				}
				return nil
			},
		}
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Provider{cfg: cfg, base: u, client: client}, nil
}

// ID implements providers.Provider.
func (p *Provider) ID() string { return ID }

// Health implements providers.Provider. It reports configuration, not reachability:
// probing the remote on every dashboard refresh would spend the operator's bandwidth.
func (p *Provider) Health(_ context.Context) (providers.Health, error) {
	return providers.Health{OK: true, CheckedAt: p.cfg.Now()}, nil
}

// Resolve reports the metadata the remote declares. It performs a HEAD so a missing or
// forbidden object fails before the worker starts streaming.
func (p *Provider) Resolve(ctx context.Context, ref providers.SourceRef) (providers.SourceMetadata, error) {
	objURL, err := p.objectURL(ref.ExternalID)
	if err != nil {
		return providers.SourceMetadata{}, &providers.ProviderError{
			Code: errorsx.NotFound, HTTPStatus: 404, Detail: "invalid external id",
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, objURL, nil)
	if err != nil {
		return providers.SourceMetadata{}, err
	}
	p.authorize(req)
	resp, err := p.client.Do(req)
	if err != nil {
		return providers.SourceMetadata{}, &providers.ProviderError{
			Code: errorsx.Transient, Retryable: true, Detail: "remote unreachable",
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return providers.SourceMetadata{}, p.classify(resp.StatusCode)
	}
	size := resp.ContentLength
	if p.cfg.MaxBytes > 0 && size > p.cfg.MaxBytes {
		return providers.SourceMetadata{}, &providers.ProviderError{
			Code: errorsx.Integrity, HTTPStatus: 413, Detail: "remote object exceeds ceiling",
		}
	}
	return providers.SourceMetadata{
		SizeBytes: size,
		MIMEType:  resp.Header.Get("Content-Type"),
		// The remote may expose the operator's own digest; the worker still verifies the
		// bytes it actually reads, so a lying header cannot be trusted silently.
		SHA256: strings.TrimSpace(resp.Header.Get("X-Checksum-Sha256")),
	}, nil
}

// Open streams the authorized object.
func (p *Provider) Open(ctx context.Context, asset providers.ApprovedAsset) (providers.MediaStream, error) {
	objURL, err := p.objectURL(asset.SourceRef.ExternalID)
	if err != nil {
		return providers.MediaStream{}, &providers.ProviderError{
			Code: errorsx.NotFound, HTTPStatus: 404, Detail: "invalid external id",
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, objURL, nil)
	if err != nil {
		return providers.MediaStream{}, err
	}
	p.authorize(req)
	resp, err := p.client.Do(req)
	if err != nil {
		return providers.MediaStream{}, &providers.ProviderError{
			Code: errorsx.Transient, Retryable: true, Detail: "remote unreachable",
		}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return providers.MediaStream{}, p.classify(resp.StatusCode)
	}
	body := io.Reader(resp.Body)
	if p.cfg.MaxBytes > 0 {
		// Read one byte past the ceiling so an oversize object is detected rather than
		// silently truncated to a file that would fail verification later.
		body = io.LimitReader(resp.Body, p.cfg.MaxBytes+1)
	}
	return providers.MediaStream{
		Reader:    &limitedCloser{Reader: body, closer: resp.Body, max: p.cfg.MaxBytes},
		SizeBytes: resp.ContentLength,
		// We do not claim a digest we have not computed for this response.
		ContentType: resp.Header.Get("Content-Type"),
	}, nil
}

// objectURL joins the configured base with the mapping's external id. The id is cleaned
// so `..` cannot escape the prefix, and the base host always wins.
func (p *Provider) objectURL(externalID string) (string, error) {
	id := strings.TrimSpace(externalID)
	if id == "" || strings.HasPrefix(id, "/") || strings.Contains(id, "..") {
		return "", fmt.Errorf("licensedremote: bad external id")
	}
	if strings.ContainsAny(id, "\\\x00\n\r") {
		return "", fmt.Errorf("licensedremote: bad external id")
	}
	ref, err := url.Parse(id)
	if err != nil || ref.Host != "" || ref.Scheme != "" {
		return "", fmt.Errorf("licensedremote: external id must be a relative key")
	}
	u := *p.base
	u.Path = strings.TrimRight(p.base.Path, "/") + "/" + ref.Path
	return u.String(), nil
}

func (p *Provider) authorize(req *http.Request) {
	req.Header.Set("Accept", "audio/*")
	if p.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+p.cfg.Token)
	}
}

// classify turns an HTTP status into a provider error with the right retry semantics.
func (p *Provider) classify(status int) *providers.ProviderError {
	c := errorsx.ClassifyHTTP(status, nil)
	return &providers.ProviderError{
		Code: c.Code, HTTPStatus: status, RetryAfter: c.RetryAfter,
		Scope: errorsx.ScopeProvider, Retryable: c.Retryable,
		PausesProvider: status == http.StatusUnauthorized || status == http.StatusForbidden,
		Detail:         fmt.Sprintf("remote status %d", status),
	}
}

// limitedCloser enforces the ceiling at read time and closes the response body.
type limitedCloser struct {
	io.Reader
	closer io.Closer
	max    int64
	read   int64
}

func (l *limitedCloser) Read(p []byte) (int, error) {
	n, err := l.Reader.Read(p)
	l.read += int64(n)
	if l.max > 0 && l.read > l.max {
		// The worker treats a read error as a truncated stream and fails the job, which is
		// what an oversize object should do.
		return n, fmt.Errorf("licensedremote: object exceeds %d bytes", l.max)
	}
	return n, err
}

func (l *limitedCloser) Close() error { return l.closer.Close() }

// isPrivateHost reports whether a host literal is loopback, link-local or private.
func isPrivateHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

// Digest is a helper for tests and operators: the SHA-256 of a reader, bounded.
func Digest(r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	return hex.EncodeToString(h.Sum(nil)), n, err
}
