// Package ingest accepts operator-supplied audio: files a maintainer produced or
// holds a license to distribute.
//
// This is the only path by which real, non-synthetic media enters the platform. It
// deliberately does *not* publish anything by itself: an upload becomes an approved
// source mapping, and the ordinary admission → queue → worker → publisher pipeline
// then streams, verifies and publishes it. That keeps one acquisition path, one set of
// integrity checks and one place where rights are enforced.
//
// Two invariants matter more than the code below:
//   - The request body is never held in memory. It is streamed to disk under the
//     staging root with a hard byte ceiling, hashing as it goes.
//   - An upload is only accepted when the caller names a track whose rights policy is
//     already approved. An upload cannot create rights.
package ingest

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/media"
	"github.com/kadirjohn/amdl-platform/internal/providers/upload"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// Request is one authorized upload.
type Request struct {
	// TrackID is required: the upload is attached to an already-reviewed track.
	TrackID domain.TrackID
	// ProfileID is the quality target the file must satisfy.
	ProfileID domain.ProfileID
	// Filename is the operator's original name. It is only carried into the audit
	// trail; it never becomes part of a filesystem path.
	Filename string
	// StorefrontScope defaults to "upload".
	StorefrontScope string
	// Body is the multipart file part.
	Body io.Reader
	// DeclaredSize is the part's Content-Length when known, else -1.
	DeclaredSize int64
	// Actor is the operator recorded in the audit log.
	Actor string
}

// Result describes the recorded source.
type Result struct {
	TrackID                string `json:"track_id"`
	ProfileID              string `json:"profile_id"`
	SourceMappingID        string `json:"source_mapping_id"`
	AssetID                string `json:"asset_id"`
	ExternalID             string `json:"external_id"`
	Container              string `json:"container"`
	Codec                  string `json:"codec"`
	MIMEType               string `json:"mime_type"`
	Bytes                  int64  `json:"bytes"`
	SHA256                 string `json:"sha256"`
	DurationMS             int64  `json:"duration_ms,omitempty"`
	Recoverability         string `json:"recoverability"`
	RightsPolicyID         string `json:"rights_policy_id"`
	RightsPolicyVersion    int64  `json:"rights_policy_version"`
	AuthorizationReference string `json:"authorization_reference,omitempty"`
}

var (
	// ErrRightsNotApproved refuses an upload for a track without an approved policy.
	ErrRightsNotApproved = errors.New("ingest: track has no approved rights policy")
	// ErrUnsupportedContainer refuses anything that is not a known audio container.
	ErrUnsupportedContainer = errors.New("ingest: unsupported audio container")
	// ErrProfileMismatch refuses a file that does not match the requested profile.
	ErrProfileMismatch = errors.New("ingest: file does not match profile container")
	// ErrTooLarge refuses a body over the configured ceiling.
	ErrTooLarge = errors.New("ingest: upload exceeds maximum size")
	// ErrNotFound marks an unknown track or profile.
	ErrNotFound = errors.New("ingest: not found")
)

// Service places uploads into the staging root and records them as sources.
type Service struct {
	DB      *db.DB
	Staging *ephemeral.Store
	// MaxBytes caps one upload; zero means "whatever the staging store allows".
	MaxBytes int64
	Now      func() time.Time
}

