// Package db owns the platform SQLite database: connection setup, embedded
// migrations and every SQL query in the platform.
//
// The database is single-instance by design (the spec pins SQLite for v1). Queries
// therefore favour short write transactions, compare-and-swap updates for leases,
// and partial unique indexes for "at most one" invariants rather than application
// mutexes that would serialise network I/O.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

//go:generate go run ./gen

// DB wraps *sql.DB with the platform's helpers.
type DB struct {
	SQL  *sql.DB
	path string
	// budgetMu serialises rolling-budget reservations (read-then-write under SQLite's
	// single writer).
	budgetMu sync.Mutex
}

// MigrateResult summarises what ApplyMigrations did.
type MigrateResult struct {
	Applied []int
	Version int
}

// Open opens (creating if needed) the SQLite database at path and applies
// migrations. foreign_keys, WAL and busy_timeout are applied per connection.
func Open(ctx context.Context, path string) (*DB, MigrateResult, error) {
	if path == "" {
		return nil, MigrateResult{}, errors.New("db: path must not be empty")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, MigrateResult{}, fmt.Errorf("db: create directory: %w", err)
		}
	}
	// modernc.org/sqlite parses these pragmas at connection time; every pooled
	// connection therefore enforces foreign keys, waits out writer contention and
	// shares the WAL. Order matters: the busy handler must be installed before any
	// other statement can contend.
	dsn := "file:" + path +
		"?_pragma=busy_timeout(15000)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, MigrateResult{}, fmt.Errorf("db: open: %w", err)
	}
	// SQLite allows a single writer. Under WAL, readers proceed concurrently; a small
	// pool keeps contention low without starving workers.
	sqlDB.SetMaxOpenConns(32)
	sqlDB.SetMaxIdleConns(8)
	sqlDB.SetConnMaxLifetime(time.Hour)

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		sqlDB.Close()
		return nil, MigrateResult{}, fmt.Errorf("db: ping: %w", err)
	}
	d := &DB{SQL: sqlDB, path: path}
	res, err := d.applyMigrations(ctx)
	if err != nil {
		sqlDB.Close()
		return nil, res, err
	}
	return d, res, nil
}

// Path returns the file path the database was opened from.
func (d *DB) Path() string { return d.path }

// Close closes the underlying pool.
func (d *DB) Close() error { return d.SQL.Close() }

type migration struct {
	version int
	name    string
	sql     string
}

func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		parts := strings.SplitN(e.Name(), "_", 2)
		v, err := strconv.Atoi(parts[0])
		if err != nil {
			return nil, fmt.Errorf("migration %q: bad version prefix", e.Name())
		}
		data, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: v, name: e.Name(), sql: string(data)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	for i := 1; i < len(out); i++ {
		if out[i].version == out[i-1].version {
			return nil, fmt.Errorf("duplicate migration version %d", out[i].version)
		}
	}
	return out, nil
}

func (d *DB) applyMigrations(ctx context.Context) (MigrateResult, error) {
	migrations, err := loadMigrations()
	if err != nil {
		return MigrateResult{}, err
	}
	if _, err := d.SQL.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    INTEGER PRIMARY KEY,
			name       TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		)`); err != nil {
		return MigrateResult{}, fmt.Errorf("create schema_migrations: %w", err)
	}
	var current int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return MigrateResult{}, err
	}
	res := MigrateResult{Version: current}
	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		if err := d.applyOne(ctx, m); err != nil {
			return res, fmt.Errorf("migration %s: %w", m.name, err)
		}
		res.Applied = append(res.Applied, m.version)
		res.Version = m.version
	}
	return res, nil
}

func (d *DB) applyOne(ctx context.Context, m migration) error {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
		m.version, m.name, time.Now().UTC().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

// SchemaVersion returns the highest applied migration.
func (d *DB) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := d.SQL.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

// IntegrityCheck runs SQLite's PRAGMA integrity_check and reports whether the
// database is structurally sound.
func (d *DB) IntegrityCheck(ctx context.Context) error {
	var result string
	if err := d.SQL.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity_check: %s", result)
	}
	return nil
}

// -- transaction helper -------------------------------------------------------

// Tx runs fn inside a transaction. fn returning an error rolls back; a nil error
// commits. Nested callers must pass the same *sql.Tx explicitly through db methods
// that take a DBTX, so a request admission stays one short transaction.
func (d *DB) Tx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return d.TxOpts(ctx, nil, fn)
}

// TxOpts is Tx with explicit options. modernc.org/sqlite has no deferred/immediate
// switch on BeginTx, so a plain transaction is used; the busy_timeout on every
// connection absorbs writer contention, and callers with hot paths keep the
// transaction short and retry on SQLITE_BUSY.
func (d *DB) TxOpts(ctx context.Context, opts *sql.TxOptions, fn func(tx *sql.Tx) error) error {
	tx, err := d.SQL.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() {
		// Rollback after an explicit Commit is a no-op returning ErrTxDone.
		_ = tx.Rollback()
	}()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// WriteTx is Tx for work that reads before it writes. A plain transaction starts as a reader,
// and if another writer commits before its first write SQLite refuses that write at once,
// whatever the busy timeout. Taking the write lock first makes the work wait its turn instead.
func (d *DB) WriteTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	return d.Tx(ctx, func(tx *sql.Tx) error {
		// Changes no row; an UPDATE takes the lock before it looks for one.
		if _, err := tx.ExecContext(ctx, `UPDATE requests SET id = id WHERE 0`); err != nil {
			return err
		}
		return fn(tx)
	})
}

// DBTX is satisfied by both *sql.DB and *sql.Tx so query helpers work inside or
// outside a transaction.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// IsUniqueViolation reports whether err is a SQLite UNIQUE constraint failure.
func IsUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// IsBusy reports whether err is a transient SQLITE_BUSY/locked failure that is safe
// to retry.
func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "SQLITE_BUSY")
}

// NowMS is the canonical timestamp representation: UTC milliseconds.
func NowMS() int64 { return time.Now().UTC().UnixMilli() }

// MS converts a stored millisecond epoch to a time, treating 0 as the zero time.
func MS(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// ToMS converts a time to stored milliseconds.
func ToMS(t time.Time) int64 { return t.UTC().UnixMilli() }

// NullMS converts an optional time to a nullable column value.
func NullMS(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().UnixMilli()
}

// MSFromNull converts a nullable column to an optional time.
func MSFromNull(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := MS(n.Int64)
	return &t
}
