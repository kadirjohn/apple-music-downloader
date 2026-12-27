package delivery

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
)

// FallbackReason explains why a Telegram-first request switched to web.
type FallbackReason string

const (
	FallbackTargetForbidden FallbackReason = "telegram_target_forbidden"
	FallbackRateLimited     FallbackReason = "telegram_rate_limited"
	FallbackFileUnavailable FallbackReason = "telegram_file_unavailable"
	FallbackNoLink          FallbackReason = "telegram_not_linked"
	FallbackUserChoice      FallbackReason = "user_selected"
)

// FallbackOutcome describes the result of a fallback attempt.
type FallbackOutcome struct {
	// Ready is true when a downloadable web location is now available.
	Ready bool
	// NeedsAcquisition is true when the bytes must be re-prepared from an authorized
	// source (e.g. the native-only copy was lost).
	NeedsAcquisition bool
	// AvailableUntil is the ephemeral TTL when Ready.
	AvailableUntil *time.Time
	// Unavailable explains a hard failure the user must see.
	Unavailable bool
	Reason      string
}

// FallbackService moves a Telegram-first request onto the web path without changing
// its request id. It honours the consent captured at admission: no fallback happens
// unless the request recorded `fallback_allowed`.
type FallbackService struct {
	DB  *db.DB
	Now func() time.Time
	// PrepareWeb asks the acquisition layer to produce an ephemeral location from an
	// authorized source. It must not touch Telegram. `needsAcquisition` true means a
	// new job was queued and the caller should retry later.
	PrepareWeb func(ctx context.Context, req domain.Request) (needsAcquisition bool, err error)
	// Events records fallback ledger entries.
	Events EventWriter
}

// EventWriter appends a user-visible event (implemented by internal/events).
type EventWriter interface {
	Append(ctx context.Context, tx *sql.Tx, ev domain.Event) (int64, error)
}

// Fallback is one decision to record and act on.
type Fallback struct {
	Request domain.Request
	Reason  FallbackReason
	// ConsentAllowed is the admission snapshot; false blocks fallback entirely.
	ConsentAllowed bool
}

// Apply performs the fallback for a request.
func (s *FallbackService) Apply(ctx context.Context, fb Fallback) (FallbackOutcome, error) {
	now := s.Now()
	if !fb.Request.FallbackAllowed || !fb.ConsentAllowed {
		return FallbackOutcome{Unavailable: true, Reason: "fallback_not_allowed"}, nil
	}
	// 1. Is there already a usable web-compatible location (library/remote/ephemeral)?
	//    A Telegram-only publish leaves none, so this is where a fresh web copy is
	//    required rather than a silent reuse.
	if loc, err := s.DB.HealthyLocalLocationAny(ctx, fb.Request.AssetID, domain.StorageEphemeral, now); err == nil {
		return s.ready(ctx, fb, loc.AvailableUntil, "fallback_location_reused")
	}
	if _, err := s.DB.HealthyLocalLocationAny(ctx, fb.Request.AssetID, domain.StorageLibrary, now); err == nil {
		return s.ready(ctx, fb, nil, "fallback_location_reused")
	}
	// 2. No web-compatible bytes yet: queue a web acquisition for the same asset.
	// The source is re-checked by the worker; nothing here touches Telegram.
	if s.PrepareWeb != nil {
		needs, err := s.PrepareWeb(ctx, fb.Request)
		if err != nil {
			return FallbackOutcome{}, err
		}
		if needs {
			s.record(ctx, fb, "fallback_acquisition_queued")
			return FallbackOutcome{NeedsAcquisition: true, Reason: "fallback_acquisition_queued"}, nil
		}
		if loc, err := s.DB.HealthyLocalLocationAny(ctx, fb.Request.AssetID, domain.StorageEphemeral, now); err == nil {
			return s.ready(ctx, fb, loc.AvailableUntil, "fallback_stage_reused")
		}
	}
	// 3. No source and no location: the asset is genuinely unavailable.
	s.record(ctx, fb, "fallback_unavailable")
	return FallbackOutcome{Unavailable: true, Reason: "no_authorized_source"}, nil
}

func (s *FallbackService) ready(ctx context.Context, fb Fallback, until *time.Time, eventType string) (FallbackOutcome, error) {
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		if err := db.SetRequestState(ctx, tx, fb.Request.ID, domain.RequestReady); err != nil {
			return err
		}
		s.appendEvent(ctx, tx, fb, eventType)
		s.appendEvent(ctx, tx, fb, "fallback_ready")
		return nil
	})
	if err != nil {
		return FallbackOutcome{}, err
	}
	return FallbackOutcome{Ready: true, AvailableUntil: until, Reason: eventType}, nil
}

func (s *FallbackService) record(ctx context.Context, fb Fallback, eventType string) {
	_ = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		s.appendEvent(ctx, tx, fb, eventType)
		return nil
	})
}

func (s *FallbackService) appendEvent(ctx context.Context, tx *sql.Tx, fb Fallback, eventType string) {
	if s.Events == nil {
		return
	}
	payload := `{"request_id":"` + string(fb.Request.ID) + `","reason":"` + string(fb.Reason) + `"}`
	_, _ = s.Events.Append(ctx, tx, domain.Event{
		EventType: eventType, EntityKind: "request", EntityID: string(fb.Request.ID),
		AudienceScope: "user:" + string(fb.Request.UserID), PayloadJSON: payload,
		CreatedAt: s.Now(),
	})
}

// NewDeliveryJobForFallback creates the web delivery record for a fallback, keeping
// the same request id and a fresh unique operation id.
func (s *FallbackService) NewDeliveryJobForFallback(ctx context.Context, req domain.Request) error {
	return s.DB.Tx(ctx, func(tx *sql.Tx) error {
		return db.InsertDeliveryJob(ctx, tx, domain.DeliveryJob{
			ID: domain.DeliveryID(ids.New(ids.Delivery)), RequestID: req.ID, AssetID: req.AssetID,
			DestinationKind: domain.DestWeb, State: domain.DeliveryQueued,
			OperationID: string(ids.New(ids.RemoteOp)), NextAttemptAt: s.Now(),
		})
	})
}

// ErrNoFallbackConsent is returned when a request never consented to fallback.
var ErrNoFallbackConsent = errors.New("delivery: fallback consent not recorded")
