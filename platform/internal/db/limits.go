package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/limits"
)

// LimitState is the persisted pacing state for one policy scope.
type LimitState struct {
	PolicyID             string
	NextAllowedAt        time.Time
	CooldownUntil        time.Time
	ConsecutiveTransient int
	PausedReason         string
}

// LimitPolicyByScope loads a scope's policy plus state. A missing row is ErrNotFound
// so callers can fall back to the default policy.
func (d *DB) LimitPolicyByScope(ctx context.Context, scopeType, scopeID string) (limits.Policy, LimitState, error) {
	var p limits.Policy
	var st LimitState
	var next, cooldown int64
	var window, minInt, fixed, base, maxW, hold int64
	err := d.SQL.QueryRowContext(ctx, `
		SELECT p.id, p.scope_id, p.mode, p.daily_budget, p.window_seconds,
		       p.min_interval_seconds, p.fixed_cooldown_seconds, p.transient_base_wait_seconds,
		       p.transient_max_wait_seconds, p.success_hold_down_seconds, p.max_concurrent,
		       p.max_attempts, p.version,
		       COALESCE(s.next_allowed_at,0), COALESCE(s.cooldown_until,0),
		       COALESCE(s.consecutive_transient_count,0), COALESCE(s.paused_reason,'')
		FROM limit_policies p LEFT JOIN limit_state s ON s.policy_id = p.id
		WHERE p.scope_type = ? AND p.scope_id = ?`, scopeType, scopeID).
		Scan(&p.ID, &p.ScopeID, &p.Mode, &p.DailyBudget, &window, &minInt, &fixed, &base, &maxW,
			&hold, &p.MaxConcurrent, &p.MaxAttempts, &p.Version, &next, &cooldown,
			&st.ConsecutiveTransient, &st.PausedReason)
	if errors.Is(err, sql.ErrNoRows) {
		return p, st, ErrNotFound
	}
	if err != nil {
		return p, st, err
	}
	p.WindowSeconds, p.MinIntervalSeconds, p.FixedCooldownSeconds = window, minInt, fixed
	p.TransientBaseWaitSeconds, p.TransientMaxWaitSeconds, p.SuccessHoldDownSeconds = base, maxW, hold
	st.PolicyID = p.ID
	st.NextAllowedAt, st.CooldownUntil = MS(next), MS(cooldown)
	return p, st, nil
}

// UpsertLimitPolicy writes a policy version with CAS on `expectedVersion` (0 means
// insert-or-replace regardless of version).
func (d *DB) UpsertLimitPolicy(ctx context.Context, scopeType, scopeID string, p limits.Policy, expectedVersion int64) (int64, error) {
	return d.upsertLimitPolicy(ctx, scopeType, scopeID, p, expectedVersion)
}

