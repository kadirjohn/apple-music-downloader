package db

import (
	"context"
	"database/sql"
	"time"
)

// AuditEntry is one append-only operator action record.
type AuditEntry struct {
	ActorUserID  string
	Action       string
	ResourceType string
	ResourceID   string
	DiffRedacted string
	Outcome      string
	RequestID    string
	CreatedAt    time.Time
}

// AppendAudit writes an audit row. Audit is append-only in application behaviour:
// there is deliberately no update or delete helper.
func (d *DB) AppendAudit(ctx context.Context, e AuditEntry) error {
	if e.Outcome == "" {
		e.Outcome = "ok"
	}
	if e.DiffRedacted == "" {
		e.DiffRedacted = "{}"
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = MS(NowMS())
	}
	_, err := d.SQL.ExecContext(ctx, `
		INSERT INTO audit_log (actor_user_id, action, resource_type, resource_id, diff_redacted,
		  outcome, request_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ActorUserID, e.Action, e.ResourceType, e.ResourceID, e.DiffRedacted,
		e.Outcome, e.RequestID, ToMS(e.CreatedAt))
	return err
}

// ListAudit returns recent audit rows, newest first.
func (d *DB) ListAudit(ctx context.Context, limit, offset int) ([]AuditEntry, int, error) {
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log`).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.SQL.QueryContext(ctx, `
		SELECT actor_user_id, action, resource_type, resource_id, diff_redacted, outcome, request_id, created_at
		FROM audit_log ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var created int64
		if err := rows.Scan(&e.ActorUserID, &e.Action, &e.ResourceType, &e.ResourceID,
			&e.DiffRedacted, &e.Outcome, &e.RequestID, &created); err != nil {
			return nil, 0, err
		}
		e.CreatedAt = MS(created)
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// ListBackupRuns returns recent backup records, newest first.
func (d *DB) ListBackupRuns(ctx context.Context, limit int) ([]BackupRunRow, error) {
	rows, err := d.SQL.QueryContext(ctx, `
		SELECT id, kind, state, destination_ref, checksum, bytes, created_at, finished_at, verified_at, error_code
		FROM backup_runs ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BackupRunRow{}
	for rows.Next() {
		var r BackupRunRow
		var created int64
		var finished, verified sql.NullInt64
		var destinationRef string // never leaves the process
		if err := rows.Scan(&r.ID, &r.Kind, &r.State, &destinationRef, &r.Checksum, &r.Bytes,
			&created, &finished, &verified, &r.ErrorCode); err != nil {
			return nil, err
		}
		r.CreatedAt = MS(created)
		r.FinishedAt, r.VerifiedAt = MSFromNull(finished), MSFromNull(verified)
		out = append(out, r)
	}
	return out, rows.Err()
}

// BackupRunRow is one backup history entry.
// BackupRunRow is one backup history entry as exposed to the admin UI. The server
// filesystem path is deliberately not part of the API shape.
type BackupRunRow struct {
	ID         string     `json:"backup_id"`
	Kind       string     `json:"kind"`
	State      string     `json:"state"`
	Checksum   string     `json:"checksum"`
	Bytes      int64      `json:"bytes"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
	ErrorCode  string     `json:"error_code,omitempty"`
}
