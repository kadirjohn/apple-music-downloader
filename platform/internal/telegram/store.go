package telegram

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// ErrNotFound is returned when a bot or target does not exist.
var ErrNotFound = errors.New("telegram: not found")

// Store owns bot, target and route persistence.
type Store struct{ DB *db.DB }

// NewStore builds a store over the platform database.
func NewStore(d *db.DB) *Store { return &Store{DB: d} }

// Bot is a stored bot registration. The token is never part of this type.
type Bot struct {
	ID            domain.BotID `json:"bot_id"`
	TelegramBotID int64        `json:"telegram_bot_user_id"`
	Username      string       `json:"username"`
	DisplayName   string       `json:"display_name"`
	APIMode       string       `json:"api_mode"`
	UpdateMode    string       `json:"update_mode"`
	Status        string       `json:"status"`
	Enabled       bool         `json:"enabled"`
	LastValidated *time.Time   `json:"last_validated_at,omitempty"`
}

// TargetRow is a stored chat a bot may post to. (The runtime delivery descriptor is
// telegram.Target.)
type TargetRow struct {
	ID           domain.TargetID `json:"target_id"`
	BotID        domain.BotID    `json:"bot_id"`
	ChatID       string          `json:"chat_id"`
	ChatType     string          `json:"chat_type"`
	ThreadID     int64           `json:"thread_id,omitempty"`
	DisplayName  string          `json:"display_name"`
	Purpose      string          `json:"purpose"`
	Enabled      bool            `json:"enabled"`
	RightsScope  string          `json:"rights_scope"`
	LastVerified *time.Time      `json:"last_verified_at,omitempty"`
	LastError    string          `json:"last_error_code,omitempty"`
}