func (d *DB) upsertLimitPolicy(ctx context.Context, scopeType, scopeID string, p limits.Policy, expectedVersion int64) (int64, error) {
	var newVersion int64
	err := d.Tx(ctx, func(tx *sql.Tx) error {
		if p.ID == "" {
			p.ID = "lpl_" + scopeType + "_" + sanitizeScopeID(scopeID)
		}
		var current int64
		var currentID string
		err := tx.QueryRowContext(ctx, `
			SELECT id, version FROM limit_policies WHERE scope_type = ? AND scope_id = ?`, scopeType, scopeID).
			Scan(&currentID, &current)
		if errors.Is(err, sql.ErrNoRows) {
			if expectedVersion > 0 {
				return ErrStaleVersion
			}
			current, currentID = 0, p.ID
		} else if err != nil {
			return err
		}
		if expectedVersion > 0 && expectedVersion != current {
			return ErrStaleVersion
		}
		newVersion = current + 1
		_, err = tx.ExecContext(ctx, `
			INSERT INTO limit_policies (id, scope_type, scope_id, daily_budget, window_seconds,
			  min_interval_seconds, fixed_cooldown_seconds, transient_base_wait_seconds,
			  transient_max_wait_seconds, success_hold_down_seconds, mode, max_attempts,
			  max_concurrent, version, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(scope_type, scope_id) DO UPDATE SET
			  daily_budget = excluded.daily_budget, window_seconds = excluded.window_seconds,
			  min_interval_seconds = excluded.min_interval_seconds,
			  fixed_cooldown_seconds = excluded.fixed_cooldown_seconds,
			  transient_base_wait_seconds = excluded.transient_base_wait_seconds,
			  transient_max_wait_seconds = excluded.transient_max_wait_seconds,
			  success_hold_down_seconds = excluded.success_hold_down_seconds,
			  mode = excluded.mode, max_attempts = excluded.max_attempts,
			  max_concurrent = excluded.max_concurrent, version = excluded.version,
			  updated_at = excluded.updated_at`,
			currentID, scopeType, scopeID, p.DailyBudget, p.WindowSeconds, p.MinIntervalSeconds,
			p.FixedCooldownSeconds, p.TransientBaseWaitSeconds, p.TransientMaxWaitSeconds,
			p.SuccessHoldDownSeconds, string(p.Mode), p.MaxAttempts, p.MaxConcurrent, newVersion, NowMS())
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO limit_state (policy_id, updated_at) VALUES (?, ?)`,
			currentID, NowMS())
		return err
	})
	return newVersion, err
}

func sanitizeScopeID(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			out = append(out, r)
		} else {
			out = append(out, '_')
		}
	}
	if len(out) == 0 {
		return "default"
	}
	return string(out)
}

// ErrStaleVersion signals a CAS conflict on a versioned row.
var ErrStaleVersion = errors.New("db: stale version")

// RecordLimitOutcome applies a failed operation's next-allowed time and counters.
func (d *DB) RecordLimitOutcome(ctx context.Context, tx DBTX, policyID string, nextAllowed, cooldownUntil time.Time, consecutive int, pausedReason string) error {
	// Ensure the policy row exists: limit_state has a foreign key to it, and a scope
	// that was never configured would otherwise have its state silently dropped.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO limit_policies (id, scope_type, scope_id, updated_at)
		VALUES (?, 'provider', ?, ?)
		ON CONFLICT(id) DO NOTHING`, policyID, policyID, NowMS()); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO limit_state (policy_id, next_allowed_at, cooldown_until, consecutive_transient_count,
		  paused_reason, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(policy_id) DO UPDATE SET
		  next_allowed_at = excluded.next_allowed_at,
		  cooldown_until = excluded.cooldown_until,
		  consecutive_transient_count = excluded.consecutive_transient_count,
		  paused_reason = excluded.paused_reason,
		  updated_at = excluded.updated_at`,
		policyID, ToMS(nextAllowed), ToMS(cooldownUntil), consecutive, pausedReason, NowMS())
	return err
}

// InsertLimitEvent records one observed provider outcome for telemetry.
func InsertLimitEvent(ctx context.Context, tx DBTX, providerID, accountID, serviceClass, jobID,
	outcome string, httpStatus int, requestedAt, finishedAt time.Time, retryAfter *time.Duration,
	cooldownUntil time.Time, safeCode string) error {
	var retryMS any
	if retryAfter != nil {
		retryMS = retryAfter.Milliseconds()
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO limit_events (provider_id, account_id, service_class, job_id, outcome,
		  http_status, requested_at, finished_at, retry_after_ms, cooldown_until, safe_error_code)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		providerID, accountID, serviceClass, jobID, outcome, httpStatus,
		ToMS(requestedAt), ToMS(finishedAt), retryMS, ToMS(cooldownUntil), safeCode)
	return err
}

// -- usage ledger / budget ---------------------------------------------------

// ReserveBudget atomically reserves one unit against a scope's rolling window. It
// returns the reservation id, or a *BudgetExhaustedError carrying the earliest instant
// the budget frees up. The check and the insert share one write transaction, so N
// concurrent claims can never exceed the budget (T18).
func (d *DB) ReserveBudget(ctx context.Context, scopeID, operationID string, dailyBudget int64,
	window time.Duration, now time.Time) (string, error) {
	var earliest time.Time
	exhausted := false
	// Budget reservation is a read-then-write in one transaction. Under real
	// concurrency SQLite's deferred transactions deadlock into SQLITE_BUSY while
	// upgrading to a write lock, so claims are serialised here. The critical section
	// is two SQL statements and contains no I/O.
	d.budgetMu.Lock()
	defer d.budgetMu.Unlock()
	err := d.Tx(ctx, func(tx *sql.Tx) error {
		since := now.Add(-window)
		var used int64
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM usage_ledger
			WHERE scope_id = ? AND reserved_at >= ? AND released_at IS NULL`,
			scopeID, ToMS(since)).Scan(&used); err != nil {
			return err
		}
		if dailyBudget > 0 && used >= dailyBudget {
			var firstMS sql.NullInt64
			if err := tx.QueryRowContext(ctx, `
				SELECT MIN(reserved_at) FROM usage_ledger
				WHERE scope_id = ? AND released_at IS NULL`, scopeID).Scan(&firstMS); err != nil {
				return err
			}
			exhausted = true
			if firstMS.Valid {
				earliest = MS(firstMS.Int64).Add(window)
			} else {
				earliest = now
			}
			return errRollbackBudget
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO usage_ledger (id, scope_id, operation_id, reserved_at)
			VALUES (?, ?, ?, ?)`, operationID, scopeID, operationID, ToMS(now))
		return err
	})
	if errors.Is(err, errRollbackBudget) && exhausted {
		return "", &BudgetExhaustedError{Earliest: earliest}
	}
	if err != nil {
		return "", err
	}
	return operationID, nil
}

var errRollbackBudget = errors.New("budget exhausted rollback")

// BudgetExhaustedError reports that the rolling budget is full.
type BudgetExhaustedError struct{ Earliest time.Time }

func (e *BudgetExhaustedError) Error() string { return "db: budget exhausted" }
func (e *BudgetExhaustedError) Unwrap() error { return ErrBudgetExhausted }

// ErrBudgetExhausted is the sentinel for a full rolling budget.
var ErrBudgetExhausted = errors.New("budget exhausted")

// CommitBudget marks a reservation as having started its external call.
func (d *DB) CommitBudget(ctx context.Context, tx DBTX, operationID string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE usage_ledger SET committed_at = ? WHERE operation_id = ? AND committed_at IS NULL AND released_at IS NULL`,
		NowMS(), operationID)
	return err
}

// ReleaseBudget drops a reservation that was never used (call cancelled before it
// started). A reservation whose call started is kept: the provider may well have
// counted it.
func (d *DB) ReleaseBudget(ctx context.Context, tx DBTX, operationID string) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE usage_ledger SET released_at = ? WHERE operation_id = ? AND committed_at IS NULL`,
		NowMS(), operationID)
	return err
}

// BudgetUsage reports used units in the window and remaining budget.
func (d *DB) BudgetUsage(ctx context.Context, scopeID string, window time.Duration, now time.Time, budget int64) (used int64, remaining int64, err error) {
	err = d.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM usage_ledger WHERE scope_id = ? AND reserved_at >= ? AND released_at IS NULL`,
		scopeID, ToMS(now.Add(-window))).Scan(&used)
	if err != nil {
		return
	}
	if budget > 0 {
		remaining = budget - used
		if remaining < 0 {
			remaining = 0
		}
	}
	return
}

