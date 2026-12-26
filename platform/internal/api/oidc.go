package api

import (
	"errors"
	"net/http"

	"github.com/kadirjohn/amdl-platform/internal/auth"
)

// OIDCTxCookie binds an in-flight OIDC authorization transaction to the browser that
// initiated it, preventing login CSRF on /auth/oidc/callback.
const OIDCTxCookie = "platform_oidc_tx"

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
	authURL, cookieToken, err := s.OIDC.StartAuth(r.Context(), r.URL.Query().Get("next"))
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
