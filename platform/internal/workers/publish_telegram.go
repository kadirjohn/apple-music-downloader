package workers

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

// TelegramTargetPicker resolves the bot and chat a native publish should use.
type TelegramTargetPicker interface {
	TargetFor(ctx context.Context, req domain.Request) (telegram.Target, domain.BotID, error)
}

// TelegramBotResolver turns a stored bot id into a client (token decrypted here only).
type TelegramBotResolver interface {
	Client(ctx context.Context, botID domain.BotID) (telegram.Client, error)
}

// TelegramPublisher performs the *first* native delivery of an asset: it uploads the
// verified staged bytes to the authorized bot/target and records the resulting
// file_id. Later deliveries reuse that reference (cache hits) and never upload again.
//
// Without this, Telegram-only mode could only ever serve assets that were somehow
// already in Telegram — the upload path had no implementation.
type TelegramPublisher struct {
	DB      *db.DB
	Staging *ephemeral.Store
	Bots    TelegramBotResolver
	Targets TelegramTargetPicker
	Now     func() time.Time
}

// Name implements Publisher.
func (p *TelegramPublisher) Name() domain.DeliveryMode { return domain.ModeTelegramNative }

// Publish implements Publisher. The external upload happens before the transaction
// commits; the receipt is written inside it, so a crash leaves either both or neither.
func (p *TelegramPublisher) Publish(ctx context.Context, tx *sql.Tx, claim *queue.Claim, asset domain.Asset, staged StagedFile) error {
	if p.Bots == nil || p.Targets == nil {
		return errors.New("telegram: publisher is not configured")
	}
	// Pick the destination from the request that sponsors this job.
	reqs, err := p.DB.RequestsForJob(ctx, claim.Job.Job.ID)
	if err != nil {
		return err
	}
	var req domain.Request
	found := false
	for _, r := range reqs {
		if r.DestinationKind == domain.DestTelegram && !r.State.Terminal() {
			req, found = r, true
			break
		}
	}
	if !found {
		return errors.New("telegram: no active native request for this job")
	}
	target, botID, err := p.Targets.TargetFor(ctx, req)
	if err != nil {
		return err
	}
	client, err := p.Bots.Client(ctx, botID)
	if err != nil {
		return err
	}

	f, err := p.Staging.Open(staged.Rel)
	if err != nil {
		return err
	}
	defer f.Close()

	track, err := p.DB.TrackByID(ctx, asset.TrackID)
	if err != nil {
		return err
	}
	profile, _ := p.DB.ProfileByID(ctx, asset.ProfileID)
	var tags []string
	if ts, err := p.DB.TagsForTrack(ctx, asset.TrackID); err == nil {
		for _, tg := range ts {
			tags = append(tags, tg.Slug)
		}
	}
	caption := delivery.BuildCaption(track, profile, asset, tags)

	// Audio goes through sendAudio (Telegram's music player); everything else is sent
	// as a document so lossless originals keep their exact bytes.
	var receipt telegram.Receipt
	if asset.Container == "mp3" || asset.Container == "m4a" {
		receipt, err = client.SendAudio(ctx, target, telegram.AudioInput{
			Filename: safeName(asset, ".m4a"), ContentType: asset.MIMEType,
			Reader: f, SizeBytes: staged.Bytes, DurationSec: int(track.DurationMS / 1000),
			Title: track.Title, Performer: track.Artist, Caption: caption,
		})
	} else {
		receipt, err = client.SendDocument(ctx, target, telegram.DocumentInput{
			Filename: safeName(asset, extFor(asset.Container)), ContentType: asset.MIMEType,
			Reader: f, SizeBytes: staged.Bytes, Caption: caption,
		})
	}
	if err != nil {
		return err
	}

	kind := receipt.MediaKind
	if kind == "" {
		kind = "document"
	}
	now := p.now()
	loc := domain.TelegramLocation{
		ID: domain.TGLocation(ids.New(ids.TGLocation)), AssetID: asset.ID, BotID: botID,
		SourceTargetID: targetID(target), ChatID: receipt.ChatID, MessageID: receipt.MessageID,
		MediaKind: kind, FileID: receipt.FileID, FileUniqueID: receipt.FileUniqueID,
		HealthState: domain.HealthHealthy, LastVerifiedAt: &now,
	}
	if err := db.InsertTelegramLocation(ctx, tx, loc); err != nil {
		return err
	}
	// Telegram holds the bytes, but a Telegram copy alone does not make a web fallback
	// possible (§8.1.1): only a durable source or a durable local copy does.
	return db.SetAssetRecoverability(ctx, tx, asset.ID, recoverabilityFor(ctx, p.DB, asset, false))
}

func (p *TelegramPublisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now().UTC()
}

// targetID is empty because TargetFor returns a runtime descriptor, not a row id.
func targetID(telegram.Target) domain.TargetID { return "" }

// safeName builds an attachment filename from opaque ids only.
func safeName(asset domain.Asset, ext string) string {
	return "track-" + string(asset.ID) + ext
}

var _ Publisher = (*TelegramPublisher)(nil)
