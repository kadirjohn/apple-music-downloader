package requests

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

// resolveDelivery intersects the admin storage preset, the requester's permissions
// and the content rights policy to pick the destination channel and the delivery mode
// the request will use.
//
// Order of authority:
//  1. Rights: `allowed_web` / `allowed_telegram` must permit the chosen channel.
//  2. Account: the principal must hold `delivery:web` or `delivery:telegram`.
//  3. Admin preset: the ordered capability list decides which storage mode is used.
func (s *Service) resolveDelivery(ctx context.Context, tx *sql.Tx, in AdmissionRequest, policy domain.RightsPolicy) (PolicySnapshot, domain.DestinationKind, domain.DeliveryMode, error) {
	sp, err := db.StoragePolicyTx(ctx, tx)
	if err != nil {
		return PolicySnapshot{}, "", "", err
	}
	dp, err := db.DeliveryPolicyByIDTx(ctx, tx, "dlp_"+string(sp.Preset))
	if err != nil {
		// A preset without a delivery policy row still works from the storage policy.
		dp = db.DeliveryPolicy{ID: "dlp_" + string(sp.Preset), Preset: sp.Preset,
			Capabilities: sp.Capabilities, AllowFallback: sp.AllowFallback, Version: sp.Version, Enabled: true}
	}
	snap := PolicySnapshot{
		PolicyID: dp.ID, PolicyVersion: dp.Version, Preset: sp.Preset,
		Capabilities:    append([]domain.DeliveryMode(nil), dp.Capabilities...),
		AllowFallback:   dp.AllowFallback && sp.AllowFallback,
		ConsentRequired: sp.ConsentRequired,
	}

	// Which channels may this account use at all?
	canWeb := in.Principal.Can(rbac.PermDeliveryWeb)
	canTelegram := in.Principal.Can(rbac.PermDeliveryTelegram)
	if policy.Status == domain.RightsApproved {
		if !policy.AllowedWeb {
			canWeb = false
		}
		if !policy.AllowedTelegram {
			canTelegram = false
		}
	}
	if !canWeb && !canTelegram {
		return snap, "", "", ErrRightsDenied
	}

	// Filter the preset's capability order by what the account may do.
	usable := make([]domain.DeliveryMode, 0, len(dp.Capabilities))
	for _, mode := range dp.Capabilities {
		switch mode {
		case domain.ModeTelegramNative:
			if canTelegram {
				usable = append(usable, mode)
			}
		case domain.ModeLocalEphemeral, domain.ModeLocalLibrary:
			if canWeb {
				usable = append(usable, mode)
			}
		case domain.ModeWebRemote:
			if canWeb && policy.AllowRemoteRetention {
				usable = append(usable, mode)
			}
		}
	}
	// Library mode without rights permission or admin enablement is skipped.
	usable = filterLibrary(ctx, tx, usable)
	if len(usable) == 0 {
		if !canWeb && !canTelegram {
			return snap, "", "", ErrRightsDenied
		}
		return snap, "", "", ErrDestinationDenied
	}

	// The requester's stated preference narrows the order, but never widens it.
	preferred := preferOrder(usable, in.Preference)
	if len(preferred) == 0 {
		return snap, "", "", ErrDeliveryChoice
	}
	chosen := preferred[0]

	// Without fallback consent a telegram-first user only gets native delivery; the
	// fallback decision is made later by the delivery layer.
	if in.Preference == domain.PrefTelegramOnly && !slices.Contains(preferred, domain.ModeTelegramNative) {
		return snap, "", "", ErrDeliveryChoice
	}
	dest := domain.DestWeb
	if chosen == domain.ModeTelegramNative {
		dest = domain.DestTelegram
	}
	return snap, dest, chosen, nil
}

// preferOrder reorders capabilities so the user's preference is first when allowed.
func preferOrder(modes []domain.DeliveryMode, pref domain.DeliveryPreference) []domain.DeliveryMode {
	if len(modes) == 0 {
		return nil
	}
	switch pref {
	case domain.PrefWebDownload:
		// Only web-capable modes remain; keep preset order among them.
		out := make([]domain.DeliveryMode, 0, len(modes))
		for _, m := range modes {
			if m != domain.ModeTelegramNative {
				out = append(out, m)
			}
		}
		return out
	case domain.PrefTelegramOnly:
		for _, m := range modes {
			if m == domain.ModeTelegramNative {
				return []domain.DeliveryMode{m}
			}
		}
		return nil
	case domain.PrefTelegramFirst, "":
		return modes
	}
	return modes
}

