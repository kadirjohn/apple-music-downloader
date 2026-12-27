// Package requests owns user request admission: idempotency, deduplication into one
// shared acquisition job, rights enforcement and destination policy snapshots.
//
// The whole admission runs inside one short write transaction (no network I/O), per
// the spec's dedup algorithm. Network work happens later in the worker, after a lease
// is claimed.
package requests

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// Errors mapped to stable API codes by the HTTP layer.
var (
	ErrIdempotencyConflict = errors.New("requests: idempotency key reused with a different body")
	ErrRightsDenied        = errors.New("requests: content rights do not permit this delivery")
	ErrDestinationDenied   = errors.New("requests: delivery mode not permitted for this account")
	ErrDeliveryChoice      = errors.New("requests: delivery preference unavailable")
	ErrActiveLimit         = errors.New("requests: too many active requests")
	ErrDailyLimit          = errors.New("requests: daily request budget exhausted")
	ErrBatchTooLarge       = errors.New("requests: batch exceeds the per-user limit")
	ErrQueueFull           = errors.New("requests: queue capacity reached")
	ErrNotOwner            = errors.New("requests: request belongs to another user")
	ErrIllegalState        = errors.New("requests: illegal state transition")
	ErrProfileUnavailable  = errors.New("requests: quality profile is not available for this track")
	ErrMaintenance         = errors.New("requests: new acquisitions are paused for maintenance")
)

// PolicySnapshot is the delivery policy a request captured at admission.
type PolicySnapshot struct {
	PolicyID        string
	PolicyVersion   int64
	Preset          domain.Preset
	Capabilities    []domain.DeliveryMode
	AllowFallback   bool
	ConsentRequired bool
}

// Service admits and manages requests.
type Service struct {
	DB       *db.DB
	Defaults domain.UserLimits
	Now      func() time.Time
	QueueCap int
	// Events records the admission transition so a client that connects after
	// submitting still learns how its request was resolved.
	Events *events.Emitter
	// Maintenance reports the current mode so admission can refuse ingest.
	Maintenance func(ctx context.Context) (domain.MaintenanceMode, error)
	// writeMu serialises admission write transactions. SQLite permits one writer;
	// modernc.org/sqlite's driver cannot request an IMMEDIATE lock through
	// BeginTx, so concurrent deferred transactions would otherwise fail with
	// SQLITE_BUSY instead of queueing. Admission is a short, fixed amount of SQL,
	// so serialising it here is both correct and fast (no network I/O inside).
	writeMu sync.Mutex
	// Evict is woken after a successful admission so the scheduler can claim the job.
	Wake func()
}

// AdmissionRequest is the validated input to Create.
type AdmissionRequest struct {
	UserID          domain.UserID
	Principal       *rbac.Principal
	TrackID         domain.TrackID
	ProfileID       domain.ProfileID
	Preference      domain.DeliveryPreference
	FallbackAllowed bool
	IdempotencyKey  string
	BatchID         domain.BatchID
	SequenceNumber  int64
}

// Outcome is the user-safe result of an admission.
type Outcome struct {
	Request    domain.Request
	Job        *domain.AcquisitionJob
	Policy     PolicySnapshot
	Idempotent bool         // true when an existing request was returned for the same key
	created    domain.Event // the recorded request_created event, published after commit
}

// bodyHash canonicalises the semantic request so an idempotency key reused with a
// different body is detected.
func bodyHash(a AdmissionRequest) string {
	payload := struct {
		Track    string `json:"track_id"`
		Profile  string `json:"profile_id"`
		Pref     string `json:"preference"`
		Fallback bool   `json:"fallback"`
	}{string(a.TrackID), string(a.ProfileID), string(a.Preference), a.FallbackAllowed}
	buf, _ := json.Marshal(payload)
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:])
}

func keyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// Create performs the dedup admission transaction.
func (s *Service) Create(ctx context.Context, in AdmissionRequest) (Outcome, error) {
	if in.Principal == nil {
		return Outcome{}, ErrNotOwner
	}
	hash := bodyHash(in)

	var out Outcome
	attempts := 0
	for {
		attempts++
		out = Outcome{}
		// The whole admission — including the idempotency look-up — runs under one
		// write lock. Doing the look-up outside would let N concurrent submissions
		// of the same key all observe "absent" and each create a row.
		s.writeMu.Lock()
		err := s.DB.TxOpts(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable}, func(tx *sql.Tx) error {
			if in.IdempotencyKey != "" {
				rec, err := db.LookupIdempotency(ctx, tx, in.UserID, keyHash(in.IdempotencyKey), s.now())
				if err == nil {
					if rec.BodyHash != hash {
						return ErrIdempotencyConflict
					}
					existing, err := db.RequestByIDTx(ctx, tx, rec.RequestID)
					if err != nil {
						return err
					}
					out = Outcome{Request: existing, Idempotent: true}
					return errIdempotentHit
				}
				if !errors.Is(err, db.ErrNotFound) {
					return err
				}
			}
			return s.admitTx(ctx, tx, in, hash, &out)
		})
		s.writeMu.Unlock()
		if errors.Is(err, errIdempotentHit) {
			return out, nil
		}
		if err == nil {
			// The event row was committed with the request; publish it now so live
			// subscribers see the admission without waiting for the next transition.
			if s.Events != nil && out.Request.ID != "" {
				s.Events.PublishAll(events.Pending{out.created})
			}
			if s.Wake != nil {
				s.Wake()
			}
			return out, nil
		}
		if (db.IsUniqueViolation(err) || db.IsBusy(err)) && attempts < 4 {
			time.Sleep(time.Duration(attempts) * 5 * time.Millisecond)
			continue
		}
		return Outcome{}, err
	}
}

// errIdempotentHit unwinds the transaction after returning the stored request.
var errIdempotentHit = errors.New("idempotent hit")

// now returns the service clock, defaulting to UTC wall time. Callers may inject a
// clock for tests, but a nil clock must never panic a request path.
func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

