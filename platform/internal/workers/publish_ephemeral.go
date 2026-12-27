package workers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// EphemeralPublisher commits a verified staged file as a `local_ephemeral` location
// with a TTL. The staged bytes are moved into a location-scoped name so the location
// outlives the acquisition job's staging directory.
type EphemeralPublisher struct {
	DB      *db.DB
	Staging *ephemeral.Store
	TTL     time.Duration
	RootRef string
	Now     func() time.Time
}

// Name implements Publisher.
func (p *EphemeralPublisher) Name() domain.DeliveryMode { return domain.ModeLocalEphemeral }

// Publish implements Publisher.
func (p *EphemeralPublisher) Publish(ctx context.Context, tx *sql.Tx, claim *queue.Claim, asset domain.Asset, staged StagedFile) error {
	now := p.now()
	// A stable relative path per asset, so the same logical asset never leaves two
	// live copies behind.
	rel := fmt.Sprintf("loc/%s/%s%s", asset.ID[:8], asset.ID, extFor(staged.Container))
	// If this asset's published file already exists, Finalize already ran for it and
	// moved the staged source away; re-publishing must not fail on a missing source.
	if _, statErr := p.Staging.Stat(rel); statErr != nil {
		if err := p.Finalize(staged.Rel, rel); err != nil {
			return err
		}
	}
	until := now.Add(p.TTL)
	loc := domain.LocalLocation{
		ID: domain.LocationID(ids.New(ids.Location)), AssetID: asset.ID,
		StorageKind: domain.StorageEphemeral, RootRef: p.RootRef, RelativePath: rel,
		Bytes: staged.Bytes, SHA256: staged.SHA256, HealthState: domain.HealthHealthy,
		Availability: domain.AvailActive, AvailableUntil: &until,
	}
	if err := db.InsertLocalLocation(ctx, tx, loc); err != nil {
		// The path is derived from the asset id, so a retry after a failed publish (or a
		// re-preparation after cleanup) targets the same path. Re-publishing is
		// idempotent: refresh the existing row instead of failing the job.
		if !db.IsUniqueViolation(err) {
			return err
		}
		return db.RefreshEphemeralLocation(ctx, tx, p.RootRef, rel, staged.Bytes, staged.SHA256, until)
	}
	return db.SetAssetRecoverability(ctx, tx, asset.ID, recoverabilityFor(ctx, p.DB, asset, false))
}

// Finalize moves staged bytes to their location path (same filesystem rename).
func (p *EphemeralPublisher) Finalize(from, to string) error {
	if err := ephemeral.ValidateRel(from); err != nil {
		return err
	}
	if err := ephemeral.ValidateRel(to); err != nil {
		return err
	}
	src, err := p.Staging.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	// Copy through the bounded writer, then remove the staging copy. A rename across
	// directories inside one root would be cheaper, but writing through the same
	// hashing/limit path keeps the invariants identical.
	dst, err := p.Staging.Write(io.Reader(src), ephemeral.WriteOptions{Rel: to})
	if err != nil {
		return err
	}
	_ = dst
	return p.Staging.Remove(from)
}

func extFor(container string) string {
	switch container {
	case "wav":
		return ".wav"
	case "flac":
		return ".flac"
	case "m4a":
		return ".m4a"
	case "mp3":
		return ".mp3"
	default:
		return ".bin"
	}
}

// RandomSuffix produces a short opaque token (used for deterministic object keys).
func RandomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (p *EphemeralPublisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now().UTC()
}