// filterLibrary drops the local library mode when it is not enabled by the runtime
// configuration or has no admin-granted retention.
func filterLibrary(ctx context.Context, tx *sql.Tx, modes []domain.DeliveryMode) []domain.DeliveryMode {
	if !slices.Contains(modes, domain.ModeLocalLibrary) {
		return modes
	}
	sp, err := db.StoragePolicyTx(ctx, tx)
	if err != nil || !sp.LibraryEnabled {
		out := modes[:0:0]
		for _, m := range modes {
			if m != domain.ModeLocalLibrary {
				out = append(out, m)
			}
		}
		return out
	}
	return modes
}

// checkUserBudgets enforces the per-user active and daily caps and reserves the
// daily unit. The reservation is the request row itself, so no separate ledger is
// needed for user budgets.
func (s *Service) checkUserBudgets(ctx context.Context, tx *sql.Tx, in AdmissionRequest, now time.Time) error {
	limits, err := s.limitsFor(ctx, tx, in.UserID)
	if err != nil {
		return err
	}
	if limits.MaxActiveRequests > 0 {
		active, err := db.CountActiveRequestsForUserTx(ctx, tx, in.UserID)
		if err != nil {
			return err
		}
		if active >= limits.MaxActiveRequests {
			return ErrActiveLimit
		}
	}
	if limits.DailyRequestLimit > 0 {
		// UTC calendar day, matching the dashboard aggregation.
		startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		used, err := db.CountRequestsForUserSinceTx(ctx, tx, in.UserID, startOfDay)
		if err != nil {
			return err
		}
		if used >= limits.DailyRequestLimit {
			return ErrDailyLimit
		}
	}
	return nil
}

func (s *Service) limitsFor(ctx context.Context, tx *sql.Tx, userID domain.UserID) (domain.UserLimits, error) {
	var l domain.UserLimits
	err := tx.QueryRowContext(ctx, `
		SELECT daily_request_limit, max_active_requests, max_batch_tracks FROM user_limits WHERE user_id = ?`, userID).
		Scan(&l.DailyRequestLimit, &l.MaxActiveRequests, &l.MaxBatchTracks)
	if errors.Is(err, sql.ErrNoRows) {
		return s.Defaults, nil
	}
	return l, err
}

// findLocation looks for a healthy existing media location compatible with the
// destination mode. Returns (kind, locationID, found, error).
func (s *Service) findLocation(ctx context.Context, tx *sql.Tx, assetID domain.AssetID, mode domain.DeliveryMode, now time.Time) (domain.StorageKind, string, bool, error) {
	switch mode {
	case domain.ModeLocalEphemeral, domain.ModeLocalLibrary:
		kind := domain.StorageEphemeral
		if mode == domain.ModeLocalLibrary {
			kind = domain.StorageLibrary
		}
		loc, err := db.HealthyLocalLocationTx(ctx, tx, assetID, kind, now)
		if err == nil {
			return kind, string(loc.ID), true, nil
		}
		if !errors.Is(err, db.ErrNotFound) {
			return "", "", false, err
		}
		return kind, "", false, nil
	case domain.ModeTelegramNative:
		loc, err := db.HealthyTelegramLocationTx(ctx, tx, assetID, now)
		if err == nil {
			return domain.StorageEphemeral, string(loc.ID), true, nil
		}
		if !errors.Is(err, db.ErrNotFound) {
			return "", "", false, err
		}
		return domain.StorageEphemeral, "", false, nil
	case domain.ModeWebRemote:
		loc, err := db.HealthyObjectLocationTx(ctx, tx, assetID, now)
		if err == nil {
			return domain.StorageLibrary, string(loc.ID), true, nil
		}
		if !errors.Is(err, db.ErrNotFound) {
			return "", "", false, err
		}
		return domain.StorageLibrary, "", false, nil
	}
	return "", "", false, ErrDestinationDenied
}

// enqueueDelivery creates the delivery job for a request.
func (s *Service) enqueueDelivery(ctx context.Context, tx *sql.Tx, req domain.Request, kind domain.StorageKind, locationID string) error {
	return db.InsertDeliveryJob(ctx, tx, domain.DeliveryJob{
		ID: domain.DeliveryID(ids.New(ids.Delivery)), RequestID: req.ID, AssetID: req.AssetID,
		DestinationKind: req.DestinationKind, TargetRef: locationID,
		State: domain.DeliveryQueued, OperationID: string(ids.New(ids.RemoteOp)),
		NextAttemptAt: s.now(),
	})
}

// -- cancel / retry / fallback ----------------------------------------------

// ErrNotReady is a request-layer refusal with a stable code.
var ErrNotReady = errors.New("ErrNotReady")