// admitTx is the dedup algorithm from the spec.
func (s *Service) admitTx(ctx context.Context, tx *sql.Tx, in AdmissionRequest, hash string, out *Outcome) error {
	now := s.now()

	// 1. Rights and catalog resolution.
	track, err := db.TrackByIDInTx(ctx, tx, in.TrackID)
	if err != nil {
		return err
	}
	rights, err := db.RightsForTrackTx(ctx, tx, in.TrackID)
	if err != nil {
		return err
	}
	policy, err := db.RightsPolicyByIDTx(ctx, tx, rights.PolicyID)
	if err != nil {
		return err
	}
	if err := CheckPolicy(policy, now); err != nil {
		return err
	}
	mapping, err := db.SourceMappingByIDTx(ctx, tx, rights.ApprovedSourceMapping)
	if err != nil {
		return err
	}
	profile, err := db.ProfileByIDTx(ctx, tx, in.ProfileID)
	if err != nil {
		return ErrProfileUnavailable
	}
	if !profile.Enabled || !profile.SupportsSource(mapping.SourceID) {
		return ErrProfileUnavailable
	}
	_ = track

	// 2. Destination policy: the intersection of the admin preset, the account's
	// permissions and the rights policy.
	policySnap, destKind, mode, err := s.resolveDelivery(ctx, tx, in, policy)
	if err != nil {
		return err
	}
	out.Policy = policySnap

	// 3. Maintenance gate. `read_only` and `full_maintenance` refuse new requests
	//    outright; `ingest_paused` still records the request but defers new work, so it
	//    is checked later, after the cache-hit and join paths.
	maint, err := s.maintenance(ctx)
	if err != nil {
		return err
	}
	if maint.BlocksNewRequests() {
		return ErrMaintenance
	}

	// 4. Per-user admission budgets.
	if err := s.checkUserBudgets(ctx, tx, in, now); err != nil {
		return err
	}

	// 5. Canonical asset keyed by immutable identity.
	logicalKey := catalog.LogicalKey(string(track.ID), string(profile.ID), mapping.SourceRevision, policy.ScopeKey)
	asset, created, err := db.InsertAsset(ctx, tx, domain.Asset{
		ID: domain.AssetID(ids.New(ids.Asset)), LogicalKey: logicalKey, TrackID: track.ID,
		ProfileID: profile.ID, SourceMappingID: mapping.ID, RightsPolicyID: policy.ID,
		SourceRevision: mapping.SourceRevision,
		Recoverability: domain.RecoverSourceAvailable, State: domain.AssetPending,
	})
	if err != nil {
		return err
	}
	_ = created

	// 6. Healthy compatible location -> cache hit path (no provider call).
	locKind, locID, haveLocation, err := s.findLocation(ctx, tx, asset.ID, mode, now)
	if err != nil {
		return err
	}

	firstForUser, err := db.HasPriorRequest(ctx, tx, in.UserID, track.ID, asset.ID)
	if err != nil {
		return err
	}

	req := domain.Request{
		ID: domain.RequestID(ids.New(ids.Request)), UserID: in.UserID, TrackID: track.ID,
		AssetID: asset.ID, RightsPolicyID: policy.ID,
		DestinationKind: destKind, DeliveryPolicyID: policySnap.PolicyID,
		DeliveryPolicyVersion: policySnap.PolicyVersion,
		DeliveryPreference:    in.Preference, FallbackAllowed: in.FallbackAllowed && policySnap.AllowFallback,
		State: domain.RequestQueued, SequenceNumber: in.SequenceNumber,
		FirstRequestForUser: !firstForUser, BatchID: in.BatchID, CreatedAt: now,
	}

	if haveLocation {
		req.ResolutionKind, req.State = resolutionFor(locKind), domain.RequestReady
		if err := db.InsertRequest(ctx, tx, req); err != nil {
			return err
		}
		if err := db.SetAssetState(ctx, tx, asset.ID, domain.AssetReady); err != nil {
			return err
		}
		// Web locations become immediately downloadable; native ones need a send job.
		if destKind == domain.DestWeb {
			if err := s.enqueueDelivery(ctx, tx, req, locKind, locID); err != nil {
				return err
			}
		} else {
			if err := s.enqueueDelivery(ctx, tx, req, locKind, locID); err != nil {
				return err
			}
			req.State = domain.RequestDelivering
			if err := db.SetRequestState(ctx, tx, req.ID, domain.RequestDelivering); err != nil {
				return err
			}
		}
		*out = Outcome{Request: req, Policy: policySnap}
		return s.finishAdmission(ctx, tx, in, hash, out)
	}

	// 7. Join an in-flight job if one exists for this asset.
	existingJob, jerr := db.ActiveJobForAsset(ctx, tx, asset.ID)
	if jerr == nil {
		req.ResolutionKind, req.State = domain.ResolutionJoinedInflight, domain.RequestQueued
		if err := db.InsertRequest(ctx, tx, req); err != nil {
			return err
		}
		if err := db.AttachRequest(ctx, tx, existingJob.ID, req.ID); err != nil {
			return err
		}
		*out = Outcome{Request: req, Job: &existingJob, Policy: policySnap}
		return s.finishAdmission(ctx, tx, in, hash, out)
	}
	if !errors.Is(jerr, db.ErrNotFound) {
		return jerr
	}

	// 8. `ingest_paused` does not refuse the request: the spec says new work is queued
	// and simply not started until ingestion resumes. The scheduler applies the gate, so
	// a job created here stays `queued` and the user can still see their place in line.
	// (`read_only` and `full_maintenance` were already refused above.)

	// 9. Queue capacity backpressure.
	active, err := db.CountActiveJobsTx(ctx, tx)
	if err != nil {
		return err
	}
	if s.QueueCap > 0 && active >= s.QueueCap {
		return ErrQueueFull
	}

	// 10. Create the acquisition job and attach this request as its first watcher.
	seq, err := db.NextSequence(ctx, tx, "enqueue")
	if err != nil {
		return err
	}
	job := domain.AcquisitionJob{
		ID: domain.JobID(ids.New(ids.Job)), AssetID: asset.ID, SponsorUserID: in.UserID,
		EnqueueSeq: seq, State: domain.JobQueued, NextAttemptAt: now, MaxAttempts: 3,
	}
	createdJob, inserted, err := db.InsertJob(ctx, tx, job)
	if err != nil {
		return err
	}
	if !inserted {
		// Lost a race with another admission: join the winner instead.
		req.ResolutionKind, req.State = domain.ResolutionJoinedInflight, domain.RequestQueued
		if err := db.InsertRequest(ctx, tx, req); err != nil {
			return err
		}
		if err := db.AttachRequest(ctx, tx, createdJob.ID, req.ID); err != nil {
			return err
		}
		*out = Outcome{Request: req, Job: &createdJob, Policy: policySnap}
		return s.finishAdmission(ctx, tx, in, hash, out)
	}
	req.ResolutionKind, req.State = domain.ResolutionNewAcquisition, domain.RequestQueued
	if err := db.InsertRequest(ctx, tx, req); err != nil {
		return err
	}
	if err := db.AttachRequest(ctx, tx, createdJob.ID, req.ID); err != nil {
		return err
	}
	*out = Outcome{Request: req, Job: &createdJob, Policy: policySnap}
	return s.finishAdmission(ctx, tx, in, hash, out)
}

