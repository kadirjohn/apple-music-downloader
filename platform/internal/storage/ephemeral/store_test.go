package ephemeral

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteOpenRoundTrip(t *testing.T) {
	t.Parallel()
	s, err := NewStore(t.TempDir(), 1<<20, 1<<19)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("abcdef"), 1000)
	res, err := s.Write(bytes.NewReader(payload), WriteOptions{Rel: "job_x_1/payload.verified"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Bytes != int64(len(payload)) {
		t.Fatalf("bytes: %d", res.Bytes)
	}
	sum := sha256.Sum256(payload)
	if res.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("digest mismatch")
	}
	f, err := s.Open(res.Rel)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, _ := io.ReadAll(f)
	if !bytes.Equal(got, payload) {
		t.Fatal("content mismatch")
	}
	// Mode is 0600.
	fi, _ := s.Stat(res.Rel)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode: %v", fi.Mode().Perm())
	}
	// Remove is idempotent.
	if err := s.Remove(res.Rel); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(res.Rel); err != nil {
		t.Fatalf("second remove should succeed: %v", err)
	}
}

func TestPathEscapeRejected(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"../evil", "a/../../evil", "/etc/passwd", "", "./"} {
		if err := ValidateRel(rel); err == nil {
			t.Fatalf("%q should be rejected", rel)
		}
	}
	s, _ := NewStore(t.TempDir(), 1<<20, 1<<19)
	if _, err := s.Write(strings.NewReader("x"), WriteOptions{Rel: "../escape"}); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("write escape: %v", err)
	}
	if _, err := s.Open("../../etc/passwd"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf("open escape: %v", err)
	}
}

func TestSymlinkRejected(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s, _ := NewStore(root, 1<<20, 1<<19)
	// Create a symlink inside the root pointing outside.
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.wav")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := s.Open("link.wav"); err == nil {
		t.Fatal("symlink must not be openable as a regular file")
	}
}

func TestCapacity(t *testing.T) {
	t.Parallel()
	s, _ := NewStore(t.TempDir(), 100, 60)
	if err := s.Reserve(60); err != nil {
		t.Fatal(err)
	}
	if err := s.Reserve(50); err == nil {
		t.Fatal("aggregate limit must reject")
	}

	s.Release(60)
	if err := s.Reserve(95); err != nil {
		t.Fatalf("after release: %v", err)
	}
}

func TestWriteCeilingStopsOversize(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	s, _ := NewStore(root, 1<<20, 1<<9)
	big := bytes.Repeat([]byte("z"), 2000)
	_, err := s.Write(bytes.NewReader(big), WriteOptions{Rel: "job_y/payload.part"})
	if !errors.Is(err, ErrFull) {
		t.Fatalf("expected ErrFull, got %v", err)
	}
	// The partial file must be removed on failure.
	if _, statErr := os.Stat(filepath.Join(root, "job_y/payload.part")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("oversize partial must be removed: %v", statErr)
	}
}
