package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemp(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	t.Parallel()
	cases := map[string][]byte{
		"empty":   {},
		"tiny":    []byte("hello"),
		"exact":   bytes.Repeat([]byte("A"), chunkSize),
		"chunk+1": bytes.Repeat([]byte("B"), chunkSize+1),
		"large":   mustRandom(t, 3*chunkSize+777),
	}
	pass := []byte("correct horse battery staple")
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := writeTemp(t, data)
			enc := src + ".enc"
			dec := src + ".dec"
			if err := EncryptFile(src, enc, pass); err != nil {
				t.Fatal(err)
			}
			// The ciphertext must not contain the plaintext.
			raw, _ := os.ReadFile(enc)
			if len(data) > 32 && bytes.Contains(raw, data[:32]) {
				t.Fatal("ciphertext leaks plaintext")
			}
			if err := DecryptFile(enc, dec, pass); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(dec)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, data) {
				t.Fatalf("round trip mismatch: %d vs %d bytes", len(got), len(data))
			}
		})
	}
}

func TestDecryptRejectsWrongPassphraseAndTampering(t *testing.T) {
	t.Parallel()
	data := bytes.Repeat([]byte("Z"), 5000)
	src := writeTemp(t, data)
	enc := src + ".enc"
	if err := EncryptFile(src, enc, []byte("right passphrase")); err != nil {
		t.Fatal(err)
	}
	// Wrong passphrase fails authentication.
	if err := DecryptFile(enc, src+".w", []byte("wrong passphrase")); err == nil {
		t.Fatal("wrong passphrase must fail")
	}
	// Flipping a ciphertext byte is detected.
	raw, _ := os.ReadFile(enc)
	raw[len(raw)-10] ^= 0xFF
	tampered := src + ".tampered"
	if err := os.WriteFile(tampered, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := DecryptFile(tampered, src+".t", []byte("right passphrase")); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	// Truncation is detected.
	trunc := src + ".trunc"
	if err := os.WriteFile(trunc, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := DecryptFile(trunc, src+".tr", []byte("right passphrase")); err == nil {
		t.Fatal("truncated file must fail")
	}
}

func TestEncryptRequiresPassphrase(t *testing.T) {
	t.Parallel()
	src := writeTemp(t, []byte("x"))
	if err := EncryptFile(src, src+".e", nil); err != ErrNoBackupKey {
		t.Fatalf("expected ErrNoBackupKey, got %v", err)
	}
}

func mustRandom(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeOffsite records uploads and can be told to corrupt the remote size.
type fakeOffsite struct {
	uploads  int
	lastSize int64
	report   int64 // when non-zero, the size reported back
	fail     bool
}

func (f *fakeOffsite) Upload(_ context.Context, _ string, key string) (string, int64, error) {
	if f.fail {
		return "", 0, os.ErrPermission
	}
	f.uploads++
	if f.report != 0 {
		return "backups/" + key, f.report, nil
	}
	return "backups/" + key, f.lastSize, nil
}

func TestOffsiteUploadRecordsReceipt(t *testing.T) {
	t.Parallel()
	d, _, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "o.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	svc, err := NewService(d, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	svc.Passphrase = []byte("pass")
	f := &fakeOffsite{}
	// Report the true size by reading it on the first upload.
	svc.Offsite = offsiteFromFile(t, f)
	run, err := svc.Create(context.Background(), "manual", "test")
	if err != nil {
		t.Fatal(err)
	}
	if f.uploads != 1 {
		t.Fatalf("expected one upload, got %d", f.uploads)
	}
	if run.VerifiedAt == nil {
		t.Fatal("a verified offsite receipt must stamp verified_at")
	}
	if !strings.HasPrefix(run.DestinationRef, "backups/") {
		t.Fatalf("destination should be the object key, got %q", run.DestinationRef)
	}
}

func TestOffsiteSizeMismatchFailsRun(t *testing.T) {
	t.Parallel()
	d, _, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "o2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	svc, err := NewService(d, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	svc.Offsite = &fakeOffsite{report: 1} // wrong size
	if _, err := svc.Create(context.Background(), "manual", "test"); err == nil {
		t.Fatal("a size mismatch must fail the run")
	}
	runs, err := d.ListBackupRuns(context.Background(), 5)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs: %v %d", err, len(runs))
	}
	if runs[0].State != "failed" || runs[0].ErrorCode != "offsite_size_mismatch" {
		t.Fatalf("unexpected run record: %+v", runs[0])
	}
}

func TestOffsiteFailureFailsRun(t *testing.T) {
	t.Parallel()
	d, _, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "o3.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	svc, err := NewService(d, t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	svc.Offsite = &fakeOffsite{fail: true}
	if _, err := svc.Create(context.Background(), "manual", "test"); err == nil {
		t.Fatal("an upload failure must fail the run")
	}
	runs, _ := d.ListBackupRuns(context.Background(), 5)
	if len(runs) != 1 || runs[0].ErrorCode != "offsite_upload_failed" {
		t.Fatalf("unexpected run record: %+v", runs)
	}
}

// offsiteFromFile wraps the fake so it reports the real file size.
func offsiteFromFile(t *testing.T, f *fakeOffsite) OffsiteUploader {
	return offsiteFunc(func(ctx context.Context, path, key string) (string, int64, error) {
		fi, err := os.Stat(path)
		if err != nil {
			return "", 0, err
		}
		f.lastSize = fi.Size()
		return f.Upload(ctx, path, key)
	})
}

type offsiteFunc func(context.Context, string, string) (string, int64, error)

func (fn offsiteFunc) Upload(ctx context.Context, path, key string) (string, int64, error) {
	return fn(ctx, path, key)
}
