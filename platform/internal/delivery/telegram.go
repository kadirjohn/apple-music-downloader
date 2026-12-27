package delivery

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

// TelegramSender is the narrow client surface native delivery needs.
type TelegramSender interface {
	SendAudioByFileID(ctx context.Context, target telegram.Target, ref telegram.FileIDRef, caption string) (telegram.Receipt, error)
	SendDocumentByFileID(ctx context.Context, target telegram.Target, ref telegram.FileIDRef, caption string) (telegram.Receipt, error)
	SendAudio(ctx context.Context, target telegram.Target, in telegram.AudioInput) (telegram.Receipt, error)
	SendDocument(ctx context.Context, target telegram.Target, in telegram.DocumentInput) (telegram.Receipt, error)
	CopyMessage(ctx context.Context, target telegram.Target, sourceChatID string, sourceMessageID int64) (int64, error)
}

// CaptionLimits is Telegram's caption budget for media messages.
const CaptionLimit = 1024

// NativeDeliverer performs native Telegram delivery, preferring existing file_id
// references (cache hits) over re-uploading bytes.
type NativeDeliverer struct {
	DB     *db.DB
	Client func(botID domain.BotID) (TelegramSender, error)
	Now    func() time.Time
}

// NativeOutcome describes what a delivery attempt did.
type NativeOutcome struct {
	Kind       domain.DeliveryState
	Receipt    telegram.Receipt
	ErrorCode  string
	RetryAfter time.Duration
	// UsedCacheHit is true when the bytes came from an existing file_id.
	UsedCacheHit bool
}

// DeliverRequest is one native delivery attempt.
type DeliverRequest struct {
	Delivery domain.DeliveryJob
	Request  domain.Request
	Asset    domain.Asset
	BotID    domain.BotID
	Target   telegram.Target
	Caption  string
}

// Deliver performs one native delivery. It first tries a healthy cached location for
// the SAME bot; only when none is usable does it upload staged bytes.
func (d *NativeDeliverer) Deliver(ctx context.Context, in DeliverRequest) (NativeOutcome, error) {
	client, err := d.Client(in.BotID)
	if err != nil {
		return NativeOutcome{Kind: domain.DeliveryFailed, ErrorCode: "telegram_not_configured"}, err
	}
	// Cache-hit path: find a healthy native location for this asset and bot.
	loc, err := d.cachedLocation(ctx, in.Asset.ID, in.BotID)
	if err == nil {
		ref := telegram.FileIDRef{FileID: loc.FileID, Kind: loc.MediaKind}
		var receipt telegram.Receipt
		if loc.MediaKind == "audio" {
			receipt, err = client.SendAudioByFileID(ctx, in.Target, ref, in.Caption)
		} else {
			receipt, err = client.SendDocumentByFileID(ctx, in.Target, ref, in.Caption)
		}
		if err == nil {
			return NativeOutcome{Kind: domain.DeliverySucceeded, Receipt: receipt, UsedCacheHit: true}, nil
		}
		// The reference is no longer usable: mark it and continue to upload/fallback.
		_ = d.markLocation(ctx, loc.ID, domain.HealthMissing)
		if !isRecoverableRefError(err) {
			return NativeOutcome{Kind: domain.DeliveryFailed, ErrorCode: classifyTelegram(err), RetryAfter: retryAfter(err)}, nil
		}
	}
	return d.upload(ctx, client, in)
}

// upload reports that no native reference exists. The *first* native delivery is the
// acquisition worker's TelegramPublisher (it owns the verified bytes); this stage only
// re-sends existing references, so reaching here means the bytes were never published
// natively and a fallback must be chosen.
func (d *NativeDeliverer) upload(_ context.Context, _ TelegramSender, _ DeliverRequest) (NativeOutcome, error) {
	return NativeOutcome{Kind: domain.DeliveryFailed, ErrorCode: "telegram_file_unavailable"}, nil
}

func (d *NativeDeliverer) cachedLocation(ctx context.Context, asset domain.AssetID, bot domain.BotID) (domain.TelegramLocation, error) {
	return d.DB.HealthyTelegramLocationForBot(ctx, asset, bot)
}

func (d *NativeDeliverer) markLocation(ctx context.Context, id domain.TGLocation, h domain.LocationHealth) error {
	return d.DB.SetTelegramLocationHealth(ctx, id, h)
}

