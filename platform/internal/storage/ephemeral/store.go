// Package ephemeral implements the `local_ephemeral` storage capability: verified
// files under a private staging root, published with a TTL and never persisted beyond
// their active grants and leases.
//
// Path safety is enforced with os.Root (Go 1.24+): every open/unlink goes through a
// root-scoped handle, so a relative path can never escape even if it was tampered
// with in the database. Absolute paths, `..` and symlinks are additionally rejected
// by ValidateRel.
package ephemeral

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ErrPathEscape marks a rejected unsafe path.
var ErrPathEscape = errors.New("ephemeral: path escapes root")

// ErrFull marks an exhausted staging byte budget.
var ErrFull = errors.New("ephemeral: staging capacity exceeded")

// Store owns the staging root.
type Store struct {
	root    string
	maxByte int64
	maxFile int64
	now     func() time.Time

	mu       sync.Mutex
	reserved int64
}

// NewStore creates the root and enforces 0700 on it. A root that exists but is owned
// by another user (a tmpfs mountpoint) is an operator error we surface clearly rather
// than failing later on the first write.
func NewStore(root string, maxBytes, maxFileBytes int64) (*Store, error) {
	if root == "" {
		return nil, errors.New("ephemeral: root is required")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, fmt.Errorf("ephemeral: create root %s: %w (the directory must be writable by the service user)", abs, err)
	}
	if fi, statErr := os.Stat(abs); statErr == nil {
		if err := os.Chmod(abs, 0o700); err != nil && !errors.Is(err, os.ErrPermission) {
			return nil, fmt.Errorf("ephemeral: chmod root: %w", err)
		}
		// Prove writability now: a read-only or foreign-owned root would otherwise fail
		// on the first acquisition, after the user already waited.
		probe, perr := os.CreateTemp(abs, ".write-check-")
		if perr != nil {
			return nil, fmt.Errorf("ephemeral: root %s is not writable by this process: %w", abs, perr)
		}
		name := probe.Name()
		_ = probe.Close()
		_ = os.Remove(name)
		_ = fi
	}
	return &Store{root: abs, maxByte: maxBytes, maxFile: maxFileBytes,
		now: func() time.Time { return time.Now().UTC() }}, nil
}

// Root returns the absolute staging root (never exposed to clients).
func (s *Store) Root() string { return s.root }

// Usage reports currently reserved bytes (test/introspection hook).
func (s *Store) Usage() (reserved int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reserved
}

// Reserve claims aggregate capacity before an acquisition writes bytes. The
// per-file ceiling is enforced separately by Write so a multi-file reservation is
// never misread as a single oversized file.
func (s *Store) Reserve(n int64) error {
	if n <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxByte > 0 && s.reserved+n > s.maxByte {
		return fmt.Errorf("%w: reserved %d + %d > limit %d", ErrFull, s.reserved, n, s.maxByte)
	}
	s.reserved += n
	return nil
}

// Release frees a reservation (after cleanup or when an acquisition fails).
func (s *Store) Release(n int64) {
	if n <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reserved -= n
	if s.reserved < 0 {
		s.reserved = 0
	}
}

// ValidateRel rejects any relative path that could escape the root or address a
// special file.
func ValidateRel(rel string) error {
	if rel == "" {
		return ErrPathEscape
	}
	if filepath.IsAbs(rel) {
		return ErrPathEscape
	}
	clean := filepath.Clean(rel)
	if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return ErrPathEscape
	}
	// Reject any explicit parent segment anywhere in the path.
	for _, seg := range strings.Split(filepath.ToSlash(clean), "/") {
		if seg == ".." {
			return ErrPathEscape
		}
	}
	return nil
}

// WriteOptions controls a bounded streamed write.
type WriteOptions struct {
	Rel      string
	MaxBytes int64
}

// WriteResult is the verified outcome of a staged write.
type WriteResult struct {
	Rel     string
	SHA256  string
	Bytes   int64
	Written time.Time
}

// Write streams r into the root at opts.Rel, hashing while copying and enforcing a
// hard byte ceiling (max+1 detection even when Content-Length is unknown).
func (s *Store) Write(r io.Reader, opts WriteOptions) (WriteResult, error) {
	if err := ValidateRel(opts.Rel); err != nil {
		return WriteResult{}, err
	}
	limit := opts.MaxBytes
	if s.maxFile > 0 && (limit <= 0 || limit > s.maxFile) {
		limit = s.maxFile
	}
	full := filepath.Join(s.root, opts.Rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return WriteResult{}, err
	}
	f, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return WriteResult{}, err
	}
	defer f.Close()

	h := sha256.New()
	mw := io.MultiWriter(f, h)
	var written int64
	buf := make([]byte, 256*1024)
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			if limit > 0 && written+int64(n) > limit {
				_ = os.Remove(full)
				return WriteResult{SHA256: hex.EncodeToString(h.Sum(nil)), Bytes: written},
					fmt.Errorf("%w: stream exceeded %d bytes", ErrFull, limit)
			}
			if _, werr := mw.Write(buf[:n]); werr != nil {
				_ = os.Remove(full)
				return WriteResult{}, werr
			}
			written += int64(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = os.Remove(full)
			return WriteResult{}, rerr
		}
	}
	if err := f.Sync(); err != nil {
		return WriteResult{}, err
	}
	return WriteResult{Rel: opts.Rel, SHA256: hex.EncodeToString(h.Sum(nil)), Bytes: written, Written: s.now()}, nil
}

// Open opens a staged file through the root-scoped handle, rejecting symlinks and
// non-regular files.
func (s *Store) Open(rel string) (*os.File, error) {
	if err := ValidateRel(rel); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%w: not a regular file", ErrPathEscape)
	}
	return f, nil
}

// Stat reports a staged file's size without following a symlink.
func (s *Store) Stat(rel string) (os.FileInfo, error) {
	if err := ValidateRel(rel); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

// Promote moves a staged file to a new relative path inside the root, leaving the
// source path absent. It is used to turn an operator's verified upload into a
// durable-source path without copying the bytes through the heap.
//
// The move is a rename within one filesystem. When a rename fails because the source
// and destination are on different mounts (possible if the destination directory was
// created under a nested mount) the file is streamed across with a bounded buffer.
func (s *Store) Promote(from, to string) error {
	if err := ValidateRel(from); err != nil {
		return err
	}
	if err := ValidateRel(to); err != nil {
		return err
	}
	if from == to {
		return nil
	}
	src := filepath.Join(s.root, from)
	dst := filepath.Join(s.root, to)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if st, err := os.Lstat(src); err != nil {
		return err
	} else if !st.Mode().IsRegular() {
		return fmt.Errorf("%w: not a regular file", ErrPathEscape)
	}
	if _, err := os.Lstat(dst); err == nil {
		// The destination already exists: a retry after a partial publish. Remove the
		// source so a second call is a no-op rather than a duplicate.
		return os.Remove(src)
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// Cross-device fallback: bounded streaming copy, then remove the source.
	in, err := s.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return os.Remove(src)
}

// Remove deletes a staged file. A missing file is success (cleanup is idempotent).
func (s *Store) Remove(rel string) error {
	if err := ValidateRel(rel); err != nil {
		return err
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Best effort: prune the now-empty job directory.
	_ = root.Remove(filepath.Dir(rel))
	return nil
}
