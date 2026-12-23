package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// Service coordinates password auth, sessions, invites and per-IP throttle.
type Service struct {
	DB            *db.DB
	SessionTTL    time.Duration
	Now           func() time.Time
	Logger        *slog.Logger
	limiter       *attemptLimiter
	defaultLimits domain.UserLimits
}

// NewService builds the auth service.
func NewService(d *db.DB, sessionTTL time.Duration, logger *slog.Logger) *Service {
	if sessionTTL <= 0 {
		sessionTTL = 30 * 24 * time.Hour
	}
	return &Service{
		DB: d, SessionTTL: sessionTTL,
		Now:           func() time.Time { return time.Now().UTC() },
		Logger:        logger,
		limiter:       newAttemptLimiter(5, 15*time.Minute),
		defaultLimits: domain.UserLimits{DailyRequestLimit: 20, MaxActiveRequests: 10, MaxBatchTracks: 25},
	}
}

// Errors mapped to stable API codes by the HTTP layer.
var (
	ErrBadCredentials = errors.New("auth: invalid credentials")
	ErrSuspended      = errors.New("auth: account suspended")
	ErrRateLimited    = errors.New("auth: too many attempts")
	ErrInviteInvalid  = errors.New("auth: invite invalid or expired")
	ErrStaleSession   = errors.New("auth: session no longer valid")
	// ErrUsernameTaken reports a signup collision on the normalized username.
	ErrUsernameTaken = errors.New("auth: username already taken")
)

// TokenHash is the canonical stored form of every bearer secret.
func TokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// LoginResult carries the new session plus the principal for the response.
type LoginResult struct {
	SessionToken string
	CSRFToken    string
	ExpiresAt    time.Time
	Principal    *rbac.Principal
	SessionID    domain.SessionID
}

// Login verifies credentials and creates a session. Unknown users still run a dummy
// verify so response time does not disclose account existence.
func (s *Service) Login(ctx context.Context, username, password, remoteKey string) (LoginResult, error) {
	if !s.limiter.allow(remoteKey, s.Now()) {
		return LoginResult{}, ErrRateLimited
	}
	u, err := s.DB.UserByNormalizedUsername(ctx, db.NormalizeUsername(username))
	if err != nil {
		rbac.DummyVerify(password)
		s.limiter.fail(remoteKey, s.Now())
		return LoginResult{}, ErrBadCredentials
	}
	if err := rbac.VerifyPassword(password, u.PasswordHash); err != nil {
		s.limiter.fail(remoteKey, s.Now())
		return LoginResult{}, ErrBadCredentials
	}
	if u.Status != "enabled" {
		s.limiter.fail(remoteKey, s.Now())
		return LoginResult{}, ErrSuspended
	}
	s.limiter.succeed(remoteKey)

	// Opportunistically upgrade weak hashes after a successful verification.
	if rbac.NeedsRehash(u.PasswordHash) {
		if rehash, err := rbac.HashPassword(password); err == nil {
			_ = s.DB.SetPasswordHash(ctx, s.DB.SQL, u.ID, rehash)
		}
	}

	principal, err := s.PrincipalForUser(ctx, u)
	if err != nil {
		return LoginResult{}, err
	}
	token, csrf, expires, sid, err := s.NewSession(ctx, u.ID)
	if err != nil {
		return LoginResult{}, err
	}
	principal.SessionID = string(sid)
	return LoginResult{
		SessionToken: token, CSRFToken: csrf, ExpiresAt: expires,
		Principal: principal, SessionID: sid,
	}, nil
}

// NewSession is Login's session half, returning the raw token so the HTTP layer can
// set the cookie. Used by invite acceptance and bootstrap.
func (s *Service) NewSession(ctx context.Context, userID domain.UserID) (token, csrf string, expires time.Time, id domain.SessionID, err error) {
	raw := ids.RandomToken(32)
	csrf = ids.RandomToken(24)
	id = domain.SessionID(ids.New(ids.Session))
	expires = s.Now().Add(s.SessionTTL)
	err = s.DB.CreateSession(ctx, db.Session{
		ID: id, UserID: userID, TokenHash: TokenHash(raw), CSRFToken: csrf, ExpiresAt: expires,
	})
	return raw, csrf, expires, id, err
}