// recordIdempotency stores the key for the request admitted in this transaction.
// recordAdmissionEvent writes the request_created event in the admission transaction.
func (s *Service) recordAdmissionEvent(ctx context.Context, tx *sql.Tx, out *Outcome) error {
	if s.Events == nil {
		return nil
	}
	req := out.Request
	ev, err := s.Events.Record(ctx, tx, events.RequestEvent("request_created", req,
		`{"request_id":"`+string(req.ID)+`","state":"`+string(req.State)+`","resolution_kind":"`+
			string(req.ResolutionKind)+`"}`))
	out.created = ev
	return err
}

// finishAdmission records the request_created event and, when the caller supplied an
// idempotency key, stores it — all in the same transaction as the request row.
func (s *Service) finishAdmission(ctx context.Context, tx *sql.Tx, in AdmissionRequest, hash string, out *Outcome) error {
	if err := s.recordAdmissionEvent(ctx, tx, out); err != nil {
		return err
	}
	if in.IdempotencyKey == "" {
		return nil
	}
	return db.StoreIdempotency(ctx, tx, in.UserID, keyHash(in.IdempotencyKey), hash, out.Request.ID, s.now().Add(24*time.Hour))
}

func (s *Service) maintenance(ctx context.Context) (MaintenanceView, error) {
	if s.Maintenance == nil {
		return MaintenanceView{Mode: domain.ModeNormal}, nil
	}
	m, err := s.Maintenance(ctx)
	return MaintenanceView{Mode: m}, err
}

// MaintenanceView is the admission-relevant subset of the current mode.
type MaintenanceView struct{ Mode domain.MaintenanceMode }

// BlocksNewRequests reports whether admission must refuse new requests outright.
// `read_only` stops new requests while ready assets stay deliverable.
func (m MaintenanceView) BlocksNewRequests() bool {
	switch m.Mode {
	case domain.ModeReadOnly, domain.ModeFullMaintenance:
		return true
	}
	return false
}

func resolutionFor(kind domain.StorageKind) domain.ResolutionKind {
	switch kind {
	case domain.StorageLibrary:
		return domain.ResolutionLocalLibraryHit
	default:
		return domain.ResolutionLocalEphemHit
	}
}

// CheckPolicy verifies a rights policy is currently usable.
func CheckPolicy(p domain.RightsPolicy, now time.Time) error {
	if p.Status != domain.RightsApproved {
		return ErrRightsDenied
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return ErrRightsDenied
	}
	return nil
}

// ResolveError classifies admission errors for the API layer.
func ResolveError(err error) (code string, status int) {
	switch {
	case errors.Is(err, ErrIdempotencyConflict):
		return "idempotency_conflict", 409
	case errors.Is(err, ErrRightsDenied):
		return "rights_denied", 403
	case errors.Is(err, ErrDestinationDenied), errors.Is(err, ErrDeliveryChoice):
		return "delivery_not_permitted", 403
	// The two caps need different advice — one is relieved by finishing or cancelling
	// work already in flight, the other only by waiting for the next day — so they get
	// separate codes instead of one vague "limit reached".
	case errors.Is(err, ErrActiveLimit):
		return "active_limit_reached", 429
	case errors.Is(err, ErrDailyLimit):
		return "daily_limit_reached", 429
	case errors.Is(err, ErrBatchTooLarge):
		return "batch_too_large", 422
	case errors.Is(err, ErrQueueFull):
		return "queue_capacity", 503
	case errors.Is(err, ErrProfileUnavailable):
		return "profile_unavailable", 422
	case errors.Is(err, ErrMaintenance):
		return "maintenance", 503
	case errors.Is(err, ErrNotOwner):
		return "not_found", 404
	case errors.Is(err, db.ErrNotFound):
		return "not_found", 404
	case errors.Is(err, ErrIllegalState):
		return "illegal_state", 409
	default:
		return "internal_error", 500
	}
}

// ValidateProfileSelection ensures the requested profile belongs to the track's
// available variants (used by the catalog API too).
func ValidateProfileSelection(prof domain.QualityProfile, enabled bool) error {
	if !enabled || prof.ID == "" {
		return fmt.Errorf("%w: %s", ErrProfileUnavailable, strings.TrimSpace(string(prof.ID)))
	}
	return nil
}
