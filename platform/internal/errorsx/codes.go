// Package errorsx holds the platform's stable, user- and admin-safe error codes and
// the classification of provider failures.
//
// It is intentionally a leaf package: limits, providers, workers and db all need
// these codes, so keeping them here avoids import cycles.
package errorsx

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Code is a stable failure code. UI copy derives from these; raw upstream bodies are
// never forwarded.
type Code string

const (
	RateLimited        Code = "provider_rate_limited"
	Unavailable        Code = "provider_unavailable"
	Transient          Code = "provider_transient"
	AuthRequired       Code = "provider_auth_required"
	AccessDenied       Code = "provider_access_denied"
	NotFound           Code = "source_not_found"
	ProfileUnavailable Code = "profile_unavailable"
	RightsRevoked      Code = "rights_revoked"
	TargetForbidden    Code = "telegram_target_forbidden"
	FileUnavailable    Code = "telegram_file_unavailable"
	StagingFull        Code = "staging_capacity_exceeded"
	Integrity          Code = "integrity_failed"
	Internal           Code = "internal_error"
)

// Scope says which component a limit applies to.
type Scope string

const (
	ScopeProvider Scope = "provider"
	ScopeAccount  Scope = "account"
	ScopeService  Scope = "service"
)

// Classification is the decision for one failed operation.
type Classification struct {
	Code           Code
	Retryable      bool
	RetryAfter     time.Duration // provider-mandated wait; honoured verbatim
	PausesProvider bool          // operator action required (auth/access)
	Scope          Scope
}

// ClassifyHTTP maps a provider HTTP response to a classification.
func ClassifyHTTP(status int, header http.Header) Classification {
	c := Classification{Scope: ScopeProvider}
	ra := ParseRetryAfter(header.Get("Retry-After"), time.Now().UTC())
	switch {
	case status == http.StatusTooManyRequests:
		c.Code, c.Retryable, c.RetryAfter = RateLimited, true, ra
	case status == http.StatusServiceUnavailable:
		c.Code, c.Retryable, c.RetryAfter = Unavailable, true, ra
	case status == http.StatusUnauthorized:
		c.Code, c.PausesProvider = AuthRequired, true
	case status == http.StatusForbidden:
		c.Code, c.PausesProvider = AccessDenied, true
	case status == http.StatusNotFound:
		c.Code = NotFound
	case status >= 500:
		c.Code, c.Retryable, c.RetryAfter = Transient, true, ra
	default:
		c.Code = Transient
	}
	return c
}

// ParseRetryAfter parses delta-seconds or an HTTP date. Invalid, negative, overflow
// or already-past values yield zero so the caller falls back to local backoff.
func ParseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if secs <= 0 {
			return 0
		}
		if secs > int64(30*24*time.Hour/time.Second) {
			secs = int64(30 * 24 * time.Hour / time.Second)
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		if !t.After(now) {
			return 0
		}
		return t.Sub(now)
	}
	return 0
}

// TelegramParameters is the subset of a Bot API error body we consume.
type TelegramParameters struct {
	RetryAfter      int64 `json:"retry_after"`
	MigrateToChatID int64 `json:"migrate_to_chat_id"`
}

// TelegramError is the Bot API error envelope.
type TelegramError struct {
	OK          bool               `json:"ok"`
	ErrorCode   int                `json:"error_code"`
	Description string             `json:"description"`
	Parameters  TelegramParameters `json:"parameters"`
}

// ClassifyTelegram maps a Bot API error to a classification.
func ClassifyTelegram(status int, body TelegramError) Classification {
	c := Classification{Scope: ScopeProvider}
	if body.Parameters.RetryAfter > 0 {
		secs := body.Parameters.RetryAfter
		if secs > int64(30*24*time.Hour/time.Second) {
			secs = int64(30 * 24 * time.Hour / time.Second)
		}
		c.RetryAfter = time.Duration(secs) * time.Second
	}
	desc := strings.ToLower(body.Description)
	switch {
	case status == http.StatusTooManyRequests || body.ErrorCode == http.StatusTooManyRequests:
		c.Code, c.Retryable = RateLimited, true
	case status == http.StatusForbidden || body.ErrorCode == http.StatusForbidden:
		if strings.Contains(desc, "file") {
			c.Code = FileUnavailable
		} else {
			c.Code, c.PausesProvider = TargetForbidden, false
		}
	case status == http.StatusBadRequest || body.ErrorCode == http.StatusBadRequest:
		if strings.Contains(desc, "file") && (strings.Contains(desc, "not found") || strings.Contains(desc, "invalid")) {
			c.Code = FileUnavailable
		} else {
			c.Code = Transient
		}
	case status >= 500:
		c.Code, c.Retryable = Transient, true
	default:
		c.Code = Transient
	}
	return c
}

var _ = math.MaxInt64
