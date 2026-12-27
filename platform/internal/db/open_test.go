package db

import (
	"context"
	"path/filepath"
	"testing"
)

func TestOpenMigratesAndReopens(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "platform.db")
	ctx := context.Background()
	d, res, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if len(res.Applied) == 0 {
		t.Fatalf("expected migrations applied")
	}
	var fk int
	if err := d.SQL.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("pragma: %v", err)
	}
	if fk != 1 {
		t.Fatalf("foreign_keys = %d", fk)
	}
	if err := d.IntegrityCheck(ctx); err != nil {
		t.Fatalf("integrity: %v", err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	d2, res2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer d2.Close()
	if len(res2.Applied) != 0 {
		t.Fatalf("reopen should not apply migrations, got %v", res2.Applied)
	}
	var name string
	if err := d2.SQL.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='tracks_fts'`).Scan(&name); err != nil {
		t.Fatalf("fts missing: %v", err)
	}
}
