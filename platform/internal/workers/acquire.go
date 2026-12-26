// Package workers runs the long-lived background loops: acquisition, delivery,
// health checking and janitorial cleanup.
package workers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/media"
	"github.com/kadirjohn/amdl-platform/internal/providers"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
)

// Publisher places a verified staged file into the destination storage capability.
// The acquisition worker calls it after the file is verified; each implementation
// commits a location row and reports the asset's availability.
type Publisher interface {
	// Name is the delivery mode this publisher serves.
	Name() domain.DeliveryMode
	// Publish commits `staged` (a verified relative path under the staging root) and
	// returns a receipt describing where it landed.
	Publish(ctx context.Context, tx *sql.Tx, job *queue.Claim, asset domain.Asset, staged StagedFile) error
}

// StagedFile describes a verified temporary file.
type StagedFile struct {
	Rel       string
	SHA256    string
	Bytes     int64
	Container string
	MIME      string
}

// AcquisitionWorker claims jobs and prepares verified media.
type AcquisitionWorker struct {
	DB         *db.DB
	Logger     *slog.Logger
	Sched      *queue.Scheduler
	Providers  *providers.Registry
	Staging    *ephemeral.Store
	Limits     *LimitEngine
	Publishers []Publisher
	// MaxFileBytes is the hard ceiling for one prepared file.
	MaxFileBytes int64
	// EphemeralTTL is how long a published ephemeral file stays downloadable.
	EphemeralTTL time.Duration
	// Events records state changes so SSE subscribers see job progress.
	Events *events.Emitter
	Now    func() time.Time
	// GuestPublisher handles jobs sponsored by a guest. It is never added to Publishers:
	// a guest job must not be able to fall back to Telegram or a persistent location,
	// and keeping it out of the alternates map enforces that structurally.
	GuestPublisher Publisher
	// Wake is signalled when admission creates a job.
	Wake <-chan struct{}
	// Progress records ephemeral in-flight progress for running jobs.
	Progress *queue.ProgressTracker
	// Health returns the current maintenance mode.
	Maintenance func(ctx context.Context) (domain.MaintenanceMode, error)
}

// Run loops until ctx is cancelled.
func (w *AcquisitionWorker) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.Wake:
		case <-ticker.C:
		}
		for {
			claimed, err := w.Step(ctx)
			if err != nil {
				w.log().Error("acquisition step", "error", err)
				break
			}
			if !claimed {
				break
			}
		}
	}
}

// Step claims and processes at most one job, reporting whether work was done.
func (w *AcquisitionWorker) Step(ctx context.Context) (bool, error) {
	if w.Maintenance != nil {
		mode, err := w.Maintenance(ctx)
		if err != nil {
			return false, err
		}
		if mode == domain.ModeIngestPaused || mode == domain.ModeFullMaintenance {
			return false, nil
		}
	}
	claim, err := w.Sched.ClaimNext(ctx)
	if err != nil || claim == nil {
		return false, err
	}
	w.process(ctx, claim)
	return true, nil
}

