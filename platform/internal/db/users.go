package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// ErrNotFound is returned by every store lookup that finds no row.
var ErrNotFound = errors.New("db: not found")

const userCols = `id, username, username_normalized, email, password_hash, role_id, status, oidc_issuer, oidc_subject, created_at, updated_at`

func scanUser(row interface{ Scan(...any) error }) (domain.User, error) {
	var u domain.User
	var oidcIssuer, oidcSubject sql.NullString
	var created, updated int64
	err := row.Scan(&u.ID, &u.Username, &u.UsernameNormalized, &u.Email, &u.PasswordHash,
		&u.RoleID, &u.Status, &oidcIssuer, &oidcSubject, &created, &updated)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return u, ErrNotFound
		}
		return u, err
	}
	u.OIDCIssuer = oidcIssuer.String
	u.OIDCSubject = oidcSubject.String
	u.CreatedAt, u.UpdatedAt = MS(created), MS(updated)
	return u, nil
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// CreateUser inserts a user and their limit overrides in one transaction.
func CreateUser(ctx context.Context, tx DBTX, u domain.User, limits domain.UserLimits) error {
	now := NowMS()
	_, err := tx.ExecContext(ctx, `
		INSERT INTO users (id, username, username_normalized, email, password_hash, role_id, status, oidc_issuer, oidc_subject, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.UsernameNormalized, u.Email, u.PasswordHash, u.RoleID,
		orDefault(u.Status, "enabled"), nullString(u.OIDCIssuer), nullString(u.OIDCSubject), now, now)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO user_limits (user_id, daily_request_limit, max_active_requests, max_batch_tracks, updated_at)
		VALUES (?, ?, ?, ?, ?)`,
		u.ID, limits.DailyRequestLimit, limits.MaxActiveRequests, limits.MaxBatchTracks, now)
	return err
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// UserByNormalizedUsername looks a user up for login.
func (d *DB) UserByNormalizedUsername(ctx context.Context, normalized string) (domain.User, error) {
	return scanUser(d.SQL.QueryRowContext(ctx,
		`SELECT `+userCols+` FROM users WHERE username_normalized = ?`, normalized))
}

// UserByID fetches one user.
func (d *DB) UserByID(ctx context.Context, id domain.UserID) (domain.User, error) {
	return scanUser(d.SQL.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
}

// UserByOIDC looks up a user linked to an external OIDC (issuer, subject) pair.
func (d *DB) UserByOIDC(ctx context.Context, issuer, subject string) (domain.User, error) {
	return UserByOIDCTx(ctx, d.SQL, issuer, subject)
}

// UserByOIDCTx is UserByOIDC inside a caller's transaction.
func UserByOIDCTx(ctx context.Context, tx DBTX, issuer, subject string) (domain.User, error) {
	return scanUser(tx.QueryRowContext(ctx,
		`SELECT `+userCols+` FROM users WHERE oidc_issuer = ? AND oidc_subject = ?`, issuer, subject))
}

// FirstOwnerUserTx returns the earliest owner account in the database, used when
// linking the verified single OIDC owner subject to the bootstrap owner row.
func FirstOwnerUserTx(ctx context.Context, tx DBTX) (domain.User, error) {
	return scanUser(tx.QueryRowContext(ctx, `
		SELECT `+userCols+` FROM users
		WHERE role_id = (SELECT id FROM roles WHERE name = ?)
		ORDER BY created_at ASC, id ASC LIMIT 1`, rbac.RoleOwner))
}

// LinkUserOIDCTx binds an unlinked user row to an OIDC (issuer, subject) pair.
// An already-linked account with a different subject is rejected atomically.
func LinkUserOIDCTx(ctx context.Context, tx DBTX, userID domain.UserID, issuer, subject, email string) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE users
		SET oidc_issuer = ?,
		    oidc_subject = ?,
		    email = CASE WHEN email = '' AND ? <> '' THEN ? ELSE email END,
		    updated_at = ?
		WHERE id = ?
		  AND (oidc_issuer IS NULL OR (oidc_issuer = ? AND oidc_subject = ?))`,
		issuer, subject, email, email, NowMS(), userID, issuer, subject)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateUserEmailTx updates a user's email when non-empty and different.
func UpdateUserEmailTx(ctx context.Context, tx DBTX, userID domain.UserID, email string) error {
	if email == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx,
		`UPDATE users SET email = ?, updated_at = ? WHERE id = ? AND email <> ?`,
		email, NowMS(), userID, email)
	return err
}

// RoleIDByNameTx resolves a role name to its id inside a caller's transaction.
func RoleIDByNameTx(ctx context.Context, tx DBTX, name string) (domain.RoleID, error) {
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM roles WHERE name = ?`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return domain.RoleID(id), err
}

// PermissionsForRole returns the role's permission keys.
func (d *DB) PermissionsForRole(ctx context.Context, roleID domain.RoleID) (map[rbac.Permission]bool, error) {
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT permission_key FROM role_permissions WHERE role_id = ?`, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[rbac.Permission]bool{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out[rbac.Permission(k)] = true
	}
	return out, rows.Err()
}

// RoleName resolves a role id to its display name.
func (d *DB) RoleName(ctx context.Context, roleID domain.RoleID) (string, error) {
	var name string
	err := d.SQL.QueryRowContext(ctx, `SELECT name FROM roles WHERE id = ?`, roleID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

// RoleNameTx is RoleName inside a caller's transaction.
func RoleNameTx(ctx context.Context, tx DBTX, roleID domain.RoleID) (string, error) {
	var name string
	err := tx.QueryRowContext(ctx, `SELECT name FROM roles WHERE id = ?`, roleID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return name, err
}

// RoleIDByName resolves a role name to its id.
func (d *DB) RoleIDByName(ctx context.Context, name string) (domain.RoleID, error) {
	var id string
	err := d.SQL.QueryRowContext(ctx, `SELECT id FROM roles WHERE name = ?`, name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return domain.RoleID(id), err
}

// UserLimits is the per-user admission budget.
type UserLimitsRow = domain.UserLimits

// LimitsForUser returns the user's limits, falling back to the configured defaults
// when no row exists (a user created outside CreateUser).
func (d *DB) LimitsForUser(ctx context.Context, id domain.UserID, def domain.UserLimits) (domain.UserLimits, error) {
	var l domain.UserLimits
	err := d.SQL.QueryRowContext(ctx,
		`SELECT daily_request_limit, max_active_requests, max_batch_tracks FROM user_limits WHERE user_id = ?`, id).
		Scan(&l.DailyRequestLimit, &l.MaxActiveRequests, &l.MaxBatchTracks)
	if errors.Is(err, sql.ErrNoRows) {
		return def, nil
	}
	return l, err
}

// SetUserLimits upserts the limit overrides.
func (d *DB) SetUserLimits(ctx context.Context, id domain.UserID, l domain.UserLimits) error {
	_, err := d.SQL.ExecContext(ctx, `
		INSERT INTO user_limits (user_id, daily_request_limit, max_active_requests, max_batch_tracks, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			daily_request_limit = excluded.daily_request_limit,
			max_active_requests = excluded.max_active_requests,
			max_batch_tracks    = excluded.max_batch_tracks,
			updated_at          = excluded.updated_at`,
		id, l.DailyRequestLimit, l.MaxActiveRequests, l.MaxBatchTracks, NowMS())
	return err
}

// UpdateUserRoleStatus applies an admin change and reports whether the row existed.
func (d *DB) UpdateUserRoleStatus(ctx context.Context, id domain.UserID, roleID domain.RoleID, status string) error {
	res, err := d.SQL.ExecContext(ctx,
		`UPDATE users SET role_id = ?, status = ?, updated_at = ? WHERE id = ?`,
		roleID, status, NowMS(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUserStatusTx sets a user's account status inside a caller's transaction.
func SetUserStatusTx(ctx context.Context, tx DBTX, id domain.UserID, status string) error {
	res, err := tx.ExecContext(ctx,
		`UPDATE users SET status = ?, updated_at = ? WHERE id = ?`, status, NowMS(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetUserRoleTx sets a user's role inside a caller's transaction.
func SetUserRoleTx(ctx context.Context, tx DBTX, id domain.UserID, roleID domain.RoleID) error {
	res, err := tx.ExecContext(ctx,
		`UPDATE users SET role_id = ?, updated_at = ? WHERE id = ?`, roleID, NowMS(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListUsers returns a page of users plus the total count.
func (d *DB) ListUsers(ctx context.Context, limit, offset int) ([]domain.User, int, error) {
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.SQL.QueryContext(ctx,
		`SELECT `+userCols+` FROM users ORDER BY created_at DESC, id LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []domain.User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, u)
	}
	return out, total, rows.Err()
}

