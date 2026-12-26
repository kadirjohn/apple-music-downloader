package api

import (
	"context"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/guest"
)

// GuestWorkspace is the visitor workspace the handlers drive. It is an interface so the
// handler tests can substitute a bounded fake, while production wires the real store.
// The method set is exactly what the HTTP layer needs — nothing broader.
type GuestWorkspace interface {
	ResumeOrIssue(ctx context.Context, token string, generation int64) (guest.Session, error)
	SessionLive(ctx context.Context, token string, generation int64) bool
	Authenticate(ctx context.Context, token, csrf string) (guest.Session, error)
	RotateCSRF(ctx context.Context, sessionID string) (string, error)
	Allow(ctx context.Context, scope, key string, window time.Duration, limit int) (bool, error)

	CheckTrack(ctx context.Context, c guest.TrackCandidate, now time.Time) error
	Admit(ctx context.Context, in guest.AdmitInput) (guest.Request, error)
	AttachJob(ctx context.Context, requestID string, assetID domain.AssetID, jobID domain.JobID) error
	Get(ctx context.Context, sessionID, requestID string) (guest.Request, error)
	GetByID(ctx context.Context, requestID string) (guest.Request, error)
	List(ctx context.Context, sessionID string) ([]guest.Request, error)
	CountActive(ctx context.Context, sessionID string) (int, error)
	CountCreatedSince(ctx context.Context, sessionID string, since time.Time) (int, error)
	Cancel(ctx context.Context, sessionID, requestID string) (guest.Request, error)
	MarkFailed(ctx context.Context, requestID, code string) error
	ExpireOverdue(ctx context.Context) ([]string, error)
	FailEndedJobs(ctx context.Context) error
	DetachAndExpire(ctx context.Context, requestID string) error

	IssueGrant(ctx context.Context, sessionID, requestID string) (guest.Grant, error)
	PrepareGrant(ctx context.Context, token string, byteRange string) (guest.Request, domain.LeaseID, error)
	RecordRange(ctx context.Context, leaseID domain.LeaseID, start, end int64) (bool, error)
	FinishTransfer(ctx context.Context, leaseID domain.LeaseID, completed bool, sent int64) error
	OpenTransfers(ctx context.Context, requestID string) (int, error)
	LiveGrants(ctx context.Context, requestID string) (int, error)
	CountWaitingOnJob(ctx context.Context, jobID string) (int, error)
}

// GuestCatalog is the guest view of the catalog and the shared job queue.
type GuestCatalog interface {
	SearchTracks(ctx context.Context, query string, limit int) ([]guest.TrackCandidate, guest.QueryKind, error)
	TrackCandidate(ctx context.Context, id domain.TrackID) (guest.TrackCandidate, error)
	AdmitGuest(ctx context.Context, in guest.GuestAdmission) (guest.GuestAdmissionResult, error)
	GuestAssetState(ctx context.Context, assetID domain.AssetID) (guest.AssetState, error)
	CancelGuest(ctx context.Context, assetID domain.AssetID, jobID domain.JobID) error
	QueuePosition(ctx context.Context, jobID domain.JobID) (int, int64, bool, error)
}

// GuestFileStore resolves a guest storage key to a path on disk.
type GuestFileStore interface {
	FilePath(rel string) (string, error)
}

// The real workspace must satisfy the interface; a method drifting out of step breaks
// the build here rather than at wiring time in internal/app.
var _ GuestWorkspace = (*guest.Store)(nil)
