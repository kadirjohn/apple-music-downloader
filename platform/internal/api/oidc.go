package api

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/kadirjohn/amdl-platform/internal/auth"
)

// OIDCTxCookie binds an in-flight OIDC authorization transaction to the browser that
// initiated it, preventing login CSRF on /auth/oidc/callback.
const OIDCTxCookie = "platform_oidc_tx"

// OIDCBackchannelPath receives signed IdP back-channel events.
const OIDCBackchannelPath = "/auth/oidc/backchannel"

func (s *Server) handleAuthProviders(w http.ResponseWriter, r *http.Request) {
	if s.OIDC == nil {
		writeJSON(w, r, http.StatusOK, map[string]any{
			"oidcEnabled": false,
			"oidcLabel":   "",
		})
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"oidcEnabled": true,
		"oidcLabel":   s.OIDC.Label(),
	})
}

func (s *Server) handleOIDCStart(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.OIDC == nil {
		writeError(w, r, http.StatusNotFound, "not_found", humanMessage("not_found"))
		return
	}
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	authURL, cookieToken, err := s.OIDC.StartAuthWithProvider(r.Context(), r.URL.Query().Get("next"), provider)
	if err != nil {
		s.log.Warn("oidc start failed", "request_id", requestIDFrom(r.Context()), "reason", oidcErrorReason(err))
		http.Redirect(w, r, "/login?error=oidc_unavailable", http.StatusFound)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     OIDCTxCookie,
		Value:    cookieToken,
		Path:     "/",
		MaxAge:   600,
		HttpOnly: true,
		Secure:   s.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var cookieToken string
	if c, err := r.Cookie(OIDCTxCookie); err == nil {
		cookieToken = c.Value
	}
	// Always clear the transaction cookie on callback regardless of outcome.
	http.SetCookie(w, &http.Cookie{
		Name:     OIDCTxCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.SecureCookies,
		SameSite: http.SameSiteLaxMode,
	})

	if s.OIDC == nil {
		http.Redirect(w, r, "/login?error=oidc_unavailable", http.StatusFound)
		return
	}
	if providerErr := r.URL.Query().Get("error"); providerErr != "" {
		if providerErr == "access_denied" {
			http.Redirect(w, r, "/login?error=access_denied", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/login?error=oidc_failed", http.StatusFound)
		return
	}

	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	claims, nextPath, err := s.OIDC.CompleteAuth(r.Context(), state, code, cookieToken)
	if err != nil {
		s.log.Warn("oidc callback verification failed",
			"request_id", requestIDFrom(r.Context()),
			"reason", oidcErrorReason(err))
		http.Redirect(w, r, "/login?error=oidc_failed", http.StatusFound)
		return
	}

	res, err := s.Auth.LoginWithOIDC(r.Context(), claims, s.OIDC.AppID(), s.OIDC.OwnerSub())
	if err != nil {
		switch {
		case errors.Is(err, auth.ErrOIDCAccessDenied):
			s.log.Warn("oidc access denied", "request_id", requestIDFrom(r.Context()))
			http.Redirect(w, r, "/login?error=access_denied", http.StatusFound)
		case errors.Is(err, auth.ErrSuspended):
			s.log.Warn("oidc suspended account rejected", "request_id", requestIDFrom(r.Context()))
			http.Redirect(w, r, "/login?error=account_suspended", http.StatusFound)
		default:
			s.log.Error("oidc login failed", "request_id", requestIDFrom(r.Context()), "error", err)
			http.Redirect(w, r, "/login?error=oidc_failed", http.StatusFound)
		}
		return
	}

	s.setSessionCookie(w, res.SessionToken, res.ExpiresAt)
	http.Redirect(w, r, auth.SafeNextPath(nextPath), http.StatusFound)
}

// handleOIDCBackchannel applies a signed IdP event (session revocation, account
// disable/enable/delete, app or role change) to the linked local account.
func (s *Server) handleOIDCBackchannel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.OIDC == nil {
		writeError(w, r, http.StatusNotFound, "not_found", humanMessage("not_found"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, auth.BackchannelMaxBodyBytes+1))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if len(body) > auth.BackchannelMaxBodyBytes {
		writeError(w, r, http.StatusRequestEntityTooLarge, "payload_too_large", "İstek gövdesi çok büyük.")
		return
	}
	ev, err := s.OIDC.VerifyBackchannel(r.Header.Get("X-OIDC-Timestamp"), r.Header.Get("X-OIDC-Signature"), body)
	if err != nil {
		if errors.Is(err, auth.ErrBackchannelInvalid) {
			s.log.Warn("oidc backchannel rejected", "request_id", requestIDFrom(r.Context()), "reason", "invalid_payload")
			writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
			return
		}
		s.log.Warn("oidc backchannel rejected", "request_id", requestIDFrom(r.Context()), "reason", "unauthorized")
		writeError(w, r, http.StatusUnauthorized, "unauthenticated", humanMessage("unauthenticated"))
		return
	}
	if replayed, stale := s.OIDC.CheckBackchannelFreshness(ev); replayed || stale {
		s.log.Info("oidc backchannel skipped",
			"request_id", requestIDFrom(r.Context()),
			"event", ev.Event,
			"replayed", replayed,
			"stale", stale)
		writeJSON(w, r, http.StatusOK, map[string]any{"status": "ok", "matched": false, "replayed": replayed, "stale": stale})
		return
	}
	res, err := s.Auth.ApplyOIDCBackchannel(r.Context(), ev, s.OIDC.AppID(), s.OIDC.OwnerSub())
	if err != nil {
		s.log.Error("oidc backchannel apply failed", "request_id", requestIDFrom(r.Context()), "event", ev.Event, "error", err)
		writeError(w, r, http.StatusInternalServerError, "internal_error", humanMessage("internal_error"))
		return
	}
	s.OIDC.MarkBackchannelApplied(ev)
	s.log.Info("oidc backchannel applied",
		"request_id", requestIDFrom(r.Context()),
		"event", ev.Event,
		"matched", res.Matched,
		"owner", res.Owner,
		"action", res.Action,
		"revoked_sessions", res.RevokedSessions)
	writeJSON(w, r, http.StatusOK, map[string]any{"status": "ok", "matched": res.Matched})
}

func oidcErrorReason(err error) string {
	switch {
	case errors.Is(err, auth.ErrOIDCInvalidState):
		return "invalid_state"
	case errors.Is(err, auth.ErrOIDCDiscovery):
		return "discovery_failed"
	case errors.Is(err, auth.ErrOIDCExchange):
		return "token_exchange_failed"
	case errors.Is(err, auth.ErrOIDCTokenInvalid):
		return "id_token_invalid"
	default:
		return "unknown"
	}
}
