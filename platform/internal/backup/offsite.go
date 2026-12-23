package backup

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

// ObjectOffsite ships snapshots into the configured object store under a dedicated
// prefix, so backups are stored separately from media.
type ObjectOffsite struct {
	Store  ObjectStore
	Prefix string
}

// ObjectStore is the subset of the object-store API backups need.
type ObjectStore interface {
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) error
	Stat(ctx context.Context, key string) (int64, error)
}

// Upload implements OffsiteUploader. The returned reference is the object key, which
// is stable and contains no credentials or absolute paths.
func (o *ObjectOffsite) Upload(ctx context.Context, localPath, objectKey string) (string, int64, error) {
	key := o.Prefix
	if key == "" {
		key = "backups"
	}
	key = strings.Trim(key, "/") + "/" + objectKey

	f, err := os.Open(localPath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if err := o.Store.Put(ctx, key, f, fi.Size(), "application/octet-stream"); err != nil {
		return "", 0, err
	}
	// Confirm the remote object exists at the expected size. A truncated or partially
	// uploaded snapshot is an unusable backup, so a mismatch is a failure here rather
	// than something the caller might forget to check.
	remote, err := o.Store.Stat(ctx, key)
	if err != nil {
		return "", 0, err
	}
	if remote != fi.Size() {
		return "", 0, fmt.Errorf("offsite: %s holds %d bytes, expected %d", key, remote, fi.Size())
	}
	return key, remote, nil
}