// process runs the full acquisition pipeline for one claim. All errors are recorded
// against the job; the worker never leaves a job stuck in `running`.
func (w *AcquisitionWorker) process(ctx context.Context, claim *queue.Claim) {
	jobID := claim.Job.Job.ID
	w.Progress.Set(jobID, 0.02, "preparing")
	defer w.Progress.Delete(jobID)
	defer func() {
		if r := recover(); r != nil {
			w.log().Error("acquisition panic", "job", jobID, "panic", fmt.Sprint(r))
			w.release(claim, domain.JobFailed, "internal_error", 0)
		}
	}()

	asset, err := w.DB.AssetByID(ctx, claim.Job.Job.AssetID)
	if err != nil {
		w.release(claim, domain.JobFailed, "asset_missing", 0)
		return
	}
	// Re-check rights before spending any provider budget.
	policy, err := w.DB.RightsPolicyByID(ctx, asset.RightsPolicyID)
	if err != nil || policy.Status != domain.RightsApproved {
		w.failAllWatchers(ctx, claim, domain.RequestDenied, "rights_revoked")
		w.release(claim, domain.JobFailed, "rights_revoked", 0)
		return
	}
	if policy.ExpiresAt != nil && !w.now().Before(*policy.ExpiresAt) {
		w.failAllWatchers(ctx, claim, domain.RequestDenied, "rights_revoked")
		w.release(claim, domain.JobFailed, "rights_revoked", 0)
		return
	}

	mapping, err := w.DB.SourceMappingByID(ctx, asset.SourceMappingID)
	if err != nil {
		w.release(claim, domain.JobFailed, "source_not_found", 0)
		return
	}
	profile, err := w.DB.ProfileByID(ctx, asset.ProfileID)
	if err != nil {
		w.release(claim, domain.JobFailed, "profile_unavailable", 0)
		return
	}
	provider := w.Providers.Get(mapping.SourceID)
	if provider == nil {
		w.release(claim, domain.JobFailed, "source_not_found", 0)
		return
	}

	// Reserve provider budget before the external call.
	operationID := string(ids.New(ids.RemoteOp))
	if w.Limits != nil {
		ok, wait, reason, err := w.Limits.Admit(ctx, claim, string(asset.ID), operationID)
		if err != nil {
			w.release(claim, domain.JobRetryWait, "limit_error", 30*time.Second)
			return
		}
		if !ok {
			w.log().Info("acquisition deferred", "job", jobID, "reason", reason, "wait", wait)
			w.release(claim, domain.JobWaitingRateLimit, reason, wait)
			// Reflect the wait in the user-visible request state, so the UI can explain
			// why nothing is happening instead of showing a bare "queued".
			_ = w.DB.Tx(ctx, func(tx *sql.Tx) error {
				return w.DB.PromoteWatchers(ctx, tx, jobID, domain.RequestWaiting)
			})
			return
		}
	}

	// The budget unit is committed only here, immediately before the provider call, so
	// work abandoned earlier in this method does not consume quota.
	if w.Limits != nil {
		if err := w.Limits.CommitOperation(ctx, operationID); err != nil {
			w.Limits.ReleaseOperation(ctx, operationID)
			w.release(claim, domain.JobRetryWait, "limit_error", 30*time.Second)
			return
		}
	}

	// Stream and verify.
	staged, err := w.acquire(ctx, claim, provider, asset, mapping, profile)
	if err != nil {
		w.handleAcquireError(ctx, claim, err)
		return
	}

	// Publish to the requested capability.
	w.Progress.Set(jobID, 0.96, "packaging")
	if err := w.publish(ctx, claim, asset, staged); err != nil {
		w.handleAcquireError(ctx, claim, err)
		return
	}
}

