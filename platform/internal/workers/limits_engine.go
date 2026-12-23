package workers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/limits"
	"github.com/kadirjohn/amdl-platform/internal/providers"
	"github.com/kadirjohn/amdl-platform/internal/queue"
)

// LimitEngine applies provider pacing and the rolling usage budget at claim time.
type LimitEngine struct {
	DB     *db.DB
	Logger *slog.Logger
	Now    func() time.Time
	// ScopeID is the provider/provider-account scope key used for budgets.
	ScopeID string
	// DefaultPolicy is used when a scope has no admin policy row.
	DefaultPolicy limits.Policy

	mu sync.Mutex
}

// NewLimitEngine builds the limit engine for one provider scope.
func NewLimitEngine(d *db.DB, logger *slog.Logger, scopeID string) *LimitEngine {
	return &LimitEngine{
		DB: d, Logger: logger, ScopeID: scopeID,
		Now: func() time.Time { return time.Now().UTC() },
		DefaultPolicy: limits.Policy{
			Mode: limits.ModeFixed, DailyBudget: 200, WindowSeconds: 86400,
			MinIntervalSeconds: 1, FixedCooldownSeconds: 30,
			TransientBaseWaitSeconds: 60, TransientMaxWaitSeconds: 3600,
			MaxAttempts: 3, MaxConcurrent: 1,
		},
	}
}

// Admit decides whether an operation may start now. When it may not, it returns the
// reason and how long to wait; the job is parked in `waiting_rate_limit`.
func (e *LimitEngine) Admit(ctx context.Context, claim *queue.Claim, assetID, operationID string) (bool, time.Duration, string, error) {
	now := e.Now()
	policy, state, err := e.policyFor(ctx)
	if err != nil {
		return false, 0, "", err
	}
	if state.PausedReason != "" {
		return false, 0, "provider_paused:" + state.PausedReason, nil
	}
	if !state.NextAllowedAt.IsZero() && now.Before(state.NextAllowedAt) {
		return false, state.NextAllowedAt.Sub(now), "provider_cooldown", nil
	}
	// Rolling daily budget reservation.
	window := time.Duration(policy.WindowSeconds) * time.Second
	if window <= 0 {
		window = 24 * time.Hour
	}
	if _, err := e.DB.ReserveBudget(ctx, e.ScopeID, operationID, policy.DailyBudget, window, now); err != nil {
		var exhausted *db.BudgetExhaustedError
		if errors.As(err, &exhausted) {
			wait := exhausted.Earliest.Sub(now)
			if wait < 0 {
				wait = 0
			}
			return false, wait, "daily_budget", nil
		}
		return false, 0, "", err
	}
	// The reservation is committed by the caller immediately before the provider call
	// (CommitOperation), so an operation abandoned in between releases its unit instead
	// of consuming quota for work that never happened.
	return true, 0, "", nil
}

// CommitOperation marks the reservation as started. Call it immediately before the
// external provider call; until then ReleaseOperation can return the unit.
func (e *LimitEngine) CommitOperation(ctx context.Context, operationID string) error {
	return e.DB.CommitBudget(ctx, e.DB.SQL, operationID)
}

// ReleaseOperation returns a reservation whose call never started.
func (e *LimitEngine) ReleaseOperation(ctx context.Context, operationID string) {
	_ = e.DB.ReleaseBudget(ctx, e.DB.SQL, operationID)
}

// RecordFailure persists a failed operation's cooldown and returns the next allowed
// instant. It also records a telemetry event for the admin providers screen.
func (e *LimitEngine) RecordFailure(ctx context.Context, claim *queue.Claim, perr *providers.ProviderError) time.Time {
	now := e.Now()
	policy, state, err := e.policyFor(ctx)
	if err != nil {
		return now.Add(time.Minute)
	}
	class := errorsx.Classification{Code: perr.Code, Retryable: perr.Retryable, RetryAfter: perr.RetryAfter, Scope: perr.Scope}
	consecutive := state.ConsecutiveTransient + 1
	next := policy.NextAllowed(state.NextAllowedAt, now, class, consecutive)
	cooldown := next
	failureReason := ""
	if class.PausesProvider {
		failureReason = string(perr.Code)
	}
	err = e.DB.Tx(ctx, func(tx *sql.Tx) error {
		if err := e.DB.RecordLimitOutcome(ctx, tx, policy.ID, next, cooldown, consecutive, failureReason); err != nil {
			return err
		}
		var retry *time.Duration
		if perr.RetryAfter > 0 {
			r := perr.RetryAfter
			retry = &r
		}
		return db.InsertLimitEvent(ctx, tx, e.ScopeID, "", "authorized_media", string(claim.Job.Job.ID),
			"failure", perr.HTTPStatus, now, now, retry, cooldown, string(perr.Code))
	})
	if err != nil && e.Logger != nil {
		e.Logger.Error("record limit failure", "error", err)
	}
	return next
}

