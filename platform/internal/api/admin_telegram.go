package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/secrets"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
)

// WithTelegram configures the Telegram admin surface. It is optional: a deployment
// without a master key exposes no bot onboarding.
func (s *Server) WithTelegram(store *telegram.Store, vault *secrets.Vault,
	newClient func(token, baseURL string) (telegram.Client, error), localBaseURL string) {
	s.TelegramStore = store
	s.Vault = vault
	s.telegramClient = newClient
	s.telegramLocalBase = localBaseURL
}

func (s *Server) telegramRoutes(mux *http.ServeMux) {
	if s.TelegramStore == nil {
		return
	}
	mux.HandleFunc("GET /api/platform/v1/admin/telegram/bots", requirePerm(rbac.PermAdminTelegramConf, s.handleListBots))
	mux.HandleFunc("POST /api/platform/v1/admin/telegram/bots", requirePerm(rbac.PermAdminTelegramConf, s.handleCreateBot))
	mux.HandleFunc("PATCH /api/platform/v1/admin/telegram/bots/{bot_id}", requirePerm(rbac.PermAdminTelegramConf, s.handlePatchBot))
	mux.HandleFunc("POST /api/platform/v1/admin/telegram/bots/{bot_id}/rotate-token", requirePerm(rbac.PermAdminSecretsRotate, s.handleRotateToken))
	mux.HandleFunc("GET /api/platform/v1/admin/telegram/targets", requirePerm(rbac.PermAdminTelegramConf, s.handleListTargets))
	mux.HandleFunc("POST /api/platform/v1/admin/telegram/targets", requirePerm(rbac.PermAdminTelegramConf, s.handleCreateTarget))
	mux.HandleFunc("POST /api/platform/v1/admin/telegram/targets/{target_id}/verify", requirePerm(rbac.PermAdminTelegramConf, s.handleVerifyTarget))
	mux.HandleFunc("POST /api/platform/v1/admin/telegram/targets/{target_id}/test", requirePerm(rbac.PermAdminTelegramConf, s.handleTestTarget))
	mux.HandleFunc("GET /api/platform/v1/admin/telegram/routes", requirePerm(rbac.PermAdminTelegramConf, s.handleTelegramRoutes))
	mux.HandleFunc("PUT /api/platform/v1/admin/telegram/routes", requirePerm(rbac.PermAdminTelegramConf, s.handleTelegramRoutes))
	mux.HandleFunc("POST /api/platform/v1/admin/telegram/import-review", requirePerm(rbac.PermAdminTelegramConf, s.handleImportReview))
}

func (s *Server) handleListBots(w http.ResponseWriter, r *http.Request) {
	bots, err := s.TelegramStore.ListBots(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// Tokens are never returned; each bot reports only whether a secret is configured.
	writeJSON(w, r, http.StatusOK, map[string]any{"bots": bots})
}

type createBotInput struct {
	Token       string `json:"token"`
	DisplayName string `json:"display_name"`
	APIMode     string `json:"api_mode"`
	UpdateMode  string `json:"update_mode"`
}

// handleCreateBot validates the token with getMe before storing it encrypted. The
// caller's token is used exactly once and never echoed or logged.
func (s *Server) handleCreateBot(w http.ResponseWriter, r *http.Request) {
	var in createBotInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if strings.TrimSpace(in.Token) == "" {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Bot token zorunlu.")
		return
	}
	if in.APIMode == "" {
		in.APIMode = "cloud"
	}
	base := telegram.CloudBaseURL
	if in.APIMode == "local_bot_api" && s.telegramLocalBase != "" {
		base = s.telegramLocalBase
	}
	client, err := s.telegramClient(in.Token, base)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Bot istemcisi oluşturulamadı.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15e9)
	defer cancel()
	me, err := client.GetMe(ctx)
	if err != nil {
		// The upstream message is not forwarded; a stable code is.
		writeError(w, r, http.StatusBadGateway, "telegram_unreachable",
			"Telegram doğrulaması başarısız. Token'ı kontrol edin.")
		return
	}
	if !me.IsBot {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Bu token bir bota ait değil.")
		return
	}
	ciphertext, err := s.Vault.Seal(in.Token)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := s.Now()
	bot, err := s.TelegramStore.CreateBot(ctx, telegram.Bot{
		ID: domain.BotID(ids.New(ids.TelegramBot)), TelegramBotID: me.ID, Username: me.Username,
		DisplayName: orString(in.DisplayName, me.Username), APIMode: in.APIMode,
		UpdateMode: orString(in.UpdateMode, "polling"), Status: "active", Enabled: true,
		LastValidated: &now,
	}, ciphertext, s.Vault.KeyVersion())
	if err != nil {
		writeError(w, r, http.StatusConflict, "bot_exists", "Bu bot zaten kayıtlı.")
		return
	}
	s.audit(r, "telegram.bot.create", "telegram_bot", string(bot.ID))
	// Response deliberately omits the token entirely.
	writeJSON(w, r, http.StatusCreated, bot)
}