// LatestLimitEvents returns recent outcomes for the admin providers screen.
func (d *DB) LatestLimitEvents(ctx context.Context, providerID string, limit int) ([]LimitEvent, error) {
	q := `SELECT provider_id, account_id, service_class, job_id, outcome, http_status,
		requested_at, COALESCE(retry_after_ms,0), COALESCE(cooldown_until,0), safe_error_code
		FROM limit_events`
	args := []any{}
	if providerID != "" {
		q += " WHERE provider_id = ?"
		args = append(args, providerID)
	}
	q += " ORDER BY requested_at DESC LIMIT ?"
	args = append(args, limit)
	rows, err := d.SQL.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LimitEvent{}
	for rows.Next() {
		var e LimitEvent
		var requested, cooldown int64
		var retryMS int64
		if err := rows.Scan(&e.ProviderID, &e.AccountID, &e.ServiceClass, &e.JobID, &e.Outcome,
			&e.HTTPStatus, &requested, &retryMS, &cooldown, &e.SafeErrorCode); err != nil {
			return nil, err
		}
		e.RequestedAt, e.CooldownUntil = MS(requested), MS(cooldown)
		e.RetryAfterMS = retryMS
		out = append(out, e)
	}
	return out, rows.Err()
}

// LimitEvent is one recorded provider outcome.
type LimitEvent struct {
	ProviderID    string
	AccountID     string
	ServiceClass  string
	JobID         string
	Outcome       string
	HTTPStatus    int
	RequestedAt   time.Time
	RetryAfterMS  int64
	CooldownUntil time.Time
	SafeErrorCode string
}

// LimitPolicyByID loads a policy and its state by policy id, for engines that fall back
// to a built-in default whose state lives under that id.
func (d *DB) LimitPolicyByID(ctx context.Context, id string) (limits.Policy, LimitState, error) {
	var p limits.Policy
	var st LimitState
	var next, cooldown int64
	var window, minInt, fixed, base, maxW, hold int64
	err := d.SQL.QueryRowContext(ctx, `
		SELECT p.id, p.scope_id, p.mode, p.daily_budget, p.window_seconds,
		       p.min_interval_seconds, p.fixed_cooldown_seconds, p.transient_base_wait_seconds,
		       p.transient_max_wait_seconds, p.success_hold_down_seconds, p.max_concurrent,
		       p.max_attempts, p.version,
		       COALESCE(s.next_allowed_at,0), COALESCE(s.cooldown_until,0),
		       COALESCE(s.consecutive_transient_count,0), COALESCE(s.paused_reason,'')
		FROM limit_policies p LEFT JOIN limit_state s ON s.policy_id = p.id
		WHERE p.id = ?`, id).
		Scan(&p.ID, &p.ScopeID, &p.Mode, &p.DailyBudget, &window, &minInt, &fixed, &base, &maxW,
			&hold, &p.MaxConcurrent, &p.MaxAttempts, &p.Version, &next, &cooldown,
			&st.ConsecutiveTransient, &st.PausedReason)
	if errors.Is(err, sql.ErrNoRows) {
		return p, st, ErrNotFound
	}
	if err != nil {
		return p, st, err
	}
	p.WindowSeconds, p.MinIntervalSeconds, p.FixedCooldownSeconds = window, minInt, fixed
	p.TransientBaseWaitSeconds, p.TransientMaxWaitSeconds, p.SuccessHoldDownSeconds = base, maxW, hold
	st.PolicyID = p.ID
	st.NextAllowedAt, st.CooldownUntil = MS(next), MS(cooldown)
	return p, st, nil
}
