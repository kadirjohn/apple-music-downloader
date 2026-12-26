// Package guestadapter connects the guest service to the platform database.
//
// It exists so internal/guest can stay small and free of catalog internals while the
// real wiring — eligibility SQL, shared-job admission, scheduler position — lives next
// to the code it mirrors. Every method here is a read of member data or a write to the
// *shared* job tables; a guest never creates a member request, session or user row.
package guestadapter

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/guest"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/queue"
)

// Main adapts *db.DB to the guest.MainDB interface.
type Main struct {
	DB *db.DB
	// Now is the shared clock.
	Now func() time.Time
	// LibraryEnabled reports whether a local-library copy could exist. It is consulted
	// only to describe availability; a guest never receives library bytes.
	LibraryEnabled func() bool
	// Importer is set only when the operator explicitly enables engine imports.
	// Imported policies still need a separate allow_guest_download grant.
	Importer catalog.RemoteImporter
}

// SQL exposes the platform handle for narrow reads.
func (m *Main) SQL() *sql.DB { return m.DB.SQL }

func (m *Main) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now().UTC()
}

// AccessSettings implements guest.MainDB.
func (m *Main) AccessSettings(ctx context.Context) (domain.AccessSettings, error) {
	return m.DB.AccessSettings(ctx)
}

// GuestGeneration implements guest.MainDB.
func (m *Main) GuestGeneration(ctx context.Context) (int64, error) {
	return m.DB.GuestGeneration(ctx)
}

// guestEligibilitySQL is the one place guest visibility is defined. It is written as a
// single SELECT so a search row and an admission row are decided by identical SQL:
//   - the track is active (a removed or under-review track is invisible, not "unavailable");
//   - its rights policy is approved, not expired, permits web *and* guest download;
//   - the approved source mapping exists and belongs to this track;
//   - at least one enabled profile survives for it.
//
// `allow_guest_download` is a separate column from `allowed_web` on purpose: widening
// member access must never widen public access.
const guestEligibilitySQL = `
SELECT t.id, t.title, t.artist, t.album, t.artwork_url, t.duration_ms, t.status,
       rp.id, rp.status, rp.allowed_web, rp.allow_guest_download,
       CASE WHEN rp.expires_at IS NOT NULL AND rp.expires_at <= ? THEN 1 ELSE 0 END AS expired,
       sm.id, sm.source_kind, sm.source_id, sm.source_revision,
       rp.version, rp.scope_key
FROM tracks t
LEFT JOIN track_rights tr ON tr.track_id = t.id
LEFT JOIN rights_policies rp ON rp.id = tr.policy_id
LEFT JOIN source_mappings sm ON sm.id = tr.approved_source_mapping_id AND sm.track_id = t.id
WHERE t.id = ?`

// describeRow is the raw eligibility row before a profile is chosen.
type describeRow struct {
	trackID                              domain.TrackID
	title, artist, album                 string
	artworkURL                           string
	durationMS                           sql.NullInt64
	status                               string
	policyID                             sql.NullString
	policyStatus                         sql.NullString
	allowedWeb, allowGuest, expired      sql.NullInt64
	mappingID                            sql.NullString
	sourceKind, sourceID, sourceRevision sql.NullString
	policyVersion                        sql.NullInt64
	policyScope                          sql.NullString
}

// TrackCandidate implements guest.MainDB.
func (m *Main) TrackCandidate(ctx context.Context, id domain.TrackID) (guest.TrackCandidate, error) {
	row, err := m.describe(ctx, id)
	if err != nil {
		return guest.TrackCandidate{}, err
	}
	return m.candidateFor(ctx, row)
}

func (m *Main) describe(ctx context.Context, id domain.TrackID) (describeRow, error) {
	var r describeRow
	err := m.DB.SQL.QueryRowContext(ctx, guestEligibilitySQL, db.ToMS(m.now()), id).
		Scan(&r.trackID, &r.title, &r.artist, &r.album, &r.artworkURL, &r.durationMS, &r.status,
			&r.policyID, &r.policyStatus, &r.allowedWeb, &r.allowGuest, &r.expired,
			&r.mappingID, &r.sourceKind, &r.sourceID, &r.sourceRevision, &r.policyVersion,
			&r.policyScope)
	if errors.Is(err, sql.ErrNoRows) {
		return r, db.ErrNotFound
	}
	return r, err
}

