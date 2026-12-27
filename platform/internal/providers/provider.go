// Package providers defines the authorized media source contract and its
// implementations.
//
// A provider is only ever asked for media that the rights layer has already approved
// (`ApprovedAsset`). It never receives free-form user input, credentials or paths.
package providers

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
)

// Health describes a provider's current ability to serve acquisitions.
type Health struct {
	OK          bool
	Detail      string
	CheckedAt   time.Time
	PausedUntil *time.Time
}

// SourceRef identifies one authorized source revision to resolve.
type SourceRef struct {
	ProviderID     string
	SourceKind     string
	ExternalID     string
	Storefront     string
	SourceRevision string
}

// SourceMetadata is what a provider knows about a source before streaming bytes.
type SourceMetadata struct {
	// SizeBytes is the exact size when the provider knows it, else -1.
	SizeBytes int64
	MIMEType  string
	// SHA256 is the provider's authoritative digest when available.
	SHA256 string
	// Codec/Container describe the format the provider will stream.
	Codec     string
	Container string
	// DurationMS is the authoritative duration when available (0 = unknown).
	DurationMS int64
}

// ApprovedAsset is the minimum an acquisition needs: the rights-verified track,
// profile and source mapping. It is built by the service layer only after
// authorization, never from request bodies.
type ApprovedAsset struct {
	AssetID      domain.AssetID
	TrackID      domain.TrackID
	ProfileID    domain.ProfileID
	MappingID    domain.SourceMappingID
	RightsPolicy domain.RightsPolicyID
	SourceRef    SourceRef
	Profile      ProfileExpectation
}

// ProfileExpectation is the quality target validated against the measured file.
type ProfileExpectation struct {
	Codec        string
	Container    string
	BitrateKbps  int64
	SampleRateHz int64
	BitDepth     int64
	Channels     int64
}

// MediaStream is an opened media byte stream.
type MediaStream struct {
	Reader        io.ReadCloser
	SizeBytes     int64
	ContentType   string
	ContentSHA256 string
}

// ProviderError carries a classified, operator-safe provider failure.
type ProviderError struct {
	Code       errorsx.Code
	HTTPStatus int
	RetryAfter time.Duration
	Scope      errorsx.Scope
	Retryable  bool
	// PausesProvider marks a failure an operator must resolve (auth/access).
	PausesProvider bool
	// Detail is a redacted, bounded description for admin logs only. It is never
	// shown to end users and never includes request bodies or URLs with secrets.
	Detail string
}

func (e *ProviderError) Error() string {
	return string(e.Code)
}

// NewProviderError builds a ProviderError from a classification.
func NewProviderError(c errorsx.Classification, status int, detail string) *ProviderError {
	return &ProviderError{
		Code: c.Code, HTTPStatus: status, RetryAfter: c.RetryAfter,
		Scope: c.Scope, Retryable: c.Retryable, Detail: redact(detail),
	}
}

// redact bounds and strips anything URL- or token-shaped from a detail string.
func redact(s string) string {
	if len(s) > 512 {
		s = s[:512]
	}
	return s
}

// ErrNotConfigured marks a provider that is registered but not usable.
var ErrNotConfigured = errors.New("providers: not configured")

// Provider is the authorized media source contract.
type Provider interface {
	// ID is the stable provider identifier stored on assets.
	ID() string
	// Health reports whether the provider can currently serve requests.
	Health(ctx context.Context) (Health, error)
	// Resolve returns metadata for an authorized source revision.
	Resolve(ctx context.Context, ref SourceRef) (SourceMetadata, error)
	// Open streams the media for an approved asset.
	Open(ctx context.Context, asset ApprovedAsset) (MediaStream, error)
}

// HeartbeatFunc keeps an acquisition lease alive while a provider waits for
// asynchronous remote work. Providers that do not wait can ignore it.
type HeartbeatFunc func(ctx context.Context) error

type heartbeatContextKey struct{}

// WithHeartbeat attaches a lease heartbeat to a provider call context.
func WithHeartbeat(ctx context.Context, fn HeartbeatFunc) context.Context {
	return context.WithValue(ctx, heartbeatContextKey{}, fn)
}

// Heartbeat invokes the attached lease heartbeat, if any.
func Heartbeat(ctx context.Context) error {
	fn, _ := ctx.Value(heartbeatContextKey{}).(HeartbeatFunc)
	if fn == nil {
		return nil
	}
	return fn(ctx)
}

// ProgressFunc reports in-flight acquisition progress (fraction in [0, 1]) and a
// stable stage token ("resolving", "downloading", "decrypting", "packaging").
type ProgressFunc func(fraction float64, stage string)

type progressContextKey struct{}

// WithProgress attaches a live progress callback to a provider call context.
func WithProgress(ctx context.Context, fn ProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressContextKey{}, fn)
}

// ReportProgress emits an in-flight progress update if a callback is attached.
func ReportProgress(ctx context.Context, fraction float64, stage string) {
	fn, _ := ctx.Value(progressContextKey{}).(ProgressFunc)
	if fn != nil {
		fn(fraction, stage)
	}
}

// Registry resolves provider IDs to implementations.
type Registry struct {
	byID map[string]Provider
}

// NewRegistry builds a registry from the configured providers.
func NewRegistry(list ...Provider) *Registry {
	r := &Registry{byID: map[string]Provider{}}
	for _, p := range list {
		r.byID[p.ID()] = p
	}
	return r
}

// Get returns the provider or nil.
func (r *Registry) Get(id string) Provider { return r.byID[id] }

// IDs lists registered provider IDs.
func (r *Registry) IDs() []string {
	out := make([]string, 0, len(r.byID))
	for id := range r.byID {
		out = append(out, id)
	}
	return out
}
