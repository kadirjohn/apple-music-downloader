package errorsx

import (
	"net/http"
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"30", 30 * time.Second},
		{"0", 0},
		{"-5", 0},
		{" 45 ", 45 * time.Second},
		{"not-a-date", 0},
		{now.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0}, // past date
		{"99999999999999999999", 0},                        // overflow -> fallback
	}
	for _, tc := range cases {
		if got := ParseRetryAfter(tc.in, now); got != tc.want {
			t.Fatalf("ParseRetryAfter(%q)=%v want %v", tc.in, got, tc.want)
		}
	}
	// Absurdly large delta-seconds are clamped, not wrapped negative.
	if got := ParseRetryAfter("999999999999999", now); got <= 0 || got > 40*24*time.Hour {
		t.Fatalf("clamp failed: %v", got)
	}
}

func TestClassifyHTTP(t *testing.T) {
	t.Parallel()
	h := func(kv ...string) http.Header {
		hd := http.Header{}
		for i := 0; i+1 < len(kv); i += 2 {
			hd.Set(kv[i], kv[i+1])
		}
		return hd
	}
	c := ClassifyHTTP(429, h("Retry-After", "30"))
	if c.Code != RateLimited || !c.Retryable || c.RetryAfter != 30*time.Second {
		t.Fatalf("429: %+v", c)
	}
	c = ClassifyHTTP(503, h("Retry-After", "10"))
	if c.Code != Unavailable || !c.Retryable || c.RetryAfter != 10*time.Second {
		t.Fatalf("503: %+v", c)
	}
	c = ClassifyHTTP(401, nil)
	if c.Code != AuthRequired || !c.PausesProvider || c.Retryable {
		t.Fatalf("401: %+v", c)
	}
	c = ClassifyHTTP(403, nil)
	if c.Code != AccessDenied || !c.PausesProvider {
		t.Fatalf("403: %+v", c)
	}
	c = ClassifyHTTP(500, nil)
	if c.Code != Transient || !c.Retryable {
		t.Fatalf("500: %+v", c)
	}
	c = ClassifyHTTP(404, nil)
	if c.Code != NotFound || c.Retryable {
		t.Fatalf("404: %+v", c)
	}
}

func TestClassifyTelegram(t *testing.T) {
	t.Parallel()
	c := ClassifyTelegram(429, TelegramError{ErrorCode: 429, Parameters: TelegramParameters{RetryAfter: 17}})
	if c.Code != RateLimited || c.RetryAfter != 17*time.Second || !c.Retryable {
		t.Fatalf("telegram 429: %+v", c)
	}
	c = ClassifyTelegram(403, TelegramError{ErrorCode: 403, Description: "Forbidden: bot was blocked by the user"})
	if c.Code != TargetForbidden {
		t.Fatalf("blocked: %+v", c)
	}
	c = ClassifyTelegram(400, TelegramError{ErrorCode: 400, Description: "Bad Request: invalid file_id"})
	if c.Code != FileUnavailable || c.Retryable {
		t.Fatalf("bad file: %+v", c)
	}
	c = ClassifyTelegram(502, TelegramError{ErrorCode: 502})
	if c.Code != Transient || !c.Retryable {
		t.Fatalf("5xx: %+v", c)
	}
}