type patchBotInput struct {
	Enabled    *bool   `json:"enabled"`
	Status     *string `json:"status"`
	UpdateMode *string `json:"update_mode"`
}

func (s *Server) handlePatchBot(w http.ResponseWriter, r *http.Request) {
	var in patchBotInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if in.Status != nil {
		switch *in.Status {
		case "active", "auth_required", "disabled":
		default:
			writeError(w, r, http.StatusBadRequest, "bad_request", "Bilinmeyen durum.")
			return
		}
	}
	if in.UpdateMode != nil {
		switch *in.UpdateMode {
		case "polling", "webhook":
		default:
			writeError(w, r, http.StatusBadRequest, "bad_request", "Bilinmeyen güncelleme modu.")
			return
		}
	}
	id := domain.BotID(r.PathValue("bot_id"))
	if err := s.TelegramStore.UpdateBot(r.Context(), id, in.Enabled, in.Status, in.UpdateMode); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "telegram.bot.update", "telegram_bot", string(id))
	bot, err := s.TelegramStore.BotByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, bot)
}

type rotateTokenInput struct {
	Token string `json:"token"`
}

// handleRotateToken verifies the replacement token resolves to the SAME bot before
// swapping the ciphertext: a different bot identity needs a new bot record.
func (s *Server) handleRotateToken(w http.ResponseWriter, r *http.Request) {
	var in rotateTokenInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	id := domain.BotID(r.PathValue("bot_id"))
	bot, err := s.TelegramStore.BotByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	base := telegram.CloudBaseURL
	if bot.APIMode == "local_bot_api" && s.telegramLocalBase != "" {
		base = s.telegramLocalBase
	}
	client, err := s.telegramClient(in.Token, base)
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Token geçersiz.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15e9)
	defer cancel()
	me, err := client.GetMe(ctx)
	if err != nil {
		writeError(w, r, http.StatusBadGateway, "telegram_unreachable", "Telegram doğrulaması başarısız.")
		return
	}
	if me.ID != bot.TelegramBotID {
		writeError(w, r, http.StatusConflict, "bot_mismatch",
			"Bu token farklı bir bota ait. Ayrı bir bot kaydı oluşturun.")
		return
	}
	ciphertext, err := s.Vault.Seal(in.Token)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.TelegramStore.RotateToken(ctx, id, ciphertext, s.Vault.KeyVersion()); err != nil {
		s.serverError(w, r, err)
		return
	}
	now := s.Now()
	_ = s.TelegramStore.MarkValidated(ctx, id, now)
	s.audit(r, "telegram.bot.rotate_token", "telegram_bot", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{"bot_id": id, "rotated": true})
}

func (s *Server) handleListTargets(w http.ResponseWriter, r *http.Request) {
	botID := domain.BotID(r.URL.Query().Get("bot_id"))
	targets, err := s.TelegramStore.ListTargets(r.Context(), botID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"targets": targets})
}

type createTargetInput struct {
	BotID       string `json:"bot_id"`
	ChatID      string `json:"chat_id"`
	ThreadID    int64  `json:"thread_id"`
	Purpose     string `json:"purpose"`
	RightsScope string `json:"rights_scope"`
	// Route, when true, makes this target the destination for native delivery.
	Route bool `json:"route"`
}

