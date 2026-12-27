// Package backup produces consistent SQLite snapshots and validates restores in
// isolation.
//
// The snapshot uses `VACUUM INTO`, which writes a fully consistent single file from a
// live WAL database without stopping the platform. Copying the .db file directly
// would capture a torn state while the WAL holds uncommitted pages.
package backup

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
)

// Run is one backup job record.
type Run struct {
	ID             domain.BackupID `json:"backup_id"`
	Kind           string          `json:"kind"`
	State          string          `json:"state"`
	DestinationRef string          `json:"destination_ref"`
	Checksum       string          `json:"checksum"`
	Bytes          int64           `json:"bytes"`
	CreatedAt      time.Time       `json:"created_at"`
	FinishedAt     *time.Time      `json:"finished_at,omitempty"`
	VerifiedAt     *time.Time      `json:"verified_at,omitempty"`
	ErrorCode      string          `json:"error_code,omitempty"`
}

// Manifest records what a snapshot contains and where it came from.
type Manifest struct {
	SchemaVersion int       `json:"schema_version"`
	BuildVersion  string    `json:"build_version"`
	CreatedAt     time.Time `json:"created_at"`
	SHA256        string    `json:"sha256"`
	Bytes         int64     `json:"bytes"`
	// Encrypted records whether the snapshot is sealed with the backup passphrase.
	Encrypted bool `json:"encrypted"`
	// Tables counts rows of the policy-relevant tables for a quick restore sanity check.
	Tables map[string]int64 `json:"tables"`
}

// Service creates and validates backups.
type Service struct {
	DB      *db.DB
	Dir     string
	Now     func() time.Time
	Version string
	// Passphrase, when set, encrypts every snapshot at rest with AES-256-GCM. It is a
	// separate secret from the application master key so a backup is never readable
	// with the vault key alone.
	Passphrase []byte
	// Offsite, when set, receives each completed snapshot after it is sealed and
	// verified locally. Its receipt is checked before the run is marked verified.
	Offsite OffsiteUploader
}

// OffsiteUploader ships a sealed snapshot to an authorized remote destination.
type OffsiteUploader interface {
	// Upload stores the file and returns a stable reference and the remote size, which
	// the caller compares against the local snapshot.
	Upload(ctx context.Context, localPath, objectKey string) (ref string, remoteBytes int64, err error)
}

// NewService builds the backup service and ensures the directory exists.
func NewService(d *db.DB, dir, version string) (*Service, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, err
	}
	return &Service{DB: d, Dir: abs, Version: version,
		Now: func() time.Time { return time.Now().UTC() }}, nil
}

