// Package upload is the authorized media source for files a maintainer uploads
// themselves — audio they produced or hold a license to distribute.
//
// It is a *provider*, not a bypass: the acquisition worker still checks the rights
// policy, still verifies container and digest against a quality profile, and still
// publishes through the normal publishers. The only thing this provider replaces is
// the remote fetch — the bytes come from local storage that an operator filled
// through `POST /admin/ingest/uploads`.
//
// Bytes live under the staging root in a `source/` subtree so they are covered by the
// same root-scoped path checks (os.OpenRoot) and the same TTL janitor as staged
// acquisitions. Nothing here holds a whole file in memory.
package upload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/media"
	"github.com/kadirjohn/amdl-platform/internal/providers"
)

// ID is the provider identifier stored on assets whose source is an operator upload.
const ID = "upload"

// SourceKindUpload marks a source mapping whose external id names an uploaded file.
const SourceKindUpload = "upload"

// Store is the subset of the staging store this provider needs.
type Store interface {
	Open(rel string) (*os.File, error)
	Stat(rel string) (os.FileInfo, error)
	Promote(from, to string) error
	Remove(rel string) error
}

// Provider streams previously uploaded files.
type Provider struct {
	Store Store
	// Now is the clock, injectable for tests.
	Now func() time.Time
}

// New builds an upload provider over the staging store.
func New(store Store) *Provider {
	return &Provider{Store: store, Now: func() time.Time { return time.Now().UTC() }}
}

func (p *Provider) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now().UTC()
}

// ID implements providers.Provider.
func (p *Provider) ID() string { return ID }

// Health implements providers.Provider. The provider is healthy when its backing
// store is present; a missing store is an operator misconfiguration, not an outage.
func (p *Provider) Health(_ context.Context) (providers.Health, error) {
	if p.Store == nil {
		return providers.Health{OK: false, Detail: "upload store not configured", CheckedAt: p.now()}, nil
	}
	return providers.Health{OK: true, CheckedAt: p.now()}, nil
}

// Resolve reports the real facts of an uploaded file by stat-ing it and reading only
// its header. It never guesses a codec: if the container cannot be sniffed the file is
// reported with an empty container and verification will reject the profile match.
func (p *Provider) Resolve(_ context.Context, ref providers.SourceRef) (providers.SourceMetadata, error) {
	if p.Store == nil {
		return providers.SourceMetadata{}, &providers.ProviderError{Code: errorsx.Unavailable, Detail: "upload store not configured"}
	}
	rel, err := RelForExternalID(ref.ExternalID)
	if err != nil {
		return providers.SourceMetadata{}, &providers.ProviderError{
			Code: errorsx.NotFound, HTTPStatus: 400, Detail: "invalid upload external id",
		}
	}
	info, err := p.Store.Stat(rel)
	if err != nil {
		return providers.SourceMetadata{}, &providers.ProviderError{
			Code: errorsx.NotFound, HTTPStatus: 404, Detail: "uploaded file not found",
		}
	}
	f, err := p.Store.Open(rel)
	if err != nil {
		return providers.SourceMetadata{}, &providers.ProviderError{Code: errorsx.NotFound, HTTPStatus: 404, Detail: "uploaded file not readable"}
	}
	defer f.Close()
	container, mime, codec := sniffFile(f)
	return providers.SourceMetadata{
		SizeBytes: info.Size(),
		MIMEType:  mime,
		Codec:     codec,
		Container: container,
	}, nil
}

// Open streams an uploaded file for an approved asset.
func (p *Provider) Open(_ context.Context, asset providers.ApprovedAsset) (providers.MediaStream, error) {
	if p.Store == nil {
		return providers.MediaStream{}, &providers.ProviderError{Code: errorsx.Unavailable, Detail: "upload store not configured"}
	}
	rel, err := RelForExternalID(asset.SourceRef.ExternalID)
	if err != nil {
		return providers.MediaStream{}, &providers.ProviderError{
			Code: errorsx.NotFound, HTTPStatus: 400, Detail: "invalid upload external id",
		}
	}
	f, err := p.Store.Open(rel)
	if err != nil {
		return providers.MediaStream{}, &providers.ProviderError{
			Code: errorsx.NotFound, HTTPStatus: 404, Detail: "uploaded file not found",
		}
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return providers.MediaStream{}, err
	}
	container, mime, _ := sniffFile(f)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return providers.MediaStream{}, err
	}
	_ = container
	// The digest is computed by the acquisition worker while it streams; this provider
	// deliberately does not claim an authoritative SHA-256 it has not verified for this
	// read, so an integrity mismatch is detected from the actual bytes.
	return providers.MediaStream{
		Reader:      f,
		SizeBytes:   info.Size(),
		ContentType: mime,
	}, nil
}

// RelForExternalID maps a source external id to a staging-relative path. External ids
// for uploads are opaque asset-scoped tokens (`upl_<24 hex>`), so the mapping is
// injective and cannot address a path outside the upload subtree.
func RelForExternalID(externalID string) (string, error) {
	id := strings.TrimSpace(externalID)
	if !strings.HasPrefix(id, "upl_") {
		return "", errors.New("upload: external id must be an upload token")
	}
	body := id[len("upl_"):]
	if len(body) < 8 || len(body) > 64 {
		return "", errors.New("upload: bad token length")
	}
	for _, r := range body {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return "", errors.New("upload: token must be lowercase hex")
		}
	}
	return fmt.Sprintf("source/%s/%s.audio", body[:2], body), nil
}

// RelForToken returns the staging path for a freshly generated upload token.
func RelForToken(token string) string {
	return fmt.Sprintf("source/%s/%s.audio", token[:2], token)
}

func sniffFile(f *os.File) (container, mime, codec string) {
	head := make([]byte, 64)
	n, _ := io.ReadFull(f, head)
	container, mime, codec = media.Sniff(head[:n])
	if container == "" {
		// A partial read of a very short file still yields a usable sniff result;
		// keep the octet-stream default otherwise.
		mime = "application/octet-stream"
	}
	return container, mime, codec
}

// DigestFile computes a file's SHA-256 with a bounded buffer (worker-side checks).
func DigestFile(f io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// SourceNamespace builds the asset-scoped external id for an upload.
func SourceNamespace(assetID domain.AssetID) string { return "upload:" + string(assetID) }
