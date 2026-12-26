package guest

import (
	"context"
	"database/sql"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// MainDB is the guest service's *read and shared-job* view of the platform database.
//
// The guest package deliberately does not import internal/db: the dependency runs one
// way (db knows nothing about guests) and every guest-visible fact — catalog visibility,
// rights, access settings, acquisition jobs — is reached through this narrow interface.
// That keeps the security surface small and reviewable: this file is the complete list
// of what a guest path can ask the main database.
type MainDB interface {
	// AccessSettings reads the current policy; an absent row reads as login-required.
	AccessSettings(ctx context.Context) (domain.AccessSettings, error)
	// GuestGeneration reads the monotonic session generation for the current policy.
	GuestGeneration(ctx context.Context) (int64, error)

	// SearchTracks resolves a free-text or link query into guest-eligible results.
	SearchTracks(ctx context.Context, query string, limit int) ([]TrackCandidate, QueryKind, error)
	// TrackCandidate loads one track for eligibility re-checking at admission.
	TrackCandidate(ctx context.Context, id domain.TrackID) (TrackCandidate, error)
	// ProfileFor loads an enabled quality profile.
	ProfileFor(ctx context.Context, id domain.ProfileID) (domain.QualityProfile, error)

	// AdmitGuest creates (or joins) the shared acquisition job for a guest track and
	// returns the job id plus the resolved asset. It never creates a member request row.
	AdmitGuest(ctx context.Context, in GuestAdmission) (GuestAdmissionResult, error)
	// GuestAssetState reports whether the asset's bytes are ready and where they are.
	GuestAssetState(ctx context.Context, assetID domain.AssetID) (AssetState, error)
	// CancelGuest detaches a guest from its job, cancelling the job when it is the last
	// interested party.
	CancelGuest(ctx context.Context, assetID domain.AssetID, jobID domain.JobID) error
	// QueuePosition reports how many jobs are ahead of this one, and a rough ETA.
	QueuePosition(ctx context.Context, jobID domain.JobID) (ahead int, etaSeconds int64, known bool, err error)

	// SQL exposes the platform handle for the few narrow reads that do not deserve a
	// named method (asset lookup by id, provider pause state). Never used to write.
	SQL() *sql.DB
}

// QueryKind mirrors catalog.QueryKind without importing the catalog package's
// classifier: the guest layer only needs to tell the UI whether the input was a link.
type QueryKind string

const (
	KindText    QueryKind = "text"
	KindURL     QueryKind = "url"
	KindInvalid QueryKind = "invalid"
)

// TrackCandidate is everything the guest layer needs to decide eligibility and render
// a result. It is captured in one query so the check and the render see the same facts.
type TrackCandidate struct {
	TrackID       domain.TrackID
	Title         string
	Artist        string
	Album         string
	HasArtwork    bool
	DurationMS    int64
	Status        string
	PolicyID      domain.RightsPolicyID
	AssetState    string
	ProfileID     domain.ProfileID
	ProfileName   string
	RealContainer string
	RealCodec     string
	Bytes         int64
	// Eligible is false when any required condition fails; Reason carries a stable
	// code the API maps to a user-facing message (never shown raw to a visitor).
	Eligible bool
	Reason   string
	// SourceKind/SourceID describe the approved source, so admission can refuse a
	// source a guest could never be served from (an operator upload, for instance).
	SourceKind string
	SourceID   string
	// Revision is an opaque token derived from the source revision and rights version;
	// the browser uses it to key its local copy without ever seeing the raw values.
	Revision string
}

// GuestAdmission is the validated input to AdmitGuest.
type GuestAdmission struct {
	SessionID string
	TrackID   domain.TrackID
	ProfileID domain.ProfileID
	// IdempotencyHash identifies the intent so a double-click cannot start two jobs.
	IdempotencyHash string
	BodyHash        string
	Now             time.Time
}

// GuestAdmissionResult reports what the admission did.
type GuestAdmissionResult struct {
	AssetID    domain.AssetID
	JobID      domain.JobID
	State      domain.JobState
	Reused     bool
	QueueAhead int
	ETASeconds int64
	ETAKnown   bool
}

// AssetState describes the shared asset's readiness.
type AssetState struct {
	Ready     bool
	State     domain.AssetState
	MIMEType  string
	Container string
	Bytes     int64
	SHA256    string
	// SourceKind/ProviderID let the worker decide whether the bytes can be produced
	// for a guest at all (e.g. an upload exists only in the member staging area).
	SourceKind string
	ProviderID string
}