// ObserveSuccess decays the consecutive-transient counter after a success so the
// adaptive backoff walks back to the operator's fixed floor.
func (e *LimitEngine) ObserveSuccess(ctx context.Context) {
	policy, state, err := e.policyFor(ctx)
	if err != nil {
		return
	}
	if state.ConsecutiveTransient == 0 {
		return
	}
	decayed := limits.DecaySuccess(state.ConsecutiveTransient)
	_ = e.DB.Tx(ctx, func(tx *sql.Tx) error {
		return e.DB.RecordLimitOutcome(ctx, tx, policy.ID, state.NextAllowedAt, state.CooldownUntil, decayed, state.PausedReason)
	})
}

func (e *LimitEngine) policyFor(ctx context.Context) (limits.Policy, db.LimitState, error) {
	policy, state, err := e.DB.LimitPolicyByScope(ctx, "provider", e.ScopeID)
	if err == nil {
		return policy, state, nil
	}
	if !errors.Is(err, db.ErrNotFound) {
		return policy, state, err
	}
	// No admin policy row for this scope: use the built-in defaults, but read the state
	// that belongs to the fallback policy id. Returning an empty state here silently
	// dropped every recorded cooldown and pause, so the provider kept being admitted
	// during a rate limit.
	fallback := e.DefaultPolicy
	if fallback.ID == "" {
		fallback.ID = "lpl_default_provider"
	}
	// Preferred: the seeded default policy and its state.
	if p, st, derr := e.DB.LimitPolicyByID(ctx, fallback.ID); derr == nil {
		return p, st, nil
	}
	return fallback, db.LimitState{PolicyID: fallback.ID}, nil
}

// Pause parks the provider scope with a reason (admin or automatic auth failure).
func (e *LimitEngine) Pause(ctx context.Context, reason string) error {
	policy, state, err := e.policyFor(ctx)
	if err != nil {
		return err
	}
	return e.DB.Tx(ctx, func(tx *sql.Tx) error {
		return e.DB.RecordLimitOutcome(ctx, tx, policy.ID, state.NextAllowedAt, state.CooldownUntil,
			state.ConsecutiveTransient, reason)
	})
}

// Resume clears the pause and cooldown so work can start immediately.
func (e *LimitEngine) Resume(ctx context.Context) error {
	policy, _, err := e.policyFor(ctx)
	if err != nil {
		return err
	}
	now := e.Now()
	return e.DB.Tx(ctx, func(tx *sql.Tx) error {
		return e.DB.RecordLimitOutcome(ctx, tx, policy.ID, now, now, 0, "")
	})
}

// Snapshot is the admin-facing state of one provider scope.
type Snapshot struct {
	Policy            limits.Policy
	NextAllowedAt     time.Time
	CooldownUntil     time.Time
	PausedReason      string
	UsedBudget        int64
	RemainingBudget   int64
	ConfiguredBudget  int64
	TelemetryCoverage string
}

// Snapshot returns the current limit state for the admin providers screen.
func (e *LimitEngine) Snapshot(ctx context.Context) (Snapshot, error) {
	now := e.Now()
	policy, state, err := e.policyFor(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	window := time.Duration(policy.WindowSeconds) * time.Second
	if window <= 0 {
		window = 24 * time.Hour
	}
	used, remaining, err := e.DB.BudgetUsage(ctx, e.ScopeID, window, now, policy.DailyBudget)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{
		Policy: policy, NextAllowedAt: state.NextAllowedAt, CooldownUntil: state.CooldownUntil,
		PausedReason: state.PausedReason, UsedBudget: used, RemainingBudget: remaining,
		ConfiguredBudget: policy.DailyBudget, TelemetryCoverage: "partial",
	}, nil
}