// candidateFor folds the raw row plus the chosen profile into one candidate with a
// reason when it is not eligible. The reason vocabulary matches guest.reasonError.
func (m *Main) candidateFor(ctx context.Context, r describeRow) (guest.TrackCandidate, error) {
	c := guest.TrackCandidate{
		TrackID: r.trackID, Title: r.title, Artist: r.artist, Album: r.album,
		HasArtwork: strings.TrimSpace(r.artworkURL) != "", Status: r.status,
	}
	if r.durationMS.Valid {
		c.DurationMS = r.durationMS.Int64
	}
	if r.status != "active" {
		c.Reason = "inactive"
		return c, nil
	}
	if !r.policyID.Valid {
		c.Reason = "unmapped"
		return c, nil
	}
	c.PolicyID = domain.RightsPolicyID(r.policyID.String)
	if !r.policyStatus.Valid || r.policyStatus.String != string(domain.RightsApproved) ||
		!r.allowedWeb.Valid || r.allowedWeb.Int64 != 1 ||
		!r.allowGuest.Valid || r.allowGuest.Int64 != 1 {
		c.Reason = "rights"
		return c, nil
	}
	if r.expired.Valid && r.expired.Int64 == 1 {
		c.Reason = "expired"
		return c, nil
	}
	if !r.mappingID.Valid {
		c.Reason = "unmapped"
		return c, nil
	}
	// An upload exists only where the member staged it, so a guest could never be
	// served from it and must not be promised a download.
	c.SourceID = r.sourceID.String
	c.SourceKind = r.sourceKind.String

	// Pick the newest enabled profile compatible with the approved source.
	prof, asset, err := m.pickProfile(ctx, c.TrackID, c.SourceID)
	if err != nil {
		return c, err
	}
	c.ProfileID, c.ProfileName = prof.ID, prof.DisplayName
	c.AssetState = string(asset.State)
	c.RealContainer, c.RealCodec, c.Bytes = asset.Container, asset.ActualCodec, asset.Bytes
	if prof.ID == "" {
		c.Reason = "profile"
		return c, nil
	}
	// The revision keys the browser's local copy. It changes when either the source
	// revision or the rights version changes, so a re-authorized file is never mistaken
	// for the one already stored.
	sum := sha256.Sum256([]byte(string(c.TrackID) + "|" + string(prof.ID) + "|" +
		r.sourceRevision.String + "|" + itoa(r.policyVersion.Int64)))
	c.Revision = hex.EncodeToString(sum[:8])
	c.Eligible = true
	return c, nil
}

// pickProfile chooses the profile a guest would receive and the asset backing it.
func (m *Main) pickProfile(ctx context.Context, trackID domain.TrackID, sourceID string) (domain.QualityProfile, domain.Asset, error) {
	profiles, err := m.DB.ListEnabledProfilesForSource(ctx, sourceID)
	if err != nil {
		return domain.QualityProfile{}, domain.Asset{}, err
	}
	var fallback domain.QualityProfile
	for _, p := range profiles {
		if fallback.ID == "" {
			fallback = p
		}
		asset, aerr := m.DB.LatestAssetFor(ctx, trackID, p.ID)
		if aerr == nil && asset.State == domain.AssetReady {
			return p, asset, nil
		}
	}
	if fallback.ID != "" {
		return fallback, domain.Asset{State: domain.AssetPending}, nil
	}
	return domain.QualityProfile{}, domain.Asset{}, nil
}

// ProfileFor implements guest.MainDB.
func (m *Main) ProfileFor(ctx context.Context, id domain.ProfileID) (domain.QualityProfile, error) {
	return m.DB.ProfileByID(ctx, id)
}

// guestVisibleWhere is the SQL predicate the search path uses. It duplicates the
// conditions of guestEligibilitySQL by design: search must filter *before* paging, or
// hidden rows consume the first page. A test asserts the two agree.
const guestVisibleWhere = `
	t.status = 'active'
	AND EXISTS (
		SELECT 1 FROM track_rights tr
		JOIN rights_policies rp ON rp.id = tr.policy_id
		JOIN source_mappings sm ON sm.id = tr.approved_source_mapping_id AND sm.track_id = t.id
		JOIN quality_profiles qp ON qp.enabled = 1 AND (
			qp.source_id = '' OR instr(',' || replace(qp.source_id, ' ', '') || ',',
				',' || sm.source_id || ',') > 0
		)
		WHERE tr.track_id = t.id AND rp.status = 'approved' AND rp.allowed_web = 1
		  AND rp.allow_guest_download = 1 AND (rp.expires_at IS NULL OR rp.expires_at > ?)
	)`

