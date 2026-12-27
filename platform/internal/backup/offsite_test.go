package backup

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type stubStore struct {
	putErr   error
	statSize int64
	statErr  error
	puts     int
	key      string
}

func (s *stubStore) Put(_ context.Context, key string, r io.Reader, size int64, _ string) error {
	s.puts++
	s.key = key
	_, _ = io.Copy(io.Discard, r)
	return s.putErr
}

func (s *stubStore) Stat(_ context.Context, key string) (int64, error) {
	if s.statErr != nil {
		return 0, s.statErr
	}
	return s.statSize, nil
}

func writeTmp(t *testing.T, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "snap.db")
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOffsiteUploadVerifiesSize(t *testing.T) {
	t.Parallel()
	path := writeTmp(t, "0123456789")
	st := &stubStore{statSize: 10}
	o := &ObjectOffsite{Store: st, Prefix: "backups"}
	ref, n, err := o.Upload(context.Background(), path, "bak_x.db")
	if err != nil {
		t.Fatal(err)
	}
	if n != 10 || ref != "backups/bak_x.db" {
		t.Fatalf("ref=%q n=%d", ref, n)
	}
}

func TestOffsiteRejectsSizeMismatch(t *testing.T) {
	t.Parallel()
	path := writeTmp(t, "0123456789")
	st := &stubStore{statSize: 4} // remote reports fewer bytes than local
	o := &ObjectOffsite{Store: st, Prefix: "backups"}
	if _, _, err := o.Upload(context.Background(), path, "bak_y.db"); err == nil {
		t.Fatal("a remote size mismatch must be reported")
	}
}
