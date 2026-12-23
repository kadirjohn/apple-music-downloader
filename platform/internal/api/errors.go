// Package api is the platform's HTTP surface: JSON REST, SSE and the download route.
//
// Handlers only decode, authorize, call a service and encode. Business rules live in
// the service packages; every error a service returns is mapped here onto the
// documented HTTP status and a stable machine code.
package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/requests"
)

// APIError is the documented error envelope.
type APIError struct {
	Error struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Details map[string]any `json:"details,omitempty"`
	} `json:"error"`
	RequestID string `json:"request_id,omitempty"`
}

// writeJSON encodes v with the given status.
func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if id := requestIDFrom(r.Context()); id != "" {
		w.Header().Set("X-Request-Id", id)
	}
	w.WriteHeader(status)
	if v == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Default().Error("encode response", "error", err)
	}
}

// writeError emits a stable error envelope.
func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	writeErrorDetails(w, r, status, code, message, nil)
}

func writeErrorDetails(w http.ResponseWriter, r *http.Request, status int, code, message string, details map[string]any) {
	var body APIError
	body.Error.Code = code
	body.Error.Message = message
	body.Error.Details = details
	body.RequestID = requestIDFrom(r.Context())
	writeJSON(w, r, status, body)
}

// mapError converts a service error to (status, code, message).
func mapError(err error) (int, string, string) {
	if err == nil {
		return http.StatusOK, "", ""
	}
	if code, status := requests.ResolveError(err); code != "internal_error" || errors.Is(err, requests.ErrNotOwner) {
		return status, code, humanMessage(code)
	}
	switch {
	case errors.Is(err, db.ErrNotFound):
		return http.StatusNotFound, "not_found", humanMessage("not_found")
	case errors.Is(err, db.ErrStaleVersion):
		return http.StatusConflict, "stale_version", humanMessage("stale_version")
	case errors.Is(err, auth.ErrBadCredentials):
		return http.StatusUnauthorized, "bad_credentials", humanMessage("bad_credentials")
	case errors.Is(err, auth.ErrRateLimited):
		return http.StatusTooManyRequests, "too_many_attempts", humanMessage("too_many_attempts")
	case errors.Is(err, auth.ErrSuspended):
		return http.StatusForbidden, "account_suspended", humanMessage("account_suspended")
	case errors.Is(err, auth.ErrStaleSession):
		return http.StatusUnauthorized, "unauthenticated", humanMessage("unauthenticated")
	case errors.Is(err, auth.ErrInviteInvalid):
		return http.StatusBadRequest, "invite_invalid", humanMessage("invite_invalid")
	case errors.Is(err, auth.ErrUsernameTaken):
		return http.StatusConflict, "username_taken", humanMessage("username_taken")
	case errors.Is(err, delivery.ErrGrantNotFound):
		return http.StatusNotFound, "grant_not_found", humanMessage("grant_not_found")
	case errors.Is(err, delivery.ErrGrantExpired), errors.Is(err, delivery.ErrLocationExpired):
		return http.StatusGone, "grant_expired", humanMessage("grant_expired")
	case errors.Is(err, delivery.ErrGrantForbidden):
		return http.StatusForbidden, "forbidden", humanMessage("forbidden")
	case errors.Is(err, delivery.ErrRightsRevoked):
		return http.StatusForbidden, "rights_denied", humanMessage("rights_denied")
	case errors.Is(err, errBadRequest):
		return http.StatusBadRequest, "bad_request", humanMessage("bad_request")
	case errors.Is(err, errForbidden):
		return http.StatusForbidden, "forbidden", humanMessage("forbidden")
	case errors.Is(err, errTooLarge):
		return http.StatusRequestEntityTooLarge, "payload_too_large", humanMessage("payload_too_large")
	default:
		return http.StatusInternalServerError, "internal_error", humanMessage("internal_error")
	}
}

// humanMessage keeps user-facing copy stable and free of internals.
func humanMessage(code string) string {
	switch code {
	case "not_found", "grant_not_found":
		return "İstenen kayıt bulunamadı."
	case "unauthenticated":
		return "Oturum gerekli."
	case "bad_credentials":
		return "Kullanıcı adı veya parola hatalı."
	case "too_many_attempts":
		return "Çok fazla deneme. Lütfen biraz sonra tekrar deneyin."
	case "account_suspended":
		return "Hesap askıya alınmış."
	case "username_taken":
		return "Bu kullanıcı adı kullanılıyor."
	case "invite_invalid":
		return "Davet geçersiz veya süresi dolmuş."
	case "idempotency_conflict":
		return "Aynı anahtar farklı bir istekle kullanılmış."
	case "rights_denied":
		return "Bu içerik için erişim izni bulunmuyor."
	case "delivery_not_permitted":
		return "Bu teslim yöntemi hesabınız için etkin değil."
	case "active_limit_reached":
		return "Aynı anda açık talep sınırına ulaştınız. Önce mevcut taleplerinizden birini tamamlayın veya iptal edin."
	case "daily_limit_reached":
		return "Günlük talep sınırına ulaştınız. Sınır ertesi gün yenilenir."
	case "batch_too_large":
		return "Seçilen parça sayısı sınırı aşıyor."
	case "queue_capacity":
		return "Kuyruk kapasitesi dolu, lütfen sonra deneyin."
	case "profile_unavailable":
		return "Bu kalite profili bu parça için kullanılamıyor."
	case "maintenance":
		return "Yeni talepler bakım nedeniyle geçici olarak durduruldu."
	case "stale_version":
		return "Ayar başka bir oturumda değiştirildi; güncel değeri yükleyin."
	case "grant_expired":
		return "İndirme bağlantısının süresi doldu."
	case "forbidden":
		return "Bu işlem için yetkiniz yok."
	case "payload_too_large":
		return "Gönderilen veri çok büyük."
	case "bad_request":
		return "İstek doğrulanamadı."
	default:
		return "Beklenmeyen bir hata oluştu."
	}
}

var (
	errBadRequest = errors.New("bad request")
	errForbidden  = errors.New("forbidden")
	errTooLarge   = errors.New("too large")
)
