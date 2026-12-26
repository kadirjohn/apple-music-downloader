package workers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/guest"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// Janitor removes expired ephemeral bytes once no grant or transfer lease still
// needs them, and reclaims staging reservations.
//
// The rule is deliberately conservative: a location is only deleted after its TTL
// passed AND it has no live download grant AND no active transfer lease. That keeps
// a file alive for a slow downloader (T33) while still guaranteeing zero persistent
// media once everyone is done.
type Janitor struct {
	DB      *db.DB
	Staging *ephemeral.Store
	Now     func() time.Time
	Logger  *slog.Logger
	// Batch bounds how many locations one pass examines.
	Batch int
	// OrphanGrace is how old an unreferenced file must be before it is deleted, so a
	// stage being written right now is never removed from under a worker.
	OrphanGrace time.Duration
	// Guests is the visitor workspace; GuestRoot is its staging directory. Both are
	// optional: a deployment without guest access runs with neither.
	Guests    guestJanitorStore
	GuestRoot string
}

// guestJanitorStore is the janitor's narrow view of the guest workspace.
type guestJanitorStore interface {
	FinishedDeliveries(ctx context.Context, limit int) ([]guest.Request, error)
	ReadyRequests(ctx context.Context, limit int) ([]guest.Request, error)
	OpenTransfers(ctx context.Context, requestID string) (int, error)
	DetachAndExpire(ctx context.Context, requestID string) error
	PurgeExpired(ctx context.Context) (sessions, requests int64, err error)
	FailEndedJobs(ctx context.Context) error
	SQL() *sql.DB
}

// RunOnce performs one cleanup pass and returns how many files were removed.
func (j *Janitor) RunOnce(ctx context.Context) (int, error) {
	// Guest bytes are reclaimed on the same pass; the count is added to the member total
	// so an operator sees one truthful number for "files removed".
	guestRemoved, gerr := j.runGuest(ctx)
	if gerr != nil {
		j.log().Warn("guest janitor", "error", gerr)
	}
	now := j.now()
	locs, err := j.DB.ActiveEphemeralLocations(ctx)
	if err != nil {
		return 0, err
	}
	if j.Batch > 0 && len(locs) > j.Batch {
		locs = locs[:j.Batch]
	}
	removed := 0
	for _, loc := range locs {
		expired := loc.AvailableUntil != nil && !now.Before(*loc.AvailableUntil)
		grants, err := j.DB.LiveGrantsForLocation(ctx, loc.ID, now)
		if err != nil {
			return removed, err
		}
		leases, err := j.DB.ActiveTransferLeases(ctx, loc.ID, now)
		if err != nil {
			return removed, err
		}
		if !expired && grants == 0 && leases == 0 {
			// Live file: keep it.
			continue
		}
		if grants > 0 || leases > 0 {
			// Someone may still be downloading: close the location to new grants but
			// keep the bytes until the last lease finishes (T33).
			if !expired {
				if err := j.DB.Tx(ctx, func(tx *sql.Tx) error {
					return db.ExpireLocalLocation(ctx, tx, loc.ID)
				}); err != nil {
					return removed, err
				}
			}
			continue
		}
		// Delete the bytes first. Marking the row removed before the file is gone would
		// orphan the file on disk with no row tracking it, and nothing would ever
		// reclaim it.
		if err := j.Staging.Remove(loc.RelativePath); err != nil {
			j.log().Warn("janitor remove", "location", loc.ID, "error", err)
			continue
		}
		if err := j.DB.Tx(ctx, func(tx *sql.Tx) error {
			return db.RemoveLocalLocation(ctx, tx, loc.ID)
		}); err != nil {
			return removed, err
		}
		j.Staging.Release(loc.Bytes)
		removed++
	}
	// Reclaim bytes no row references — left by a crash between write and commit, or by
	// a location deleted while its file survived.
	orphans, err := j.sweepOrphans(ctx, now)
	if err != nil {
		return removed, err
	}
	removed += orphans + guestRemoved

	if removed > 0 {
		j.log().Info("janitor cleaned", "removed", removed, "orphans", orphans)
	}
	return removed, nil
}

func (j *Janitor) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now().UTC()
}

func (j *Janitor) log() *slog.Logger {
	if j.Logger != nil {
		return j.Logger
	}
	return slog.Default()
}

var _ = domain.AvailExpired

// sweepOrphans deletes files under the staging root that no active location row
// references and that are older than OrphanGrace. Without this, a crash between
// writing bytes and committing the location would leave media on disk forever.
func (j *Janitor) sweepOrphans(ctx context.Context, now time.Time) (int, error) {
	referenced, err := j.DB.ActiveRelativePaths(ctx)
	if err != nil {
		return 0, err
	}
	grace := j.OrphanGrace
	if grace <= 0 {
		grace = time.Hour
	}
	root := j.Staging.Root()
	removed := 0
	err = filepath.Walk(root, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return nil // a vanished path is not an error worth failing the pass
		}
		if info.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil || referenced[rel] {
			return nil
		}
		age := now.Sub(info.ModTime())
		if age < 0 {
			// The file is newer than our clock (clock skew, or a restored file with a
			// future mtime). A negative age would make every such file immortal, so
			// fall back to the filesystem's own view of age.
			age = time.Since(info.ModTime())
		}
		if age >= 0 && age < grace {
			return nil // possibly in flight
		}
		if rerr := j.Staging.Remove(rel); rerr != nil {
			j.log().Warn("janitor orphan remove", "path", rel, "error", rerr)
			return nil
		}
		removed++
		return nil
	})
	if err != nil {
		return removed, err
	}
	return removed, nil
}