// PrincipalForUser loads permissions and delivery modes for a user.
func (s *Service) PrincipalForUser(ctx context.Context, u domain.User) (*rbac.Principal, error) {
	perms, err := s.DB.PermissionsForRole(ctx, u.RoleID)
	if err != nil {
		return nil, err
	}
	roleName, err := s.DB.RoleName(ctx, u.RoleID)
	if err != nil {
		return nil, err
	}
	return &rbac.Principal{
		UserID: string(u.ID), Username: u.Username, Role: roleName, Permissions: perms,
	}, err
}

// Authenticate resolves a cookie token to a principal.
func (s *Service) Authenticate(ctx context.Context, token string) (*rbac.Principal, *Session, error) {
	if token == "" {
		return nil, nil, ErrStaleSession
	}
	sess, err := s.DB.SessionByTokenHash(ctx, TokenHash(token))
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, nil, ErrStaleSession
		}
		return nil, nil, err
	}
	u, err := s.DB.UserByID(ctx, sess.UserID)
	if err != nil {
		return nil, nil, ErrStaleSession
	}
	if u.Status != "enabled" {
		return nil, nil, ErrSuspended
	}
	p, err := s.PrincipalForUser(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	p.SessionID = string(sess.ID)
	return p, &Session{CSRF: sess.CSRFToken, SessionID: sess.ID, ExpiresAt: sess.ExpiresAt}, nil
}

// Session is the request-scoped view of an authenticated session.
type Session struct {
	CSRF      string
	SessionID domain.SessionID
	ExpiresAt time.Time
}

// Logout revokes the session.
func (s *Service) Logout(ctx context.Context, id domain.SessionID) error {
	return s.DB.RevokeSession(ctx, id)
}

// ChangePassword verifies the old password, stores the new hash and revokes every
// other session for the account in one transaction.
func (s *Service) ChangePassword(ctx context.Context, userID domain.UserID, currentSession domain.SessionID, oldPass, newPass string) error {
	u, err := s.DB.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if err := rbac.VerifyPassword(oldPass, u.PasswordHash); err != nil {
		return ErrBadCredentials
	}
	hash, err := rbac.HashPassword(newPass)
	if err != nil {
		return err
	}
	return s.DB.Tx(ctx, func(tx *sql.Tx) error {
		if err := s.DB.SetPasswordHash(ctx, tx, userID, hash); err != nil {
			return err
		}
		_, err := s.DB.RevokeUserSessions(ctx, tx, userID, currentSession)
		return err
	})
}

// AcceptInvite creates a user from a single-use invite and returns a session. The
// invite is consumed and the user inserted in one transaction, so a crash cannot
// both burn the invite and lose the account.
// InvitePreview describes an invite to a not-yet-registered user without consuming it.
type InvitePreview struct {
	Role      string
	ExpiresAt time.Time
}

// PreviewInvite reports what an invite grants so the signup screen can state it
// before the user types anything. It never consumes the invite.
func (s *Service) PreviewInvite(ctx context.Context, token string) (InvitePreview, error) {
	var out InvitePreview
	if strings.TrimSpace(token) == "" {
		return out, ErrInviteInvalid
	}
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		inv, err := db.PeekInvite(ctx, tx, TokenHash(token))
		if err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return ErrInviteInvalid
			}
			return err
		}
		role, err := db.RoleNameTx(ctx, tx, inv.RoleID)
		if err != nil {
			return err
		}
		out = InvitePreview{Role: role, ExpiresAt: inv.ExpiresAt}
		return nil
	})
	return out, err
}

