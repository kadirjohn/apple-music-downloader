package fixture

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/providers"
)

func TestFixtureProducesRealVerifiedWAV(t *testing.T) {
	t.Parallel()
	p := New(Options{SampleRateHz: 8000, Seconds: 0.5})
	ctx := context.Background()
	meta, err := p.Resolve(ctx, AssetRef("song:42"))
	if err != nil {
		t.Fatal(err)
	}
	stream, err := p.Open(ctx, providers.ApprovedAsset{SourceRef: AssetRef("song:42")})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Reader.Close()
	data, err := io.ReadAll(stream.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(data)) != meta.SizeBytes || int64(len(data)) != stream.SizeBytes {
		t.Fatalf("size mismatch: meta=%d stream=%d len=%d", meta.SizeBytes, stream.SizeBytes, len(data))
	}
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if got != meta.SHA256 || got != stream.ContentSHA256 {
		t.Fatalf("digest mismatch: computed=%s meta=%s stream=%s", got, meta.SHA256, stream.ContentSHA256)
	}
	props, err := p.Verify("song:42")
	if err != nil {
		t.Fatal(err)
	}
	if props.SampleRateHz != 8000 || props.DurationMS != 500 {
		t.Fatalf("props: %+v", props)
	}
	// Different seeds must produce different audio.
	other := New(Options{SampleRateHz: 8000, Seconds: 0.5})
	meta2, _ := other.Resolve(ctx, AssetRef("song:43"))
	if meta2.SHA256 == meta.SHA256 {
		t.Fatal("different tracks must not share audio")
	}
}

func TestFixtureFailureInjection(t *testing.T) {
	t.Parallel()
	p := New(Options{})
	p.SetFailNext(func() *providers.ProviderError {
		return &providers.ProviderError{Code: "provider_rate_limited", HTTPStatus: 429, Retryable: true}
	})
	_, err := p.Resolve(context.Background(), AssetRef("song:1"))
	if err == nil {
		t.Fatal("expected injected failure")
	}
	// The injector is one-shot: the next call succeeds.
	if _, err := p.Resolve(context.Background(), AssetRef("song:1")); err != nil {
		t.Fatalf("second call should succeed: %v", err)
	}
}

func TestGuardedDisablesOutsideDev(t *testing.T) {
	t.Parallel()
	p := Guarded(false)
	if _, err := p.Open(context.Background(), providers.ApprovedAsset{}); err != ErrDisabled {
		t.Fatalf("expected ErrDisabled, got %v", err)
	}
	h, _ := p.Health(context.Background())
	if h.OK {
		t.Fatal("disabled provider must report unhealthy")
	}
}
