package telegram

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
)

// LinkTokenTTL bounds how long a one-use deep link stays valid. The spec asks for
// 5–10 minutes; the shorter end is used because the token is displayed in a browser
// page and copied by hand.
const LinkTokenTTL = 8 * time.Minute

// ErrLinkTokenInvalid covers expiry, replay and unknown tokens with one answer, so a
// caller cannot distinguish "expired" from "never existed".
var ErrLinkTokenInvalid = errors.New("telegram: link token invalid")

// ErrAlreadyLinked reports that this bot already has an active link for the user.
var ErrAlreadyLinked = errors.New("telegram: already linked")

// ErrNotLinked reports that there is nothing to unlink.
var ErrNotLinked = errors.New("telegram: not linked")

// LinkToken is a freshly minted one-use token. The plaintext is returned exactly once;
// only its hash is stored.
type LinkToken struct {
	Token     string       `json:"token"`
	BotID     domain.BotID `json:"bot_id"`
	DeepLink  string       `json:"deep_link,omitempty"`
	ExpiresAt time.Time    `json:"expires_at"`
}

// Link is an active association between a platform user and a Telegram identity.
type Link struct {
	ID          string       `json:"id"`
	UserID      string       `json:"user_id"`
	BotID       domain.BotID `json:"bot_id"`
	ConsentedAt time.Time    `json:"consented_at"`
	RevokedAt   *time.Time   `json:"revoked_at,omitempty"`
}

// hashToken is the storage form of a link token: SHA-256, so a database dump does not
// yield usable links.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newSecret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("telegram: entropy source failed: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// CreateLinkToken mints a one-use token for the user and bot. botUsername, when known,
// is used to build the deep link the UI shows.
func (s *Store) CreateLinkToken(ctx context.Context, userID domain.UserID, botID domain.BotID,
	botUsername string, now time.Time) (LinkToken, error) {
	// Confirm the bot exists before minting: a token for a deleted bot is unusable and
	// would show the user a dead link.
	if _, err := s.BotByID(ctx, botID); err != nil {
		return LinkToken{}, err
	}
	token := newSecret()
	expires := now.Add(LinkTokenTTL)
	if _, err := s.DB.SQL.ExecContext(ctx, `
		INSERT INTO telegram_link_tokens (id, token_hash, user_id, bot_id, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		string(ids.New(ids.Session)), hashToken(token), userID, botID,
		expires.UnixMilli(), now.UnixMilli()); err != nil {
		return LinkToken{}, err
	}
	out := LinkToken{Token: token, BotID: botID, ExpiresAt: expires}
	if botUsername != "" {
		out.DeepLink = "https://t.me/" + botUsername + "?start=link_" + token
	}
	return out, nil
}

// ConsumeLinkToken validates and burns a token, returning the user it belongs to.
// Everything is one transaction so two concurrent redemptions cannot both succeed.
func (s *Store) ConsumeLinkToken(ctx context.Context, botID domain.BotID, token string, now time.Time) (domain.UserID, error) {
	var userID domain.UserID
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		var id string
		var expiresAt int64
		var consumed sql.NullInt64
		var tokenBot string
		err := tx.QueryRowContext(ctx, `
			SELECT id, user_id, bot_id, expires_at, consumed_at
			FROM telegram_link_tokens WHERE token_hash = ?`, hashToken(token)).
			Scan(&id, &userID, &tokenBot, &expiresAt, &consumed)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLinkTokenInvalid
		}
		if err != nil {
			return err
		}
		if consumed.Valid || tokenBot != string(botID) || now.UnixMilli() >= expiresAt {
			return ErrLinkTokenInvalid
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE telegram_link_tokens SET consumed_at = ? WHERE id = ? AND consumed_at IS NULL`,
			now.UnixMilli(), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			// Lost the race to another redemption.
			return ErrLinkTokenInvalid
		}
		return nil
	})
	return userID, err
}

