// Package domain holds the platform's typed identifiers, enums and record shapes.
//
// Records mirror the SQLite columns one-to-one; they are never serialized directly
// to HTTP. Handlers map services' results onto explicit DTOs so adding a column can
// never leak a secret through a generic JSON encoder.
package domain

import (
	"strings"
	"time"
)

// -- Typed identifiers -------------------------------------------------------

type (
	TrackID         string
	AssetID         string
	RequestID       string
	BatchID         string
	JobID           string
	DeliveryID      string
	ProfileID       string
	SourceMappingID string
	RightsPolicyID  string
	ProviderID      string
	TagID           string
	UserID          string
	RoleID          string
	SessionID       string
	InviteID        string
	BotID           string
	TargetID        string
	RouteID         string
	LocationID      string
	TGLocation      string
	GrantID         string // stores the token hash; the token itself is never persisted
	LeaseID         string
	RemoteOpID      string
	BackupID        string
	LimitPolicyID   string
	StagingID       string
)

// -- Enumerations ------------------------------------------------------------

// RequestState is the user-facing request lifecycle.
type RequestState string

const (
	RequestQueued      RequestState = "queued"
	RequestWaiting     RequestState = "waiting"
	RequestProcessing  RequestState = "processing"
	RequestReady       RequestState = "ready"
	RequestDelivering  RequestState = "delivering"
	RequestFulfilled   RequestState = "fulfilled"
	RequestNeedsReview RequestState = "needs_review"
	RequestFailed      RequestState = "failed"
	RequestCancelled   RequestState = "cancelled"
	RequestDenied      RequestState = "denied"
)

// Terminal reports whether the state will not change without a new user action.
func (s RequestState) Terminal() bool {
	switch s {
	case RequestFulfilled, RequestFailed, RequestCancelled, RequestDenied:
		return true
	}
	return false
}

// Active reports whether the request still holds interest in a shared job.
func (s RequestState) Active() bool {
	switch s {
	case RequestQueued, RequestWaiting, RequestProcessing, RequestReady, RequestDelivering, RequestNeedsReview:
		return true
	}
	return false
}

// ResolutionKind records how a request was satisfied at admission time.
type ResolutionKind string

const (
	ResolutionTelegramCacheHit ResolutionKind = "telegram_cache_hit"
	ResolutionRemoteCacheHit   ResolutionKind = "remote_cache_hit"
	ResolutionLocalEphemHit    ResolutionKind = "local_ephemeral_hit"
	ResolutionLocalLibraryHit  ResolutionKind = "local_library_hit"
	ResolutionJoinedInflight   ResolutionKind = "joined_inflight"
	ResolutionNewAcquisition   ResolutionKind = "new_acquisition"
	ResolutionFallbackAcq      ResolutionKind = "fallback_acquisition"
	ResolutionNeedsReview      ResolutionKind = "needs_review"
	ResolutionUnavailable      ResolutionKind = "unavailable"
)

// DeliveryMode is a storage/delivery capability the backend can select.
type DeliveryMode string

const (
	ModeTelegramNative DeliveryMode = "telegram_native"
	ModeLocalEphemeral DeliveryMode = "local_ephemeral"
	ModeLocalLibrary   DeliveryMode = "local_library"
	ModeWebRemote      DeliveryMode = "web_remote"
)

// Preset is an admin-selectable storage/delivery policy.
type Preset string

const (
	PresetTelegramOnly     Preset = "telegram_only"
	PresetTelegramFirstWeb Preset = "telegram_first_web_fallback"
	PresetDownloadOnly     Preset = "download_only"
	PresetLocalLibrary     Preset = "local_library"
	PresetRemoteWebHybrid  Preset = "remote_web_hybrid"
)

// JobState is the acquisition job lifecycle (see the spec's state diagram).
type JobState string

const (
	JobQueued           JobState = "queued"
	JobPaused           JobState = "paused"
	JobWaitingRateLimit JobState = "waiting_rate_limit"
	JobRunning          JobState = "running"
	JobVerifying        JobState = "verifying"
	JobPublishing       JobState = "publishing"
	JobRetryWait        JobState = "retry_wait"
	JobUncertain        JobState = "uncertain"
	JobReady            JobState = "ready"
	JobFailed           JobState = "failed"
	JobCancelled        JobState = "cancelled"
)