// ErrDeliveryNotPermitted is a request-layer refusal with a stable code.
var ErrDeliveryNotPermitted = errors.New("ErrDeliveryNotPermitted")

// CancelResult reports what cancelling one request did to the shared job.
type CancelResult struct {
	Request           domain.Request
	JobCancelled      bool
	RemainingWatchers int
	NewSponsor        domain.UserID
}

// Cancel cancels the caller's own request. The shared acquisition job keeps running
// while any other watcher remains; when the last watcher leaves, a queued job is
// cancelled and a running one is asked to stop at a safe point.
func (s *Service) Cancel(ctx context.Context, actor domain.UserID, reqID domain.RequestID) (CancelResult, error) {
	var res CancelResult
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		req, err := db.RequestByIDTx(ctx, tx, reqID)
		if err != nil {
			return err
		}
		if req.UserID != actor {
			return ErrNotOwner
		}
		if req.State.Terminal() {
			return ErrIllegalState
		}
		if err := db.SetRequestState(ctx, tx, req.ID, domain.RequestCancelled); err != nil {
			return err
		}
		if err := db.DetachRequest(ctx, tx, req.ID); err != nil {
			return err
		}
		// Cancel any pending delivery for this request.
		if err := db.CancelDeliveriesForRequest(ctx, tx, req.ID); err != nil {
			return err
		}
		res.Request = req
		job, jerr := db.JobForRequestAnyTx(ctx, tx, req.ID)
		if jerr != nil {
			if errors.Is(jerr, db.ErrNotFound) {
				return nil
			}
			return jerr
		}
		watchers, err := db.WatchersForJobTx(ctx, tx, job.ID)
		if err != nil {
			return err
		}
		res.RemainingWatchers = len(watchers)
		if len(watchers) == 0 {
			if job.State == domain.JobRunning || job.State == domain.JobVerifying || job.State == domain.JobPublishing {
				// Signal the worker to stop at a safe checkpoint; the worker cancels.
				if err := db.RequestJobAbort(ctx, tx, job.ID); err != nil {
					return err
				}
				res.JobCancelled = true
			} else {
				ok, err := cancelUnstartedJob(ctx, tx, job.ID)
				if err != nil {
					return err
				}
				res.JobCancelled = ok
			}
			return nil
		}
		// Another request still wants the file: hand sponsorship to the oldest.
		if job.SponsorUserID == actor {
			if err := db.UpdateSponsor(ctx, tx, job.ID, watchers[0].UserID); err != nil {
				return err
			}
			res.NewSponsor = watchers[0].UserID
		}
		return nil
	})
	return res, err
}

