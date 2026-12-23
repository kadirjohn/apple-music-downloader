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
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/secrets"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

// BotResolver turns a stored bot id into a live Telegram client. The token is
// decrypted here and never leaves the process.
type BotResolver interface {
	Client(ctx context.Context, botID domain.BotID) (telegram.Client, error)
}

// TargetResolver picks the delivery target for a request.
type TargetResolver interface {
	TargetFor(ctx context.Context, req domain.Request) (telegram.Target, domain.BotID, error)
}

// NativeSenderImpl implements NativeSender using the community components above.
type NativeSenderImpl struct {
	DB      *db.DB
	Bots    BotResolver
	Targets TargetResolver
	// Captions renders a caption for a track/profile/asset.
	Deliverer *delivery.NativeDeliverer
	Now       func() time.Time
	Logger    *slog.Logger
}

// Deliver implements NativeSender.
func (s *NativeSenderImpl) Deliver(ctx context.Context, req domain.Request, asset domain.Asset, deliveryID domain.DeliveryID) (telegram.Receipt, error) {
	target, botID, err := s.Targets.TargetFor(ctx, req)
	if err != nil {
		return telegram.Receipt{}, err
	}
	_ = deliveryID
	// Capture the caption from the track's primary tag and metadata.
	track, err := s.DB.TrackByID(ctx, req.TrackID)
	if err != nil {
		return telegram.Receipt{}, err
	}
	profile, _ := s.DB.ProfileByID(ctx, asset.ProfileID)
	tags, _ := s.DB.TagsForTrack(ctx, track.ID)
	var tagSlugs []string
	for _, t := range tags {
		tagSlugs = append(tagSlugs, t.Slug)
	}
	caption := delivery.BuildCaption(track, profile, asset, tagSlugs)

	// Persist an intent before the external call so a crash leaves a reconciliable
	// record rather than a silent duplicate.
	operationID := string(ids.New(ids.RemoteOp))
	if err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		return db.InsertRemoteIntent(ctx, tx, db.RemoteOp{
			ID: domain.RemoteOpID(ids.New(ids.RemoteOp)), OperationID: operationID, Kind: "telegram_send",
			AssetID: string(asset.ID), State: "in_flight", StartedAt: s.now(),
		})
	}); err != nil {
		return telegram.Receipt{}, err
	}

	out, err := s.Deliverer.Deliver(ctx, delivery.DeliverRequest{
		Asset: asset, Request: req, BotID: botID, Target: target, Caption: caption,
	})
	if err != nil {
		_ = s.DB.Tx(ctx, func(tx *sql.Tx) error {
			return db.SetRemoteOpState(ctx, tx, operationID, "uncertain", "", "delivery_error")
		})
		return telegram.Receipt{}, err
	}
	if out.Kind != domain.DeliverySucceeded {
		_ = s.DB.Tx(ctx, func(tx *sql.Tx) error {
			return db.SetRemoteOpState(ctx, tx, operationID, "failed", "", out.ErrorCode)
		})
		return telegram.Receipt{}, &telegram.Error{Code: 400, Description: out.ErrorCode}
	}
	// Record the receipt and promote the request in one transaction.
	err = s.DB.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := s.Deliverer.PersistReceipt(ctx, tx, botID, asset, req, out.Receipt); err != nil {
			return err
		}
		return db.SetRemoteOpState(ctx, tx, operationID, "succeeded", "", "")
	})
	if err != nil {
		return telegram.Receipt{}, err
	}
	return out.Receipt, nil
}

func (s *NativeSenderImpl) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

// VaultBotResolver resolves bot clients from the encrypted token store.
type VaultBotResolver struct {
	DB    *db.DB
	Vault *secrets.Vault
	// NewClient builds a client for a decrypted token and base URL.
	NewClient func(token, baseURL string) (telegram.Client, error)
	// LocalBaseURL is used for bots configured in local_bot_api mode.
	LocalBaseURL string
}

// Client implements BotResolver.
func (r *VaultBotResolver) Client(ctx context.Context, botID domain.BotID) (telegram.Client, error) {
	var ciphertext, mode string
	var keyVersion int64
	err := r.DB.SQL.QueryRowContext(ctx, `
		SELECT token_ciphertext, key_version, api_mode FROM telegram_bots WHERE id = ? AND enabled = 1`, botID).
		Scan(&ciphertext, &keyVersion, &mode)
	if err != nil {
		return nil, err
	}
	if int(keyVersion) != r.Vault.KeyVersion() {
		return nil, errors.New("telegram: bot token encrypted with an unavailable key version")
	}
	token, err := r.Vault.Open(ciphertext)
	if err != nil {
		return nil, err
	}
	base := telegram.CloudBaseURL
	if mode == "local_bot_api" && r.LocalBaseURL != "" {
		base = r.LocalBaseURL
	}
	return r.NewClient(token, base)
}

// RouteTargetResolver picks the first enabled route's target for a request.
type RouteTargetResolver struct{ DB *db.DB }

// TargetFor implements TargetResolver.
func (r *RouteTargetResolver) TargetFor(ctx context.Context, req domain.Request) (telegram.Target, domain.BotID, error) {
	var botID, chatID string
	var threadID sql.NullInt64
	err := r.DB.SQL.QueryRowContext(ctx, `
		SELECT t.bot_id, t.chat_id, t.thread_id
		FROM telegram_routes rt
		JOIN telegram_targets t ON t.id = rt.destination_target_id
		WHERE rt.enabled = 1 AND t.enabled = 1 AND t.purpose = 'native_media'
		ORDER BY rt.priority ASC, rt.id ASC LIMIT 1`).Scan(&botID, &chatID, &threadID)
	if err != nil {
		return telegram.Target{}, "", err
	}
	return telegram.Target{ChatID: chatID, ThreadID: threadID.Int64, Purpose: "native_media"},
		domain.BotID(botID), nil
}