// CreateBot stores a bot with an already-encrypted token. The returned Bot carries no
// secret, and the plaintext token is never persisted.
func (s *Store) CreateBot(ctx context.Context, b Bot, tokenCiphertext string, keyVersion int) (Bot, error) {
	if b.APIMode == "" {
		b.APIMode = "cloud"
	}
	if b.UpdateMode == "" {
		b.UpdateMode = "polling"
	}
	if b.Status == "" {
		b.Status = "active"
	}
	_, err := s.DB.SQL.ExecContext(ctx, `
		INSERT INTO telegram_bots (id, telegram_bot_user_id, username, display_name, token_ciphertext,
		  key_version, api_mode, update_mode, status, enabled, last_validated_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.TelegramBotID, b.Username, b.DisplayName, tokenCiphertext, keyVersion,
		b.APIMode, b.UpdateMode, b.Status, boolInt(b.Enabled), db.NullMS(b.LastValidated), db.NowMS())
	if err != nil {
		if db.IsUniqueViolation(err) {
			return Bot{}, errors.New("telegram: this bot is already registered")
		}
		return Bot{}, err
	}
	return b, nil
}

// ListBots returns every registered bot without any secret material.
func (s *Store) ListBots(ctx context.Context) ([]Bot, error) {
	rows, err := s.DB.SQL.QueryContext(ctx, `
		SELECT id, telegram_bot_user_id, username, display_name, api_mode, update_mode,
		       status, enabled, last_validated_at
		FROM telegram_bots ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bot{}
	for rows.Next() {
		var b Bot
		var enabled int
		var validated sql.NullInt64
		if err := rows.Scan(&b.ID, &b.TelegramBotID, &b.Username, &b.DisplayName, &b.APIMode,
			&b.UpdateMode, &b.Status, &enabled, &validated); err != nil {
			return nil, err
		}
		b.Enabled = enabled == 1
		b.LastValidated = db.MSFromNull(validated)
		out = append(out, b)
	}
	return out, rows.Err()
}

// BotByID fetches one bot.
func (s *Store) BotByID(ctx context.Context, id domain.BotID) (Bot, error) {
	var b Bot
	var enabled int
	var validated sql.NullInt64
	err := s.DB.SQL.QueryRowContext(ctx, `
		SELECT id, telegram_bot_user_id, username, display_name, api_mode, update_mode,
		       status, enabled, last_validated_at
		FROM telegram_bots WHERE id = ?`, id).
		Scan(&b.ID, &b.TelegramBotID, &b.Username, &b.DisplayName, &b.APIMode,
			&b.UpdateMode, &b.Status, &enabled, &validated)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	if err != nil {
		return b, err
	}
	b.Enabled = enabled == 1
	b.LastValidated = db.MSFromNull(validated)
	return b, nil
}

// UpdateBot applies an enable/status/mode change.
func (s *Store) UpdateBot(ctx context.Context, id domain.BotID, enabled *bool, status, updateMode *string) error {
	if enabled != nil {
		if _, err := s.DB.SQL.ExecContext(ctx, `UPDATE telegram_bots SET enabled = ? WHERE id = ?`,
			boolInt(*enabled), id); err != nil {
			return err
		}
	}
	if status != nil {
		if _, err := s.DB.SQL.ExecContext(ctx, `UPDATE telegram_bots SET status = ? WHERE id = ?`,
			*status, id); err != nil {
			return err
		}
	}
	if updateMode != nil {
		if _, err := s.DB.SQL.ExecContext(ctx, `UPDATE telegram_bots SET update_mode = ? WHERE id = ?`,
			*updateMode, id); err != nil {
			return err
		}
	}
	return nil
}

// RotateToken replaces a bot's ciphertext after the caller verified the new token
// belongs to the same bot.
func (s *Store) RotateToken(ctx context.Context, id domain.BotID, ciphertext string, keyVersion int) error {
	res, err := s.DB.SQL.ExecContext(ctx, `
		UPDATE telegram_bots SET token_ciphertext = ?, key_version = ? WHERE id = ?`,
		ciphertext, keyVersion, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkValidated records a successful getMe/getChat verification.
func (s *Store) MarkValidated(ctx context.Context, id domain.BotID, at time.Time) error {
	_, err := s.DB.SQL.ExecContext(ctx, `UPDATE telegram_bots SET last_validated_at = ? WHERE id = ?`,
		db.ToMS(at), id)
	return err
}

// CreateTarget stores a chat target for a bot.
func (s *Store) CreateTarget(ctx context.Context, t TargetRow) (TargetRow, error) {
	if t.Purpose == "" {
		t.Purpose = "native_media"
	}
	if t.ChatType == "" {
		t.ChatType = "channel"
	}
	_, err := s.DB.SQL.ExecContext(ctx, `
		INSERT INTO telegram_targets (id, bot_id, chat_id, chat_type, thread_id, display_name,
		  purpose, enabled, rights_scope, last_verified_at, last_error_code, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.BotID, t.ChatID, t.ChatType, nullThread(t.ThreadID), t.DisplayName,
		t.Purpose, boolInt(t.Enabled), t.RightsScope, db.NullMS(t.LastVerified), t.LastError, db.NowMS())
	if err != nil {
		if db.IsUniqueViolation(err) {
			return TargetRow{}, errors.New("telegram: this target already exists for the bot")
		}
		return TargetRow{}, err
	}
	return t, nil
}

// ListTargets returns targets, optionally filtered by bot.
func (s *Store) ListTargets(ctx context.Context, botID domain.BotID) ([]TargetRow, error) {
	q := `SELECT id, bot_id, chat_id, chat_type, COALESCE(thread_id,0), display_name, purpose,
	             enabled, rights_scope, last_verified_at, last_error_code
	      FROM telegram_targets`
	args := []any{}
	if botID != "" {
		q += " WHERE bot_id = ?"
		args = append(args, botID)
	}
	q += " ORDER BY created_at"
	rows, err := s.DB.SQL.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TargetRow{}
	for rows.Next() {
		var t TargetRow
		var enabled int
		var verified sql.NullInt64
		if err := rows.Scan(&t.ID, &t.BotID, &t.ChatID, &t.ChatType, &t.ThreadID, &t.DisplayName,
			&t.Purpose, &enabled, &t.RightsScope, &verified, &t.LastError); err != nil {
			return nil, err
		}
		t.Enabled = enabled == 1
		t.LastVerified = db.MSFromNull(verified)
		out = append(out, t)
	}
	return out, rows.Err()
}

// TargetByID fetches one target.
func (s *Store) TargetByID(ctx context.Context, id domain.TargetID) (TargetRow, error) {
	var t TargetRow
	var enabled int
	var verified sql.NullInt64
	err := s.DB.SQL.QueryRowContext(ctx, `
		SELECT id, bot_id, chat_id, chat_type, COALESCE(thread_id,0), display_name, purpose,
		       enabled, rights_scope, last_verified_at, last_error_code
		FROM telegram_targets WHERE id = ?`, id).
		Scan(&t.ID, &t.BotID, &t.ChatID, &t.ChatType, &t.ThreadID, &t.DisplayName,
			&t.Purpose, &enabled, &t.RightsScope, &verified, &t.LastError)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	t.Enabled = enabled == 1
	t.LastVerified = db.MSFromNull(verified)
	return t, nil
}

// VerifyTarget records the result of a permission check.
func (s *Store) VerifyTarget(ctx context.Context, id domain.TargetID, errCode string, at time.Time) error {
	_, err := s.DB.SQL.ExecContext(ctx, `
		UPDATE telegram_targets SET last_verified_at = ?, last_error_code = ? WHERE id = ?`,
		db.ToMS(at), errCode, id)
	return err
}

// UpsertRoute points a scope at a target so delivery can find it.
func (s *Store) UpsertRoute(ctx context.Context, routeID string, targetID domain.TargetID, scope string, priority int64, enabled bool) error {
	_, err := s.DB.SQL.ExecContext(ctx, `
		INSERT INTO telegram_routes (id, scope_key, destination_target_id, priority, enabled, version, created_at)
		VALUES (?, ?, ?, ?, ?, 1, ?)
		ON CONFLICT(id) DO UPDATE SET scope_key = excluded.scope_key,
		  destination_target_id = excluded.destination_target_id, priority = excluded.priority,
		  enabled = excluded.enabled, version = version + 1`,
		routeID, scope, targetID, priority, boolInt(enabled), db.NowMS())
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullThread(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// RouteRow is one native delivery route.
type RouteRow struct {
	RouteID  string          `json:"route_id"`
	TargetID domain.TargetID `json:"target_id"`
	Scope    string          `json:"scope"`
	Priority int64           `json:"priority"`
	Enabled  bool            `json:"enabled"`
	ChatID   string          `json:"chat_id,omitempty"`
	BotID    domain.BotID    `json:"bot_id,omitempty"`
}

// ListRoutes returns the routing table with the target's chat and bot inlined, which is
// what the admin UI needs to explain where a delivery will actually go.
func (s *Store) ListRoutes(ctx context.Context) ([]RouteRow, error) {
	rows, err := s.DB.SQL.QueryContext(ctx, `
		SELECT r.route_id, r.target_id, r.scope, r.priority, r.enabled,
		       COALESCE(t.chat_id, ''), COALESCE(t.bot_id, '')
		FROM telegram_routes r
		LEFT JOIN telegram_targets t ON t.id = r.target_id
		ORDER BY r.priority DESC, r.route_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RouteRow, 0, 8)
	for rows.Next() {
		var r RouteRow
		var enabled int
		if err := rows.Scan(&r.RouteID, &r.TargetID, &r.Scope, &r.Priority, &enabled,
			&r.ChatID, &r.BotID); err != nil {
			return nil, err
		}
		r.Enabled = enabled == 1
		out = append(out, r)
	}
	return out, rows.Err()
}
