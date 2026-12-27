// Package artwork serves authoritative catalog artwork through a bounded,
// same-origin proxy. Remote Apple URLs never become client-visible metadata.
package artwork

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

const (
	DefaultWidth = 640
	MinWidth     = 64
	MaxWidth     = 1200
	maxBytes     = 4 << 20
)

var (
	ErrNotFound     = errors.New("artwork not found")
	ErrInvalidWidth = errors.New("invalid artwork width")
	ErrUpstream     = errors.New("artwork upstream failed")
)

var jpgTemplateTail = regexp.MustCompile(`(\{w\}x\{h\}[a-z-]*)\.jpg$`)

// Result is one verified image response.
type Result struct {
	ContentType string
	Bytes       []byte
}

// Service loads a track's authoritative template and fetches its image.
type Service struct {
	db        *db.DB
	http      *http.Client
	allowHost func(string) bool
}

// NewService builds an Apple-CDN-confined image client.
func NewService(database *db.DB, client *http.Client) *Service {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	s := &Service{db: database, http: client, allowHost: appleArtworkHost}
	clone := *client
	previousRedirect := clone.CheckRedirect
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := s.validateRemote(req.URL); err != nil {
			return err
		}
		if previousRedirect != nil {
			return previousRedirect(req, via)
		}
		if len(via) >= 3 {
			return fmt.Errorf("too many artwork redirects")
		}
		return nil
	}
	s.http = &clone
	return s
}

func appleArtworkHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return host == "mzstatic.com" || strings.HasSuffix(host, ".mzstatic.com")
}

func (s *Service) hostAllowed(host string) bool {
	if s.allowHost != nil {
		return s.allowHost(host)
	}
	return appleArtworkHost(host)
}

func (s *Service) validateRemote(u *url.URL) error {
	if u == nil || u.Scheme != "https" || u.Host == "" || u.User != nil || !s.hostAllowed(u.Hostname()) {
		return ErrUpstream
	}
	return nil
}

// remoteURL fills Apple's image template. Pre-signed URLs without placeholders
// are used verbatim, as required by Apple's private-playlist artwork contract.
func (s *Service) remoteURL(raw string, width int) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", ErrUpstream
	}
	if err := s.validateRemote(u); err != nil {
		return "", err
	}
	path := jpgTemplateTail.ReplaceAllString(u.Path, `$1.{f}`)
	path = strings.ReplaceAll(path, "{w}", fmt.Sprintf("%d", width))
	path = strings.ReplaceAll(path, "{h}", fmt.Sprintf("%d", width))
	path = strings.ReplaceAll(path, "{f}", "webp")
	u.Path = path
	u.RawPath = ""
	return u.String(), nil
}

// Fetch returns one size-bounded, signature-verified image for a track.
func (s *Service) Fetch(ctx context.Context, trackID domain.TrackID, width int) (Result, error) {
	if width == 0 {
		width = DefaultWidth
	}
	if width < MinWidth || width > MaxWidth {
		return Result{}, ErrInvalidWidth
	}
	if s == nil || s.db == nil {
		return Result{}, ErrNotFound
	}
	track, err := s.db.TrackByID(ctx, trackID)
	if errors.Is(err, db.ErrNotFound) {
		return Result{}, ErrNotFound
	}
	if err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(track.ArtworkURL) == "" {
		return Result{}, ErrNotFound
	}
	endpoint, err := s.remoteURL(track.ArtworkURL, width)
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Result{}, fmt.Errorf("%w: request construction failed", ErrUpstream)
	}
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg")
	resp, err := s.http.Do(req)
	if err != nil {
		// url.Error can contain a pre-signed query; never wrap or log it here.
		return Result{}, fmt.Errorf("%w: request failed", ErrUpstream)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("%w: HTTP %d", ErrUpstream, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || len(data) > maxBytes {
		return Result{}, fmt.Errorf("%w: unreadable or oversized response", ErrUpstream)
	}
	contentType := imageContentType(data)
	if contentType == "" {
		return Result{}, fmt.Errorf("%w: invalid image signature", ErrUpstream)
	}
	return Result{ContentType: contentType, Bytes: data}, nil
}

func imageContentType(data []byte) string {
	switch {
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	default:
		return ""
	}
}