// handleCreateTarget resolves the chat with getChat so the platform stores the stable
// numeric id and type rather than trusting operator-supplied text.
func (s *Server) handleCreateTarget(w http.ResponseWriter, r *http.Request) {
	var in createTargetInput
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	if in.ChatID == "" || in.BotID == "" {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Bot ve sohbet kimliği zorunlu.")
		return
	}
	bot, err := s.TelegramStore.BotByID(r.Context(), domain.BotID(in.BotID))
	if err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", "Bot bulunamadı.")
		return
	}
	client, err := s.resolveBotClient(r.Context(), bot)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15e9)
	defer cancel()
	chat, err := client.GetChat(ctx, in.ChatID)
	if err != nil {
		writeError(w, r, http.StatusBadGateway, "telegram_unreachable",
			"Sohbet doğrulanamadı. Botun sohbete erişimi olduğundan emin olun.")
		return
	}
	// A group upgraded to a supergroup reports the new id; never silently deliver to
	// the stale id.
	if chat.MigrateToChatID != 0 {
		writeErrorDetails(w, r, http.StatusConflict, "chat_migrated",
			"Sohbet bir üst gruba taşınmış; yeni kimliği kullanın.",
			map[string]any{"migrate_to_chat_id": chat.MigrateToChatID})
		return
	}
	now := s.Now()
	target, err := s.TelegramStore.CreateTarget(ctx, telegram.TargetRow{
		ID: domain.TargetID(ids.New(ids.Target)), BotID: bot.ID,
		ChatID: formatChatID(chat.ID), ChatType: chat.Type, ThreadID: in.ThreadID,
		DisplayName: chat.Title, Purpose: orString(in.Purpose, "native_media"),
		Enabled: true, RightsScope: in.RightsScope, LastVerified: &now,
	})
	if err != nil {
		writeError(w, r, http.StatusConflict, "target_exists", "Bu hedef zaten kayıtlı.")
		return
	}
	if in.Route {
		if err := s.TelegramStore.UpsertRoute(ctx, "route_native_"+string(target.ID),
			target.ID, in.RightsScope, 100, true); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.audit(r, "telegram.target.create", "telegram_target", string(target.ID))
	writeJSON(w, r, http.StatusCreated, target)
}

func (s *Server) handleVerifyTarget(w http.ResponseWriter, r *http.Request) {
	id := domain.TargetID(r.PathValue("target_id"))
	target, err := s.TelegramStore.TargetByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	bot, err := s.TelegramStore.BotByID(r.Context(), target.BotID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	client, err := s.resolveBotClient(r.Context(), bot)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15e9)
	defer cancel()
	_, chatErr := client.GetChat(ctx, target.ChatID)
	code := ""
	if chatErr != nil {
		code = "telegram_unreachable"
	}
	now := s.Now()
	if err := s.TelegramStore.VerifyTarget(ctx, id, code, now); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.audit(r, "telegram.target.verify", "telegram_target", string(id))
	writeJSON(w, r, http.StatusOK, map[string]any{"verified": chatErr == nil, "error_code": code})
}

// resolveBotClient decrypts a bot token and builds a client. The token never leaves
// this function.
func (s *Server) resolveBotClient(ctx context.Context, bot telegram.Bot) (telegram.Client, error) {
	var ciphertext string
	var keyVersion int
	if err := s.DB.SQL.QueryRowContext(ctx,
		`SELECT token_ciphertext, key_version FROM telegram_bots WHERE id = ?`, bot.ID).
		Scan(&ciphertext, &keyVersion); err != nil {
		return nil, err
	}
	token, err := s.Vault.Open(ciphertext)
	if err != nil {
		return nil, err
	}
	base := telegram.CloudBaseURL
	if bot.APIMode == "local_bot_api" && s.telegramLocalBase != "" {
		base = s.telegramLocalBase
	}
	return s.telegramClient(token, base)
}

func formatChatID(id int64) string {
	// Telegram chat ids are signed 64-bit and may be negative for channels/groups.
	return strconv.FormatInt(id, 10)
}

