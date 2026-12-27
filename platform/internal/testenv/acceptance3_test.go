package testenv_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
)

// T07: two rights scopes over the same audio never share an asset, and a user
// authorized in one scope gains nothing in the other.
func TestT07_RightsScopeIsolation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	user := env.CreateUser("scope", "user")

	// Two tracks in different scopes with the same nominal audio identity.
	a := env.AddTrack("Same Audio", "Artist", "song:scope1", "")
	b := env.AddTrack("Same Audio", "Artist", "song:scope2", "")
	// Put them under distinct scope keys explicitly.
	if _, err := env.DB.SQL.Exec(`UPDATE rights_policies SET scope_key = 'scope_alpha'
		WHERE id IN (SELECT policy_id FROM track_rights WHERE track_id = ?)`, a); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.SQL.Exec(`UPDATE rights_policies SET scope_key = 'scope_beta'
		WHERE id IN (SELECT policy_id FROM track_rights WHERE track_id = ?)`, b); err != nil {
		t.Fatal(err)
	}

	ra, err := env.Admit(user, a, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	rb, err := env.Admit(user, b, "prf_wav_pcm", domain.PrefWebDownload, "")
	if err != nil {
		t.Fatal(err)
	}
	if ra.Request.AssetID == rb.Request.AssetID {
		t.Fatal("different rights scopes must not share an asset")
	}
	// Revoking one scope leaves the other usable.
	if _, err := env.DB.SQL.Exec(`UPDATE rights_policies SET status = 'revoked'
		WHERE scope_key = 'scope_alpha'`); err != nil {
		t.Fatal(err)
	}
	// A new request in the revoked scope is denied...
	if _, err := env.Admit(env.CreateUser("scope2", "user"), a, "prf_wav_pcm", domain.PrefWebDownload, ""); !errors.Is(err, requests.ErrRightsDenied) {
		t.Fatalf("revoked scope must deny, got %v", err)
	}
	// ...while the other scope still admits.
	if _, err := env.Admit(env.CreateUser("scope3", "user"), b, "prf_wav_pcm", domain.PrefWebDownload, ""); err != nil {
		t.Fatalf("independent scope must stay usable: %v", err)
	}
}

// T37: path traversal, symlinks and oversized uploads never produce an unsafe file
// access. The staging root is the only reachable location.
func TestT37_UnsafePathsRejected(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	root := env.Staging.Root()

	// A traversal path cannot be written.
	if _, err := env.Staging.Write(strings.NewReader("x"), ephemeral.WriteOptions{Rel: "../escape.wav"}); err == nil {
		t.Fatal("traversal path must be rejected")
	}
	// A traversal path cannot be opened either.
	if _, err := env.Staging.Open("../../etc/passwd"); err == nil {
		t.Fatal("opening outside the root must fail")
	}

	// A symlink inside the root pointing at a secret outside it is not readable.
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.wav")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if _, err := env.Staging.Open("link.wav"); err == nil {
		t.Fatal("a symlink must not be readable as a regular file")
	}

	// An explicit per-write ceiling is enforced and leaves no partial file behind.
	big := strings.NewReader(strings.Repeat("z", 4096))
	if _, err := env.Staging.Write(big, ephemeral.WriteOptions{Rel: "op_big/payload.part", MaxBytes: 1024}); err == nil {
		t.Fatal("a stream above the configured ceiling must be refused")
	}
	if _, err := env.Staging.Stat("op_big/payload.part"); err == nil {
		t.Fatal("a refused oversize write must not leave a partial file")
	}
}

// T20b: an uncertain delivery can be settled by an operator, and a successful
// reconciliation fulfils the request without re-sending anything.
func TestUncertainDeliveryReconcile(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetTelegramFirstWeb})
	track := env.AddTrack("Reconcile", "Artist", "song:rec", "")
	user := env.CreateUser("rec", "user")
	out, err := env.AdmitConsent(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	dlvID := env.InsertDelivery(t, out.Request.ID, out.Request.AssetID, domain.DestTelegram)
	// Mark it uncertain, as a timed-out send would.
	if _, err := env.DB.SQL.Exec(`UPDATE delivery_jobs SET state = 'uncertain' WHERE id = ?`, dlvID); err != nil {
		t.Fatal(err)
	}

	// The operator confirms the message arrived.
	if err := env.DB.ReconcileDelivery(context.Background(), dlvID,
		domain.DeliverySucceeded, "reconciled_delivered"); err != nil {
		t.Fatal(err)
	}
	job, err := env.DB.DeliveryByID(context.Background(), dlvID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliverySucceeded {
		t.Fatalf("state = %s, want succeeded", job.State)
	}
	req, err := env.DB.RequestByID(context.Background(), out.Request.ID)
	if err != nil {
		t.Fatal(err)
	}
	if req.State != domain.RequestFulfilled {
		t.Fatalf("a reconciled-delivered request must be fulfilled, got %s", req.State)
	}
	// Reconciling again is refused: the delivery is already terminal.
	if err := env.DB.ReconcileDelivery(context.Background(), dlvID,
		domain.DeliverySucceeded, "again"); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("a terminal delivery must not be reconciled twice, got %v", err)
	}
}