// -- sessions ----------------------------------------------------------------

// Session is a server-side session row; TokenHash is the SHA-256 of the cookie
// token, never the token itself.
type Session struct {
	ID        domain.SessionID
	UserID    domain.UserID
	TokenHash string
	CSRFToken string
	ExpiresAt time.Time
	RevokedAt *time.Time
	CreatedAt time.Time
}

// CreateSession inserts a session.
func (d *DB) CreateSession(ctx context.Context, s Session) error {
	now := NowMS()
	_, err := d.SQL.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, csrf_token, expires_at, last_seen_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.TokenHash, s.CSRFToken, ToMS(s.ExpiresAt), now, now)
	return err
}

// SessionByTokenHash returns a live session (not revoked, not expired).
func (d *DB) SessionByTokenHash(ctx context.Context, hash string) (Session, error) {
	var s Session
	var expires, created, seen int64
	var revoked sql.NullInt64
	err := d.SQL.QueryRowContext(ctx, `
		SELECT id, user_id, token_hash, csrf_token, expires_at, revoked_at, created_at
		FROM sessions WHERE token_hash = ?`, hash).
		Scan(&s.ID, &s.UserID, &s.TokenHash, &s.CSRFToken, &expires, &revoked, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return s, ErrNotFound
	}
	if err != nil {
		return s, err
	}
	s.ExpiresAt, s.CreatedAt = MS(expires), MS(created)
	s.RevokedAt = MSFromNull(revoked)
	_ = seen
	if s.RevokedAt != nil || time.Now().UTC().After(s.ExpiresAt) {
		return s, ErrNotFound
	}
	return s, nil
}