// ActiveStates lists every non-terminal state. The partial unique index
// acquisition_one_active_per_asset in migration 001 must be kept in step; a test in
// internal/db asserts the index predicate matches this list.
func ActiveJobStates() []JobState {
	return []JobState{
		JobQueued, JobPaused, JobWaitingRateLimit, JobRetryWait,
		JobRunning, JobVerifying, JobPublishing, JobUncertain,
	}
}

// Terminal reports whether the job has finished for good.
func (s JobState) Terminal() bool {
	switch s {
	case JobReady, JobFailed, JobCancelled:
		return true
	}
	return false
}

// DeliveryState is the delivery job (native send or web grant) lifecycle.
type DeliveryState string

const (
	DeliveryQueued    DeliveryState = "queued"
	DeliverySending   DeliveryState = "sending"
	DeliverySucceeded DeliveryState = "succeeded"
	DeliveryRetryWait DeliveryState = "retry_wait"
	DeliveryUncertain DeliveryState = "uncertain"
	DeliveryFailed    DeliveryState = "failed"
	DeliveryCancelled DeliveryState = "cancelled"
)

// DestinationKind is the channel a delivery job targets.
type DestinationKind string

const (
	DestTelegram DestinationKind = "telegram"
	DestWeb      DestinationKind = "web"
)

// AssetState is the record-level availability of an asset.
type AssetState string

const (
	AssetPending     AssetState = "pending"
	AssetReady       AssetState = "ready"
	AssetUnavailable AssetState = "unavailable"
	AssetRevoked     AssetState = "revoked"
)

// LocationHealth is the per-location verification state.
type LocationHealth string

const (
	HealthHealthy LocationHealth = "healthy"
	HealthUnknown LocationHealth = "unknown"
	HealthSuspect LocationHealth = "suspect"
	HealthMissing LocationHealth = "missing"
	HealthBlocked LocationHealth = "blocked"
	HealthRevoked LocationHealth = "revoked"
)

// LocationAvailability tracks the lifecycle of a local ephemeral file.
type LocationAvailability string

const (
	AvailActive  LocationAvailability = "active"
	AvailExpired LocationAvailability = "expired"
	AvailRemoved LocationAvailability = "removed"
)

// StorageKind distinguishes the local location families.
type StorageKind string

const (
	StorageEphemeral StorageKind = "ephemeral"
	StorageLibrary   StorageKind = "library"
)

// RightsStatus is the review status of a rights policy version.
type RightsStatus string

const (
	RightsPending  RightsStatus = "pending"
	RightsApproved RightsStatus = "approved"
	RightsRevoked  RightsStatus = "revoked"
	RightsExpired  RightsStatus = "expired"
)

// MaintenanceMode is the operator-controlled service mode.
type MaintenanceMode string

const (
	ModeNormal          MaintenanceMode = "normal"
	ModeIngestPaused    MaintenanceMode = "ingest_paused"
	ModeReadOnly        MaintenanceMode = "read_only"
	ModeFullMaintenance MaintenanceMode = "full_maintenance"
)

// Recoverability states whether media bytes can be rebuilt from an approved source.
type Recoverability string

const (
	RecoverSourceAvailable Recoverability = "source_available"
	RecoverLocationOnly    Recoverability = "location_only"
)

// DeliveryPreference is the user's requested channel at admission time.
type DeliveryPreference string

const (
	PrefTelegramFirst DeliveryPreference = "telegram_first"
	PrefWebDownload   DeliveryPreference = "web_download"
	PrefTelegramOnly  DeliveryPreference = "telegram_only"
)

// -- Records -----------------------------------------------------------------

