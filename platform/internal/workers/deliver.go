package workers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

// NativeSender performs the actual Telegram send for one delivery.
type NativeSender interface {
	// DeliverRequest resolves the bot client and target for a delivery and sends the
	// captioned media (cache hit preferred).
	Deliver(ctx context.Context, req domain.Request, asset domain.Asset, deliveryID domain.DeliveryID) (telegram.Receipt, error)
}

// DeliveryWorker drains the delivery outbox: it claims due delivery jobs, sends them
// natively, and falls back to web delivery when the user consented and the native
// path is unavailable.
//
// It is deliberately separate from the acquisition worker: a delivery failure must
// never re-run an acquisition that already succeeded.
type DeliveryWorker struct {
	DB *db.DB
	// Events records state changes so SSE subscribers see delivery outcomes.
	Events      *events.Emitter
	Logger      *slog.Logger
	Sender      NativeSender
	Fallback    *delivery.FallbackService
	Now         func() time.Time
	Lease       time.Duration
	MaxAttempts int
	// Wake is signalled when a new delivery is enqueued.
	Wake <-chan struct{}
}

// Run loops until ctx is cancelled.
func (w *DeliveryWorker) Run(ctx context.Context) {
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
			done, err := w.Step(ctx)
			if err != nil {
				w.log().Error("delivery step", "error", err)
				break
			}
			if !done {
				break
			}
		}
	}
}

// Step processes at most one due delivery, reporting whether it did work.
func (w *DeliveryWorker) Step(ctx context.Context) (bool, error) {
	now := w.now()
	due, err := w.DB.DueDeliveries(ctx, now, 1)
	if err != nil || len(due) == 0 {
		return false, err
	}
	d := due[0]
	token := ids.RandomToken(24)
	ok, gen, err := w.DB.ClaimDelivery(ctx, d.ID, token, now.Add(w.lease()), now)
	if err != nil || !ok {
		return false, err
	}
	w.process(ctx, d, token, gen)
	return true, nil
}

func (w *DeliveryWorker) process(ctx context.Context, d domain.DeliveryJob, token string, gen int64) {
	req, err := w.DB.RequestByID(ctx, d.RequestID)
	if err != nil {
		w.finish(ctx, d.ID, token, gen, domain.DeliveryFailed, "request_missing", 0, "")
		return
	}
	// A cancelled request needs no delivery.
	if req.State == domain.RequestCancelled || req.State == domain.RequestDenied {
		w.finish(ctx, d.ID, token, gen, domain.DeliveryCancelled, "request_cancelled", 0, "")
		return
	}
	asset, err := w.DB.AssetByID(ctx, d.AssetID)
	if err != nil {
		w.finish(ctx, d.ID, token, gen, domain.DeliveryFailed, "asset_missing", 0, "")
		return
	}
	// Re-check rights immediately before the external call.
	policy, err := w.DB.RightsPolicyByID(ctx, asset.RightsPolicyID)
	if err != nil || !catalogPolicyOK(policy, w.now()) {
		w.finish(ctx, d.ID, token, gen, domain.DeliveryFailed, "rights_revoked", 0, "")
		_ = w.DB.Tx(ctx, func(tx *sql.Tx) error {
			return db.SetRequestState(ctx, tx, req.ID, domain.RequestDenied)
		})
		return
	}

	if d.DestinationKind == domain.DestWeb {
		// Web deliveries have no outbox side effect: the grant endpoint serves bytes.
		// Mark the delivery succeeded and ensure the request is ready.
		w.finish(ctx, d.ID, token, gen, domain.DeliverySucceeded, "", 0, "")
		_ = w.DB.Tx(ctx, func(tx *sql.Tx) error {
			return db.SetRequestState(ctx, tx, req.ID, domain.RequestReady)
		})
		return
	}

	if w.Sender == nil {
		// No master key means no encrypted bot tokens, so native delivery is not
		// configured. Report it as a stable failure instead of panicking the worker.
		w.finish(ctx, d.ID, token, gen, domain.DeliveryFailed, "telegram_not_configured", 0, "")
		_ = w.DB.Tx(ctx, func(tx *sql.Tx) error {
			return db.SetRequestState(ctx, tx, req.ID, domain.RequestNeedsReview)
		})
		return
	}
	receipt, err := w.Sender.Deliver(ctx, req, asset, d.ID)
	if err != nil {
		w.handleDeliveryError(ctx, d, req, token, gen, err)
		return
	}
	w.finish(ctx, d.ID, token, gen, domain.DeliverySucceeded, "", 0, receipt.FileID)
	_ = w.DB.Tx(ctx, func(tx *sql.Tx) error {
		if err := db.SetRequestState(ctx, tx, req.ID, domain.RequestFulfilled); err != nil {
			return err
		}
		ev, err := w.Events.Record(ctx, tx, events.RequestEvent("request_updated", req,
			`{"request_id":"`+string(req.ID)+`","state":"fulfilled"}`))
		if err == nil {
			w.Events.PublishAll(events.Pending{ev})
		}
		return err
	})
}