func (s *Service) AcceptInvite(ctx context.Context, token, username, password string) (*rbac.Principal, string, string, time.Time, error) {
	hash, err := rbac.HashPassword(password)
	if err != nil {
		return nil, "", "", time.Time{}, err
	}
	norm := db.NormalizeUsername(username)
	if norm == "" {
		return nil, "", "", time.Time{}, errors.New("auth: username required")
	}
	var (
		user domain.User
	)
	err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		// Read the invite without consuming it yet: `consumed_by` references users, so the
		// account must exist before the invite can record who used it.
		inv, err := db.PeekInvite(ctx, tx, TokenHash(token))
		if err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return ErrInviteInvalid
			}
			return err
		}
		user = domain.User{
			ID: domain.UserID(ids.New(ids.User)), Username: username,
			UsernameNormalized: norm, PasswordHash: hash, RoleID: inv.RoleID, Status: "enabled",
		}
		if err := db.CreateUser(ctx, tx, user, s.defaultLimits); err != nil {
			if db.IsUniqueViolation(err) {
				return ErrUsernameTaken
			}
			return err
		}
		// Now the user exists, so the single-use consumption can record them. Doing it in
		// the same transaction means a failed signup leaves the invite usable, and two
		// concurrent redemptions cannot both succeed.
		if _, err := db.ConsumeInvite(ctx, tx, TokenHash(token), user.ID); err != nil {
			if errors.Is(err, db.ErrNotFound) {
				return ErrInviteInvalid
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, "", "", time.Time{}, err
	}
	principal, err := s.PrincipalForUser(ctx, user)
	if err != nil {
		return nil, "", "", time.Time{}, err
	}
	tok, csrf, expires, sid, err := s.NewSession(ctx, user.ID)
	if err != nil {
		return nil, "", "", time.Time{}, err
	}
	principal.SessionID = string(sid)
	return principal, tok, csrf, expires, nil
}

// Bootstrap creates the first owner account when the database has no users. It is
// idempotent: once any user exists it does nothing.
func (s *Service) Bootstrap(ctx context.Context, username, password string) (bool, error) {
	n, err := s.DB.CountUsers(ctx)
	if err != nil || n > 0 {
		return false, err
	}
	if username == "" || password == "" {
		return false, errors.New("auth: bootstrap requires PLATFORM_BOOTSTRAP_OWNER_USER and _PASSWORD")
	}
	hash, err := rbac.HashPassword(password)
	if err != nil {
		return false, err
	}
	ownerID, err := s.DB.RoleIDByName(ctx, rbac.RoleOwner)
	if err != nil {
		return false, err
	}
	u := domain.User{
		ID: domain.UserID(ids.New(ids.User)), Username: username,
		UsernameNormalized: db.NormalizeUsername(username), PasswordHash: hash,
		RoleID: ownerID, Status: "enabled",
	}
	if err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		return db.CreateUser(ctx, tx, u, s.defaultLimits)
	}); err != nil {
		if db.IsUniqueViolation(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

type attemptLimiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	entries map[string]*attempt
}

type attempt struct {
	count     int
	windowEnd time.Time
}

func newAttemptLimiter(max int, window time.Duration) *attemptLimiter {
	return &attemptLimiter{max: max, window: window, entries: map[string]*attempt{}}
}

func (l *attemptLimiter) allow(key string, now time.Time) bool {
	if key == "" {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok || now.After(e.windowEnd) {
		return true
	}
	return e.count < l.max
}

func (l *attemptLimiter) fail(key string, now time.Time) {
	if key == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[key]
	if !ok || now.After(e.windowEnd) {
		l.entries[key] = &attempt{count: 1, windowEnd: now.Add(l.window)}
		return
	}
	e.count++
	// Bound memory: prune expired windows opportunistically.
	if len(l.entries) > 4096 {
		for k, v := range l.entries {
			if now.After(v.windowEnd) {
				delete(l.entries, k)
			}
		}
	}
}

func (l *attemptLimiter) succeed(key string) {
	if key == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// RedactUsername keeps usernames out of logs at info level.
func RedactUsername(u string) string {
	if len(u) <= 2 {
		return strings.Repeat("*", len(u))
	}
	return u[:1] + strings.Repeat("*", len(u)-2) + u[len(u)-1:]
}
