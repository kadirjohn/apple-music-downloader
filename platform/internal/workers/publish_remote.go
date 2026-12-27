package workers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// RemoteStore is the object-store surface the publisher needs.
type RemoteStore interface {
	ObjectKey(assetID, sha256hex, container string) string
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	Stat(ctx context.Context, key string) (int64, error)
}

// RemotePublisher publishes verified bytes into the approved private object store and
// records an object location. No media is retained on the VPS.
type RemotePublisher struct {
	DB        *db.DB
	Staging   *ephemeral.Store
	Store     RemoteStore
	BackendID string
	BucketRef string
	Now       func() time.Time
}

// Name implements Publisher.
func (p *RemotePublisher) Name() domain.DeliveryMode { return domain.ModeWebRemote }

// Publish implements Publisher.
func (p *RemotePublisher) Publish(ctx context.Context, tx *sql.Tx, claim *queue.Claim, asset domain.Asset, staged StagedFile) error {
	if p.Store == nil {
		return errors.New("remote: no object store configured")
	}
	key := p.Store.ObjectKey(string(asset.ID), staged.SHA256, staged.Container)

	src, err := p.Staging.Open(staged.Rel)
	if err != nil {
		return err
	}
	defer src.Close()
	if err := p.Store.Put(ctx, key, src, staged.Bytes, staged.MIME); err != nil {
		return fmt.Errorf("remote publish: %w", err)
	}
	// Confirm the object exists at the expected size before recording it as healthy.
	size, err := p.Store.Stat(ctx, key)
	if err != nil {
		return fmt.Errorf("remote verify: %w", err)
	}
	if size != staged.Bytes {
		return fmt.Errorf("remote verify: size %d != %d", size, staged.Bytes)
	}

	// Register the backend once so the location's foreign key resolves; this is the
	// operator's approval of the destination recorded in the database.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO storage_backends (id, kind, display_name, config_safe_json, state, created_at)
		VALUES (?, 's3', 'Remote object store', '{}', 'enabled', ?)
		ON CONFLICT(id) DO NOTHING`, p.BackendID, db.NowMS()); err != nil {
		return err
	}

	now := p.now()
	_, err = tx.ExecContext(ctx, `
		INSERT INTO object_locations (id, asset_id, backend_id, bucket_ref, object_key, version_id,
		  bytes, sha256, health_state, last_verified_at, last_error_code, created_at)
		VALUES (?, ?, ?, ?, ?, '', ?, ?, 'healthy', ?, '', ?)
		ON CONFLICT(backend_id, bucket_ref, object_key) DO UPDATE SET
		  bytes = excluded.bytes, sha256 = excluded.sha256, health_state = 'healthy',
		  last_verified_at = excluded.last_verified_at, last_error_code = ''`,
		ids.New(ids.Location), asset.ID, p.BackendID, p.BucketRef, key,
		staged.Bytes, staged.SHA256, db.ToMS(now), db.ToMS(now))
	if err != nil {
		return err
	}
	// A remote object is a durable copy independent of local staging.
	return db.SetAssetRecoverability(ctx, tx, asset.ID, recoverabilityFor(ctx, p.DB, asset, true))
}

func (p *RemotePublisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now().UTC()
}