// handleDeliveryError classifies a native failure. Transient errors schedule a
// delivery-only retry; permanent ones either fall back to web (with consent) or end
// the delivery so the user sees an actionable state.
func (w *DeliveryWorker) handleDeliveryError(ctx context.Context, d domain.DeliveryJob,
	req domain.Request, token string, gen int64, err error) {
	var te *telegram.Error
	if errors.As(err, &te) {
		switch {
		case te.Code == 429 || te.Code >= 500:
			delay := te.RetryAfter
			if delay <= 0 {
				delay = 30 * time.Second
			}
			w.finish(ctx, d.ID, token, gen, domain.DeliveryRetryWait, "telegram_transient", delay, "")
			return
		case te.Code == 403:
			// Target/permission problem: fall back when the user consented.
			w.tryFallback(ctx, d, req, token, gen, delivery.FallbackTargetForbidden)
			return
		case te.Code == 400:
			w.tryFallback(ctx, d, req, token, gen, delivery.FallbackFileUnavailable)
			return
		}
	}
	// Unknown transport error: retry with backoff, then fail.
	if d.AttemptCount < w.maxAttempts() {
		w.finish(ctx, d.ID, token, gen, domain.DeliveryRetryWait, "delivery_transient", 30*time.Second, "")
		return
	}
	w.tryFallback(ctx, d, req, token, gen, delivery.FallbackRateLimited)
}

func (w *DeliveryWorker) tryFallback(ctx context.Context, d domain.DeliveryJob, req domain.Request,
	token string, gen int64, reason delivery.FallbackReason) {
	if w.Fallback == nil {
		w.finish(ctx, d.ID, token, gen, domain.DeliveryFailed, string(reason), 0, "")
		return
	}
	out, err := w.Fallback.Apply(ctx, delivery.Fallback{
		Request: req, Reason: reason, ConsentAllowed: req.FallbackAllowed,
	})
	if err != nil {
		w.log().Error("fallback failed", "delivery", d.ID, "request", req.ID, "error", err)
		w.finish(ctx, d.ID, token, gen, domain.DeliveryFailed, "fallback_error", 0, "")
		return
	}
	switch {
	case out.Ready:
		w.finish(ctx, d.ID, token, gen, domain.DeliverySucceeded, "", 0, "")
	case out.NeedsAcquisition:
		// The acquisition worker will re-prepare the bytes; this delivery stays queued
		// until a location exists, so retry after a short delay.
		w.finish(ctx, d.ID, token, gen, domain.DeliveryRetryWait, "fallback_acquisition", 20*time.Second, "")
	default:
		w.finish(ctx, d.ID, token, gen, domain.DeliveryFailed, out.Reason, 0, "")
		_ = w.DB.Tx(ctx, func(tx *sql.Tx) error {
			return db.SetRequestState(ctx, tx, req.ID, domain.RequestNeedsReview)
		})
	}
}

func (w *DeliveryWorker) finish(ctx context.Context, id domain.DeliveryID, token string, gen int64,
	state domain.DeliveryState, code string, delay time.Duration, receipt string) {
	next := w.now().Add(delay)
	if delay <= 0 {
		next = w.now()
	}
	var from []domain.DeliveryState
	switch state {
	case domain.DeliverySucceeded, domain.DeliveryFailed, domain.DeliveryCancelled:
	default:
		from = []domain.DeliveryState{domain.DeliverySending}
	}
	err := w.DB.Tx(ctx, func(tx *sql.Tx) error {
		ok, err := w.DB.TransitionDelivery(ctx, tx, id, token, gen,
			append(from, domain.DeliverySending), state, next, receipt, code)
		if err != nil {
			return err
		}
		if !ok {
			return queue.ErrLeaseLost
		}
		return nil
	})
	if err != nil && !errors.Is(err, queue.ErrLeaseLost) {
		w.log().Error("delivery finish", "delivery", id, "error", err)
	}
}

func (w *DeliveryWorker) lease() time.Duration {
	if w.Lease > 0 {
		return w.Lease
	}
	return 90 * time.Second
}

func (w *DeliveryWorker) maxAttempts() int {
	if w.MaxAttempts > 0 {
		return w.MaxAttempts
	}
	return 5
}

func (w *DeliveryWorker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now().UTC()
}

func (w *DeliveryWorker) log() *slog.Logger {
	if w.Logger != nil {
		return w.Logger
	}
	return slog.Default()
}

func catalogPolicyOK(p domain.RightsPolicy, now time.Time) bool {
	if p.Status != domain.RightsApproved {
		return false
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return false
	}
	return true
}
