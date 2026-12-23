// Package cache keeps media location health honest.
//
// Telegram file references and object-store keys are database rows that outlive the
// thing they point at: a channel message can be deleted, a bot can lose access, an
// object can be overwritten. This package re-verifies those references on a bounded,
// low-frequency schedule and records what it observed, so delivery never silently
// promises a file that is gone.
package cache

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// Store is the persistence this checker needs.
type Checker struct {
	DB      *db.DB
	Staging *ephemeral.Store
	Now     func() time.Time
	Logger  *slog.Logger
	// Batch bounds how many locations one pass examines, so a health scan can never
	// consume the delivery budget.
	Batch int
}

// Result summarises one scan.
type Result struct {
	Checked int
	Healthy int
	Missing int
	Suspect int
}

// CheckLocalLocations verifies the on-disk state of ephemeral and library files.
//
// It only marks a file `missing` on positive evidence (the file cannot be opened and
// the error is "not exist"). A permission error or I/O failure is `suspect`, because
// declaring a transient condition "missing" would discard a usable file.
func (c *Checker) CheckLocalLocations(ctx context.Context) (Result, error) {
	locs, err := c.DB.ActiveEphemeralLocations(ctx)
	if err != nil {
		return Result{}, err
	}
	if c.Batch > 0 && len(locs) > c.Batch {
		locs = locs[:c.Batch]
	}
	res := Result{}
	for _, loc := range locs {
		res.Checked++
		_, statErr := c.Staging.Stat(loc.RelativePath)
		var health domain.LocationHealth
		switch {
		case statErr == nil:
			health = domain.HealthHealthy
			res.Healthy++
		case errors.Is(statErr, os.ErrNotExist):
			health = domain.HealthMissing
			res.Missing++
			c.log().Warn("local location missing on disk",
				"location", loc.ID, "asset", loc.AssetID)
		default:
			health = domain.HealthSuspect
			res.Suspect++
			c.log().Warn("local location unreadable", "location", loc.ID, "error", statErr)
		}
		if loc.HealthState != health {
			if err := c.DB.SetLocalLocationHealth(ctx, loc.ID, health); err != nil {
				return res, err
			}
			if health == domain.HealthMissing {
				c.recordEvent(ctx, loc, "asset_location_health_changed", "missing")
			}
		}
	}
	return res, nil
}

// MarkTelegramSuspect flags native references that have not been verified within the
// staleness window. It never marks them missing: Telegram offers no general
// message-existence guarantee, and a send is the only definitive test.
func (c *Checker) MarkTelegramSuspect(ctx context.Context, maxAge time.Duration) (int, error) {
	if maxAge <= 0 {
		maxAge = 7 * 24 * time.Hour
	}
	cutoff := c.now().Add(-maxAge)
	n, err := c.DB.MarkStaleTelegramLocationsSuspect(ctx, cutoff)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		c.log().Info("native references marked suspect", "count", n)
	}
	return n, nil
}

// RunOnce performs one bounded pass over local locations and native staleness.
func (c *Checker) RunOnce(ctx context.Context) (Result, error) {
	res, err := c.CheckLocalLocations(ctx)
	if err != nil {
		return res, err
	}
	// A week without a successful send is "unknown quality", not "gone".
	if _, err := c.MarkTelegramSuspect(ctx, 7*24*time.Hour); err != nil {
		return res, err
	}
	return res, nil
}

// Run loops until the context is cancelled.
func (c *Checker) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := c.RunOnce(ctx); err != nil {
				c.log().Error("cache health check", "error", err)
			}
		}
	}
}

func (c *Checker) recordEvent(ctx context.Context, loc domain.LocalLocation, kind, state string) {
	// Best effort: a health event must never fail the scan.
	_ = c.DB.AppendAudit(ctx, db.AuditEntry{
		Action: "cache." + kind, ResourceType: "location", ResourceID: string(loc.ID),
		DiffRedacted: `{"health_state":"` + state + `"}`, CreatedAt: c.now(),
	})
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now().UTC()
}

func (c *Checker) log() *slog.Logger {
	if c.Logger != nil {
		return c.Logger
	}
	return slog.Default()
}