// TouchSession updates last_seen_at, throttled by the caller.
func (d *DB) TouchSession(ctx context.Context, id domain.SessionID) error {
	_, err := d.SQL.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, NowMS(), id)
	return err
}

// RevokeSession marks one session revoked.
func (d *DB) RevokeSession(ctx context.Context, id domain.SessionID) error {
	_, err := d.SQL.ExecContext(ctx, `UPDATE sessions SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		NowMS(), id)
	return err
}

// RevokeUserSessions revokes every live session for a user, optionally excluding one
// (so a password change can keep the current session).
func (d *DB) RevokeUserSessions(ctx context.Context, tx DBTX, userID domain.UserID, except domain.SessionID) (int64, error) {
	res, err := tx.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL AND id <> ?`,
		NowMS(), userID, string(except))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetPasswordHash updates a user's password hash.
func (d *DB) SetPasswordHash(ctx context.Context, tx DBTX, userID domain.UserID, hash string) error {
	_, err := tx.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		hash, NowMS(), userID)
	return err
}

// -- invites -----------------------------------------------------------------

// CreateInvite stores a hashed single-use invite token.
func (d *DB) CreateInvite(ctx context.Context, id domain.InviteID, tokenHash string, roleID domain.RoleID,
	createdBy domain.UserID, expiresAt time.Time, note string) error {
	_, err := d.SQL.ExecContext(ctx, `
		INSERT INTO invites (id, token_hash, role_id, created_by, expires_at, note, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, tokenHash, roleID, createdBy, ToMS(expiresAt), note, NowMS())
	return err
}

// Invite is a pending invite.
type Invite struct {
	ID        domain.InviteID
	RoleID    domain.RoleID
	ExpiresAt time.Time
	Note      string
}

// ConsumeInvite atomically marks an invite used and returns it. A second attempt with
// the same token finds no row because consumed_at is already set.
//
// `consumer` may be empty when called at redemption time, before the account exists:
// `invites.consumed_by` has a foreign key to users, so writing a placeholder here would
// fail the constraint. The fully-validated path calls this with the real new user id
// after the user row is inserted.
func ConsumeInvite(ctx context.Context, tx DBTX, tokenHash string, consumer domain.UserID) (Invite, error) {
	var inv Invite
	var expires int64
	db := tx.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	})
	err := db.QueryRowContext(ctx, `
		SELECT id, role_id, expires_at, note FROM invites
		WHERE token_hash = ? AND consumed_at IS NULL AND expires_at > ?`, tokenHash, NowMS()).
		Scan(&inv.ID, &inv.RoleID, &expires, &inv.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return inv, ErrNotFound
	}
	if err != nil {
		return inv, err
	}
	inv.ExpiresAt = MS(expires)
	var res sql.Result
	if consumer == "" {
		res, err = tx.ExecContext(ctx, `
			UPDATE invites SET consumed_at = ?
			WHERE id = ? AND consumed_at IS NULL`, NowMS(), inv.ID)
	} else {
		res, err = tx.ExecContext(ctx, `
			UPDATE invites SET consumed_at = ?, consumed_by = ?
			WHERE id = ? AND consumed_at IS NULL`, NowMS(), consumer, inv.ID)
	}
	if err != nil {
		return inv, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return inv, ErrNotFound
	}
	return inv, nil
}

// CountUsers reports how many accounts exist (bootstrap decision).
func (d *DB) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// NormalizeUsername is the login key form: trimmed and lower-cased.
func NormalizeUsername(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// FormatUserError keeps DB errors out of HTTP responses.
func FormatUserError(op string, err error) error {
	if errors.Is(err, ErrNotFound) {
		return ErrNotFound
	}
	return fmt.Errorf("%s: %w", op, err)
}

// CreateUserForTest inserts a user with no limit row; used by API tests that only
// need an authenticatable account.
func (d *DB) CreateUserForTest(ctx context.Context, u domain.User) error {
	return d.Tx(ctx, func(tx *sql.Tx) error {
		return CreateUser(ctx, tx, u, domain.UserLimits{DailyRequestLimit: 1000, MaxActiveRequests: 100, MaxBatchTracks: 50})
	})
}

// PeekInvite returns an unconsumed, unexpired invite without marking it used. Callers
// that must create related rows first (for example the account a consumed_by foreign
// key points at) read with this and consume afterwards, inside the same transaction.
func PeekInvite(ctx context.Context, tx DBTX, tokenHash string) (Invite, error) {
	var inv Invite
	var expires int64
	err := tx.QueryRowContext(ctx, `
		SELECT id, role_id, expires_at, note FROM invites
		WHERE token_hash = ? AND consumed_at IS NULL AND expires_at > ?`, tokenHash, NowMS()).
		Scan(&inv.ID, &inv.RoleID, &expires, &inv.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return inv, ErrNotFound
	}
	if err != nil {
		return inv, err
	}
	inv.ExpiresAt = MS(expires)
	return inv, nil
}
