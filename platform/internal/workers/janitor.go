package workers

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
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
}

// RunOnce performs one cleanup pass and returns how many files were removed.
func (j *Janitor) RunOnce(ctx context.Context) (int, error) {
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
	removed += orphans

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
