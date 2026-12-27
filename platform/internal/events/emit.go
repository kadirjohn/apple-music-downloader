package events

import (
	"context"
	"database/sql"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// Emitter writes state-change events inside the caller's transaction and fans them
// out to live subscribers afterwards.
//
// Writing in the same transaction as the state change is what makes replay safe: a
// subscriber that reconnects with its cursor can never observe a transition that was
// committed without its event (or the reverse).
type Emitter struct {
	Store *Store
	Hub   *Hub
}

// Pending collects events written during a transaction so they can be published once
// it commits. Events from a rolled-back transaction are simply dropped.
type Pending []domain.Event

// Record appends an event inside tx and returns it, with its ledger id, for later
// publication. Publish what this returns and not the event passed in: a live stream skips
// everything at or below its cursor, so an event without an id never reaches anyone.
func (e *Emitter) Record(ctx context.Context, tx *sql.Tx, ev domain.Event) (domain.Event, error) {
	if e == nil || e.Store == nil {
		return ev, nil
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = e.Store.Now()
	}
	id, err := e.Store.AppendTx(ctx, tx, ev)
	if err != nil {
		return ev, err
	}
	ev.ID = id
	return ev, nil
}

// PublishAll fans committed events out to subscribers.
func (e *Emitter) PublishAll(events Pending) {
	if e == nil || e.Hub == nil {
		return
	}
	for _, ev := range events {
		e.Hub.Publish(ev)
	}
}

// RequestEvent builds a user-scoped request event.
func RequestEvent(kind string, req domain.Request, payload string) domain.Event {
	audience := "user:" + string(req.UserID)
	if payload == "" {
		payload = "{}"
	}
	return domain.Event{
		EventType: kind, EntityKind: "request", EntityID: string(req.ID),
		ActorUserID: req.UserID, AudienceScope: audience, PayloadJSON: payload,
	}
}

// AdminEvent builds an event visible to admins only.
func AdminEvent(kind, entityKind, entityID, payload string) domain.Event {
	if payload == "" {
		payload = "{}"
	}
	return domain.Event{
		EventType: kind, EntityKind: entityKind, EntityID: entityID,
		AudienceScope: "admin", PayloadJSON: payload,
	}
}
