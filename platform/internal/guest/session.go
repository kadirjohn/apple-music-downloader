package guest

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SessionTTL is the absolute ceiling on one visitor identity. A refresh never extends
// it: the browser keeps the same identity for a day and then the server forgets it.
const SessionTTL = 24 * time.Hour

// Session is the server-side record of one browser profile's guest identity.
type Session struct {
	ID         string
	Token      string // plaintext, returned once and then only carried by the cookie
	CSRF       string
	Generation int64
	ExpiresAt  time.Time
	CreatedAt  time.Time
}

// ResumeOrIssue returns the caller's existing session when its cookie still names a
// live session, otherwise mints a new one. A page refresh must not create a new identity
// or a new quota bucket, so this is the only entry point and it prefers the existing row.
//
// The session is bound to the access generation: a cookie minted while guest mode was
// open at generation N is dead once the operator closes and reopens access (N+1). That
// is what stops a stale tab or an unused link from surviving a policy change.
func (s *Store) ResumeOrIssue(ctx context.Context, token string, settingsGeneration int64) (Session, error) {
	now := s.now()
	if token != "" {
		sess, err := s.sessionByToken(ctx, token)
		switch {
		case err == nil:
			if sess.Generation != settingsGeneration {
				// The policy generation moved on; this identity is void.
				_ = s.Revoke(ctx, sess.ID)
				return s.issue(ctx, settingsGeneration, now)
			}
			if !now.Before(sess.ExpiresAt) {
				_ = s.Revoke(ctx, sess.ID)
				return s.issue(ctx, settingsGeneration, now)
			}
			// Touch without extending: last_seen_at is diagnostic only.
			_, _ = s.guestDB.ExecContext(ctx,
				`UPDATE guest_sessions SET last_seen_at = ? WHERE id = ?`, msOf(now), sess.ID)
			// The CSRF plaintext is not stored, so it cannot be returned here. A resume
			// therefore returns an empty CSRF and leaves the stored hash untouched: a
			// background status poll must not invalidate the token the page is holding.
			// Rotation happens only in RotateCSRF, whose new value is handed to the
			// client explicitly.
			return sess, nil
		case errors.Is(err, ErrSessionNotFound):
			// Fall through and mint a replacement.
		default:
			return Session{}, err
		}
	}
	return s.issue(ctx, settingsGeneration, now)
}

// SessionLive reports whether ResumeOrIssue would keep this cookie's session rather than
// mint a new one, so the caller can charge minting to the network budget first.
func (s *Store) SessionLive(ctx context.Context, token string, settingsGeneration int64) bool {
	if token == "" {
		return false
	}
	sess, err := s.sessionByToken(ctx, token)
	return err == nil && sess.Generation == settingsGeneration && s.now().Before(sess.ExpiresAt)
}

// issue creates a session row and returns its plaintext token exactly once.
func (s *Store) issue(ctx context.Context, generation int64, now time.Time) (Session, error) {
	token := newToken()
	csrf := newToken()
	// The id is derived from the token hash so a log line or admin view that shows an
	// id can never be used to reconstruct the cookie value.
	hash := hashToken(token)
	id := "gsx_" + hash[:24]
	expires := now.Add(SessionTTL)
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.guestDB.ExecContext(ctx, `
		INSERT INTO guest_sessions (id, token_hash, csrf_hash, generation, created_at, expires_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, hash, hashToken(csrf), generation, msOf(now), msOf(expires), msOf(now))
	if err != nil {
		return Session{}, err
	}
	return Session{ID: id, Token: token, CSRF: csrf, Generation: generation,
		ExpiresAt: expires, CreatedAt: now}, nil
}

// sessionByToken resolves a cookie value to a live session record.
func (s *Store) sessionByToken(ctx context.Context, token string) (Session, error) {
	var (
		sess      Session
		revoked   sql.NullInt64
		expiresMS int64
		createdMS int64
	)
	err := s.guestDB.QueryRowContext(ctx, `
		SELECT id, generation, expires_at, created_at, revoked_at
		FROM guest_sessions WHERE token_hash = ?`, hashToken(token)).
		Scan(&sess.ID, &sess.Generation, &expiresMS, &createdMS, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrSessionNotFound
	}
	if err != nil {
		return Session{}, err
	}
	if revoked.Valid {
		return Session{}, ErrSessionRevoked
	}
	sess.Token = token
	sess.ExpiresAt = timeOfMS(expiresMS)
	sess.CreatedAt = timeOfMS(createdMS)
	return sess, nil
}

// RotateCSRF mints a new CSRF value for an existing session and returns the plaintext.
// It is called only where the response body can carry the new value (the session
// endpoint), never on an ordinary read.
func (s *Store) RotateCSRF(ctx context.Context, sessionID string) (string, error) {
	return s.rotateCSRF(ctx, sessionID)
}

// rotateCSRF stores a new CSRF hash for the session and returns the plaintext.
func (s *Store) rotateCSRF(ctx context.Context, sessionID string) (string, error) {
	csrf := newToken()
	_, err := s.guestDB.ExecContext(ctx,
		`UPDATE guest_sessions SET csrf_hash = ? WHERE id = ?`, hashToken(csrf), sessionID)
	return csrf, err
}

// Authenticate validates a cookie value plus the caller-supplied CSRF header for a
// mutating request. It returns a distinguishable error for every failure so the API can
// answer 401 (unknown/expired) and 403 (bad CSRF) without revealing whether an id exists.
func (s *Store) Authenticate(ctx context.Context, token, csrf string) (Session, error) {
	sess, err := s.sessionByToken(ctx, token)
	if err != nil {
		return Session{}, err
	}
	if !s.now().Before(sess.ExpiresAt) {
		return Session{}, ErrSessionNotFound
	}
	if csrf == "" {
		return Session{}, ErrCSRF
	}
	var stored string
	if err := s.guestDB.QueryRowContext(ctx,
		`SELECT csrf_hash FROM guest_sessions WHERE id = ?`, sess.ID).Scan(&stored); err != nil {
		return Session{}, err
	}
	if stored != hashToken(csrf) {
		return Session{}, ErrCSRF
	}
	return sess, nil
}

// Revoke kills one session and every request, grant and transfer it owns. It is used
// when a session is replaced or when the policy generation changes.
func (s *Store) Revoke(ctx context.Context, sessionID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.guestDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Revoke grants first so any in-flight download token stops working even if the
	// request rows are cleaned up later.
	if _, err := tx.ExecContext(ctx, `
		UPDATE guest_grants SET revoked_at = ? WHERE session_id = ? AND revoked_at IS NULL`,
		msOf(s.now()), sessionID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE guest_sessions SET revoked_at = ? WHERE id = ?`, msOf(s.now()), sessionID); err != nil {
		return err
	}
	return tx.Commit()
}