// Upload streams the body to a transient staging path, verifies it, promotes it to a
// durable source path and records the source mapping and asset.
func (s *Service) Upload(ctx context.Context, req Request) (Result, error) {
	if s.Staging == nil {
		return Result{}, errors.New("ingest: staging is not configured")
	}
	if req.TrackID == "" || req.ProfileID == "" {
		return Result{}, errors.New("ingest: track_id and profile_id are required")
	}
	track, err := s.DB.TrackByID(ctx, req.TrackID)
	if err != nil {
		return Result{}, ErrNotFound
	}
	policy, err := s.approvedPolicy(ctx, track.ID)
	if err != nil {
		return Result{}, err
	}
	profile, err := s.DB.ProfileByID(ctx, req.ProfileID)
	if err != nil {
		return Result{}, ErrNotFound
	}
	if !profile.Enabled {
		return Result{}, fmt.Errorf("ingest: profile %s is disabled", profile.ID)
	}
	// A declared size over the ceiling is refused before reading a single byte. An
	// undeclared size is caught by the streamed write (max+1 detection).
	if s.MaxBytes > 0 && req.DeclaredSize > s.MaxBytes {
		return Result{}, ErrTooLarge
	}

	tmpRel := "upload-staging/" + newToken() + ".part"
	written, err := s.Staging.Write(req.Body, ephemeral.WriteOptions{Rel: tmpRel, MaxBytes: s.MaxBytes})
	if err != nil {
		_ = s.Staging.Remove(tmpRel)
		return Result{}, err
	}
	if written.Bytes == 0 {
		_ = s.Staging.Remove(tmpRel)
		return Result{}, errors.New("ingest: empty upload")
	}

	container, codec, mime, durationMS, ierr := s.inspect(written.Rel)
	if ierr != nil {
		_ = s.Staging.Remove(written.Rel)
		return Result{}, ierr
	}
	// The file must actually be what the profile claims; substituting a "close enough"
	// container would make the profile a lie for every downstream consumer.
	if profile.ExpectedContainer != "" && container != profile.ExpectedContainer {
		_ = s.Staging.Remove(written.Rel)
		return Result{}, fmt.Errorf("%w: got %s want %s", ErrProfileMismatch, container, profile.ExpectedContainer)
	}

	token := newToken()
	externalID := "upl_" + token
	finalRel, err := upload.RelForExternalID(externalID)
	if err != nil {
		_ = s.Staging.Remove(written.Rel)
		return Result{}, err
	}
	if err := s.Staging.Promote(written.Rel, finalRel); err != nil {
		_ = s.Staging.Remove(written.Rel)
		return Result{}, err
	}

	mapping := domain.SourceMapping{
		ID:         domain.SourceMappingID(ids.New(ids.SourceMapping)),
		TrackID:    track.ID,
		SourceID:   upload.ID,
		SourceKind: upload.SourceKindUpload,
		ExternalID: externalID,
		// An upload has no canonical URL; recording a fabricated one would violate the
		// "authoritative metadata only" rule, so the field stays empty.
		StorefrontScope: orDefault(req.StorefrontScope, "upload"),
		// The revision is the content digest, so replacing the file yields a new asset
		// key instead of silently reusing verified facts from different bytes.
		SourceRevision: written.SHA256,
	}
	created, _, err := s.DB.CreateSourceMapping(ctx, mapping)
	if err != nil {
		_ = s.Staging.Remove(finalRel)
		return Result{}, err
	}

	logicalKey := catalog.LogicalKey(string(track.ID), string(profile.ID), created.SourceRevision, policy.ScopeKey)
	asset, _, err := db.InsertAssetShared(ctx, s.DB, domain.Asset{
		ID: domain.AssetID(ids.New(ids.Asset)), LogicalKey: logicalKey, TrackID: track.ID,
		ProfileID: profile.ID, SourceMappingID: created.ID, RightsPolicyID: policy.ID,
		SourceRevision: created.SourceRevision,
		// The only copy is the temporary upload. Unless a durable library or remote copy
		// is published later, this asset is recoverable from its location alone — a
		// Telegram copy does not by itself enable a web fallback (§8.1.1).
		Recoverability: domain.RecoverLocationOnly,
		State:          domain.AssetPending,
	})
	if err != nil {
		return Result{}, err
	}

	// Record what was measured so the admin library can show it before any request
	// exists. The acquisition worker re-verifies from the actual bytes later.
	if err := s.DB.SetAssetVerifiedFacts(ctx, asset.ID, domain.Asset{
		ActualCodec: codec, Container: container, MIMEType: mime,
		Bytes: written.Bytes, SHA256: written.SHA256, DurationMS: durationMS,
	}); err != nil {
		return Result{}, err
	}

	// Make the upload the track's approved source. Admission builds every asset from
	// `track_rights.approved_source_mapping_id`, so recording the mapping without
	// pointing the track at it would ingest a file that no request can ever reach.
	// The policy is unchanged: this only redirects *where* the bytes come from.
	if err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		return db.UpsertTrackRights(ctx, tx, db.TrackRights{
			TrackID:               track.ID,
			PolicyID:              policy.ID,
			ApprovedSourceMapping: created.ID,
		})
	}); err != nil {
		return Result{}, err
	}

	return Result{
		TrackID: string(track.ID), ProfileID: string(profile.ID),
		SourceMappingID: string(created.ID), AssetID: string(asset.ID), ExternalID: externalID,
		Container: container, Codec: codec, MIMEType: mime,
		Bytes: written.Bytes, SHA256: written.SHA256, DurationMS: durationMS,
		Recoverability: string(domain.RecoverLocationOnly),
		RightsPolicyID: string(policy.ID), RightsPolicyVersion: policy.Version,
		AuthorizationReference: policy.DistributionAuthorizationRef,
	}, nil
}

// approvedPolicy returns the track's approved, unexpired rights policy.
func (s *Service) approvedPolicy(ctx context.Context, trackID domain.TrackID) (domain.RightsPolicy, error) {
	rights, err := s.DB.RightsForTrack(ctx, trackID)
	if err != nil || rights.PolicyID == "" {
		return domain.RightsPolicy{}, ErrRightsNotApproved
	}
	policy, err := s.DB.RightsPolicyByID(ctx, rights.PolicyID)
	if err != nil {
		return domain.RightsPolicy{}, ErrRightsNotApproved
	}
	if policy.Status != domain.RightsApproved {
		return domain.RightsPolicy{}, ErrRightsNotApproved
	}
	if policy.ExpiresAt != nil && !s.now().Before(*policy.ExpiresAt) {
		return domain.RightsPolicy{}, ErrRightsNotApproved
	}
	return policy, nil
}

// inspect reads only what it needs: the leading bytes for the container, and for WAV
// the chunk headers for duration.
func (s *Service) inspect(rel string) (container, codec, mime string, durationMS int64, err error) {
	f, err := s.Staging.Open(rel)
	if err != nil {
		return "", "", "", 0, err
	}
	head := make([]byte, 64)
	n, _ := io.ReadFull(f, head)
	_ = f.Close()
	container, mime, codec = media.Sniff(head[:n])
	if container == "" || !media.AllowedUploadContainer(container) {
		return "", "", "", 0, ErrUnsupportedContainer
	}
	if container == "wav" {
		f2, oerr := s.Staging.Open(rel)
		if oerr == nil {
			if props, perr := media.ParseWAVHeader(f2); perr == nil {
				durationMS = props.DurationMS
			}
			_ = f2.Close()
		}
	}
	return container, codec, mime, durationMS, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func orDefault(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func newToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// An entropy failure makes every other security property meaningless.
		panic("ingest: entropy source failed: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

var _ = sql.ErrNoRows
