package guestadapter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/guest"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// GuestPublisher places a guest job's verified bytes into the guest staging root — and
// nowhere else.
//
// It is a Publisher like any other, so a guest job runs through the same acquisition
// worker, the same verification and the same lease as a member job. What makes it safe
// is what it cannot do: it writes no local_locations row, contacts no publisher, and
// keeps its bytes under a root that the member janitor does not scan. A guest delivery
// therefore cannot create a library copy, a remote object, or a Telegram message even if
// the operator's preset asks for one — the preset simply never reaches this code.
type GuestPublisher struct {
	DB *db.DB
	// Guests is the workspace: readiness is recorded there, not in the member database.
	Guests *guest.Store
	// Root is the guest staging directory, a sibling of (never inside) the member
	// staging root.
	Root string
	// MemberStaging is where the acquisition worker wrote the verified file.
	MemberStaging interface {
		Open(rel string) (*os.File, error)
		Remove(rel string) error
	}
	// ReadyTTL is how long a prepared file waits for a visitor before it is removed.
	ReadyTTL func() time.Duration
	Now      func() time.Time
}

// Name implements workers.Publisher. It reports the ephemeral web capability: a guest
// result is a temporary web download and nothing else.
func (p *GuestPublisher) Name() domain.DeliveryMode { return domain.ModeLocalEphemeral }

// Publish implements workers.Publisher.
func (p *GuestPublisher) Publish(ctx context.Context, tx *sql.Tx, claim *queue.Claim, asset domain.Asset, staged workers.StagedFile) error {
	jobID := string(claim.Job.Job.ID)
	// Which guest request(s) asked for this job. There may be several (two visitors, or
	// one visitor on two devices), and each gets its own physical copy so that one
	// visitor's cleanup can never delete another's download.
	rows, err := p.Guests.SQL().QueryContext(ctx,
		`SELECT id, storage_key FROM guest_requests WHERE job_id = ? AND state = 'queued'`, jobID)
	if err != nil {
		return err
	}
	type target struct{ id, key string }
	var targets []target
	for rows.Next() {
		var t target
		if err := rows.Scan(&t.id, &t.key); err != nil {
			rows.Close()
			return err
		}
		targets = append(targets, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(targets) == 0 {
		// Every guest cancelled while the job ran: leave the bytes where they are and let
		// the worker discard them rather than publishing a file nobody owns.
		return nil
	}

	ttl := 10 * time.Minute
	if p.ReadyTTL != nil {
		if v := p.ReadyTTL(); v > 0 {
			ttl = v
		}
	}
	readyUntil := p.now().Add(ttl)

	// The visitor asked for this song by name, so the file carries that name. A track row
	// that cannot be read only costs the readable name, never the delivery.
	var title, artist string
	if err := tx.QueryRowContext(ctx, `SELECT title, artist FROM tracks WHERE id = ?`, asset.TrackID).
		Scan(&title, &artist); err != nil {
		title, artist = "", ""
	}

	for _, t := range targets {
		if err := p.copyInto(t.key, staged); err != nil {
			return err
		}
		name := delivery.TrackFilename(artist, title, asset.Container, guestFallbackName(t.id))
		if err := p.Guests.MarkReady(ctx, t.id, guest.ReadyFile{
			StorageKey: t.key, Bytes: staged.Bytes, SHA256: staged.SHA256,
			FileName: name, MIME: staged.MIME,
		}, readyUntil); err != nil {
			return err
		}
	}
	return nil
}

// copyInto writes the verified staging file to `rel` under the guest root. The copy is
// bounded by the size already verified, and a partial write is removed so a truncated
// file can never be offered as ready.
func (p *GuestPublisher) copyInto(rel string, staged workers.StagedFile) error {
	if err := safeRel(rel); err != nil {
		return err
	}
	dst := filepath.Join(p.Root, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	src, err := p.MemberStaging.Open(staged.Rel)
	if err != nil {
		return err
	}
	defer src.Close()
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(src, staged.Bytes))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil || written != staged.Bytes {
		_ = os.Remove(tmp)
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		return fmt.Errorf("guest publish: short copy %d/%d", written, staged.Bytes)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// guestFallbackName names a file whose track has no readable title. It is derived from the
// request id, so it cannot disclose a member's data or a filesystem layout.
func guestFallbackName(requestID string) string {
	short := strings.TrimPrefix(requestID, "gst_")
	if len(short) > 10 {
		short = short[:10]
	}
	return "amdl-" + short
}

// safeRel refuses a storage key that would escape the guest root.
func safeRel(rel string) error {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") {
		return errors.New("guest publish: invalid storage key")
	}
	if path.Clean(rel) != rel {
		return errors.New("guest publish: unnormalised storage key")
	}
	return nil
}

// FilePath resolves a request's storage key to an absolute path under the guest root.
func (p *GuestPublisher) FilePath(rel string) (string, error) {
	if err := safeRel(rel); err != nil {
		return "", err
	}
	return filepath.Join(p.Root, rel), nil
}

func (p *GuestPublisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now().UTC()
}

// IsGuestJob reports whether a job is sponsored by a guest sentinel, so the acquisition
// worker can route it to the guest publisher regardless of the member storage preset.
func IsGuestJob(sponsor domain.UserID) bool { return string(sponsor) == "guest" }