// handleTestTarget sends an explicit, one-off message so an operator can prove a target
// works before any real delivery depends on it. This is the only admin action that
// posts into a chat, so it is audited and clearly marked as a test in the message body.
func (s *Server) handleTestTarget(w http.ResponseWriter, r *http.Request) {
	id := domain.TargetID(r.PathValue("target_id"))
	target, err := s.TelegramStore.TargetByID(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	bot, err := s.TelegramStore.BotByID(r.Context(), target.BotID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	client, err := s.resolveBotClient(r.Context(), bot)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20e9)
	defer cancel()
	p := principalFrom(ctx)
	actor := ""
	if p != nil {
		actor = p.Username
	}
	text := fmt.Sprintf("AMDL Platform test mesajı (%s). Bu chat teslimat için kullanılabilir.",
		s.Now().UTC().Format(time.RFC3339))
	err = client.SendMessage(ctx, telegram.Target{ChatID: target.ChatID, ThreadID: target.ThreadID}, text)
	code := ""
	if err != nil {
		code = "telegram_send_failed"
	}
	_ = s.TelegramStore.VerifyTarget(ctx, id, code, s.Now())
	s.audit(r, "telegram.target.test", "telegram_target", string(id))
	if err != nil {
		writeJSON(w, r, http.StatusOK, map[string]any{
			"sent": false, "error_code": code, "actor": actor,
			"detail": "Telegram gönderimi başarısız; token, chat ve bot yetkisini kontrol edin."})
		return
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"sent": true})
}

// handleTelegramRoutes lists and replaces the native routing table.
func (s *Server) handleTelegramRoutes(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet || r.Method == "" {
		rows, err := s.TelegramStore.ListRoutes(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		writeJSON(w, r, http.StatusOK, map[string]any{"routes": rows})
		return
	}
	var in struct {
		Routes []struct {
			RouteID  string `json:"route_id"`
			TargetID string `json:"target_id"`
			Scope    string `json:"scope"`
			Priority int64  `json:"priority"`
			Enabled  bool   `json:"enabled"`
		} `json:"routes"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeError(w, r, http.StatusBadRequest, "bad_request", humanMessage("bad_request"))
		return
	}
	for _, rt := range in.Routes {
		if strings.TrimSpace(rt.TargetID) == "" {
			writeError(w, r, http.StatusBadRequest, "bad_request", "target_id zorunlu.")
			return
		}
		// A route to a target that does not exist would fail every delivery at send time,
		// so reject it now while the operator is looking.
		if _, err := s.TelegramStore.TargetByID(r.Context(), domain.TargetID(rt.TargetID)); err != nil {
			writeError(w, r, http.StatusBadRequest, "bad_request", "Hedef bulunamadı: "+rt.TargetID)
			return
		}
		routeID := rt.RouteID
		if routeID == "" {
			routeID = string(ids.New(ids.Route))
		}
		if err := s.TelegramStore.UpsertRoute(r.Context(), routeID, domain.TargetID(rt.TargetID),
			orStr(rt.Scope, "global"), rt.Priority, rt.Enabled); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.audit(r, "telegram.routes", "route", "batch")
	rows, _ := s.TelegramStore.ListRoutes(r.Context())
	writeJSON(w, r, http.StatusOK, map[string]any{"routes": rows})
}

// handleImportReview reports which existing native attachments are eligible for an
// authorized import. It is a read-only review step: nothing is imported until an
// operator explicitly confirms, and each row shows why it is or is not eligible.
func (s *Server) handleImportReview(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.SQL.QueryContext(r.Context(), `
		SELECT tgl.asset_id, tgl.bot_id, tgl.chat_id, tgl.message_id, tgl.health_state,
		       a.rights_policy_id, rp.status
		FROM telegram_locations tgl
		JOIN assets a ON a.id = tgl.asset_id
		LEFT JOIN rights_policies rp ON rp.id = a.rights_policy_id
		ORDER BY tgl.created_at DESC LIMIT 200`)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	defer rows.Close()
	items := make([]map[string]any, 0)
	for rows.Next() {
		var assetID, botID, chatID, health, policyID string
		var messageID int64
		var policyStatus sql.NullString
		if err := rows.Scan(&assetID, &botID, &chatID, &messageID, &health, &policyID, &policyStatus); err != nil {
			s.serverError(w, r, err)
			return
		}
		eligible := policyStatus.Valid && policyStatus.String == "approved" && health != "missing"
		reason := ""
		switch {
		case !policyStatus.Valid:
			reason = "no rights policy"
		case policyStatus.String != "approved":
			reason = "rights policy is " + policyStatus.String
		case health == "missing":
			reason = "attachment is missing"
		}
		items = append(items, map[string]any{
			"asset_id": assetID, "bot_id": botID, "chat_id": chatID, "message_id": messageID,
			"health": health, "rights_policy_id": policyID, "eligible": eligible, "reason": reason,
		})
	}
	writeJSON(w, r, http.StatusOK, map[string]any{"candidates": items})
}
