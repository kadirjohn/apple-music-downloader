// Package fixture is the offline, no-network authorized media source used by tests,
// local development and the Docker fixture profile.
//
// It generates a deterministic PCM WAV (a pure sine tone) for each requested source
// revision. The bytes are real audio: they parse as WAV, have a real duration and a
// real SHA-256, so downstream verification and delivery exercise the same code path
// as a production provider. It is never a stand-in for a real catalog.
package fixture

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/fnv"
	"io"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/media"
	"github.com/kadirjohn/amdl-platform/internal/providers"
)

// ID is the provider identifier stored on fixture assets.
const ID = "fixture"

// Options tune the generated audio and injected failures.
type Options struct {
	SampleRateHz int
	Seconds      float64
	// FailNext, when non-zero, makes the next N Open calls return the supplied
	// classification — used by E2E tests for 429/503 simulation.
	FailNext func() *providers.ProviderError
}

// Provider implements providers.Provider.
type Provider struct {
	opts     Options
	opens    atomic.Int64
	resolves atomic.Int64
	mu       sync.Mutex
	health   providers.Health
	// Notify is called after each state change so tests can wait for calls.
	onCall func(kind string)
}

// New builds a fixture provider.
func New(opts Options) *Provider {
	if opts.SampleRateHz <= 0 {
		opts.SampleRateHz = 44100
	}
	if opts.Seconds <= 0 {
		opts.Seconds = 1
	}
	return &Provider{opts: opts, health: providers.Health{OK: true, CheckedAt: time.Now().UTC()}}
}

// OnCall registers an observer invoked on each Resolve/Open (test signal).
func (p *Provider) OnCall(fn func(kind string)) { p.onCall = fn }

func (p *Provider) notify(kind string) {
	if p.onCall != nil {
		p.onCall(kind)
	}
}

// ID implements providers.Provider.
func (p *Provider) ID() string { return ID }

// Health implements providers.Provider.
func (p *Provider) Health(_ context.Context) (providers.Health, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	h := p.health
	h.CheckedAt = time.Now().UTC()
	return h, nil
}

// ResolveCount reports how many Resolve calls happened (test assertion hook).
func (p *Provider) ResolveCount() int64 { return p.resolves.Load() }

// OpenCount reports how many Open calls happened.
func (p *Provider) OpenCount() int64 { return p.opens.Load() }

// Resolve implements providers.Provider. It returns deterministic metadata derived
// from the source revision, without any network access.
func (p *Provider) Resolve(_ context.Context, ref providers.SourceRef) (providers.SourceMetadata, error) {
	p.resolves.Add(1)
	p.notify("resolve")
	if strings.TrimSpace(ref.ExternalID) == "" {
		return providers.SourceMetadata{}, &providers.ProviderError{
			Code: errorsx.NotFound, HTTPStatus: 404, Detail: "empty external id",
		}
	}
	if err := p.takeFailure(); err != nil {
		return providers.SourceMetadata{}, err
	}
	// The fixture streams a real PCM WAV. It advertises exactly that; a profile asking
	// for a different container must fail verification rather than receive mislabelled
	// bytes. Profiles are matched by the worker against these declared facts.
	return providers.SourceMetadata{
		SizeBytes:  p.byteSize(),
		MIMEType:   "audio/wav",
		Codec:      "pcm_s16le",
		Container:  "wav",
		DurationMS: int64(p.opts.Seconds * 1000),
		SHA256:     p.digestHex(ref.ExternalID),
	}, nil
}

func (p *Provider) byteSize() int64 {
	frames := int64(p.opts.Seconds * float64(p.opts.SampleRateHz))
	// 2 channels * 16-bit samples.
	data := frames * 2 * 2
	return data + 44
}

func (p *Provider) digestHex(seed string) string {
	// The digest must match the bytes Open produces for the same seed.
	sum := sha256.Sum256(p.render(seed))
	return hex.EncodeToString(sum[:])
}

// Open implements providers.Provider by synthesizing the WAV tone.
func (p *Provider) Open(_ context.Context, asset providers.ApprovedAsset) (providers.MediaStream, error) {
	p.opens.Add(1)
	p.notify("open")
	if err := p.takeFailure(); err != nil {
		return providers.MediaStream{}, err
	}
	data := p.render(asset.SourceRef.ExternalID)
	return providers.MediaStream{
		Reader:        io.NopCloser(bytes.NewReader(data)),
		SizeBytes:     int64(len(data)),
		ContentType:   "audio/wav",
		ContentSHA256: p.digestHex(asset.SourceRef.ExternalID),
	}, nil
}