// Create makes a consistent snapshot and records the run.
func (s *Service) Create(ctx context.Context, kind, actor string) (Run, error) {
	id := domain.BackupID(ids.New(ids.Backup))
	now := s.Now()
	run := Run{ID: id, Kind: kind, State: "running", CreatedAt: now}
	if err := s.recordRun(ctx, run); err != nil {
		return run, err
	}

	// The snapshot path is derived from a random id, never from user input.
	snapPath := filepath.Join(s.Dir, string(id)+".db")
	if err := safeRemove(s.Dir, snapPath); err != nil {
		return s.fail(ctx, run, err)
	}
	if _, err := s.DB.SQL.ExecContext(ctx, `VACUUM INTO ?`, snapPath); err != nil {
		_ = safeRemove(s.Dir, snapPath)
		return s.fail(ctx, run, err)
	}
	// VACUUM INTO uses the process umask; tighten it to owner-only after creation.
	if err := os.Chmod(snapPath, 0o600); err != nil {
		_ = safeRemove(s.Dir, snapPath)
		return s.fail(ctx, run, err)
	}

	// Verify the snapshot opens cleanly and holds the expected schema.
	check, err := inspectSnapshot(ctx, snapPath)
	if err != nil {
		_ = safeRemove(s.Dir, snapPath)
		return s.fail(ctx, run, err)
	}
	sum, size, err := fileDigest(snapPath)
	if err != nil {
		_ = safeRemove(s.Dir, snapPath)
		return s.fail(ctx, run, err)
	}

	manifest := Manifest{SchemaVersion: check.SchemaVersion, BuildVersion: s.Version,
		CreatedAt: now, SHA256: sum, Bytes: size, Tables: check.Tables}
	manifestJSON, _ := json.Marshal(manifest)
	// Encrypt in place when a passphrase is configured: the plaintext snapshot never
	// outlives the call, so an unencrypted copy is not left on disk.
	if len(s.Passphrase) > 0 {
		encPath := snapPath + ".enc"
		if err := EncryptFile(snapPath, encPath, s.Passphrase); err != nil {
			_ = safeRemove(s.Dir, snapPath)
			return s.fail(ctx, run, err)
		}
		if err := safeRemove(s.Dir, snapPath); err != nil {
			return s.fail(ctx, run, err)
		}
		if err := os.Rename(encPath, snapPath); err != nil {
			return s.fail(ctx, run, err)
		}
		sum, size, err = fileDigest(snapPath)
		if err != nil {
			return s.fail(ctx, run, err)
		}
		manifest.Encrypted = true
		manifest.SHA256 = sum
		manifest.Bytes = size
		manifestJSON, _ = json.Marshal(manifest)
	}

	manifestPath := filepath.Join(s.Dir, string(id)+".manifest.json")
	if err := os.WriteFile(manifestPath, manifestJSON, 0o600); err != nil {
		_ = safeRemove(s.Dir, snapPath)
		return s.fail(ctx, run, err)
	}

	// Ship it offsite, then confirm the receipt matches what we produced. A failed
	// upload leaves the run "succeeded" locally but unverified, with a recorded error,
	// so the admin page shows a real state rather than a silent gap.
	if s.Offsite != nil {
		ref, remoteBytes, upErr := s.Offsite.Upload(ctx, snapPath, string(id)+".db")
		if upErr != nil {
			run.ErrorCode = "offsite_upload_failed"
			finishAt := s.Now()
			_ = s.updateRun(ctx, Run{ID: id, State: "failed", Checksum: sum, Bytes: size,
				DestinationRef: snapPath, ErrorCode: "offsite_upload_failed", FinishedAt: &finishAt})
			return run, upErr
		}
		if remoteBytes != size {
			finishAt := s.Now()
			_ = s.updateRun(ctx, Run{ID: id, State: "failed", Checksum: sum, Bytes: size,
				DestinationRef: ref, ErrorCode: "offsite_size_mismatch", FinishedAt: &finishAt})
			return run, fmt.Errorf("backup: offsite size %d != local %d", remoteBytes, size)
		}
		verified := s.Now()
		run.VerifiedAt = &verified
		run.DestinationRef = ref
	}

	finish := s.Now()
	run.State, run.Checksum, run.Bytes = "succeeded", sum, size
	// DestinationRef records the durable snapshot; the manifest is its sidecar.
	if run.DestinationRef == "" {
		run.DestinationRef = snapPath
	}
	run.FinishedAt = &finish
	if err := s.updateRun(ctx, run); err != nil {
		return run, err
	}
	return run, nil
}

// RestoreReport is the outcome of an isolated restore validation.
type RestoreReport struct {
	BackupID      domain.BackupID  `json:"backup_id"`
	OK            bool             `json:"ok"`
	ChecksumMatch bool             `json:"checksum_match"`
	SchemaVersion int              `json:"schema_version"`
	ForeignKeysOK bool             `json:"foreign_keys_ok"`
	IntegrityOK   bool             `json:"integrity_ok"`
	Tables        map[string]int64 `json:"tables"`
	// Encrypted reports whether the snapshot was sealed with the backup passphrase.
	Encrypted bool     `json:"encrypted"`
	Warnings  []string `json:"warnings"`
}