// SearchTracks implements guest.MainDB.
//
// Strict link handling: an input that *looks like* a URL is either a supported Apple
// track link that maps to a managed track, or it is rejected. It is never quietly
// demoted to a full-text search, which would make a typo silently return unrelated
// results and start no acquisition for anything the visitor did not choose.
func (m *Main) SearchTracks(ctx context.Context, query string, limit int) ([]guest.TrackCandidate, guest.QueryKind, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, guest.KindText, nil
	}
	now := m.now()
	if limit <= 0 || limit > 25 {
		limit = 25
	}
	if looksLikeURL(q) {
		link, err := catalog.ParseAppleURL(q)
		if err != nil {
			return nil, guest.KindInvalid, nil
		}
		if link.TrackID == "" {
			// An album/playlist/artist link carries no song id, so there is nothing to
			// prepare. Say so instead of guessing.
			return nil, guest.KindInvalid, nil
		}
		external := catalog.FormatAppleExternalID(link)
		var trackID domain.TrackID
		lookup := func() error {
			return m.DB.SQL.QueryRowContext(ctx, `
				SELECT m.track_id FROM source_mappings m
				JOIN tracks t ON t.id = m.track_id
				WHERE m.source_id = 'apple_music' AND m.source_kind = 'apple_music'
				  AND m.external_id = ? AND (m.storefront_scope = '' OR m.storefront_scope = ?)
				LIMIT 1`, external, link.Storefront).Scan(&trackID)
		}
		err = lookup()
		if errors.Is(err, sql.ErrNoRows) && m.Importer != nil {
			if _, importErr := m.Importer.ImportTrack(ctx, q, link.Storefront, link.TrackID); importErr != nil {
				return nil, guest.KindURL, importErr
			}
			err = lookup()
		}
		if errors.Is(err, sql.ErrNoRows) {
			return nil, guest.KindURL, nil
		}
		if err != nil {
			return nil, guest.KindURL, err
		}
		if m.Importer != nil {
			track, trackErr := m.DB.TrackByID(ctx, trackID)
			if trackErr != nil {
				return nil, guest.KindURL, trackErr
			}
			if strings.TrimSpace(track.ArtworkURL) == "" {
				// Artwork backfill must not make an older, otherwise valid import vanish.
				_, _ = m.Importer.ImportTrack(ctx, q, link.Storefront, link.TrackID)
			}
		}
		row, derr := m.describe(ctx, trackID)
		if derr != nil {
			if errors.Is(derr, db.ErrNotFound) {
				return nil, guest.KindURL, nil
			}
			return nil, guest.KindURL, derr
		}
		cand, cerr := m.candidateFor(ctx, row)
		if cerr != nil {
			return nil, guest.KindURL, cerr
		}
		if !cand.Eligible {
			return nil, guest.KindURL, nil
		}
		return []guest.TrackCandidate{cand}, guest.KindURL, nil
	}

	// Text: FTS over title/artist/album, filtered by guest visibility *in the same
	// statement* so pagination never counts a hidden row.
	terms := strings.Fields(catalog.NormalizeKey(q))
	if len(terms) == 0 {
		return nil, guest.KindText, nil
	}
	if len(terms) > 8 {
		terms = terms[:8]
	}
	quoted := make([]string, 0, len(terms))
	for _, t := range terms {
		t = strings.ReplaceAll(t, `"`, "")
		if t != "" {
			quoted = append(quoted, `"`+t+`"*`)
		}
	}
	if len(quoted) == 0 {
		return nil, guest.KindText, nil
	}
	rows, err := m.DB.SQL.QueryContext(ctx, `
		SELECT t.id FROM tracks_fts f
		JOIN tracks t ON t.rowid = f.rowid
		WHERE tracks_fts MATCH ? AND `+guestVisibleWhere+`
		ORDER BY bm25(tracks_fts, 10.0, 8.0, 3.0)
		LIMIT ?`, strings.Join(quoted, " "), db.ToMS(now), limit*3)
	if err != nil {
		// An unmatchable FTS expression is an empty result, not a server error.
		return nil, guest.KindText, nil
	}
	defer rows.Close()
	var idsOut []domain.TrackID
	for rows.Next() {
		var id domain.TrackID
		if err := rows.Scan(&id); err != nil {
			return nil, guest.KindText, err
		}
		idsOut = append(idsOut, id)
	}
	if err := rows.Err(); err != nil {
		return nil, guest.KindText, err
	}
	out := make([]guest.TrackCandidate, 0, limit)
	for _, id := range idsOut {
		if len(out) >= limit {
			break
		}
		row, derr := m.describe(ctx, id)
		if derr != nil {
			continue
		}
		cand, cerr := m.candidateFor(ctx, row)
		if cerr != nil {
			return nil, guest.KindText, cerr
		}
		// One profile row per result: the newest enabled profile with a ready asset.
		if cand.Eligible {
			out = append(out, cand)
		}
	}
	return out, guest.KindText, nil
}

func looksLikeURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// AdmitGuest implements guest.MainDB: it creates or joins the shared acquisition job.
//
// This is the admission the member path performs, minus everything member-specific: no
// request row, no batch, no user limits (the guest service enforces its own), and no
// destination choice at all — a guest job can only publish to guest staging.
func (m *Main) AdmitGuest(ctx context.Context, in guest.GuestAdmission) (guest.GuestAdmissionResult, error) {
	cand, err := m.TrackCandidate(ctx, in.TrackID)
	if err != nil {
		return guest.GuestAdmissionResult{}, err
	}
	if err := m.checkServable(ctx, cand); err != nil {
		return guest.GuestAdmissionResult{}, err
	}
	row, err := m.describe(ctx, in.TrackID)
	if err != nil {
		return guest.GuestAdmissionResult{}, err
	}
	prof, err := m.DB.ProfileByID(ctx, in.ProfileID)
	if err != nil || !prof.Enabled || !prof.SupportsSource(row.sourceID.String) {
		return guest.GuestAdmissionResult{}, guest.ErrProfileDisabled
	}
	revision := row.sourceRevision.String
	policyID := domain.RightsPolicyID(row.policyID.String)
	// The logical key must be *identical* to the one the member admission builds, so a
	// guest and a member who want the same file share one asset and one job instead of
	// fetching it twice. That means the policy's scope key, not its row id: passing the id
	// here produced a second asset and a second provider call for the same song.
	logicalKey := catalog.LogicalKey(string(in.TrackID), string(prof.ID), revision, row.policyScope.String)

	var out guest.GuestAdmissionResult
	now := m.now()
	err = m.DB.Tx(ctx, func(tx *sql.Tx) error {
		asset, _, aerr := db.InsertAsset(ctx, tx, domain.Asset{
			ID: domain.AssetID(ids.New(ids.Asset)), LogicalKey: logicalKey, TrackID: in.TrackID,
			ProfileID: prof.ID, SourceMappingID: domain.SourceMappingID(row.mappingID.String),
			RightsPolicyID: policyID, SourceRevision: revision,
			Recoverability: domain.RecoverSourceAvailable, State: domain.AssetPending,
		})
		if aerr != nil {
			return aerr
		}
		out.AssetID = asset.ID
		if job, jerr := db.ActiveJobForAsset(ctx, tx, asset.ID); jerr == nil {
			out.JobID, out.State, out.Reused = job.ID, job.State, true
			return nil
		} else if !errors.Is(jerr, db.ErrNotFound) {
			return jerr
		}
		seq, serr := db.NextSequence(ctx, tx, "enqueue")
		if serr != nil {
			return serr
		}
		job := domain.AcquisitionJob{
			ID: domain.JobID(ids.New(ids.Job)), AssetID: asset.ID,
			// No member sponsor: the column is nullable precisely so a guest job can exist
			// without inventing a user row. The provider id is carried on the asset's source
			// mapping, so a guest job needs no provider column of its own.
			SponsorUserID: "",
			EnqueueSeq:    seq, State: domain.JobQueued, NextAttemptAt: now, MaxAttempts: 3,
		}
		created, inserted, ierr := db.InsertJob(ctx, tx, job)
		if ierr != nil {
			return ierr
		}
		out.JobID, out.State, out.Reused = created.ID, created.State, !inserted
		return nil
	})
	return out, err
}