// render builds a mono 16-bit stereo WAV whose frequency is derived from the seed so
// different tracks sound (and hash) differently.
func (p *Provider) render(seed string) []byte {
	h := fnv.New32a()
	_, _ = h.Write([]byte(seed))
	freq := 220.0 + float64(h.Sum32()%440)

	sampleRate := p.opts.SampleRateHz
	frames := int(p.opts.Seconds * float64(sampleRate))
	const channels = 2
	const bitsPerSample = 16
	dataSize := frames * channels * bitsPerSample / 8

	var buf bytes.Buffer
	buf.Grow(44 + dataSize)
	buf.WriteString("RIFF")
	binary.Write(&buf, binary.LittleEndian, uint32(36+dataSize))
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	binary.Write(&buf, binary.LittleEndian, uint32(16))         // chunk size
	binary.Write(&buf, binary.LittleEndian, uint16(1))          // PCM
	binary.Write(&buf, binary.LittleEndian, uint16(channels))   // channels
	binary.Write(&buf, binary.LittleEndian, uint32(sampleRate)) // sample rate
	byteRate := uint32(sampleRate * channels * bitsPerSample / 8)
	binary.Write(&buf, binary.LittleEndian, byteRate)
	binary.Write(&buf, binary.LittleEndian, uint16(channels*bitsPerSample/8)) // block align
	binary.Write(&buf, binary.LittleEndian, uint16(bitsPerSample))
	buf.WriteString("data")
	binary.Write(&buf, binary.LittleEndian, uint32(dataSize))
	for i := 0; i < frames; i++ {
		// A quiet sine so files are real audio but not jarring if played.
		v := int16(math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate)) * 0.15 * 32767)
		for c := 0; c < channels; c++ {
			binary.Write(&buf, binary.LittleEndian, v)
		}
	}
	return buf.Bytes()
}

// takeFailure consumes the installed one-shot failure injector.
func (p *Provider) takeFailure() error {
	p.mu.Lock()
	fail := p.opts.FailNext
	p.opts.FailNext = nil
	p.mu.Unlock()
	if fail == nil {
		return nil
	}
	if err := fail(); err != nil {
		return err
	}
	return nil
}

// SetFailNext installs a one-shot failure injector (safe for concurrent use).
func (p *Provider) SetFailNext(fn func() *providers.ProviderError) {
	p.mu.Lock()
	p.opts.FailNext = fn
	p.mu.Unlock()
}

// Verify checks the fixture's own output parses as WAV (test helper).
func (p *Provider) Verify(seed string) (media.WAVProperties, error) {
	return media.ParseWAVHeader(bytes.NewReader(p.render(seed)))
}

var _ providers.Provider = (*Provider)(nil)

// ErrDisabled is returned when the fixture provider is disabled in production.
var ErrDisabled = errors.New("fixture provider disabled")

// Guarded wraps the fixture so a production deployment that forgot to disable it
// fails closed rather than serving synthetic audio.
func Guarded(enabled bool) providers.Provider {
	if enabled {
		return New(Options{})
	}
	return disabled{}
}

type disabled struct{}

func (disabled) ID() string { return ID }
func (disabled) Health(context.Context) (providers.Health, error) {
	return providers.Health{OK: false, Detail: "disabled"}, nil
}
func (disabled) Resolve(context.Context, providers.SourceRef) (providers.SourceMetadata, error) {
	return providers.SourceMetadata{}, ErrDisabled
}
func (disabled) Open(context.Context, providers.ApprovedAsset) (providers.MediaStream, error) {
	return providers.MediaStream{}, ErrDisabled
}

// AssetRef builds the SourceRef a fixture asset needs (used by the seed command).
func AssetRef(externalID string) providers.SourceRef {
	return providers.SourceRef{ProviderID: ID, SourceKind: "fixture", ExternalID: externalID}
}

// AssetIDFor is the deterministic asset id for a fixture track (seed helper).
func AssetIDFor(trackID domain.TrackID) domain.AssetID {
	return domain.AssetID("ast_" + strings.TrimPrefix(string(trackID), "trk_"))
}
