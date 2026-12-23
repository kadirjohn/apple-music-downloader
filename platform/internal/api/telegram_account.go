package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

func (s *Server) telegramAccountRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/platform/v1/me/telegram",
		requireAuth(s.handleMyTelegram))
	mux.HandleFunc("POST /api/platform/v1/me/telegram/link",
		requirePerm(rbac.PermDeliveryTelegram, s.handleTelegramLink))
	mux.HandleFunc("POST /api/platform/v1/me/telegram/unlink",
		requirePerm(rbac.PermDeliveryTelegram, s.handleTelegramUnlink))
}

// handleMyTelegram lists the caller's active links and the bots available to link to.
func (s *Server) handleMyTelegram(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		writeError(w, r, http.StatusUnauthorized, "unauthenticated", humanMessage("unauthenticated"))
		return
	}
	links := make([]map[string]any, 0, 2)
	if s.TelegramStore != nil {
		rows, err := s.TelegramStore.LinksForUser(r.Context(), domain.UserID(p.UserID))
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		for _, l := range rows {
			links = append(links, map[string]any{
				"link_id": l.ID, "bot_id": l.BotID, "consented_at": l.ConsentedAt,
			})
		}
	}
	bots := make([]map[string]any, 0, 2)
	if s.TelegramStore != nil {
		list, err := s.TelegramStore.ListBots(r.Context())
		if err == nil {
			for _, b := range list {
				if !b.Enabled || b.Status != "active" {
					continue
				}
				bots = append(bots, map[string]any{
					"bot_id": b.ID, "username": b.Username, "display_name": b.DisplayName,
				})
			}
		}
	}
	writeJSON(w, r, http.StatusOK, map[string]any{
		"links": links, "bots": bots, "vault_configured": s.Vault != nil,
	})
}

// handleTelegramLink mints a one-use token for the authenticated user.
//
// The token is only ever created from an authenticated web session: if Telegram could
// mint one, anyone who found the bot could bind their identity to someone else's
// account.
func (s *Server) handleTelegramLink(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		writeError(w, r, http.StatusUnauthorized, "unauthenticated", humanMessage("unauthenticated"))
		return
	}
	if s.TelegramStore == nil || s.Vault == nil {
		writeError(w, r, http.StatusServiceUnavailable, "not_ready",
			"Telegram bağlantısı için bot ve anahtar yapılandırması gerekli.")
		return
	}
	var in struct {
		BotID string `json:"bot_id"`
	}
	_ = decodeJSON(r, &in)
	botID := domain.BotID(strings.TrimSpace(in.BotID))
	if botID == "" {
		// Default to the first enabled bot, so the UI does not have to know the id.
		list, err := s.TelegramStore.ListBots(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		for _, b := range list {
			if b.Enabled && b.Status == "active" {
				botID = b.ID
				break
			}
		}
		if botID == "" {
			writeError(w, r, http.StatusNotFound, "no_bot", "Bağlanılabilir bot yok.")
			return
		}
	}
	bot, err := s.TelegramStore.BotByID(r.Context(), botID)
	if err != nil {
		writeError(w, r, http.StatusNotFound, "not_found", humanMessage("not_found"))
		return
	}
	token, err := s.TelegramStore.CreateLinkToken(r.Context(), domain.UserID(p.UserID), botID, bot.Username, s.Now())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "telegram.link_token", "bot", string(botID))
	writeJSON(w, r, http.StatusCreated, map[string]any{
		"bot_id": token.BotID, "token": token.Token, "deep_link": token.DeepLink,
		"expires_at": token.ExpiresAt,
		// The command form is what a user pastes if they cannot follow the deep link.
		"command": "/link " + token.Token,
	})
}

// handleTelegramUnlink revokes the caller's links, optionally for one bot.
func (s *Server) handleTelegramUnlink(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p == nil {
		writeError(w, r, http.StatusUnauthorized, "unauthenticated", humanMessage("unauthenticated"))
		return
	}
	if s.TelegramStore == nil {
		writeError(w, r, http.StatusServiceUnavailable, "not_ready", humanMessage("not_ready"))
		return
	}
	var in struct {
		BotID string `json:"bot_id"`
	}
	_ = decodeJSON(r, &in)
	n, err := s.TelegramStore.Unlink(r.Context(), domain.UserID(p.UserID),
		domain.BotID(strings.TrimSpace(in.BotID)), s.Now())
	if errors.Is(err, telegram.ErrNotLinked) {
		writeError(w, r, http.StatusNotFound, "not_found", "Etkin bağlantı yok.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "telegram.unlink", "user", p.UserID)
	writeJSON(w, r, http.StatusOK, map[string]any{"revoked": n})
}
