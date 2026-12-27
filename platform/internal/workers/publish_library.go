package workers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// LibraryPublisher commits verified files into the optional persistent local library.
//
// The library root is a private directory outside the staging area and the metadata
// mount. File names are derived from opaque asset ids only; a user-supplied name can
// never influence a path. It is enabled only when the operator both sets
// PLATFORM_LIBRARY_ENABLED and selects a library-capable preset.
type LibraryPublisher struct {
	DB           *db.DB
	Staging      *ephemeral.Store
	Root         string
	MaxBytes     int64
	MaxFileBytes int64
	Now          func() time.Time
}

// NewLibraryPublisher prepares the library root.
func NewLibraryPublisher(d *db.DB, root string, maxBytes, maxFileBytes int64) (*LibraryPublisher, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("library: create root: %w", err)
	}
	return &LibraryPublisher{DB: d, Root: abs, MaxBytes: maxBytes, MaxFileBytes: maxFileBytes,
		Now: func() time.Time { return time.Now().UTC() }}, nil
}

// Name implements Publisher.
func (p *LibraryPublisher) Name() domain.DeliveryMode { return domain.ModeLocalLibrary }

// Publish implements Publisher with an atomic rename and a quota check.
func (p *LibraryPublisher) Publish(ctx context.Context, tx *sql.Tx, claim *queue.Claim, asset domain.Asset, staged StagedFile) error {
	if p.Staging == nil {
		return errors.New("library: publisher has no staging store configured")
	}
	if p.MaxBytes > 0 {
		var used int64
		if err := tx.QueryRowContext(ctx, `
			SELECT COALESCE(SUM(bytes),0) FROM local_locations
			WHERE storage_kind = 'library' AND availability = 'active'`).Scan(&used); err != nil {
			return err
		}
		if used+staged.Bytes > p.MaxBytes {
			return fmt.Errorf("%w: library quota %d + %d > %d", ephemeral.ErrFull, used, staged.Bytes, p.MaxBytes)
		}
	}
	// v1/<first-two-chars>/<asset_id>.<ext>
	ext := extFor(staged.Container)
	rel := filepath.Join("v1", string(asset.ID)[:2], string(asset.ID)+ext)

	src, err := p.Staging.Open(staged.Rel)
	if err != nil {
		return err
	}
	defer src.Close()
	dst := filepath.Join(p.Root, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	// Write to a temp sibling then rename, so a crash never leaves a partial library
	// file in place under the final name.
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}

	loc := domain.LocalLocation{
		ID: domain.LocationID(ids.New(ids.Location)), AssetID: asset.ID,
		StorageKind: domain.StorageLibrary, RootRef: "library", RelativePath: rel,
		Bytes: staged.Bytes, SHA256: staged.SHA256, HealthState: domain.HealthHealthy,
		Availability: domain.AvailActive,
	}
	if err := db.InsertLocalLocation(ctx, tx, loc); err != nil {
		_ = os.Remove(dst)
		return err
	}
	// A library copy is itself durable: the bytes survive staging cleanup.
	return db.SetAssetRecoverability(ctx, tx, asset.ID, recoverabilityFor(ctx, p.DB, asset, true))
}

// OpenLibraryFile opens a library file for web delivery (root-scoped).
func (p *LibraryPublisher) OpenLibraryFile(rel string) (*os.File, error) {
	if err := ephemeral.ValidateRel(rel); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(p.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Open(rel)
}
