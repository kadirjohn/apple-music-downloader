package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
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

// SetDefaultLimits configures the default per-user limits applied to newly created accounts
// (invites, bootstrap, and OIDC auto-provisioning).
func (s *Service) SetDefaultLimits(l domain.UserLimits) {
	if l.DailyRequestLimit > 0 {
		s.defaultLimits.DailyRequestLimit = l.DailyRequestLimit
	}
	if l.MaxActiveRequests > 0 {
		s.defaultLimits.MaxActiveRequests = l.MaxActiveRequests
	}
	if l.MaxBatchTracks > 0 {
		s.defaultLimits.MaxBatchTracks = l.MaxBatchTracks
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
	// Passwordless OIDC-only accounts carry a '!' marker and can never log in locally.
	if strings.HasPrefix(u.PasswordHash, "!") {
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

const oidcOnlyPasswordMarker = "!oidc-only!"

// LoginWithOIDC authorizes verified OIDC claims, links or provisions the corresponding
// platform user account, and issues a standard platform session.
//
// Invariants enforced:
//   - Defense-in-depth app check: claims.Apps must contain expectedApp OR the caller
//     must be the strictly verified single owner.
//   - Strict single-owner mapping: an OIDC user is mapped to the `owner` role ONLY if
//     claims.Role == "owner" AND ownerSub is non-empty AND equals claims.Subject.
//     When matched, it links to the existing bootstrap owner row so history is kept.
//   - Existing suspended/deleted accounts are always rejected.
//   - Auto-provisioned accounts receive defaultLimits (preserving daily limits) and
//     a passwordless marker so local password login cannot be used for them.
func (s *Service) LoginWithOIDC(ctx context.Context, claims OIDCClaims, expectedApp, ownerSub string) (LoginResult, error) {
	issuer := strings.TrimRight(strings.TrimSpace(claims.Issuer), "/")
	sub := strings.TrimSpace(claims.Subject)
	if issuer == "" || sub == "" {
		return LoginResult{}, ErrOIDCAccessDenied
	}
	email := strings.TrimSpace(claims.Email)
	name := strings.TrimSpace(claims.Name)
	claimRole := strings.ToLower(strings.TrimSpace(claims.Role))
	ownerSub = strings.TrimSpace(ownerSub)
	expectedApp = strings.ToLower(strings.TrimSpace(expectedApp))

	isVerifiedOwner := claimRole == rbac.RoleOwner &&
		ownerSub != "" &&
		subtle.ConstantTimeCompare([]byte(sub), []byte(ownerSub)) == 1

	hasApp := expectedApp != "" && oidcAppsContain(claims.Apps, expectedApp)
	if !hasApp && !isVerifiedOwner {
		return LoginResult{}, ErrOIDCAccessDenied
	}

	var user domain.User
	err := s.DB.WriteTx(ctx, func(tx *sql.Tx) error {
		existing, err := db.UserByOIDCTx(ctx, tx, issuer, sub)
		if err == nil {
			if existing.Status != "enabled" {
				return ErrSuspended
			}
			// Keep non-owner local role reconciled with authoritative IdP claims so a
			// transient back-channel delivery failure can never leave stale privileges.
			existingRole, rerr := db.RoleNameTx(ctx, tx, existing.RoleID)
			if rerr != nil {
				return rerr
			}
			if existingRole != rbac.RoleOwner {
				wantRole := rbac.RoleUser
				if claimRole == rbac.RoleAdmin {
					wantRole = rbac.RoleAdmin
				}
				if existingRole != wantRole {
					roleID, idErr := db.RoleIDByNameTx(ctx, tx, wantRole)
					if idErr != nil {
						return idErr
					}
					if uerr := db.SetUserRoleTx(ctx, tx, existing.ID, roleID); uerr != nil {
						return uerr
					}
					existing.RoleID = roleID
				}
			}
			if email != "" && existing.Email != email {
				if uerr := db.UpdateUserEmailTx(ctx, tx, existing.ID, email); uerr != nil {
					return uerr
				}
				existing.Email = email
			}
			user = existing
			return nil
		}
		if !errors.Is(err, db.ErrNotFound) {
			return err
		}

		// Not yet linked by (issuer, subject).
		if isVerifiedOwner {
			owner, oerr := db.FirstOwnerUserTx(ctx, tx)
			if oerr == nil {
				if owner.Status != "enabled" {
					return ErrSuspended
				}
				if owner.OIDCSubject != "" && (owner.OIDCIssuer != issuer || owner.OIDCSubject != sub) {
					return ErrOIDCAccessDenied
				}
				if lerr := db.LinkUserOIDCTx(ctx, tx, owner.ID, issuer, sub, email); lerr != nil {
					return lerr
				}
				owner.OIDCIssuer = issuer
				owner.OIDCSubject = sub
				if owner.Email == "" && email != "" {
					owner.Email = email
				}
				user = owner
				return nil
			}
			if !errors.Is(oerr, db.ErrNotFound) {
				return oerr
			}
			// Fallback if DB has no local bootstrap owner yet: create verified owner row.
			ownerRoleID, rerr := db.RoleIDByNameTx(ctx, tx, rbac.RoleOwner)
			if rerr != nil {
				return rerr
			}
			created, cerr := s.createOIDCUserTx(ctx, tx, issuer, sub, email, name, ownerRoleID)
			if cerr != nil {
				return cerr
			}
			user = created
			return nil
		}

		// Non-owner auto-provisioning: only "admin" maps to admin; everything else
		// (including unverified/spoofed "owner" claims) maps strictly to "user".
		targetRole := rbac.RoleUser
		if claimRole == rbac.RoleAdmin {
			targetRole = rbac.RoleAdmin
		}
		roleID, rerr := db.RoleIDByNameTx(ctx, tx, targetRole)
		if rerr != nil {
			return rerr
		}
		created, cerr := s.createOIDCUserTx(ctx, tx, issuer, sub, email, name, roleID)
		if cerr != nil {
			return cerr
		}
		user = created
		return nil
	})
	if err != nil {
		return LoginResult{}, err
	}

	principal, err := s.PrincipalForUser(ctx, user)
	if err != nil {
		return LoginResult{}, err
	}
	token, csrf, expires, sid, err := s.NewSession(ctx, user.ID)
	if err != nil {
		return LoginResult{}, err
	}
	principal.SessionID = string(sid)
	return LoginResult{
		SessionToken: token, CSRFToken: csrf, ExpiresAt: expires,
		Principal: principal, SessionID: sid,
	}, nil
}

// BackchannelResult summarizes what an IdP back-channel event changed locally.
type BackchannelResult struct {
	// Matched reports whether a local account is linked to the event's subject.
	Matched bool
	// Owner reports whether the matched account is protected as the owner.
	Owner bool
	// Action names the change applied: "none", "revoke_sessions", "suspend",
	// "enable" or "set_role:<role>".
	Action string
	// RevokedSessions counts sessions revoked by this event.
	RevokedSessions int64
}

// ApplyOIDCBackchannel applies a verified IdP back-channel event to the local account
// linked to (ev.Issuer, ev.Subject). An unknown subject is not an error: the event is
// idempotently acknowledged with Matched=false.
//
// Invariants enforced:
//   - The owner (role owner, or subject == ownerSub) never loses its role and is never
//     suspended; only sessions_revoked / consent_revoked revoke its sessions.
//   - role_changed maps only "admin" to admin and everything else to user — never owner.
//   - Every status/role change and its session revocation share one transaction.
func (s *Service) ApplyOIDCBackchannel(ctx context.Context, ev BackchannelEvent, expectedApp, ownerSub string) (BackchannelResult, error) {
	issuer := strings.TrimRight(strings.TrimSpace(ev.Issuer), "/")
	sub := strings.TrimSpace(ev.Subject)
	if issuer == "" || sub == "" {
		return BackchannelResult{}, ErrBackchannelInvalid
	}
	ownerSub = strings.TrimSpace(ownerSub)
	expectedApp = strings.ToLower(strings.TrimSpace(expectedApp))

	res := BackchannelResult{Action: "none"}
	err := s.DB.WriteTx(ctx, func(tx *sql.Tx) error {
		user, err := db.UserByOIDCTx(ctx, tx, issuer, sub)
		if errors.Is(err, db.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		res.Matched = true
		roleName, err := db.RoleNameTx(ctx, tx, user.RoleID)
		if err != nil {
			return err
		}
		res.Owner = roleName == rbac.RoleOwner ||
			(ownerSub != "" && subtle.ConstantTimeCompare([]byte(sub), []byte(ownerSub)) == 1)

		revoke := func() error {
			n, err := s.DB.RevokeUserSessions(ctx, tx, user.ID, "")
			res.RevokedSessions = n
			return err
		}

		if res.Owner {
			switch ev.Event {
			case BackchannelSessionsRevoked, BackchannelConsentRevoked:
				res.Action = "revoke_sessions"
				return revoke()
			}
			return nil
		}

		switch ev.Event {
		case BackchannelSessionsRevoked, BackchannelConsentRevoked, BackchannelUserDeleted, BackchannelUserDisabled:
			// Revoke active sessions immediately. Do not mutate local users.status so
			// local Music admin suspensions/deletions stay independent from IdP toggles
			// (OIDC accounts are passwordless and disabled accounts are already blocked at IdP).
			res.Action = "revoke_sessions"
			return revoke()
		case BackchannelUserEnabled:
			// Never override a local Music admin suspension or deletion; the user can
			// sign in again via OIDC if their local account is enabled.
			res.Action = "none"
			return nil
		case BackchannelAppsChanged:
			if expectedApp != "" && oidcAppsContain(ev.AllowedApps, expectedApp) {
				return nil
			}
			res.Action = "revoke_sessions"
			return revoke()
		case BackchannelRoleChanged:
			target := rbac.RoleUser
			if strings.ToLower(strings.TrimSpace(ev.Role)) == rbac.RoleAdmin {
				target = rbac.RoleAdmin
			}
			roleID, err := db.RoleIDByNameTx(ctx, tx, target)
			if err != nil {
				return err
			}
			if err := db.SetUserRoleTx(ctx, tx, user.ID, roleID); err != nil {
				return err
			}
			res.Action = "set_role:" + target
			return revoke()
		default:
			return ErrBackchannelInvalid
		}
	})
	if err != nil {
		return BackchannelResult{}, err
	}
	return res, nil
}

func (s *Service) createOIDCUserTx(ctx context.Context, tx *sql.Tx, issuer, sub, email, name string, roleID domain.RoleID) (domain.User, error) {
	base := deriveOIDCUsername(email, name)
	for attempt := 0; attempt < 25; attempt++ {
		candidate := base
		if attempt > 0 && attempt < 20 {
			candidate = fmt.Sprintf("%s-%d", truncateStr(base, 26), attempt+1)
		} else if attempt >= 20 {
			candidate = fmt.Sprintf("%s-%s", truncateStr(base, 23), strings.ToLower(ids.RandomToken(4)))
		}
		u := domain.User{
			ID:                 domain.UserID(ids.New(ids.User)),
			Username:           candidate,
			UsernameNormalized: db.NormalizeUsername(candidate),
			Email:              email,
			PasswordHash:       oidcOnlyPasswordMarker,
			RoleID:             roleID,
			Status:             "enabled",
			OIDCIssuer:         issuer,
			OIDCSubject:        sub,
		}
		if err := db.CreateUser(ctx, tx, u, s.defaultLimits); err != nil {
			if db.IsUniqueViolation(err) {
				// Retry only on username collision; if (oidc_issuer, oidc_subject) collided,
				// bail out so the outer caller doesn't loop.
				if strings.Contains(err.Error(), "oidc_subject") || strings.Contains(err.Error(), "users_oidc_identity") {
					return domain.User{}, err
				}
				continue
			}
			return domain.User{}, err
		}
		return u, nil
	}
	return domain.User{}, ErrUsernameTaken
}

func oidcAppsContain(apps []string, target string) bool {
	for _, a := range apps {
		if strings.ToLower(strings.TrimSpace(a)) == target {
			return true
		}
	}
	return false
}

func deriveOIDCUsername(email, name string) string {
	raw := ""
	if at := strings.IndexByte(email, '@'); at > 0 {
		raw = email[:at]
	} else if strings.TrimSpace(name) != "" {
		raw = name
	}
	cleaned := sanitizeUsername(raw)
	if len(cleaned) < 3 {
		if alt := sanitizeUsername(name); len(alt) >= 3 {
			cleaned = alt
		}
	}
	if len(cleaned) < 3 {
		cleaned = "user"
	}
	return truncateStr(cleaned, 32)
}

func sanitizeUsername(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	repl := strings.NewReplacer(
		"ç", "c", "ğ", "g", "ı", "i", "İ", "i", "ö", "o", "ş", "s", "ü", "u",
		" ", "-",
	)
	s = repl.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	lastSep := true
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') {
			b.WriteByte(ch)
			lastSep = false
		} else if ch == '-' || ch == '_' || ch == '.' {
			if !lastSep {
				b.WriteByte(ch)
				lastSep = true
			}
		}
	}
	return strings.Trim(b.String(), "-_.")
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.TrimRight(s[:max], "-_.")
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