// acquire opens the source stream and writes a bounded, verified staged file.
func (w *AcquisitionWorker) acquire(ctx context.Context, claim *queue.Claim, provider providers.Provider,
	asset domain.Asset, mapping domain.SourceMapping, profile domain.QualityProfile) (StagedFile, error) {
	approved := providers.ApprovedAsset{
		AssetID: asset.ID, TrackID: asset.TrackID, ProfileID: asset.ProfileID,
		MappingID: mapping.ID, RightsPolicy: asset.RightsPolicyID,
		SourceRef: providers.SourceRef{
			ProviderID: mapping.SourceID, SourceKind: mapping.SourceKind,
			ExternalID: mapping.ExternalID, Storefront: mapping.StorefrontScope,
			SourceRevision: mapping.SourceRevision,
		},
		Profile: providers.ProfileExpectation{
			Codec: profile.ExpectedCodec, Container: profile.ExpectedContainer,
		},
	}
	openCtx := providers.WithHeartbeat(ctx, func(hbCtx context.Context) error {
		ok, err := w.Sched.Heartbeat(hbCtx, claim)
		if err != nil {
			return err
		}
		if !ok {
			return queue.ErrLeaseLost
		}
		return nil
	})
	openCtx = providers.WithProgress(openCtx, func(fraction float64, stage string) {
		w.Progress.Set(claim.Job.Job.ID, fraction, stage)
	})
	stream, err := provider.Open(openCtx, approved)
	if err != nil {
		return StagedFile{}, err
	}
	defer stream.Reader.Close()

	if stream.SizeBytes > 0 && w.MaxFileBytes > 0 && stream.SizeBytes > w.MaxFileBytes {
		return StagedFile{}, fmt.Errorf("%w: announced size %d > %d", ephemeral.ErrFull, stream.SizeBytes, w.MaxFileBytes)
	}
	reserve := stream.SizeBytes
	if reserve <= 0 {
		reserve = w.MaxFileBytes
	}
	if err := w.Staging.Reserve(reserve); err != nil {
		return StagedFile{}, err
	}
	// Release the reservation when the bytes are removed; the janitor also frees it
	// on cleanup, so release exactly once on the success path here is not done.

	rel := stagingRel(claim)
	result, err := w.Staging.Write(stream.Reader, ephemeral.WriteOptions{Rel: rel, MaxBytes: w.MaxFileBytes})
	if err != nil {
		w.Staging.Release(reserve)
		return StagedFile{}, err
	}
	// Verify the provider's authoritative digest when it supplied one.
	if stream.ContentSHA256 != "" && !strings.EqualFold(stream.ContentSHA256, result.SHA256) {
		_ = w.Staging.Remove(result.Rel)
		w.Staging.Release(reserve)
		return StagedFile{}, errIntegrityMismatch
	}

	// Inspect the real container from the actual bytes.
	f, err := w.Staging.Open(result.Rel)
	if err != nil {
		w.Staging.Release(reserve)
		return StagedFile{}, err
	}
	head := make([]byte, 64)
	n, _ := f.Read(head)
	_ = f.Close()
	container, mime, codec := media.Sniff(head[:n])
	if container == "" {
		_ = w.Staging.Remove(result.Rel)
		w.Staging.Release(reserve)
		return StagedFile{}, errUnsupportedContainer
	}
	// A profile with no declared container (or one the source cannot produce) is a
	// mismatch the admin must resolve by authoring a correct profile — never a
	// silent substitution with a "close enough" format.
	if profile.ExpectedContainer != "" && container != profile.ExpectedContainer {
		_ = w.Staging.Remove(result.Rel)
		w.Staging.Release(reserve)
		return StagedFile{}, fmt.Errorf("%w: got %s want %s", errProfileMismatch, container, profile.ExpectedContainer)
	}
	_ = codec
	return StagedFile{Rel: result.Rel, SHA256: result.SHA256, Bytes: result.Bytes, Container: container, MIME: mime}, nil
}

var (
	errIntegrityMismatch    = errors.New("integrity: checksum mismatch")
	errUnsupportedContainer = errors.New("integrity: unsupported container")
	errProfileMismatch      = errors.New("profile: container mismatch")
)

func stagingRel(claim *queue.Claim) string {
	short := strings.TrimPrefix(string(claim.Job.Job.ID), "job_")
	if len(short) > 24 {
		short = short[:24]
	}
	return "op_" + short + "/payload.verified"
}