// LinkIdentity records the association. telegramUserID is hashed with the vault key so
// the raw Telegram id is not stored; the private chat id is sealed.
func (s *Store) LinkIdentity(ctx context.Context, userID domain.UserID, botID domain.BotID,
	telegramUserID int64, privateChatID string, hasher func(string) string,
	sealer func(string) (string, int, error), now time.Time) (Link, error) {
	if hasher == nil || sealer == nil {
		return Link{}, errors.New("telegram: link requires vault")
	}
	hash := hasher(telegramUserIDString(telegramUserID))
	ciphertext, version, err := sealer(privateChatID)
	if err != nil {
		return Link{}, err
	}
	link := Link{ID: string(ids.New(ids.Session)), UserID: string(userID), BotID: botID, ConsentedAt: now}
	err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		// A revoked link may be re-created; an active one is a conflict.
		var existing int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM telegram_links
			WHERE revoked_at IS NULL AND bot_id = ? AND telegram_user_id_hash = ?`,
			botID, hash).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			// Same identity re-linking is idempotent; a *different* platform user claiming
			// an identity already linked elsewhere is a conflict.
			var linkedUser string
			if err := tx.QueryRowContext(ctx, `
				SELECT user_id FROM telegram_links
				WHERE revoked_at IS NULL AND bot_id = ? AND telegram_user_id_hash = ?`,
				botID, hash).Scan(&linkedUser); err != nil {
				return err
			}
			if linkedUser != string(userID) {
				return ErrAlreadyLinked
			}
			link.UserID = linkedUser
			return nil
		}
		// One active link per (user, bot): revoke an older identity first.
		if _, err := tx.ExecContext(ctx, `
			UPDATE telegram_links SET revoked_at = ?
			WHERE revoked_at IS NULL AND user_id = ? AND bot_id = ?`,
			now.UnixMilli(), userID, botID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO telegram_links (id, user_id, bot_id, telegram_user_id_hash,
			 private_chat_ciphertext, key_version, consented_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			link.ID, userID, botID, hash, ciphertext, version, now.UnixMilli())
		return err
	})
	if err != nil {
		return Link{}, err
	}
	return link, nil
}

// LinkForIdentity resolves an active link for a Telegram identity on one bot.
func (s *Store) LinkForIdentity(ctx context.Context, botID domain.BotID, telegramUserID int64,
	hasher func(string) string) (Link, error) {
	if hasher == nil {
		return Link{}, errors.New("telegram: lookup requires vault")
	}
	var l Link
	var consented int64
	var revoked sql.NullInt64
	err := s.DB.SQL.QueryRowContext(ctx, `
		SELECT id, user_id, bot_id, consented_at, revoked_at FROM telegram_links
		WHERE revoked_at IS NULL AND bot_id = ? AND telegram_user_id_hash = ?`,
		botID, hasher(telegramUserIDString(telegramUserID))).
		Scan(&l.ID, &l.UserID, &l.BotID, &consented, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return l, db.ErrNotFound
	}
	if err != nil {
		return l, err
	}
	l.ConsentedAt = time.UnixMilli(consented).UTC()
	if revoked.Valid {
		t := time.UnixMilli(revoked.Int64).UTC()
		l.RevokedAt = &t
	}
	return l, nil
}

// LinksForUser lists the user's active links.
func (s *Store) LinksForUser(ctx context.Context, userID domain.UserID) ([]Link, error) {
	rows, err := s.DB.SQL.QueryContext(ctx, `
		SELECT id, user_id, bot_id, consented_at FROM telegram_links
		WHERE revoked_at IS NULL AND user_id = ? ORDER BY consented_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Link, 0, 4)
	for rows.Next() {
		var l Link
		var consented int64
		if err := rows.Scan(&l.ID, &l.UserID, &l.BotID, &consented); err != nil {
			return nil, err
		}
		l.ConsentedAt = time.UnixMilli(consented).UTC()
		out = append(out, l)
	}
	return out, rows.Err()
}

// Unlink revokes the user's active links, optionally for one bot only.
func (s *Store) Unlink(ctx context.Context, userID domain.UserID, botID domain.BotID, now time.Time) (int64, error) {
	var res sql.Result
	var err error
	if botID == "" {
		res, err = s.DB.SQL.ExecContext(ctx, `
			UPDATE telegram_links SET revoked_at = ? WHERE revoked_at IS NULL AND user_id = ?`,
			now.UnixMilli(), userID)
	} else {
		res, err = s.DB.SQL.ExecContext(ctx, `
			UPDATE telegram_links SET revoked_at = ?
			WHERE revoked_at IS NULL AND user_id = ? AND bot_id = ?`,
			now.UnixMilli(), userID, botID)
	}
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return 0, ErrNotLinked
	}
	return n, nil
}

// RecordUpdate persists an update id before it is processed. It reports false when the
// update was already seen, which is the whole idempotency guarantee for polling and
// webhook delivery alike.
func (s *Store) RecordUpdate(ctx context.Context, botID domain.BotID, updateID int64,
	kind string, now time.Time) (bool, error) {
	res, err := s.DB.SQL.ExecContext(ctx, `
		INSERT INTO telegram_updates (bot_id, update_id, received_at, safe_event_kind, processing_state)
		VALUES (?, ?, ?, ?, 'pending')
		ON CONFLICT(bot_id, update_id) DO NOTHING`,
		botID, updateID, now.UnixMilli(), kind)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// FinishUpdate records the outcome of processing one update.
func (s *Store) FinishUpdate(ctx context.Context, botID domain.BotID, updateID int64, state string) error {
	_, err := s.DB.SQL.ExecContext(ctx, `
		UPDATE telegram_updates SET processing_state = ?, processed_at = ?
		WHERE bot_id = ? AND update_id = ?`, state, time.Now().UnixMilli(), botID, updateID)
	return err
}

// LastUpdateID reports the highest update id already persisted for the bot, used to
// resume polling after a restart without replaying the whole backlog.
func (s *Store) LastUpdateID(ctx context.Context, botID domain.BotID) (int64, error) {
	var id sql.NullInt64
	if err := s.DB.SQL.QueryRowContext(ctx,
		`SELECT MAX(update_id) FROM telegram_updates WHERE bot_id = ?`, botID).Scan(&id); err != nil {
		return 0, err
	}
	return id.Int64, nil
}

func telegramUserIDString(id int64) string {
	return strconv.FormatInt(id, 10)
}
