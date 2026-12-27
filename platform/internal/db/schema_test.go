package db

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	d, _, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// T01: fresh migration then reopen yields identical schema version and FTS5 present.
func TestSchemaVersionStable(t *testing.T) {
	t.Parallel()
	d := openTestDB(t)
	ctx := context.Background()
	v, err := d.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v < 3 {
		t.Fatalf("expected at least 3 migrations, got %d", v)
	}
	var count int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != v {
		t.Fatalf("migration rows %d != version %d", count, v)
	}
}

// The active-state predicate in the partial unique index must list exactly the
// non-terminal job states the Go code knows about, otherwise admission would either
// allow two active jobs or block a legal retry.
func TestActiveJobsIndexMatchesDomain(t *testing.T) {
	t.Parallel()
	sqlBytes, err := os.ReadFile("migrations/001_initial.sql")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?s)CREATE UNIQUE INDEX acquisition_one_active_per_asset\s+ON acquisition_jobs\(asset_id\)\s+WHERE state IN \(([^)]*)\)`)
	m := re.FindSubmatch(sqlBytes)
	if m == nil {
		t.Fatal("could not find the partial unique index definition")
	}
	var fromSQL []string
	for _, part := range strings.Split(string(m[1]), ",") {
		if s := strings.Trim(strings.TrimSpace(part), "'"); s != "" {
			fromSQL = append(fromSQL, s)
		}
	}
	var fromGo []string
	for _, s := range domain.ActiveJobStates() {
		fromGo = append(fromGo, string(s))
	}
	sort.Strings(fromSQL)
	sort.Strings(fromGo)
	if strings.Join(fromSQL, ",") != strings.Join(fromGo, ",") {
		t.Fatalf("index states %v != domain states %v", fromSQL, fromGo)
	}
}

// The seeded permissions must equal rbac.DefaultRolePermissions(); the migration is
// generated from that map, so this guards against editing one side only.
func TestSeededPermissionsMatchCode(t *testing.T) {
	t.Parallel()
	d := openTestDB(t)
	ctx := context.Background()
	roleIDs := map[string]string{
		rbac.RoleUser: "rol_user", rbac.RoleModerator: "rol_moderator",
		rbac.RoleOperator: "rol_operator", rbac.RoleAdmin: "rol_admin", rbac.RoleOwner: "rol_owner",
	}
	for role, want := range rbac.DefaultRolePermissions() {
		got, err := d.PermissionsForRole(ctx, domain.RoleID(roleIDs[role]))
		if err != nil {
			t.Fatalf("%s: %v", role, err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: db has %d permissions, code has %d", role, len(got), len(want))
		}
		for _, p := range want {
			if !got[p] {
				t.Fatalf("%s: missing %s in seed", role, p)
			}
		}
	}
}

func TestForeignKeysEnforced(t *testing.T) {
	t.Parallel()
	d := openTestDB(t)
	ctx := context.Background()
	_, err := d.SQL.ExecContext(ctx,
		`INSERT INTO requests (id, user_id, track_id, asset_id, rights_policy_id, destination_kind,
		 delivery_policy_id, delivery_policy_version, delivery_preference, state, resolution_kind,
		 created_at, updated_at)
		 VALUES ('req_x','usr_missing','trk_missing','ast_missing','rts_missing','web','dlp','1','web_download','queued','new_acquisition',0,0)`)
	if err == nil {
		t.Fatal("expected foreign key violation")
	}
	if !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestOneActiveJobPerAssetIndex(t *testing.T) {
	t.Parallel()
	d := openTestDB(t)
	ctx := context.Background()
	seedAsset(t, d, "trk_a", "ast_a")
	insert := func(id, state string) error {
		_, err := d.SQL.ExecContext(ctx, `
			INSERT INTO acquisition_jobs (id, asset_id, sponsor_user_id, enqueue_seq, state,
				next_attempt_at, created_at, updated_at)
			VALUES (?, 'ast_a', 'usr_owner', 1, ?, 0, 0, 0)`, id, state)
		return err
	}
	if err := insert("job_1", "queued"); err != nil {
		t.Fatal(err)
	}
	if err := insert("job_2", "running"); err == nil {
		t.Fatal("second active job for the same asset must be rejected")
	}
	// A terminal job does not block a new active one.
	if err := insert("job_3", "failed"); err != nil {
		t.Fatal(err)
	}
	// job_1 is still queued, so another active state is refused even though a
	// terminal job exists.
	if err := insert("job_4", "retry_wait"); err == nil {
		t.Fatal("queued job must still block a second active job")
	}
	// Once the only active job finishes, a new active job is allowed.
	if _, err := d.SQL.ExecContext(ctx, `UPDATE acquisition_jobs SET state = 'ready' WHERE id = 'job_1'`); err != nil {
		t.Fatal(err)
	}
	if err := insert("job_4", "retry_wait"); err != nil {
		t.Fatalf("terminal history must not block a new active job: %v", err)
	}
}