// publish records the verified asset and commits a location for the requested
// delivery mode. Exactly one publisher matches the request's active capability.
func (w *AcquisitionWorker) publish(ctx context.Context, claim *queue.Claim, asset domain.Asset, staged StagedFile) error {
	if ok, err := w.Sched.Heartbeat(ctx, claim); err != nil || !ok {
		// Lost the lease: discard the staged file rather than publish a duplicate.
		_ = w.Staging.Remove(staged.Rel)
		return queue.ErrLeaseLost
	}
	mode, err := w.destinationMode(ctx, claim.Job.Job.ID)
	if err != nil {
		_ = w.Staging.Remove(staged.Rel)
		return err
	}
	// A guest-sponsored job has exactly one possible destination, whatever the operator's
	// preset says. The guest publisher is chosen here rather than inside destinationMode
	// so there is one unambiguous place where "guest bytes go to the guest root, never to
	// Telegram, the library or the object store" is decided.
	if IsGuestSponsor(claim.Job.Job.SponsorUserID) && w.GuestPublisher != nil {
		mode = domain.ModeLocalEphemeral
	}
	// A fallback re-queue exists to produce a *temporary* web-visible copy of an asset
	// whose native delivery failed, so it publishes ephemeral bytes even if the
	// operator's preset would otherwise persist to the library. A normal all-web job
	// keeps the preset's choice (including Local Library).
	if w.isFallbackRequeue(ctx, claim.Job.Job.ID, claim.Job.Job.AssetID) {
		mode = domain.ModeLocalEphemeral
	}
	// A job can be shared by both audiences: admission joins an active job by asset key,
	// so a member who asks for an asset a visitor already queued attaches to that job.
	// The guest branch therefore only takes the job exclusively when no member is also
	// waiting; otherwise the shared path below serves both.
	if IsGuestSponsor(claim.Job.Job.SponsorUserID) && w.GuestPublisher != nil && !w.hasMemberWatchers(ctx, claim.Job.Job.ID) {
		return w.publishGuest(ctx, claim, asset, staged)
	}

	var publisher Publisher
	// alternates keeps every publisher by capability so a failing native publish can
	// still preserve the verified bytes for web delivery.
	alternates := make(map[domain.DeliveryMode]Publisher, len(w.Publishers))
	for _, p := range w.Publishers {
		alternates[p.Name()] = p
		if p.Name() == mode {
			publisher = p
		}
	}
	if publisher == nil {
		// The requested capability is unavailable (e.g. no native Telegram publisher is
		// configured). Rather than discard verified bytes and fail every watcher, keep
		// them as an ephemeral web copy: that is what a Telegram-first request's web
		// fallback reuses (T28), and it costs no second provider call.
		if mode == domain.ModeTelegramNative {
			for _, p := range w.Publishers {
				if p.Name() == domain.ModeLocalEphemeral {
					publisher = p
					mode = domain.ModeLocalEphemeral
					break
				}
			}
		}
		if publisher == nil {
			_ = w.Staging.Remove(staged.Rel)
			return ErrNoPublisher
		}
	}

	now := w.now()
	asset.ActualCodec = staged.Container
	asset.Container = staged.Container
	asset.MIMEType = staged.MIME
	asset.Bytes = staged.Bytes
	asset.SHA256 = staged.SHA256
	asset.State = domain.AssetReady
	asset.VerifiedAt = &now

	publishMode := mode
	var pendingReady events.Pending
	err = w.DB.Tx(ctx, func(tx *sql.Tx) error {
		_ = w.DB.SetRequestJobState(ctx, tx, claim.Job.Job.ID, domain.JobPublishing)
		if err := db.MarkAssetVerified(ctx, tx, asset); err != nil {
			return err
		}
		// A portal visitor can be waiting on this same job, because admission shares one
		// job per asset key across both audiences. Publishing only for the member would
		// leave the visitor queued until their own TTL expired, and publishing only for
		// the visitor (the old early return) left the member without a location.
		//
		// Guest first, deliberately: the member publishers *move* the staged file (an
		// ephemeral publish renames it into a location), so reading it afterwards fails
		// with ENOENT. This is a no-op when no visitor is queued for the job.
		if w.GuestPublisher != nil {
			if werr := w.GuestPublisher.Publish(ctx, tx, claim, asset, staged); werr != nil {
				return werr
			}
		}
		if err := publisher.Publish(ctx, tx, claim, asset, staged); err != nil {
			// A native target that is not configured yet is an operator gap, not a
			// reason to throw away verified bytes: keep them as an ephemeral web copy so
			// a consented fallback can still serve the user.
			if mode == domain.ModeTelegramNative && alternates[domain.ModeLocalEphemeral] != nil &&
				errors.Is(err, sql.ErrNoRows) {
				if eerr := alternates[domain.ModeLocalEphemeral].Publish(ctx, tx, claim, asset, staged); eerr != nil {
					return eerr
				}
				mode = domain.ModeLocalEphemeral
			} else {
				return err
			}
		}
		// Promote watchers to the state appropriate for the published capability.
		if mode == domain.ModeTelegramNative {
			if err := w.DB.PromoteWatchers(ctx, tx, claim.Job.Job.ID, domain.RequestDelivering); err != nil {
				return err
			}
		} else {
			if err := w.DB.PromoteWatchers(ctx, tx, claim.Job.Job.ID, domain.RequestReady); err != nil {
				return err
			}
		}
		if err := w.DB.RecordAcquisition(ctx, tx, claim.Job.Job.ID, w.providerForJob(ctx, claim.Job.Job.ID), asset, now); err != nil {
			return err
		}
		// Notify watchers that their file is ready (or that native delivery started).
		// Events are written in this transaction and published only after it commits.
		watchers, werr := db.WatchersForJobTx(ctx, tx, claim.Job.Job.ID)
		if werr != nil {
			return werr
		}
		for _, wch := range watchers {
			req, rerr := db.RequestByIDTx(ctx, tx, wch.RequestID)
			if rerr != nil {
				return rerr
			}
			ev, eerr := w.Events.Record(ctx, tx, events.RequestEvent("request_updated", req,
				`{"request_id":"`+string(req.ID)+`","state":"`+string(req.State)+`"}`))
			if eerr != nil {
				return eerr
			}
			pendingReady = append(pendingReady, ev)
		}
		ok, err := w.DB.TransitionJob(ctx, tx, claim.Job.Job.ID, claim.Token, claim.Gen,
			[]domain.JobState{domain.JobRunning, domain.JobVerifying, domain.JobPublishing},
			domain.JobReady, now, "")
		if err != nil {
			return err
		}
		if !ok {
			return queue.ErrLeaseLost
		}
		return nil
	})
	if err == nil {
		_ = publishMode
		w.Events.PublishAll(pendingReady)
	}
	if err != nil {
		w.log().Error("publish failed", "job", claim.Job.Job.ID, "error", err)
		if errors.Is(err, queue.ErrLeaseLost) {
			_ = w.Staging.Remove(staged.Rel)
			return err
		}
		_ = w.Staging.Remove(staged.Rel)
		w.release(claim, domain.JobRetryWait, "publish_failed", 15*time.Second)
		return nil
	}

	// The bytes now live in a durable location; drop the staging copy unless a
	// publisher kept it (ephemeral publishes by moving/copying into a location).
	_ = w.Staging.Remove(staged.Rel)
	w.log().Info("acquisition ready", "job", claim.Job.Job.ID, "asset", asset.ID, "bytes", asset.Bytes)
	return nil
}

