package workers_test

import (
	"context"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
	"github.com/kadirjohn/amdl-platform/internal/testenv"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// stubSender returns a configurable result per attempt.
type stubSender struct {
	errs    []error
	calls   int
	receipt telegram.Receipt
}

func (s *stubSender) Deliver(_ context.Context, _ domain.Request, _ domain.Asset, _ domain.DeliveryID) (telegram.Receipt, error) {
	i := s.calls
	s.calls++
	if i < len(s.errs) && s.errs[i] != nil {
		return telegram.Receipt{}, s.errs[i]
	}
	return s.receipt, nil
}

// A 429 must schedule a delivery-only retry that honours Retry-After, without
// touching the acquisition job.
func TestDeliveryRetriesOn429(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetDownloadOnly})
	track := env.AddTrack("Retry", "Artist", "song:retry", "")
	user := env.CreateUser("retry", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "")
	if err != nil {
		t.Fatal(err)
	}

	dlvID := env.InsertDelivery(t, out.Request.ID, out.Request.AssetID, domain.DestTelegram)
	sender := &stubSender{errs: []error{&telegram.Error{Code: 429, RetryAfter: 25 * time.Second}}}
	worker := &workers.DeliveryWorker{
		DB: env.DB, Logger: env.Logger, Sender: sender,
		Now: func() time.Time { return env.Start }, Lease: time.Minute,
	}
	done, err := worker.Step(context.Background())
	if err != nil || !done {
		t.Fatalf("step: done=%v err=%v", done, err)
	}
	job, err := env.DB.DeliveryByID(context.Background(), dlvID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliveryRetryWait {
		t.Fatalf("state = %s, want retry_wait", job.State)
	}
	if got := job.NextAttemptAt.Sub(env.Start); got < 25*time.Second {
		t.Fatalf("retry_after not honoured: %s", got)
	}
	// The acquisition job is untouched: a successful acquisition is never re-run.
	if env.Prov.OpenCount() != 0 {
		t.Fatal("delivery retry must not call the provider")
	}
}

// A permanent 403 with fallback consent moves the same request onto the web path.
func TestDeliveryFallsBackToWebOnForbidden(t *testing.T) {
	t.Parallel()
	// Telegram First permits fallback; Download Only does not, so the preset decides
	// whether consent can ever be recorded.
	env := testenv.New(t, testenv.Options{Preset: domain.PresetTelegramFirstWeb})
	track := env.AddTrack("Fallback", "Artist", "song:fb", "")
	user := env.CreateUser("fb", "user")
	out, err := env.AdmitConsent(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	// Consent was captured at admission.
	if !out.Request.FallbackAllowed {
		t.Fatal("test requires recorded fallback consent")
	}
	// Let the acquisition finish and publish the web copy; the asset is then ready.
	env.RunAcquisitionOnce()

	dlvID := env.InsertDelivery(t, out.Request.ID, out.Request.AssetID, domain.DestTelegram)
	sender := &stubSender{errs: []error{&telegram.Error{Code: 403, Description: "Forbidden: bot was blocked"}}}
	// With no native publisher configured, the acquisition keeps its verified bytes as
	// an ephemeral web copy, so the fallback reuses them and makes no provider call.
	// If that copy were absent it would instead queue one acquisition; either way the
	// original request identity is preserved.
	opensBefore := env.Prov.OpenCount()
	var prepared bool
	fb := &delivery.FallbackService{DB: env.DB, Now: func() time.Time { return env.Start },
		PrepareWeb: func(context.Context, domain.Request) (bool, error) { prepared = true; return true, nil }}
	worker := &workers.DeliveryWorker{DB: env.DB, Logger: env.Logger, Sender: sender,
		Fallback: fb, Now: func() time.Time { return env.Start }, Lease: time.Minute}
	if _, err := worker.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	job, err := env.DB.DeliveryByID(context.Background(), dlvID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliverySucceeded {
		t.Fatalf("expected the fallback to succeed from reused bytes, got %s (%s)", job.State, job.LastErrorCode)
	}
	if prepared {
		t.Fatal("fallback must reuse the existing copy rather than queue new work")
	}
	if env.Prov.OpenCount() != opensBefore {
		t.Fatal("fallback must not call the provider when bytes already exist")
	}
	// Same request id: fallback never creates a second request.
	if n := env.CountRequests(track); n != 1 {
		t.Fatalf("fallback created %d requests", n)
	}
}

// Without consent, a native failure ends in an actionable state, not a silent retry
// loop and not a web file the user never agreed to.
func TestDeliveryWithoutConsentDoesNotFallback(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetTelegramFirstWeb})
	track := env.AddTrack("NoConsent", "Artist", "song:nc", "")
	user := env.CreateUser("nc", "user")
	out, err := env.Admit(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "")
	if err != nil {
		t.Fatal(err)
	}
	// Revoke consent on the stored request to model a user who declined fallback.
	if _, err := env.DB.SQL.Exec(`UPDATE requests SET fallback_allowed = 0 WHERE id = ?`, out.Request.ID); err != nil {
		t.Fatal(err)
	}
	req, _ := env.DB.RequestByID(context.Background(), out.Request.ID)
	if req.FallbackAllowed {
		t.Fatal("setup failed")
	}
	dlvID := env.InsertDelivery(t, req.ID, req.AssetID, domain.DestTelegram)
	sender := &stubSender{errs: []error{&telegram.Error{Code: 403}}}
	fb := &delivery.FallbackService{DB: env.DB, Now: func() time.Time { return env.Start }}
	worker := &workers.DeliveryWorker{DB: env.DB, Logger: env.Logger, Sender: sender,
		Fallback: fb, Now: func() time.Time { return env.Start }, Lease: time.Minute}
	if _, err := worker.Step(context.Background()); err != nil {
		t.Fatal(err)
	}
	job, _ := env.DB.DeliveryByID(context.Background(), dlvID)
	if job.State != domain.DeliveryFailed {
		t.Fatalf("expected failed delivery, got %s", job.State)
	}

}

// Without a configured sender the worker must fail the delivery cleanly and surface a
// review state, never panic.
func TestDeliveryWithoutSenderFailsCleanly(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, testenv.Options{Preset: domain.PresetTelegramFirstWeb})
	track := env.AddTrack("NoSender", "Artist", "song:nosender", "")
	user := env.CreateUser("ns", "user")
	out, err := env.AdmitConsent(user, track, "prf_wav_pcm", domain.PrefTelegramFirst, "", true)
	if err != nil {
		t.Fatal(err)
	}
	dlvID := env.InsertDelivery(t, out.Request.ID, out.Request.AssetID, domain.DestTelegram)

	worker := &workers.DeliveryWorker{DB: env.DB, Logger: env.Logger, Sender: nil,
		Now: func() time.Time { return env.Start }, Lease: time.Minute}
	if _, err := worker.Step(context.Background()); err != nil {
		t.Fatalf("worker must not error: %v", err)
	}
	job, err := env.DB.DeliveryByID(context.Background(), dlvID)
	if err != nil {
		t.Fatal(err)
	}
	if job.State != domain.DeliveryFailed || job.LastErrorCode != "telegram_not_configured" {
		t.Fatalf("expected a clean failure, got %s (%s)", job.State, job.LastErrorCode)
	}
	req, _ := env.DB.RequestByID(context.Background(), out.Request.ID)
	if req.State != domain.RequestNeedsReview {
		t.Fatalf("request should ask for review, got %s", req.State)
	}
}
