package telegram

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type memFile struct{ *bytes.Reader }

func (m memFile) Close() error { return nil }

func TestFakeBotLifecycleAndFileIDScoping(t *testing.T) {
	t.Parallel()
	f := NewFakeServer()
	defer f.Close()
	f.AddBot("tokenA", 111, "bot_a")
	f.AddBot("tokenB", 222, "bot_b")
	ctx := context.Background()

	ca := f.NewFakeClient("tokenA")
	cb := f.NewFakeClient("tokenB")

	me, err := ca.GetMe(ctx)
	if err != nil || me.ID != 111 {
		t.Fatalf("getMe: %v %+v", err, me)
	}

	payload := memFile{bytes.NewReader(bytes.Repeat([]byte("wavdata"), 100))}
	rec, err := ca.SendDocument(ctx, Target{ChatID: "-100999"}, DocumentInput{
		Filename: "a.wav", ContentType: "audio/wav", Reader: payload, SizeBytes: 700, Caption: "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.FileID == "" || rec.MessageID == 0 {
		t.Fatalf("receipt incomplete: %+v", rec)
	}
	if f.Uploads.Load() != 1 {
		t.Fatalf("uploads: %d", f.Uploads.Load())
	}

	// Same bot resends by file_id: no new upload.
	rec2, err := ca.SendDocumentByFileID(ctx, Target{ChatID: "-100999"}, FileIDRef{FileID: rec.FileID}, "again")
	if err != nil {
		t.Fatal(err)
	}
	if rec2.MessageID == rec.MessageID {
		t.Fatal("a resend must create a new message")
	}
	if f.Uploads.Load() != 1 {
		t.Fatalf("file_id resend must not upload: %d", f.Uploads.Load())
	}

	// A different bot must not be able to use bot A's file_id.
	if _, err := cb.SendDocumentByFileID(ctx, Target{ChatID: "-100999"}, FileIDRef{FileID: rec.FileID}, ""); err == nil {
		t.Fatal("cross-bot file_id must be rejected")
	}

	// 429 carries retry_after.
	f.FailNext("sendDocument", &Error{Code: 429, Description: "Too Many Requests", RetryAfter: 17 * time.Second})
	_, err = ca.SendDocument(ctx, Target{ChatID: "-100999"}, DocumentInput{
		Filename: "b.wav", Reader: memFile{bytes.NewReader([]byte("x"))}, SizeBytes: 1,
	})
	if delay, ok := IsRateLimited(err); !ok || delay != 17*time.Second {
		t.Fatalf("expected 17s rate limit, got %v", err)
	}
}

func TestErrorDoesNotLeakToken(t *testing.T) {
	t.Parallel()
	f := NewFakeServer()
	defer f.Close()
	f.AddBot("secret-token-xyz", 1, "b")
	f.FailNext("getMe", &Error{Code: 500, Description: "boom secret-token-xyz leak"})
	c := f.NewFakeClient("secret-token-xyz")
	_, err := c.GetMe(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("wrong type %T", err)
	}
	if strings.Contains(e.Description, "secret-token-xyz") {
		t.Fatal("token leaked in error description")
	}
}

func TestGetUpdatesOffset(t *testing.T) {
	t.Parallel()
	f := NewFakeServer()
	defer f.Close()
	f.AddBot("t", 1, "b")
	f.PushUpdate(Update{Message: &Message{MessageID: 1, Text: "/start", From: &User{ID: 5}}})
	f.PushUpdate(Update{Message: &Message{MessageID: 2, Text: "/help"}})
	c := f.NewFakeClient("t")
	ups, err := c.GetUpdates(context.Background(), 0, time.Second)
	if err != nil || len(ups) != 2 {
		t.Fatalf("updates: %v %d", err, len(ups))
	}
	// Advancing the offset past the last update yields none.
	ups, err = c.GetUpdates(context.Background(), ups[1].UpdateID+1, time.Second)
	if err != nil || len(ups) != 0 {
		t.Fatalf("offset not honoured: %v %d", err, len(ups))
	}
}