// hasMemberWatchers reports whether any member request is still attached to and waiting
// on this job. It decides whether a guest-sponsored job may be published for visitors
// only: a member who attached to the same job needs a member location too.
func (w *AcquisitionWorker) hasMemberWatchers(ctx context.Context, jobID domain.JobID) bool {
	var n int
	err := w.DB.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM job_requests
		WHERE job_id = ? AND detached_at IS NULL`, jobID).Scan(&n)
	if err != nil {
		// Fail towards serving both audiences: an unreadable count must not silently
		// strand a member, and publishing an extra ephemeral copy costs nothing.
		return true
	}
	return n > 0
}

// isFallbackRequeue reports whether this job is a *second* job for an asset that
// already reached a terminal state — i.e. a delivery fallback asking for a web copy.
// It is not "every watcher wants web": a first job under the Local Library preset is
// an ordinary acquisition and must keep the preset's storage choice.
func (w *AcquisitionWorker) isFallbackRequeue(ctx context.Context, jobID domain.JobID, assetID domain.AssetID) bool {
	var terminals int
	if err := w.DB.SQL.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM acquisition_jobs
		WHERE asset_id = ? AND id <> ? AND state IN ('ready','failed','cancelled')`,
		assetID, jobID).Scan(&terminals); err != nil {
		return false
	}
	return terminals > 0
}

