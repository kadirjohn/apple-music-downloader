// Package events owns the durable event ledger and its SSE fan-out.
//
// Events are written inside the same transaction as the state change they describe,
// so a subscriber that reconnects with a cursor can never miss a transition.
package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// Store persists and reads events.
type Store struct {
	DB  *db.DB
	Now func() time.Time
}

// NewStore builds a store.
func NewStore(d *db.DB) *Store {
	return &Store{DB: d, Now: func() time.Time { return time.Now().UTC() }}
}

// Append writes an event inside the caller's transaction and returns its ledger id.
func (s *Store) Append(ctx context.Context, tx *sql.Tx, ev domain.Event) (int64, error) {
	return s.AppendTx(ctx, tx, ev)
}

// AppendTx is Append for any DBTX (db owns the interface).
func (s *Store) AppendTx(ctx context.Context, tx db.DBTX, ev domain.Event) (int64, error) {
	if ev.PayloadJSON == "" {
		ev.PayloadJSON = "{}"
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = s.Now()
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO events (event_type, entity_kind, entity_id, actor_user_id, audience_scope, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ev.EventType, ev.EntityKind, ev.EntityID, string(ev.ActorUserID), ev.AudienceScope,
		ev.PayloadJSON, db.ToMS(ev.CreatedAt))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Since returns events with id > cursor that the audience may see. An empty audience
// means "admin" (all events).
func (s *Store) Since(ctx context.Context, audience string, cursor int64, limit int) ([]domain.Event, error) {
	q := `SELECT id, event_type, entity_kind, entity_id, actor_user_id, audience_scope, payload_json, created_at
	      FROM events WHERE id > ?`
	args := []any{cursor}
	if audience != "" {
		q += " AND (audience_scope = ? OR audience_scope = 'public')"
		args = append(args, audience)
	}
	q += " ORDER BY id LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.SQL.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Event
	for rows.Next() {
		var ev domain.Event
		var created int64
		if err := rows.Scan(&ev.ID, &ev.EventType, &ev.EntityKind, &ev.EntityID, &ev.ActorUserID,
			&ev.AudienceScope, &ev.PayloadJSON, &created); err != nil {
			return nil, err
		}
		ev.CreatedAt = db.MS(created)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// Latest returns the current maximum event id (the SSE "base" cursor).
func (s *Store) Latest(ctx context.Context) (int64, error) {
	var id int64
	if err := s.DB.SQL.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0) FROM events`).Scan(&id); err != nil {
		return 0, err
	}
	return id, nil
}

// Prune deletes events older than the retention window.
func (s *Store) Prune(ctx context.Context, retention time.Duration) (int64, error) {
	cutoff := s.Now().Add(-retention)
	res, err := s.DB.SQL.ExecContext(ctx, `DELETE FROM events WHERE created_at < ?`, db.ToMS(cutoff))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Hub fans new events out to live SSE subscribers. Writing to a full subscriber
// channel drops the event rather than blocking a worker; the subscriber then
// reconnects with its cursor and replays from the durable ledger.
type Hub struct {
	mu   sync.RWMutex
	subs map[int64]*subscriber
	next int64
}

type subscriber struct {
	audience string
	ch       chan domain.Event
}

// NewHub builds an empty hub.
func NewHub() *Hub {
	return &Hub{subs: map[int64]*subscriber{}}
}

// Subscribe registers a bounded subscriber queue.
func (h *Hub) Subscribe(audience string) (id int64, ch <-chan domain.Event, cancel func()) {
	ch2 := make(chan domain.Event, 64)
	h.mu.Lock()
	h.next++
	id = h.next
	h.subs[id] = &subscriber{audience: audience, ch: ch2}
	h.mu.Unlock()
	return id, ch2, func() {
		h.mu.Lock()
		if sub, ok := h.subs[id]; ok {
			delete(h.subs, id)
			close(sub.ch)
		}
		h.mu.Unlock()
	}
}

// Publish delivers an event to matching subscribers without blocking.
func (h *Hub) Publish(ev domain.Event) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, sub := range h.subs {
		if sub.audience != "" && sub.audience != ev.AudienceScope && ev.AudienceScope != "public" {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			// Slow subscriber: drop. Cursor replay recovers the event.
		}
	}
}

// SubscriberCount is a test/diagnostic hook.
func (h *Hub) SubscriberCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs)
}

// MarshalPayload is a helper that always produces valid JSON for SSE.
func MarshalPayload(ev domain.Event) string {
	if json.Valid([]byte(ev.PayloadJSON)) {
		return ev.PayloadJSON
	}
	return "{}"
}