// guestJanitor removes guest deliveries that are no longer downloadable: files whose
// request finished a transfer, whose ready deadline passed, or whose guest request was
// cancelled. It also reconciles orphaned guest files left by a crash.
//
// Two rules it must never break:
//   - it deletes only files under the guest root, never a member staging or library path
//     (the pointer to the guest store plus a root-prefix check make that structural);
//   - it waits for open transfers, so a slow reader is never cut off mid-file.
func (j *Janitor) runGuest(ctx context.Context) (int, error) {
	if j.Guests == nil || j.GuestRoot == "" {
		return 0, nil
	}
	now := j.now()
	removed := 0
	failed := 0

	// 1. Requests whose delivery completed: the bytes have served their purpose.
	done, err := j.Guests.FinishedDeliveries(ctx, 100)
	if err != nil {
		return removed, err
	}
	// 2. Requests whose ready deadline passed.
	ready, err := j.Guests.ReadyRequests(ctx, 200)
	if err != nil {
		return removed, err
	}
	candidates := append(append([]guest.Request{}, done...), ready...)
	for _, req := range candidates {
		expired := req.ReadyUntil != nil && !now.Before(*req.ReadyUntil)
		delivered := false
		for _, d := range done {
			if d.ID == req.ID {
				delivered = true
				break
			}
		}
		if !expired && !delivered {
			continue
		}
		if n, gerr := j.Guests.OpenTransfers(ctx, req.ID); gerr != nil {
			return removed, gerr
		} else if n > 0 {
			// Still being read: leave the bytes, but stop handing out new grants.
			continue
		}
		if req.StorageKey != "" {
			if err := removeUnder(j.GuestRoot, req.StorageKey); err != nil {
				j.log().Warn("guest janitor remove", "request", req.ID, "error", err)
				failed++
				continue
			}
			removed++
		}
		if err := j.Guests.DetachAndExpire(ctx, req.ID); err != nil {
			return removed, err
		}
	}

	// A visitor who left never asks again, so their requests learn the outcome here.
	if err := j.Guests.FailEndedJobs(ctx); err != nil {
		j.log().Warn("guest requests of ended jobs", "error", err)
	}

	// 3. Expire requests whose deadline the sweep above already passed but whose file was
	// kept alive by an open reader, plus workspace rows past their retention.
	if _, _, perr := j.Guests.PurgeExpired(ctx); perr != nil {
		j.log().Warn("guest workspace purge", "error", perr)
	}

	// 4. Orphan sweep: a file in the guest root that no live request names. It must be
	// older than the grace period so a file being written right now is never removed.
	if live, lerr := liveGuestKeys(ctx, j); lerr == nil {
		if n, serr := sweepOrphans(j.GuestRoot, live, now.Add(-j.grace())); serr == nil {
			removed += n
		}
	}
	if failed > 0 {
		j.log().Warn("guest janitor partial failure", "failed", failed)
	}
	return removed, nil
}

func liveGuestKeys(ctx context.Context, j *Janitor) (map[string]bool, error) {
	rows, err := j.Guests.SQL().QueryContext(ctx,
		`SELECT storage_key FROM guest_requests WHERE state IN ('queued','ready')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	live := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if key != "" {
			live[key] = true
		}
	}
	return live, rows.Err()
}

// removeUnder deletes a relative path only when it resolves inside root.
func removeUnder(root, rel string) error {
	if rel == "" || filepath.IsAbs(rel) || strings.Contains(rel, "..") {
		return errors.New("janitor: refusing unsafe guest path")
	}
	full := filepath.Join(root, rel)
	cleanRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	cleanFull, err := filepath.Abs(full)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(cleanFull, cleanRoot+string(filepath.Separator)) {
		return errors.New("janitor: path escapes guest root")
	}
	if err := os.Remove(cleanFull); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// sweepOrphans removes files under root that are absent from `live` and older than cutoff.
func sweepOrphans(root string, live map[string]bool, cutoff time.Time) (int, error) {
	removed := 0
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // a transient stat failure must not abort the whole sweep
		}
		if info.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if live[rel] || info.ModTime().After(cutoff) {
			return nil
		}
		if err := os.Remove(p); err == nil {
			removed++
		}
		return nil
	})
	return removed, err
}

func (j *Janitor) grace() time.Duration {
	if j.OrphanGrace > 0 {
		return j.OrphanGrace
	}
	return 15 * time.Minute
}