// PurgeExpired removes workspace rows whose time is up: expired sessions (cascading to
// their requests and grants through ON DELETE CASCADE, which the driver enforces via
// PRAGMA foreign_keys), finished requests past their retention, and spent counters.
// It returns how many sessions and requests it removed so the janitor can log real work.
func (s *Store) PurgeExpired(ctx context.Context) (sessions, requests int64, err error) {
	now := s.now()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	// First, revoke grants whose request is no longer downloadable.
	if _, err = s.guestDB.ExecContext(ctx, `
		UPDATE guest_grants SET revoked_at = ?
		WHERE revoked_at IS NULL AND (
		  expires_at <= ?
		  OR request_id IN (SELECT id FROM guest_requests WHERE state IN ('expired','failed','cancelled'))
		)`, msOf(now), msOf(now)); err != nil {
		return 0, 0, err
	}
	// Finished requests are kept briefly so a repeated status call can still answer
	// accurately, then removed. Ten minutes matches the documented retention.
	retention := msOf(now.Add(-10 * time.Minute))
	res, err := s.guestDB.ExecContext(ctx, `
		DELETE FROM guest_requests
		WHERE state IN ('expired','failed','cancelled') AND finished_at IS NOT NULL AND finished_at < ?`,
		retention)
	if err != nil {
		return 0, 0, err
	}
	requests, _ = res.RowsAffected()

	// Grants and transfers hanging off a ready request past its TTL are unusable.
	res, err = s.guestDB.ExecContext(ctx, `
		DELETE FROM guest_sessions
		WHERE (expires_at < ? OR revoked_at IS NOT NULL)
		  AND NOT EXISTS (SELECT 1 FROM guest_requests r WHERE r.session_id = guest_sessions.id)`,
		msOf(now))
	if err != nil {
		return 0, 0, err
	}
	sessions, _ = res.RowsAffected()

	// Idempotency keys live as long as a client might retry; a day is generous.
	if _, err = s.guestDB.ExecContext(ctx,
		`DELETE FROM guest_idempotency WHERE expires_at < ?`, msOf(now)); err != nil {
		return sessions, requests, err
	}
	// Counters are hourly windows; two days is more than any window needs.
	if _, err = s.guestDB.ExecContext(ctx,
		`DELETE FROM guest_counters WHERE window_start < ?`, msOf(now.Add(-48*time.Hour))); err != nil {
		return sessions, requests, err
	}
	return sessions, requests, nil
}

// -- network and per-session budgets -----------------------------------------

// CounterScope names one bounded counter. Network scopes are keyed by client, session
// scopes by session id, so clearing a cookie clears only the second.
const (
	ScopeSessionCreate = "session_create"
	ScopeSessionSearch = "session_search"
	ScopeSessionAdmit  = "session_admit"
	ScopeNetworkSearch = "network_search"
	ScopeNetworkAdmit  = "network_admit"
)

// Allow consumes one unit from a fixed window counter, returning false when the window
// is already full. `window` is the window length; the scope's bucket is floor(now/window).
//
// The counter is deliberately independent of cookies: deleting a cookie must not reset
// the network budget, which is why ScopeNetwork* is keyed by the client address.
func (s *Store) Allow(ctx context.Context, scope, key string, window time.Duration, limit int) (bool, error) {
	if limit <= 0 {
		return true, nil
	}
	if window <= 0 {
		window = time.Hour
	}
	bucket := s.now().UnixMilli() / window.Milliseconds()
	scopeKey := scope + ":" + key
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, err := s.guestDB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var used int
	err = tx.QueryRowContext(ctx,
		`SELECT count FROM guest_counters WHERE scope_key = ? AND window_start = ?`, scopeKey, bucket).Scan(&used)
	if errors.Is(err, sql.ErrNoRows) {
		used = 0
	} else if err != nil {
		return false, err
	}
	if used >= limit {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO guest_counters (scope_key, window_start, count) VALUES (?, ?, 1)
		ON CONFLICT(scope_key, window_start) DO UPDATE SET count = count + 1`, scopeKey, bucket); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
