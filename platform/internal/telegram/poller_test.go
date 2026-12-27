package telegram

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/errorsx"
)

// TestPollerProcessesAndPersistsUpdates proves the loop hands updates to the handler and
// records them, so a restart resumes instead of replaying.
func TestPollerProcessesAndPersistsUpdates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, f, store, client, botID, userID := newBotEnv(t)
	if _, err := store.LinkIdentity(ctx, userID, botID, 42, "555", testHasher, testSealer, h.Now()); err != nil {
		t.Fatal(err)
	}
	lister := &stubLister{rows: []RequestSummary{{RequestID: "r1", Title: "Song", State: "ready"}}}
	h.Lister = lister

	f.PushUpdate(Update{Message: privateMsg(555, 42, "/myrequests")})
	f.PushUpdate(Update{Message: privateMsg(555, 42, "/help")})

	ctx, cancel := context.WithCancel(ctx)
	p := &Poller{Store: store, Handler: h, Timeout: 50 * time.Millisecond,
		Backoff:   10 * time.Millisecond,
		ClientFor: func(context.Context, domain.BotID) (Client, error) { return client, nil }}

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx, botID)
	}()

	// Wait for *both* updates to be persisted, not just the first: cancelling as soon
	// as the first lands is a race, and under -race the loop may not have reached the
	// second one yet.
	deadline := time.After(5 * time.Second)
	for {
		if last, err := store.LastUpdateID(context.Background(), botID); err == nil && last >= 2 {
			break
		}
		select {
		case <-deadline:
			cancel()
			<-done
			t.Fatalf("poller did not persist both updates")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-done

	last, err := store.LastUpdateID(context.Background(), botID)
	if err != nil {
		t.Fatal(err)
	}
	if last < 2 {
		t.Fatalf("expected both updates persisted, last=%d", last)
	}

	// A second poller must resume past the persisted offset: no update is replayed, so
	// no second reply is sent.
	before := f.Messages.Load()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel2()
	var calls atomic.Int64
	p2 := &Poller{Store: store, Handler: h, Timeout: 30 * time.Millisecond, Backoff: 10 * time.Millisecond,
		ClientFor: func(context.Context, domain.BotID) (Client, error) {
			calls.Add(1)
			return client, nil
		}}
	p2.Run(ctx2, botID)
	if f.Messages.Load() != before {
		t.Fatalf("restart replayed updates: messages %d -> %d", before, f.Messages.Load())
	}
	if calls.Load() == 0 {
		t.Fatal("poller never called getUpdates")
	}
}

// TestPollerHonoursRetryAfter proves a 429 makes the loop wait Telegram's interval
// rather than spinning, and that the failure is classified for telemetry.
func TestPollerHonoursRetryAfter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, f, store, client, botID, _ := newBotEnv(t)
	f.FailNext("getUpdates", &Error{Code: 429, Description: "Too Many Requests",
		RetryAfter: 200 * time.Millisecond})

	var classified atomic.Int64
	runCtx, cancel := context.WithTimeout(ctx, 120*time.Millisecond)
	defer cancel()
	p := &Poller{Store: store, Handler: h, Timeout: 20 * time.Millisecond, Backoff: time.Millisecond,
		ClientFor: func(context.Context, domain.BotID) (Client, error) { return client, nil },
		OnError:   func(errorsx.Code) { classified.Add(1) }}
	start := time.Now()
	p.Run(runCtx, botID)
	elapsed := time.Since(start)
	if classified.Load() == 0 {
		t.Fatal("expected the 429 to be classified")
	}
	// The context times out at 120ms; retry_after is 200ms, so the loop must still be
	// sleeping when the context expires rather than retrying immediately.
	if elapsed < 100*time.Millisecond {
		t.Fatalf("poller returned after %v; it did not honour retry_after", elapsed)
	}
}