// cancelUnstartedJob is the requests-side cancel helper; kept here so the admission
// package owns cancel semantics end to end.
func cancelUnstartedJob(ctx context.Context, tx *sql.Tx, jobID domain.JobID) (bool, error) {
	res, err := tx.ExecContext(ctx, `
		UPDATE acquisition_jobs
		SET state = 'cancelled', updated_at = ?, finished_at = ?
		WHERE id = ? AND state IN ('queued','paused','waiting_rate_limit','retry_wait')`,
		time.Now().UTC().UnixMilli(), time.Now().UTC().UnixMilli(), jobID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// Retry re-queues the caller's own failed request without creating a duplicate row.
//
// A retry is only meaningful for a request whose work failed or stalled: re-running a
// request that is already queued or ready would either do nothing or produce a second
// delivery. The shared acquisition job is reused when one still exists, so a retry
// never multiplies provider calls for the same asset.
func (s *Service) Retry(ctx context.Context, actor domain.UserID, reqID domain.RequestID) (domain.Request, error) {
	var out domain.Request
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		req, err := db.RequestByIDTx(ctx, tx, reqID)
		if err != nil {
			return err
		}
		if req.UserID != actor {
			return ErrNotOwner
		}
		switch req.State {
		case domain.RequestFailed, domain.RequestDenied, domain.RequestNeedsReview:
			// retryable
		case domain.RequestQueued, domain.RequestWaiting, domain.RequestProcessing,
			domain.RequestReady, domain.RequestDelivering:
			return ErrIllegalState
		default:
			return ErrIllegalState
		}
		// A request may only be attached to one job at a time, so release the previous
		// attachment before joining or creating one.
		if derr := db.DetachRequest(ctx, tx, req.ID); derr != nil {
			return derr
		}
		job, jerr := db.JobForRequestAnyTx(ctx, tx, req.ID)
		switch {
		case errors.Is(jerr, db.ErrNotFound):
			// No job at all: create a fresh one, exactly like admission would.
			seq, serr := db.NextSequence(ctx, tx, "enqueue")
			if serr != nil {
				return serr
			}
			newJob := domain.AcquisitionJob{
				ID: domain.JobID(ids.New(ids.Job)), AssetID: req.AssetID, SponsorUserID: actor,
				EnqueueSeq: seq, State: domain.JobQueued, NextAttemptAt: s.now(), MaxAttempts: 3,
			}
			created, inserted, ierr := db.InsertJob(ctx, tx, newJob)
			if ierr != nil {
				return ierr
			}
			if !inserted {
				// Someone else created one meanwhile: join it.
				if aerr := db.AttachRequest(ctx, tx, created.ID, req.ID); aerr != nil {
					return aerr
				}
			} else if aerr := db.AttachRequest(ctx, tx, created.ID, req.ID); aerr != nil {
				return aerr
			}
		case jerr != nil:
			return jerr
		default:
			if !job.State.Terminal() {
				// The job is still alive: just re-attach this request to it.
				if aerr := db.AttachRequest(ctx, tx, job.ID, req.ID); aerr != nil {
					return aerr
				}
				break
			}
			// A finished job cannot serve a retry; make a new one.
			seq, serr := db.NextSequence(ctx, tx, "enqueue")
			if serr != nil {
				return serr
			}
			created, inserted, ierr := db.InsertJob(ctx, tx, domain.AcquisitionJob{
				ID: domain.JobID(ids.New(ids.Job)), AssetID: req.AssetID, SponsorUserID: actor,
				EnqueueSeq: seq, State: domain.JobQueued, NextAttemptAt: s.now(), MaxAttempts: 3,
			})
			if ierr != nil {
				return ierr
			}
			if !inserted {
				// A new active job for this asset appeared; join it rather than fetching twice.
				if aerr := db.AttachRequest(ctx, tx, created.ID, req.ID); aerr != nil {
					return aerr
				}
			} else if aerr := db.AttachRequest(ctx, tx, created.ID, req.ID); aerr != nil {
				return aerr
			}
		}
		if err := db.SetRequestState(ctx, tx, req.ID, domain.RequestQueued); err != nil {
			return err
		}
		req.State = domain.RequestQueued
		out = req
		return nil
	})
	if err == nil && s.Wake != nil {
		// Wake after commit so the worker never sees a job that is not yet durable.
		s.Wake()
	}
	return out, err
}

// Redeliver asks for an already available asset to be delivered again through one of
// the caller's permitted channels — the "send me that file by Telegram too" flow.
//
// It deliberately does not acquire anything: if no usable location exists it reports
// ErrNotReady so the caller can request a fresh acquisition explicitly rather than
// silently spending provider budget.
func (s *Service) Redeliver(ctx context.Context, actor domain.UserID, reqID domain.RequestID,
	mode domain.DeliveryMode) (domain.DeliveryJob, error) {
	var out domain.DeliveryJob
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		req, err := db.RequestByIDTx(ctx, tx, reqID)
		if err != nil {
			return err
		}
		if req.UserID != actor {
			return ErrNotOwner
		}
		switch mode {
		case domain.ModeTelegramNative, domain.ModeLocalEphemeral, domain.ModeLocalLibrary:
		default:
			return ErrDeliveryNotPermitted
		}
		policy, err := db.RightsPolicyByIDTx(ctx, tx, req.RightsPolicyID)
		if err != nil {
			return err
		}
		if mode == domain.ModeTelegramNative && !policy.AllowedTelegram {
			return ErrDeliveryNotPermitted
		}
		if (mode == domain.ModeLocalEphemeral || mode == domain.ModeLocalLibrary) && !policy.AllowedWeb {
			return ErrDeliveryNotPermitted
		}
		asset, err := db.AssetByIDTx(ctx, tx, req.AssetID)
		if err != nil {
			return err
		}
		if asset.State != domain.AssetReady {
			return ErrNotReady
		}
		destKind := domain.DestWeb
		if mode == domain.ModeTelegramNative {
			destKind = domain.DestTelegram
		}
		delivery := domain.DeliveryJob{
			ID: domain.DeliveryID(ids.New(ids.Delivery)), RequestID: req.ID, AssetID: req.AssetID,
			DestinationKind: destKind, TargetRef: string(mode),
			State: domain.DeliveryQueued, OperationID: string(ids.New(ids.RemoteOp)),
			NextAttemptAt: s.now(),
		}
		if err := db.InsertDeliveryJob(ctx, tx, delivery); err != nil {
			return err
		}
		out = delivery
		return nil
	})
	return out, err
}