// hasPublisher reports whether this process can publish into a capability.
func (w *AcquisitionWorker) hasPublisher(mode domain.DeliveryMode) bool {
	for _, p := range w.Publishers {
		if p.Name() == mode {
			return true
		}
	}
	return false
}

// destinationMode picks the storage capability to publish into from the first request
// attached to the job.
func (w *AcquisitionWorker) destinationMode(ctx context.Context, jobID domain.JobID) (domain.DeliveryMode, error) {
	// A guest job has no member request attached, so it has no preset to consult: its
	// only possible destination is the guest staging root.
	if owner, oerr := w.jobSponsor(ctx, jobID); oerr == nil && IsGuestSponsor(owner) {
		return domain.ModeLocalEphemeral, nil
	}
	reqs, err := w.DB.RequestsForJob(ctx, jobID)
	if err != nil {
		return "", err
	}
	if len(reqs) == 0 {
		return "", errors.New("no active request")
	}
	for _, r := range reqs {
		if r.State.Terminal() {
			continue
		}
		if r.DestinationKind == domain.DestTelegram {
			return domain.ModeTelegramNative, nil
		}
		// Web delivery: publish into the first capability the operator's preset lists
		// that this process can actually serve. That honours Local Library and Remote
		// Web rather than always falling back to ephemeral storage.
		sp, err := w.DB.StoragePolicy(ctx)
		if err == nil {
			for _, c := range sp.Capabilities {
				switch c {
				case domain.ModeLocalLibrary:
					if sp.LibraryEnabled && w.hasPublisher(domain.ModeLocalLibrary) {
						return domain.ModeLocalLibrary, nil
					}
				case domain.ModeWebRemote:
					if w.hasPublisher(domain.ModeWebRemote) {
						return domain.ModeWebRemote, nil
					}
				}
			}
		}
		return domain.ModeLocalEphemeral, nil
	}
	return "", errors.New("no active request")
}

// handleAcquireError classifies the failure and applies retry/cooldown rules.
func (w *AcquisitionWorker) handleAcquireError(ctx context.Context, claim *queue.Claim, err error) {
	var perr *providers.ProviderError
	switch {
	case errors.As(err, &perr):
		if w.Limits != nil {
			next := w.Limits.RecordFailure(ctx, claim, perr)
			if perr.PausesProvider || (w.Limits != nil && perr.Code == errorsx.AuthRequired) {
				w.failAllWatchers(ctx, claim, domain.RequestNeedsReview, string(perr.Code))
				w.release(claim, domain.JobFailed, string(perr.Code), 0)
				return
			}
			if perr.Retryable && claim.Job.Job.AttemptCount < claim.Job.Job.MaxAttempts {
				w.release(claim, domain.JobRetryWait, string(perr.Code), next.Sub(w.now()))
				return
			}
			w.failAllWatchers(ctx, claim, domain.RequestFailed, string(perr.Code))
			w.release(claim, domain.JobFailed, string(perr.Code), 0)
			return
		}
		w.release(claim, domain.JobFailed, string(perr.Code), 0)
	case errors.Is(err, ephemeral.ErrFull):
		w.release(claim, domain.JobRetryWait, "staging_capacity_exceeded", 30*time.Second)
	case errors.Is(err, errIntegrityMismatch), errors.Is(err, errUnsupportedContainer), errors.Is(err, errProfileMismatch):
		w.failAllWatchers(ctx, claim, domain.RequestFailed, "integrity_failed")
		w.release(claim, domain.JobFailed, "integrity_failed", 0)
	case errors.Is(err, context.Canceled):
		w.release(claim, domain.JobQueued, "cancelled", 0)
	default:
		// Always surface the underlying cause: an unclassified failure that only
		// reports "provider_transient" hides real defects from operators.
		w.log().Error("acquisition failed", "job", claim.Job.Job.ID, "error", err)
		if claim.Job.Job.AttemptCount < claim.Job.Job.MaxAttempts {
			w.release(claim, domain.JobRetryWait, "provider_transient", 30*time.Second)
			return
		}
		w.failAllWatchers(ctx, claim, domain.RequestFailed, "internal_error")
		w.release(claim, domain.JobFailed, "internal_error", 0)
	}
}