// User is a platform account. PasswordHash and external OIDC identifiers are never serialized.
type User struct {
	ID                 UserID    `json:"id"`
	Username           string    `json:"username"`
	UsernameNormalized string    `json:"-"`
	Email              string    `json:"email,omitempty"`
	PasswordHash       string    `json:"-"`
	RoleID             RoleID    `json:"role_id"`
	Status             string    `json:"status"` // enabled | suspended | deleted
	OIDCIssuer         string    `json:"-"`
	OIDCSubject        string    `json:"-"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// Track is a canonical internal recording identity.
type Track struct {
	ID     TrackID `json:"id"`
	Title  string  `json:"title"`
	Artist string  `json:"artist"`
	Album  string  `json:"album"`
	// ArtworkURL is the authoritative remote template. It is never serialized
	// directly; API DTOs expose a same-origin, authorization-checked endpoint.
	ArtworkURL  string    `json:"-"`
	ReleaseDate string    `json:"release_date,omitempty"` // ISO date from an authoritative source
	DiscNumber  int       `json:"disc_number,omitempty"`
	TrackNumber int       `json:"track_number,omitempty"`
	DurationMS  int64     `json:"duration_ms,omitempty"`
	ISRC        string    `json:"isrc,omitempty"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// SourceMapping binds a track to an authorized external catalog identity.
type SourceMapping struct {
	ID                SourceMappingID `json:"id"`
	TrackID           TrackID         `json:"track_id"`
	SourceID          string          `json:"source_id"`
	SourceKind        string          `json:"source_kind"` // apple_music | fixture | upload | licensed_remote
	ExternalID        string          `json:"external_id"`
	StorefrontScope   string          `json:"storefront_scope,omitempty"`
	CanonicalURL      string          `json:"canonical_url,omitempty"`
	SourceRevision    string          `json:"source_revision,omitempty"`
	MetadataCheckedAt *time.Time      `json:"metadata_checked_at,omitempty"`
}

// QualityProfile is an admin-managed, versioned quality target.
type QualityProfile struct {
	ID   ProfileID `json:"id"`
	Code string    `json:"code"`
	// SourceID is a comma-separated provider allowlist. Empty means every provider.
	SourceID          string `json:"source_id,omitempty"`
	DisplayName       string `json:"display_name"`
	ExpectedCodec     string `json:"expected_codec,omitempty"`
	ExpectedContainer string `json:"expected_container,omitempty"`
	QualityJSON       string `json:"-"`
	Version           int64  `json:"version"`
	Enabled           bool   `json:"enabled"`
}

// SupportsSource reports whether this profile may be acquired from sourceID.
func (p QualityProfile) SupportsSource(sourceID string) bool {
	if p.SourceID == "" {
		return true
	}
	for _, candidate := range strings.Split(p.SourceID, ",") {
		if strings.TrimSpace(candidate) == sourceID {
			return true
		}
	}
	return false
}

// RightsPolicy is an immutable, versioned content-rights decision.
type RightsPolicy struct {
	ID                           RightsPolicyID `json:"id"`
	ScopeKey                     string         `json:"scope_key"`
	Version                      int64          `json:"version"`
	Status                       RightsStatus   `json:"status"`
	SourceAuthorizationRef       string         `json:"source_authorization_ref,omitempty"`
	DistributionAuthorizationRef string         `json:"distribution_authorization_ref,omitempty"`
	AllowedWeb                   bool           `json:"allowed_web"`
	AllowedTelegram              bool           `json:"allowed_telegram"`
	AllowRemoteRetention         bool           `json:"allow_remote_retention"`
	AllowLocalLibraryRetention   bool           `json:"allow_local_library_retention"`
	// AllowGuestDownload is a separate grant from AllowedWeb: widening member access
	// must never widen unauthenticated access. Both are required to serve a guest.
	AllowGuestDownload bool       `json:"allow_guest_download"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
	ReviewedBy         string     `json:"reviewed_by,omitempty"`
	ReviewedAt         *time.Time `json:"reviewed_at,omitempty"`
}

// Asset is one concrete audio rendition under a rights scope.
type Asset struct {
	ID              AssetID         `json:"id"`
	LogicalKey      string          `json:"-"`
	TrackID         TrackID         `json:"track_id"`
	ProfileID       ProfileID       `json:"profile_id"`
	SourceMappingID SourceMappingID `json:"source_mapping_id"`
	RightsPolicyID  RightsPolicyID  `json:"rights_policy_id"`
	SourceRevision  string          `json:"source_revision,omitempty"`
	Recoverability  Recoverability  `json:"recoverability"`
	ActualCodec     string          `json:"actual_codec,omitempty"`
	Container       string          `json:"container,omitempty"`
	SampleRateHz    int64           `json:"sample_rate_hz,omitempty"`
	BitDepth        int64           `json:"bit_depth,omitempty"`
	BitrateKbps     int64           `json:"bitrate_kbps,omitempty"`
	Channels        int64           `json:"channels,omitempty"`
	DurationMS      int64           `json:"duration_ms,omitempty"`
	MIMEType        string          `json:"mime_type,omitempty"`
	Bytes           int64           `json:"bytes,omitempty"`
	SHA256          string          `json:"sha256,omitempty"`
	State           AssetState      `json:"state"`
	CreatedAt       time.Time       `json:"created_at"`
	VerifiedAt      *time.Time      `json:"verified_at,omitempty"`
}

// LocalLocation is an on-disk location (ephemeral staging or library) for an asset.
type LocalLocation struct {
	ID             LocationID           `json:"id"`
	AssetID        AssetID              `json:"asset_id"`
	StorageKind    StorageKind          `json:"storage_kind"`
	RootRef        string               `json:"root_ref"`
	RelativePath   string               `json:"-"`
	StagingLeaseID string               `json:"-"`
	Bytes          int64                `json:"bytes"`
	SHA256         string               `json:"sha256,omitempty"`
	HealthState    LocationHealth       `json:"health_state"`
	Availability   LocationAvailability `json:"availability"`
	AvailableUntil *time.Time           `json:"available_until,omitempty"`
	RetainPolicyID string               `json:"retain_policy_id,omitempty"`
	CreatedAt      time.Time            `json:"created_at"`
}

// TelegramLocation is a native Telegram media reference used for cache hits.
type TelegramLocation struct {
	ID             TGLocation     `json:"id"`
	AssetID        AssetID        `json:"asset_id"`
	BotID          BotID          `json:"bot_id"`
	SourceTargetID TargetID       `json:"source_target_id,omitempty"`
	ChatID         string         `json:"-"`
	MessageID      int64          `json:"-"`
	MediaKind      string         `json:"media_kind"` // audio | document | video_note
	FileID         string         `json:"-"`
	FileUniqueID   string         `json:"-"`
	HealthState    LocationHealth `json:"health_state"`
	LastVerifiedAt *time.Time     `json:"last_verified_at,omitempty"`
	Failures       int            `json:"failures"`
	CreatedAt      time.Time      `json:"created_at"`
}

// Request is one user's claim on an asset plus a delivery preference snapshot.
type Request struct {
	ID                    RequestID          `json:"id"`
	UserID                UserID             `json:"user_id"`
	TrackID               TrackID            `json:"track_id"`
	AssetID               AssetID            `json:"asset_id"`
	RightsPolicyID        RightsPolicyID     `json:"rights_policy_id"`
	DestinationKind       DestinationKind    `json:"destination_kind"`
	DestinationRef        string             `json:"-"`
	DeliveryPolicyID      string             `json:"-"`
	DeliveryPolicyVersion int64              `json:"delivery_policy_version"`
	DeliveryPreference    DeliveryPreference `json:"delivery_preference"`
	FallbackAllowed       bool               `json:"fallback_allowed"`
	State                 RequestState       `json:"state"`
	Priority              int64              `json:"priority"`
	CreatedAt             time.Time          `json:"created_at"`
	UpdatedAt             time.Time          `json:"updated_at"`
	CancelledAt           *time.Time         `json:"cancelled_at,omitempty"`
	FulfilledAt           *time.Time         `json:"fulfilled_at,omitempty"`
	FirstRequestForUser   bool               `json:"first_request_for_user"`
	ResolutionKind        ResolutionKind     `json:"resolution_kind"`
	BatchID               BatchID            `json:"batch_id,omitempty"`
	SequenceNumber        int64              `json:"sequence_number,omitempty"`
}

// AcquisitionJob is the shared media preparation work for one asset.
type AcquisitionJob struct {
	ID              JobID      `json:"id"`
	AssetID         AssetID    `json:"asset_id"`
	SponsorUserID   UserID     `json:"sponsor_user_id"`
	Priority        int64      `json:"priority"`
	EnqueueSeq      int64      `json:"enqueue_seq"`
	State           JobState   `json:"state"`
	NextAttemptAt   time.Time  `json:"next_attempt_at"`
	AttemptCount    int        `json:"attempt_count"`
	MaxAttempts     int        `json:"max_attempts"`
	LeaseToken      string     `json:"-"`
	LeaseGeneration int64      `json:"lease_generation"`
	LeaseExpiresAt  *time.Time `json:"lease_expires_at,omitempty"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	LastErrorCode   string     `json:"last_error_code,omitempty"`
	PausedReason    string     `json:"paused_reason,omitempty"`
	// QueueSeq is the fair-served tick stamp shared by the scheduler and ETA.
	QueueSeq int64 `json:"-"`
}

// DeliveryJob is one delivery of one asset to one request's destination.
type DeliveryJob struct {
	ID              DeliveryID      `json:"id"`
	RequestID       RequestID       `json:"request_id"`
	AssetID         AssetID         `json:"asset_id"`
	DestinationKind DestinationKind `json:"destination_kind"`
	TargetRef       string          `json:"-"`
	State           DeliveryState   `json:"state"`
	OperationID     string          `json:"operation_id"`
	NextAttemptAt   time.Time       `json:"next_attempt_at"`
	AttemptCount    int             `json:"attempt_count"`
	LeaseToken      string          `json:"-"`
	LeaseGeneration int64           `json:"lease_generation"`
	LeaseExpiresAt  *time.Time      `json:"lease_expires_at,omitempty"`
	ReceiptID       string          `json:"receipt_id,omitempty"`
	LastErrorCode   string          `json:"last_error_code,omitempty"`
}

// Event is one append-only ledger row exposed through SSE.
type Event struct {
	ID            int64     `json:"id"`
	EventType     string    `json:"event_type"`
	EntityKind    string    `json:"entity_kind"`
	EntityID      string    `json:"entity_id"`
	ActorUserID   UserID    `json:"actor_user_id,omitempty"`
	AudienceScope string    `json:"audience_scope"` // user:<id> | admin | public
	PayloadJSON   string    `json:"-"`
	CreatedAt     time.Time `json:"created_at"`
}

// -- Guest access ------------------------------------------------------------

// AccessSettings is the single public-access decision. `LoginRequired` is the only
// stored truth: guest mode is derived as `!LoginRequired` everywhere, so the two can
// never disagree. The numeric fields are guest budgets and are independent of the
// member storage decisions.
type AccessSettings struct {
	LoginRequired        bool `json:"login_required"`
	GuestMaxActive       int  `json:"guest_max_active"`
	GuestDailyLimit      int  `json:"guest_daily_limit"`
	GuestReadyTTLSeconds int  `json:"guest_ready_ttl_seconds"`
	// GuestOpenUntil closes guest access by itself; nil leaves it open until an operator
	// closes it. Readers never see a passed deadline: they get LoginRequired instead.
	GuestOpenUntil *time.Time `json:"guest_open_until"`
	Version        int64      `json:"version"`
}

// GuestMode reports whether unauthenticated visitors may search and download.
// Deriving it here means no caller can accidentally consult a second flag.
func (a AccessSettings) GuestMode() bool { return !a.LoginRequired }

// DefaultAccess is the fail-closed policy: a fresh install or an unreadable setting
// admits nobody. It is also what an absent settings row resolves to.
func DefaultAccess() AccessSettings {
	return AccessSettings{
		LoginRequired: true, GuestMaxActive: 2, GuestDailyLimit: 20, GuestReadyTTLSeconds: 600,
	}
}

// GuestRequestState is the guest-visible lifecycle. It is deliberately smaller than
// RequestState: a guest has no notion of "needs review" or provider cooldowns.
type GuestRequestState string

const (
	GuestQueued   GuestRequestState = "queued"
	GuestReady    GuestRequestState = "ready"
	GuestExpired  GuestRequestState = "expired"
	GuestFailed   GuestRequestState = "failed"
	GuestCanceled GuestRequestState = "cancelled"
)

// Terminal reports whether no further server transition is expected.
func (s GuestRequestState) Terminal() bool {
	switch s {
	case GuestExpired, GuestFailed, GuestCanceled:
		return true
	}
	return false
}

// UserLimits is the per-user admission budget; limits override the deployment
// defaults set in config.
type UserLimits struct {
	DailyRequestLimit int `json:"daily_request_limit"`
	MaxActiveRequests int `json:"max_active_requests"`
	MaxBatchTracks    int `json:"max_batch_tracks"`
}

// Batch is a bounded, explicitly selected group of requests.
type Batch struct {
	ID          BatchID `json:"id"`
	UserID      UserID  `json:"user_id"`
	Title       string  `json:"title"`
	TotalTracks int     `json:"total_tracks"`
}
