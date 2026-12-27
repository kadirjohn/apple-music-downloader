// Package maintenance owns the operator-controlled service mode.
package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// State is the current maintenance mode and why it is active.
// State is the current maintenance mode. JSON tags are part of the API contract: the
// admin dashboard and the public status page both read these field names.
type State struct {
	Mode          domain.MaintenanceMode `json:"mode"`
	ReasonPublic  string                 `json:"reason_public"`
	ReasonPrivate string                 `json:"reason_private"`
	SetBy         string                 `json:"set_by"`
	Since         time.Time              `json:"since"`
	Until         *time.Time             `json:"until,omitempty"`
	Version       int64                  `json:"version"`
}

// BlocksIngest reports whether new acquisition work must wait.
func (s State) BlocksIngest() bool {
	return s.Mode == domain.ModeIngestPaused || s.Mode == domain.ModeFullMaintenance
}

// BlocksDelivery reports whether ready assets may still be delivered.
func (s State) BlocksDelivery() bool {
	return s.Mode == domain.ModeFullMaintenance
}

// BlocksNewRequests reports whether admission itself must refuse requests.
func (s State) BlocksNewRequests() bool {
	return s.Mode == domain.ModeFullMaintenance || s.Mode == domain.ModeReadOnly
}

// CacheDeliveryAllowed reports whether existing ready assets stay downloadable.
func (s State) CacheDeliveryAllowed() bool {
	return s.Mode != domain.ModeFullMaintenance
}

// Service reads and updates the mode.
type Service struct {
	DB  *db.DB
	Now func() time.Time
	// OnChange is invoked after a successful transition (SSE + worker wake).
	OnChange func(ctx context.Context, s State)
}

// Current returns the live mode, auto-expiring a scheduled window.
func (s *Service) Current(ctx context.Context) (State, error) {
	var st State
	var since int64
	var until sql.NullInt64
	err := s.DB.SQL.QueryRowContext(ctx, `
		SELECT mode, reason_public, reason_private, set_by, since, until_optional, version
		FROM maintenance_state WHERE singleton_id = 1`).
		Scan(&st.Mode, &st.ReasonPublic, &st.ReasonPrivate, &st.SetBy, &since, &until, &st.Version)
	if err != nil {
		return st, err
	}
	st.Since = db.MS(since)
	st.Until = db.MSFromNull(until)
	// A scheduled window that has elapsed returns the platform to normal operation.
	if st.Until != nil && !s.Now().Before(*st.Until) && st.Mode != domain.ModeNormal {
		_ = s.DB.Tx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `
				UPDATE maintenance_state SET mode = 'normal', reason_public = '', reason_private = '',
				  until_optional = NULL, version = version + 1, since = ? WHERE singleton_id = 1`, db.NowMS())
			return err
		})
		st.Mode = domain.ModeNormal
		st.Until = nil
	}
	return st, nil
}

// Set transitions the mode with CAS on the expected version.
func (s *Service) Set(ctx context.Context, mode domain.MaintenanceMode, publicReason, privateReason,
	setBy string, until *time.Time, expectedVersion int64) (State, error) {
	switch mode {
	case domain.ModeNormal, domain.ModeIngestPaused, domain.ModeReadOnly, domain.ModeFullMaintenance:
	default:
		return State{}, errors.New("maintenance: unknown mode")
	}
	var out State
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		var current int64
		if err := tx.QueryRowContext(ctx, `SELECT version FROM maintenance_state WHERE singleton_id = 1`).Scan(&current); err != nil {
			return err
		}
		if expectedVersion > 0 && expectedVersion != current {
			return db.ErrStaleVersion
		}
		now := s.Now()
		_, err := tx.ExecContext(ctx, `
			UPDATE maintenance_state SET mode = ?, reason_public = ?, reason_private = ?,
			  set_by = ?, since = ?, until_optional = ?, version = version + 1 WHERE singleton_id = 1`,
			string(mode), publicReason, privateReason, setBy, db.ToMS(now), db.NullMS(until))
		if err != nil {
			return err
		}
		out = State{Mode: mode, ReasonPublic: publicReason, ReasonPrivate: privateReason,
			SetBy: setBy, Since: now, Until: until, Version: current + 1}
		return nil
	})
	if err != nil {
		return State{}, err
	}
	if s.OnChange != nil {
		s.OnChange(ctx, out)
	}
	return out, nil
}