// checkServable refuses a source a guest can never receive bytes from.
func (m *Main) checkServable(ctx context.Context, c guest.TrackCandidate) error {
	if !c.Eligible {
		switch c.Reason {
		case "inactive":
			return guest.ErrTrackInactive
		case "expired":
			return guest.ErrPolicyExpired
		case "profile":
			return guest.ErrProfileDisabled
		case "unmapped":
			return guest.ErrNoApprovedSource
		}
		return guest.ErrRightsDenied
	}
	// An upload lives only in the member staging area and is never copied for a guest;
	// a not-yet-published upload therefore has no path to a guest at all.
	if c.SourceKind == "upload" {
		return guest.ErrSourceNotServable
	}
	return nil
}

// GuestAssetState implements guest.MainDB.
func (m *Main) GuestAssetState(ctx context.Context, assetID domain.AssetID) (guest.AssetState, error) {
	var (
		st                                   guest.AssetState
		state                                string
		mime, container, sha, srcKind, srcID string
		bytes                                int64
	)
	err := m.DB.SQL.QueryRowContext(ctx, `
		SELECT a.state, a.mime_type, a.container, a.sha256, a.bytes,
		       COALESCE(sm.source_kind, ''), COALESCE(sm.source_id, '')
		FROM assets a LEFT JOIN source_mappings sm ON sm.id = a.source_mapping_id
		WHERE a.id = ?`, assetID).
		Scan(&state, &mime, &container, &sha, &bytes, &srcKind, &srcID)
	if errors.Is(err, sql.ErrNoRows) {
		return st, db.ErrNotFound
	}
	if err != nil {
		return st, err
	}
	st.State = domain.AssetState(state)
	st.Ready = st.State == domain.AssetReady && bytes > 0
	st.MIMEType, st.Container, st.SHA256, st.Bytes = mime, container, sha, bytes
	st.SourceKind, st.ProviderID = srcKind, srcID
	return st, nil
}

// CancelGuest implements guest.MainDB. A guest detaches from the shared job; when it was
// the last interested party the job is cancelled or asked to stop, so a cancelled guest
// still frees provider budget.
func (m *Main) CancelGuest(ctx context.Context, assetID domain.AssetID, jobID domain.JobID) error {
	if jobID == "" {
		return nil
	}
	// Other guests still waiting on this job are counted by the caller, which owns the
	// guest workspace: `guest_requests` lives in a different SQLite file, so it can never
	// appear in a query against the platform database.
	return m.DB.Tx(ctx, func(tx *sql.Tx) error {
		var members int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM job_requests jr
			JOIN requests r ON r.id = jr.request_id
			WHERE jr.job_id = ? AND jr.detached_at IS NULL
			  AND r.state IN ('queued','waiting','processing','ready','delivering','needs_review')`,
			string(jobID)).Scan(&members); err != nil {
			return err
		}
		if members > 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `
			UPDATE acquisition_jobs SET state = CASE
			    WHEN state IN ('running','verifying','publishing') THEN 'cancelled'
			    WHEN state IN ('queued','paused','waiting_rate_limit','retry_wait') THEN 'cancelled'
			    ELSE state END,
			  finished_at = ?, updated_at = ?
			WHERE id = ?`, db.ToMS(m.now()), db.ToMS(m.now()), string(jobID))
		return err
	})
}

// QueuePosition implements guest.MainDB using the same scheduler view the member UI uses.
func (m *Main) QueuePosition(ctx context.Context, jobID domain.JobID) (int, int64, bool, error) {
	eligible, err := m.DB.EligibleJobs(ctx, m.now(), 1000)
	if err != nil {
		return 0, 0, false, err
	}
	pos := queue.Position(eligible, jobID)
	if pos <= 0 {
		return 0, 0, false, nil
	}
	var target db.EligibleJob
	for _, e := range eligible {
		if e.Job.ID == jobID {
			target = e
			break
		}
	}
	samples, _ := m.DB.RecentAcquisitionDurations(ctx, "fixture", "", 50)
	est := queue.Estimator{Now: m.Now, Workers: 1, DeliveryBuffer: 3 * time.Second}
	eta := est.Estimate(queue.QueueInput{Eligible: eligible, TargetJob: target,
		TargetFound: true, Stats: queue.Summarize(samples)})
	// Only a real estimate is shown; an unknown ETA must not become a made-up number.
	return pos, eta.HighSeconds, eta.HighSeconds > 0, nil
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
