// Package limits implements provider pacing: error classification, Retry-After
// parsing, fixed/adaptive cooldowns and the per-scope usage budget.
package limits

import (
	"errors"
	"fmt"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/errorsx"
)

// Error codes, Classification and Retry-After parsing live in errorsx, a leaf
// package shared by providers, workers and db without import cycles.

// Policy is the admin-configurable pacing policy for one scope.
// Policy is the operator-tunable rate-limit contract. The JSON tags are part of the
// admin API: without them the wire format is Go field names, which is both a leaky
// abstraction and impossible for a client to depend on.
type Policy struct {
	ID                       string `json:"policy_id"`
	ScopeID                  string `json:"scope_id"`
	Mode                     Mode   `json:"mode"`
	DailyBudget              int64  `json:"daily_budget"`
	WindowSeconds            int64  `json:"window_seconds"`
	MinIntervalSeconds       int64  `json:"min_interval_seconds"`
	FixedCooldownSeconds     int64  `json:"fixed_cooldown_seconds"`
	TransientBaseWaitSeconds int64  `json:"transient_base_wait_seconds"`
	TransientMaxWaitSeconds  int64  `json:"transient_max_wait_seconds"`
	SuccessHoldDownSeconds   int64  `json:"success_hold_down_seconds"`
	MaxConcurrent            int    `json:"max_concurrent"`
	MaxAttempts              int    `json:"max_attempts"`
	Version                  int64  `json:"version"`
}

// Mode selects fixed or adaptive cooldown computation.
type Mode string

const (
	ModeFixed    Mode = "fixed"
	ModeAdaptive Mode = "adaptive"
)

// ErrInvalidPolicy marks a rejected admin policy write.
var ErrInvalidPolicy = errors.New("limits: invalid policy")

// Validate rejects nonsense policies before they are persisted.
func (p Policy) Validate() error {
	var errs []error
	if p.Mode != ModeFixed && p.Mode != ModeAdaptive {
		errs = append(errs, fmt.Errorf("%w: unknown mode %q", ErrInvalidPolicy, p.Mode))
	}
	if p.MinIntervalSeconds < 0 || p.FixedCooldownSeconds < 0 ||
		p.TransientBaseWaitSeconds < 0 || p.TransientMaxWaitSeconds < 0 || p.SuccessHoldDownSeconds < 0 {
		errs = append(errs, fmt.Errorf("%w: negative durations", ErrInvalidPolicy))
	}
	if p.DailyBudget < 0 || p.MaxConcurrent < 0 || p.MaxAttempts < 0 {
		errs = append(errs, fmt.Errorf("%w: negative counters", ErrInvalidPolicy))
	}
	if p.Mode == ModeAdaptive && p.TransientBaseWaitSeconds > p.TransientMaxWaitSeconds {
		errs = append(errs, fmt.Errorf("%w: base wait exceeds max wait", ErrInvalidPolicy))
	}
	if p.WindowSeconds <= 0 {
		errs = append(errs, fmt.Errorf("%w: window must be positive", ErrInvalidPolicy))
	}
	return errors.Join(errs...)
}

// NextAllowed computes the next admissible instant after an outcome at time `at`.
//
// Fixed mode: max(existing, at+fixed_cooldown, retryDeadline).
// Adaptive mode: also at+min_interval, and on retryable errors an exponential
// backoff capped by TransientMaxWaitSeconds. A provider-mandated Retry-After always
// wins over local backoff.
//
// consecutive is the number of consecutive transient failures *including* this one
// (>=1 for a failure, 0 for success).
func (p Policy) NextAllowed(existing time.Time, at time.Time, class errorsx.Classification, consecutive int) time.Time {
	next := existing
	bump := func(d time.Duration) {
		if d <= 0 {
			return
		}
		if cand := at.Add(d); cand.After(next) {
			next = cand
		}
	}
	minInterval := time.Duration(p.MinIntervalSeconds) * time.Second
	fixed := time.Duration(p.FixedCooldownSeconds) * time.Second

	if p.Mode == ModeFixed {
		if class.Retryable || class.Code == errorsx.RateLimited {
			bump(fixed)
		}
	} else {
		bump(minInterval)
		if class.Retryable {
			bump(fixed)
			bump(p.backoff(consecutive))
		}
	}
	// The provider's own deadline is authoritative in both modes and is never
	// shortened by jitter.
	bump(class.RetryAfter)
	return next
}

// backoff returns base * 2^(consecutive-1) capped at TransientMaxWaitSeconds, with
// overflow protection.
func (p Policy) backoff(consecutive int) time.Duration {
	if consecutive < 1 {
		consecutive = 1
	}
	base := time.Duration(p.TransientBaseWaitSeconds) * time.Second
	if base <= 0 {
		return 0
	}
	capDur := time.Duration(p.TransientMaxWaitSeconds) * time.Second
	if capDur <= 0 {
		capDur = base
	}
	if base >= capDur {
		return capDur
	}
	// 2^(n-1); n is bounded so the shift cannot overflow.
	shift := consecutive - 1
	if shift > 30 {
		return capDur
	}
	mult := time.Duration(int64(1) << uint(shift))
	if d := base * mult; d > 0 && d < capDur && d/base == mult {
		return d
	}
	return capDur
}

// DecaySuccess reduces the consecutive-transient counter towards zero after a
// success, in line with "successes in a stable window walk back to the base interval".
func DecaySuccess(consecutive int) int {
	if consecutive <= 0 {
		return 0
	}
	return consecutive - 1
}