func (w *AcquisitionWorker) failAllWatchers(ctx context.Context, claim *queue.Claim, state domain.RequestState, code string) {
	_ = w.DB.Tx(ctx, func(tx *sql.Tx) error {
		return w.DB.PromoteWatchersWithState(ctx, tx, claim.Job.Job.ID, state, code)
	})
}

func (w *AcquisitionWorker) release(claim *queue.Claim, to domain.JobState, code string, wait time.Duration) {
	// Record the human-readable reason so the admin queue can explain failures.
	if w.Logger != nil {
		w.Logger.Debug("job release", "job", claim.Job.Job.ID, "to", to, "code", code, "wait", wait)
	}
	if wait < 0 {
		wait = 0
	}
	next := w.now().Add(wait)
	from := []domain.JobState{domain.JobRunning, domain.JobVerifying, domain.JobPublishing}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if to == domain.JobQueued {
		from = append(from, domain.JobWaitingRateLimit)
	}
	ok, err := w.Sched.Release(ctx, claim, to, next, code, from...)
	if err != nil {
		w.log().Error("release job", "job", claim.Job.Job.ID, "error", err)
	}
	if !ok {
		w.log().Warn("release ignored: lease lost", "job", claim.Job.Job.ID)
	}
}

// ErrNoPublisher marks a job whose destination capability has no publisher wired.
var ErrNoPublisher = errors.New("workers: no publisher for destination mode")

func (w *AcquisitionWorker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now().UTC()
}

func (w *AcquisitionWorker) log() *slog.Logger {
	if w.Logger != nil {
		return w.Logger
	}
	return slog.Default()
}

// providerForJob resolves the provider id used by a job's asset for telemetry.
func (w *AcquisitionWorker) providerForJob(ctx context.Context, jobID domain.JobID) string {
	job, err := w.DB.JobByID(ctx, jobID)
	if err != nil {
		return "unknown"
	}
	asset, err := w.DB.AssetByID(ctx, job.AssetID)
	if err != nil {
		return "unknown"
	}
	m, err := w.DB.SourceMappingByID(ctx, asset.SourceMappingID)
	if err != nil {
		return "unknown"
	}
	return m.SourceID
}

// durableSourceKinds lists source kinds whose bytes can be re-fetched later without any
// local copy: a remote platform that will serve the same revision again. An operator
// upload is deliberately absent — it exists only where it was staged, so losing that
// copy means losing the file.
var durableSourceKinds = map[string]bool{
	"fixture":         true,
	"apple_music":     true,
	"licensed_remote": true,
}

