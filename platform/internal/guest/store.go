// Package guest owns unauthenticated visitor access: a short-lived session, a bounded
// working set of requests, and ephemeral delivery that never touches member data.
//
// Design decisions worth stating, because they are the guarantees the feature rests on:
//
//   - The workspace is a *separate SQLite database* (`platform.guest.db`). The member
//     database stores nothing about a visitor — no session, no pasted link, no request —
//     so a snapshot/backup of the metadata database cannot carry guest activity, and
//     no member foreign key ever needs a synthetic "guest user".
//
//   - Identity is an opaque token whose plaintext exists only in a host-only HttpOnly
//     cookie. The database keeps a SHA-256 of it. There is no guest principal that could
//     be confused with a member principal: the API layer attaches a *GuestSession, never
//     an rbac.Principal.
//
//   - Every guest request references a real acquisition job in the main database. Guest
//     work therefore runs through the same admission, scheduler, provider budget and
//     worker as member work — it is a separate *owner* of the same shared job, not a
//     second pipeline. Only the publish destination differs: a guest job can only ever
//     write into the guest staging root.
package guest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite" // driver registration
)

// Errors mapped onto stable API codes by the HTTP layer.
var (
	ErrSessionNotFound = errors.New("guest: session not found or expired")
	ErrSessionRevoked  = errors.New("guest: session revoked")
	ErrCSRF            = errors.New("guest: csrf mismatch")
	ErrDisabled        = errors.New("guest: public access is disabled")
	ErrNotFound        = errors.New("guest: request not found")
	ErrIdempotent      = errors.New("guest: idempotency key reused with a different body")
	ErrActiveLimit     = errors.New("guest: too many active requests")
	ErrDailyLimit      = errors.New("guest: daily request budget exhausted")
	ErrNotReady        = errors.New("guest: file is not ready")
	ErrExpired         = errors.New("guest: file has expired")
	ErrGenerationStale = errors.New("guest: session belongs to a closed access generation")
)

// Store is the guest workspace. One instance per process.
type Store struct {
	// guestDB is the disposable workspace database.
	guestDB *sql.DB
	// main is the platform database, read for catalog, rights and settings and written
	// for nothing. Keeping the handles distinct is what makes "a guest write cannot
	// touch member rows" a structural property rather than a review checklist.
	main MainDB

	// writeMu serialises guest writes for the same reason the member side does: the
	// modernc sqlite driver cannot request an IMMEDIATE lock through BeginTx, so two
	// concurrent deferred writers would collide instead of queueing.
	writeMu sync.Mutex

	Now func() time.Time
}

// Open creates the workspace (if absent) and returns a store.
func Open(guestPath string) (*sql.DB, error) {
	if dir := filepath.Dir(guestPath); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("guest workspace dir: %w", err)
		}
	}
	dsn := guestPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One writer at a time; the workspace is small and every query is short.
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	schema, err := schemaSQL()
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("guest workspace schema: %w", err)
	}
	return db, nil
}

// New builds a Store over an opened workspace.
func New(workspace *sql.DB, main MainDB, now func() time.Time) *Store {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Store{guestDB: workspace, main: main, Now: now}
}

// SQL exposes the workspace handle for the janitor and tests. Callers must not issue
// cross-database joins through it: the two files are deliberately independent.
func (s *Store) SQL() *sql.DB { return s.guestDB }

// now is the store clock.
func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

// -- tokens ----------------------------------------------------------------

// newToken mints an opaque bearer value. 32 bytes of crypto/rand is far beyond
// guessing range; only its hash is ever persisted.
func newToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("guest: crypto/rand failed: %v", err))
	}
	return lowerB32(b[:])
}

func lowerB32(b []byte) string {
	return lower(base32NoPad.EncodeToString(b))
}

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

func lower(s string) string {
	out := []byte(s)
	for i := range out {
		if out[i] >= 'A' && out[i] <= 'Z' {
			out[i] += 'a' - 'A'
		}
	}
	return string(out)
}

// hashToken is the only stored form of a session or grant token.
func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// Guest-generation helpers keep the two clocks in one place so a test can move them.
func msOf(t time.Time) int64 { return t.UnixMilli() }

func timeOfMS(ms int64) time.Time { return time.UnixMilli(ms).UTC() }
