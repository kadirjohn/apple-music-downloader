package limits

import (
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/errorsx"
)

func TestNextAllowedFixed(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	p := Policy{Mode: ModeFixed, FixedCooldownSeconds: 30, MinIntervalSeconds: 5, TransientMaxWaitSeconds: 600}
	got := p.NextAllowed(time.Time{}, at, errorsx.Classification{Code: errorsx.RateLimited, Retryable: true}, 1)
	if !got.Equal(at.Add(30 * time.Second)) {
		t.Fatalf("fixed cooldown: %v", got)
	}
	// Provider deadline longer than the fixed cooldown wins verbatim.
	got = p.NextAllowed(time.Time{}, at, errorsx.Classification{Code: errorsx.RateLimited, Retryable: true, RetryAfter: 5 * time.Minute}, 1)
	if !got.Equal(at.Add(5 * time.Minute)) {
		t.Fatalf("provider deadline: %v", got)
	}
	// An existing later deadline is never pulled earlier.
	existing := at.Add(time.Hour)
	got = p.NextAllowed(existing, at, errorsx.Classification{Code: errorsx.RateLimited, Retryable: true}, 1)
	if !got.Equal(existing) {
		t.Fatalf("existing deadline regressed: %v", got)
	}
}

func TestNextAllowedAdaptive(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	p := Policy{Mode: ModeAdaptive, FixedCooldownSeconds: 5, MinIntervalSeconds: 1,
		TransientBaseWaitSeconds: 10, TransientMaxWaitSeconds: 120}
	if got := p.NextAllowed(time.Time{}, at, errorsx.Classification{Code: errorsx.Transient, Retryable: true}, 1); !got.Equal(at.Add(10 * time.Second)) {
		t.Fatalf("base: %v", got)
	}
	if got := p.NextAllowed(time.Time{}, at, errorsx.Classification{Code: errorsx.Transient, Retryable: true}, 3); !got.Equal(at.Add(40 * time.Second)) {
		t.Fatalf("exp: %v", got)
	}
	if got := p.NextAllowed(time.Time{}, at, errorsx.Classification{Code: errorsx.Transient, Retryable: true}, 10); !got.Equal(at.Add(120 * time.Second)) {
		t.Fatalf("cap: %v", got)
	}
	if got := p.NextAllowed(time.Time{}, at, errorsx.Classification{Code: errorsx.Transient, Retryable: true}, 200); got.Before(at) || got.After(at.Add(121*time.Second)) {
		t.Fatalf("overflow: %v", got)
	}
	if got := p.NextAllowed(time.Time{}, at, errorsx.Classification{Code: errorsx.RateLimited, Retryable: true, RetryAfter: time.Hour}, 1); !got.Equal(at.Add(time.Hour)) {
		t.Fatalf("provider still wins: %v", got)
	}
	if got := p.NextAllowed(time.Time{}, at, errorsx.Classification{Code: errorsx.NotFound}, 0); !got.Equal(at.Add(time.Second)) {
		t.Fatalf("min interval: %v", got)
	}
}

func TestPolicyValidate(t *testing.T) {
	t.Parallel()
	good := Policy{Mode: ModeFixed, WindowSeconds: 86400}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := []Policy{
		{Mode: "nonsense", WindowSeconds: 1},
		{Mode: ModeFixed, WindowSeconds: 0},
		{Mode: ModeFixed, WindowSeconds: 1, MinIntervalSeconds: -1},
		{Mode: ModeAdaptive, WindowSeconds: 1, TransientBaseWaitSeconds: 100, TransientMaxWaitSeconds: 10},
	}
	for i, p := range bad {
		if err := p.Validate(); err == nil {
			t.Fatalf("case %d should fail", i)
		}
	}
}

func TestDecaySuccess(t *testing.T) {
	t.Parallel()
	if DecaySuccess(0) != 0 || DecaySuccess(3) != 2 {
		t.Fatal("decay must step down towards zero")
	}
}