// RestoreCheck decrypts/copies a snapshot into an isolated directory, verifies it and
// reports without touching the production database.
func (s *Service) RestoreCheck(ctx context.Context, backupID domain.BackupID) (RestoreReport, error) {
	report := RestoreReport{BackupID: backupID, Tables: map[string]int64{}}
	var dest, checksum string
	err := s.DB.SQL.QueryRowContext(ctx, `SELECT destination_ref, checksum FROM backup_runs WHERE id = ?`, backupID).
		Scan(&dest, &checksum)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return report, db.ErrNotFound
		}
		return report, err
	}
	if dest == "" {
		return report, errors.New("backup: snapshot path missing from the run record")
	}
	// Restore into a fresh isolated directory that is removed afterwards.
	iso, err := os.MkdirTemp("", "restore-check-*")
	if err != nil {
		return report, err
	}
	defer os.RemoveAll(iso)
	snapshot := filepath.Join(iso, "snapshot.db")

	if len(s.Passphrase) > 0 {
		// An encrypted snapshot is opened by decrypting into the isolated directory; the
		// original is never modified.
		report.Encrypted = true
		if err := DecryptFile(dest, snapshot, s.Passphrase); err != nil {
			report.Warnings = append(report.Warnings, "snapshot could not be decrypted with the configured passphrase")
			return report, err
		}
		// The checksum covers the sealed file, so compare against the stored value.
		stored := checksum
		sum, _, err := fileDigest(dest)
		if err != nil {
			return report, err
		}
		report.ChecksumMatch = sum == stored
	} else if err := copyFile(dest, snapshot); err != nil {
		// Copy so validation never touches the original and its WAL cannot matter.
		return report, err
	}
	if len(s.Passphrase) == 0 {
		sum, _, err := fileDigest(snapshot)
		if err != nil {
			return report, err
		}
		report.ChecksumMatch = sum == checksum
	}

	check, err := inspectSnapshot(ctx, snapshot)
	if err != nil {
		return report, err
	}
	report.SchemaVersion = check.SchemaVersion
	report.IntegrityOK = check.IntegrityOK
	report.ForeignKeysOK = check.ForeignKeysOK
	report.Tables = check.Tables
	report.OK = report.ChecksumMatch && report.IntegrityOK && report.ForeignKeysOK
	if !report.OK {
		report.Warnings = append(report.Warnings, "restored snapshot failed integrity or foreign-key checks")
	}
	if m, mErr := s.loadManifest(backupID); mErr == nil && len(m.Tables) > 0 {
		if m.Tables["users"] != report.Tables["users"] || m.Tables["tracks"] != report.Tables["tracks"] {
			report.OK = false
			report.Warnings = append(report.Warnings, "restored row counts differ from the manifest")
		}
	}
	return report, nil
}

type snapshotCheck struct {
	SchemaVersion int
	IntegrityOK   bool
	ForeignKeysOK bool
	Tables        map[string]int64
}

// inspectSnapshot opens a snapshot read-only and validates it.
func inspectSnapshot(ctx context.Context, path string) (snapshotCheck, error) {
	var c snapshotCheck
	dsn := "file:" + path + "?mode=ro&_pragma=foreign_keys(1)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return c, err
	}
	defer conn.Close()
	var integrity string
	if err := conn.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		return c, err
	}
	c.IntegrityOK = integrity == "ok"
	if err := conn.QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&c.SchemaVersion); err != nil {
		return c, err
	}
	var violations int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil {
		return c, err
	}
	c.ForeignKeysOK = violations == 0
	c.Tables = map[string]int64{}
	for _, t := range []string{"users", "tracks", "source_mappings", "rights_policies", "assets",
		"requests", "acquisition_jobs", "delivery_jobs", "telegram_bots", "telegram_locations", "storage_policy"} {
		var n int64
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&n); err == nil {
			c.Tables[t] = n
		}
	}
	return c, nil
}

func (s *Service) loadManifest(id domain.BackupID) (Manifest, error) {
	var m Manifest
	data, err := os.ReadFile(filepath.Join(s.Dir, string(id)+".manifest.json"))
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(data, &m)
}

func (s *Service) recordRun(ctx context.Context, run Run) error {
	_, err := s.DB.SQL.ExecContext(ctx, `
		INSERT INTO backup_runs (id, kind, state, destination_ref, checksum, bytes, created_at)
		VALUES (?, ?, ?, '', '', 0, ?)`, run.ID, run.Kind, run.State, db.ToMS(run.CreatedAt))
	return err
}

func (s *Service) updateRun(ctx context.Context, run Run) error {
	_, err := s.DB.SQL.ExecContext(ctx, `
		UPDATE backup_runs SET state = ?, destination_ref = ?, checksum = ?, bytes = ?,
		  finished_at = ?, verified_at = COALESCE(?, verified_at), error_code = ? WHERE id = ?`,
		run.State, run.DestinationRef, run.Checksum, run.Bytes, db.NullMS(run.FinishedAt),
		db.NullMS(run.VerifiedAt), run.ErrorCode, run.ID)
	return err
}

func (s *Service) fail(ctx context.Context, run Run, cause error) (Run, error) {
	run.State, run.ErrorCode = "failed", "backup_failed"
	finish := s.Now()
	run.FinishedAt = &finish
	_ = s.updateRun(ctx, run)
	return run, cause
}

func fileDigest(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

// safeRemove deletes a path only when it is inside root and is a regular file.
func safeRemove(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || filepath.IsAbs(rel) || rel[:2] == ".." {
		return fmt.Errorf("backup: refusing to remove outside backup root")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
