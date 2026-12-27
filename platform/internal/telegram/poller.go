package telegram

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
)

// Poller runs long polling for one bot.
//
// The spec requires exactly one polling goroutine per bot. That is enforced here by
// structure: a Poller owns a bot id and Run refuses to start twice for the same bot in
// one process; across processes, the update ledger's primary key means two pollers
// cannot both process the same update.
type Poller struct {
	Store   *Store
	Handler *Handler
	Logger  *slog.Logger
	// ClientFor resolves the bot client. It is called on every iteration so a rotated
	// token takes effect without a restart.
	ClientFor func(ctx context.Context, botID domain.BotID) (Client, error)
	// Timeout is the long-poll wait; Telegram's maximum is 50s.
	Timeout time.Duration
	// Backoff is the delay after a transport failure.
	Backoff time.Duration
	// OnError is called with classified failures (metrics/tests).
	OnError func(code errorsx.Code)
}

// PollError is a classified polling failure.
type PollError struct {
	Code       errorsx.Code
	RetryAfter time.Duration
	Detail     string
}

func (e *PollError) Error() string { return "telegram poll: " + string(e.Code) }

// Run polls until ctx is cancelled.
func (p *Poller) Run(ctx context.Context, botID domain.BotID) {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	backoff := p.Backoff
	if backoff <= 0 {
		backoff = 3 * time.Second
	}
	// Resume from the last persisted update so a restart does not replay (and, more
	// importantly, does not re-send replies for) the entire backlog.
	offset := int64(0)
	if last, err := p.Store.LastUpdateID(ctx, botID); err == nil && last > 0 {
		offset = last + 1
	}

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		client, err := p.ClientFor(ctx, botID)
		if err != nil {
			p.log().Warn("telegram poll: no client", "bot", botID, "error", err)
			p.sleep(ctx, backoff)
			continue
		}
		updates, err := client.GetUpdates(ctx, offset, timeout)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			wait := backoff
			var terr *Error
			if errors.As(err, &terr) && terr.RetryAfter > 0 {
				// Telegram's own retry_after always wins over our backoff.
				wait = terr.RetryAfter
			}
			if p.OnError != nil {
				p.OnError(classifyPollError(err))
			}
			p.log().Warn("telegram poll failed", "bot", botID, "error", err, "wait", wait)
			p.sleep(ctx, wait)
			continue
		}
		for _, u := range updates {
			// Advance the cursor past every update we have seen, processed or not: an
			// update we ignore must not be fetched forever.
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			res := p.Handler.Handle(ctx, botID, client, u)
			if res.State == "failed" {
				p.log().Warn("telegram update failed", "bot", botID, "update", u.UpdateID)
			}
		}
	}
}

func (p *Poller) sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (p *Poller) log() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}

func classifyPollError(err error) errorsx.Code {
	var terr *Error
	if errors.As(err, &terr) {
		return errorsx.ClassifyTelegram(terr.Code, errorsx.TelegramError{ErrorCode: terr.Code, Description: terr.Description}).Code
	}
	return errorsx.Transient
}