func isRecoverableRefError(err error) bool {
	var e *telegram.Error
	if !errors.As(err, &e) {
		return true
	}
	// 429 / 5xx are transient: the reference may still be valid.
	return e.Code == 429 || e.Code >= 500
}

func retryAfter(err error) time.Duration {
	var e *telegram.Error
	if errors.As(err, &e) {
		return e.RetryAfter
	}
	return 0
}

func classifyTelegram(err error) string {
	var e *telegram.Error
	if errors.As(err, &e) {
		switch {
		case e.Code == 429:
			return "telegram_rate_limited"
		case e.Code == 403:
			return "telegram_target_forbidden"
		case e.Code == 400:
			return "telegram_file_unavailable"
		default:
			return "telegram_transient"
		}
	}
	return "telegram_transient"
}

// BuildCaption renders the caption for a track. It is plain text (no parse mode), so
// no escaping is required and no markup can be injected by metadata.
//
// The identity line is mandatory and reserved first; title, artist/album and quality
// are then fitted to the remaining budget, and tags fill only what is left. Every
// field can be truncated, so a pathological title cannot push the caption past
// Telegram's limit or evict the identity.
func BuildCaption(track domain.Track, profile domain.QualityProfile, asset domain.Asset, tags []string) string {
	identity := "Track: " + string(track.ID)
	budget := CaptionLimit - utf8.RuneCountInString(identity) - 1

	// The quality line is the cheapest to drop, so it is computed but trimmed last.
	quality := profile.DisplayName
	if asset.Container != "" {
		quality = strings.ToUpper(asset.Container)
	}
	if track.DurationMS > 0 {
		quality = fmt.Sprintf("%s · %d s", quality, int(track.DurationMS/1000))
	}

	// Reserve one rune per newline separator between the four content lines.
	separators := 3
	available := budget - separators

	title := truncateRunes(track.Title, available)
	available -= utf8.RuneCountInString(title)

	secondary := track.Artist
	if track.Album != "" {
		secondary += " · " + track.Album
	}
	secondary = truncateRunes(secondary, maxInt(available, 0))
	available -= utf8.RuneCountInString(secondary)

	quality = truncateRunes(quality, maxInt(available, 0))
	available -= utf8.RuneCountInString(quality)

	// Tags get whatever remains, in order, dropping the ones that do not fit.
	var kept []string
	for _, t := range tags {
		candidate := "#" + strings.TrimPrefix(t, "#")
		need := utf8.RuneCountInString(candidate) + 1
		if need > available {
			break
		}
		available -= need
		kept = append(kept, candidate)
	}

	var b strings.Builder
	for _, line := range []string{title, secondary, quality} {
		if line == "" {
			continue
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("\n")
	if len(kept) > 0 {
		b.WriteString(strings.Join(kept, " "))
		b.WriteString("\n")
	}
	b.WriteString(identity)
	return b.String()
}

// truncateRunes shortens s to at most n runes without splitting a multi-byte glyph.
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	if n <= 1 {
		return ""
	}
	runes := []rune(s)
	return string(runes[:n-1]) + "…"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// PersistReceipt stores a successful native send as a new telegram_location and marks
// the request fulfilled, in one transaction.
func (d *NativeDeliverer) PersistReceipt(ctx context.Context, tx *sql.Tx, botID domain.BotID,
	asset domain.Asset, req domain.Request, rec telegram.Receipt) (domain.TelegramLocation, error) {
	kind := rec.MediaKind
	if kind == "" {
		kind = "document"
	}
	loc := domain.TelegramLocation{
		ID: domain.TGLocation(ids.New(ids.TGLocation)), AssetID: asset.ID, BotID: botID,
		ChatID: rec.ChatID, MessageID: rec.MessageID, MediaKind: kind,
		FileID: rec.FileID, FileUniqueID: rec.FileUniqueID, HealthState: domain.HealthHealthy,
	}
	now := d.now()
	loc.LastVerifiedAt = &now
	if err := db.InsertTelegramLocation(ctx, tx, loc); err != nil {
		return loc, err
	}
	if err := db.SetRequestState(ctx, tx, req.ID, domain.RequestFulfilled); err != nil {
		return loc, err
	}
	return loc, nil
}

func (d *NativeDeliverer) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now().UTC()
}