// recoverabilityFor decides whether an asset's bytes can be rebuilt after a cleanup.
//
// It is derived from the *source mapping*, not from what the publisher just wrote:
//   - a durable remote source means the file can always be fetched again;
//   - a local library or remote object copy is itself durable, so it counts;
//   - an ephemeral or Telegram-only copy is not durable, and an upload has no other
//     original, so those stay `location_only`.
func recoverabilityFor(ctx context.Context, dbx *db.DB, asset domain.Asset, durableCopies bool) domain.Recoverability {
	if durableCopies {
		return domain.RecoverSourceAvailable
	}
	mapping, err := dbx.SourceMappingByID(ctx, asset.SourceMappingID)
	if err != nil {
		// Unknown mapping: do not claim recoverability we cannot prove.
		return domain.RecoverLocationOnly
	}
	if durableSourceKinds[mapping.SourceKind] || durableSourceKinds[mapping.SourceID] {
		return domain.RecoverSourceAvailable
	}
	return domain.RecoverLocationOnly
}

// jobSponsor reads a job's sponsor without loading the whole record.
func (w *AcquisitionWorker) jobSponsor(ctx context.Context, jobID domain.JobID) (domain.UserID, error) {
	var sponsor sql.NullString
	if err := w.DB.SQL.QueryRowContext(ctx,
		`SELECT sponsor_user_id FROM acquisition_jobs WHERE id = ?`, jobID).Scan(&sponsor); err != nil {
		return "", err
	}
	if !sponsor.Valid {
		return "", nil
	}
	return domain.UserID(sponsor.String), nil
}

// IsGuestSponsor reports whether a job belongs to the unauthenticated surface. A guest
// job has no member sponsor at all, which is the only way a job reaches the guest
// publisher: a member id always names a row in `users`, so the two cannot be confused.
func IsGuestSponsor(id domain.UserID) bool { return id == "" }

// publishGuest runs the publish step for a guest-sponsored job: verify the lease, hand
// the bytes to the guest publisher, and end the job. It deliberately does not touch
// request state, delivery jobs or events — those belong to the member surface, and a
// guest has none of them.
func (w *AcquisitionWorker) publishGuest(ctx context.Context, claim *queue.Claim, asset domain.Asset, staged StagedFile) error {
	if ok, err := w.Sched.Heartbeat(ctx, claim); err != nil || !ok {
		_ = w.Staging.Remove(staged.Rel)
		return queue.ErrLeaseLost
	}
	now := w.now()
	asset.ActualCodec = staged.Container
	asset.Container = staged.Container
	asset.MIMEType = staged.MIME
	asset.Bytes = staged.Bytes
	asset.SHA256 = staged.SHA256
	asset.State = domain.AssetReady
	asset.VerifiedAt = &now

	err := w.DB.Tx(ctx, func(tx *sql.Tx) error {
		_ = w.DB.SetRequestJobState(ctx, tx, claim.Job.Job.ID, domain.JobPublishing)
		if err := db.MarkAssetVerified(ctx, tx, asset); err != nil {
			return err
		}
		if err := w.GuestPublisher.Publish(ctx, tx, claim, asset, staged); err != nil {
			return err
		}
		ok, terr := w.DB.TransitionJob(ctx, tx, claim.Job.Job.ID, claim.Token, claim.Gen,
			[]domain.JobState{domain.JobRunning, domain.JobVerifying, domain.JobPublishing},
			domain.JobReady, now, "")
		if terr != nil {
			return terr
		}
		if !ok {
			return queue.ErrLeaseLost
		}
		return nil
	})
	if err != nil {
		_ = w.Staging.Remove(staged.Rel)
		if errors.Is(err, queue.ErrLeaseLost) {
			return err
		}
		w.log().Error("guest publish failed", "job", claim.Job.Job.ID, "error", err)
		w.release(claim, domain.JobRetryWait, "publish_failed", 15*time.Second)
		return nil
	}
	_ = w.Staging.Remove(staged.Rel)
	w.log().Info("guest acquisition ready", "job", claim.Job.Job.ID, "bytes", asset.Bytes)
	return nil
}
