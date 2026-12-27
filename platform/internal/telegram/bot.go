// This file implements the bot's user-facing surface: command dispatch, the one-use
// account-link flow, and inline-keyboard callbacks.
//
// Everything here is driven by updates that have *already* been de-duplicated by
// Store.RecordUpdate, so a replayed update can never create a second request or a
// second link. The handler holds no state between updates; anything that must survive
// a restart lives in the database.

package telegram

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// CatalogSearch is the small slice of the catalog the bot needs.
type CatalogSearch interface {
	// SearchTracks returns up to limit results for a free-text query.
	SearchTracks(ctx context.Context, query string, limit int) ([]TrackResult, error)
}

// TrackResult is one catalog hit rendered to the user.
type TrackResult struct {
	TrackID   string
	Title     string
	Artist    string
	HasRights bool
}

// RequestAdmitter creates a request on the user's behalf. The bot only ever asks for
// telegram_first; it never invents a delivery mode.
type RequestAdmitter interface {
	AdmitFromBot(ctx context.Context, userID string, trackID string, profileID string,
		preference domain.DeliveryPreference) (requestID string, state string, err error)
}

// RequestSummary is one row of /queue and /myrequests output.
type RequestSummary struct {
	RequestID  string
	Title      string
	State      string
	Position   int
	ETASeconds int
}

// RequestLister reads and cancels the user's own requests.
type RequestLister interface {
	ListOwnRequests(ctx context.Context, userID string, states []domain.RequestState, limit int) ([]RequestSummary, error)
	CancelOwn(ctx context.Context, userID string, requestID string) error
}

// Handler processes one bot's updates.
type Handler struct {
	Store    *Store
	Catalog  CatalogSearch
	Requests RequestAdmitter
	Lister   RequestLister
	// Vault hashes Telegram identities and seals private chat ids.
	Hasher func(string) string
	Sealer func(string) (string, int, error)
	// BotUsername builds deep links in /link replies.
	BotUsername string
	// WebBaseURL is the public origin, used for download links.
	WebBaseURL string
	Now        func() time.Time
	// OnHandled counts handled updates by kind (optional).
	OnHandled func(kind string)
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now().UTC()
}

// Result is the outcome of processing one update, kept for tests and metrics.
type Result struct {
	State string // processed | ignored | failed
	Reply string // the text sent back, when any
}

// Handle processes one update exactly once.
func (h *Handler) Handle(ctx context.Context, botID domain.BotID, c Client, u Update) Result {
	kind := "unknown"
	switch {
	case u.Message != nil && strings.HasPrefix(strings.TrimSpace(u.Message.Text), "/"):
		kind = "command"
	case u.Message != nil:
		kind = "message"
	case u.CallbackQuery != nil:
		kind = "callback"
	}
	fresh, err := h.Store.RecordUpdate(ctx, botID, u.UpdateID, kind, h.now())
	if err != nil {
		return Result{State: "failed"}
	}
	if !fresh {
		// A replayed update: the first outcome stands, and the cursor may still advance.
		return Result{State: "processed"}
	}
	if h.OnHandled != nil {
		h.OnHandled(kind)
	}
	var res Result
	switch {
	case u.Message != nil:
		res = h.handleMessage(ctx, botID, c, u.Message)
	case u.CallbackQuery != nil:
		res = h.handleCallback(ctx, botID, c, u.CallbackQuery)
	default:
		res = Result{State: "ignored"}
	}
	_ = h.Store.FinishUpdate(ctx, botID, u.UpdateID, res.State)
	return res
}

const helpText = `Komutlar:
/search <ad> — katalogda ara
/queue, /status — bekleyen talepleriniz
/myrequests — talep geçmişiniz
/cancel <talep> — kendi talebinizi iptal edin
/link — web hesabınıza güvenli bağlantı
/privacy — veri kullanımı ve silme talebi
/help — bu mesaj`

func (h *Handler) handleMessage(ctx context.Context, botID domain.BotID, c Client, msg *Message) Result {
	text := strings.TrimSpace(msg.Text)
	// A personal command in a group would expose one person's history to the room, so
	// only the private chat gets an answer; group use is acknowledged and ignored.
	if msg.Chat.Type != "" && msg.Chat.Type != "private" {
		// The one exception is /link, which is meaningless in a group anyway.
		return Result{State: "ignored"}
	}
	if !strings.HasPrefix(text, "/") {
		return Result{State: "ignored"}
	}
	// Strip an @botname suffix Telegram appends in groups.
	cmd, arg := splitCommand(text)
	switch cmd {
	case "/start":
		// `/start link_<token>` is the deep-link form; a bare /start is a greeting.
		if strings.HasPrefix(arg, "link_") {
			return h.consumeLink(ctx, botID, c, msg, strings.TrimPrefix(arg, "link_"))
		}
		return h.say(ctx, c, msg, h.welcome(ctx, botID, msg))
	case "/link":
		if arg != "" {
			return h.consumeLink(ctx, botID, c, msg, arg)
		}
		return h.say(ctx, c, msg, h.linkPrompt(ctx, botID, msg))
	case "/help":
		return h.say(ctx, c, msg, helpText)
	case "/privacy":
		return h.say(ctx, c, msg, h.privacyText())
	case "/search":
		return h.search(ctx, c, msg, arg)
	case "/queue", "/status":
		return h.list(ctx, botID, c, msg, "Aktif talepleriniz:", []domain.RequestState{
			domain.RequestQueued, domain.RequestWaiting, domain.RequestProcessing,
			domain.RequestReady, domain.RequestDelivering})
	case "/myrequests":
		return h.list(ctx, botID, c, msg, "Talep geçmişiniz:", nil)
	case "/cancel":
		return h.cancel(ctx, botID, c, msg, arg)
	default:
		return h.say(ctx, c, msg, "Bilinmeyen komut. /help yazın.")
	}
}

func splitCommand(text string) (cmd, arg string) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return "", ""
	}
	cmd = fields[0]
	if i := strings.IndexByte(cmd, '@'); i > 0 {
		cmd = cmd[:i]
	}
	if len(fields) > 1 {
		arg = strings.Join(fields[1:], " ")
	}
	return strings.ToLower(cmd), strings.TrimSpace(arg)
}

// say sends text to the sender's private chat and echoes it for tests.
func (h *Handler) say(ctx context.Context, c Client, msg *Message, text string) Result {
	if c == nil {
		return Result{State: "failed", Reply: text}
	}
	target := Target{ChatID: msg.Chat.IDString()}
	if err := c.SendMessage(ctx, target, text); err != nil {
		return Result{State: "failed", Reply: text}
	}
	return Result{State: "processed", Reply: text}
}

func (h *Handler) welcome(ctx context.Context, botID domain.BotID, msg *Message) string {
	if h.linkFor(ctx, botID, msg) != nil {
		return fmt.Sprintf("Merhaba %s. Hesabınız bağlı.\n\n%s", firstName(msg), helpText)
	}
	return fmt.Sprintf("Merhaba %s.\n"+
		"Bu bot yalnızca web hesabınıza bağlandıktan sonra taleplerinizi gösterir. "+
		"Web arayüzünden bir bağlantı kodu alın, ardından /link <kod> yazın.\n\n%s",
		firstName(msg), helpText)
}

func firstName(msg *Message) string {
	if msg.From != nil && msg.From.FirstName != "" {
		return msg.From.FirstName
	}
	return "yolcu"
}

func (h *Handler) privacyText() string {
	return "Verileriniz:\n" +
		"• Telegram kimliğiniz yalnızca sizinle eşleştirmek için saklanır; ham kimlik yerine " +
		"anahtarlı özet tutulur.\n" +
		"• Sohbet kimliği şifreli saklanır.\n" +
		"• Ham mesaj içeriği kalıcı olarak tutulmaz.\n" +
		"Bağlantıyı kaldırmak için web arayüzünden \"Bağlantıyı kaldır\" kullanın. " +
		"Tüm verilerin silinmesi için web arayüzünden veri silme talebi oluşturabilirsiniz."
}

// linkPrompt answers /link from Telegram by telling the user where to get a code.
// Deliberately it does *not* mint a token: the token must originate from an
// authenticated web session, otherwise anyone could bind an identity to an account.
func (h *Handler) linkPrompt(ctx context.Context, botID domain.BotID, msg *Message) string {
	if h.linkFor(ctx, botID, msg) != nil {
		return "Hesabınız bu botta zaten bağlı. Kaldırmak için web arayüzünü kullanın."
	}
	base := h.WebBaseURL
	if base == "" {
		base = "web arayüzü"
	}
	return "Bağlamak için web arayüzünde Hesap sayfasından bir kod üretin, " +
		"sonra buraya /link <kod> yazın. (" + base + "/account)"
}

// consumeLink redeems a one-use token, binding the Telegram identity to the account
// that minted it.
func (h *Handler) consumeLink(ctx context.Context, botID domain.BotID, c Client,
	msg *Message, token string) Result {
	token = strings.TrimSpace(token)
	if token == "" || msg.From == nil {
		return h.say(ctx, c, msg, "Bağlantı kodu eksik. /link <kod> biçiminde yazın.")
	}
	userID, err := h.Store.ConsumeLinkToken(ctx, botID, token, h.now())
	if err != nil {
		return h.say(ctx, c, msg, "Kod geçersiz, süresi dolmuş veya daha önce kullanılmış. "+
			"Web arayüzünden yeni bir kod alın.")
	}
	if _, err := h.Store.LinkIdentity(ctx, userID, botID, msg.From.ID, msg.Chat.IDString(),
		h.Hasher, h.Sealer, h.now()); err != nil {
		return h.say(ctx, c, msg, "Bu Telegram hesabı başka bir kullanıcıya bağlı. "+
			"Tarayıcıda Hesap sayfasından bağlantıyı kaldırın.")
	}
	return h.say(ctx, c, msg, "Hesabınız bağlandı. Artık /queue ve /myrequests kullanabilirsiniz.")
}

// linkFor resolves the caller's active link, or nil.
func (h *Handler) linkFor(ctx context.Context, botID domain.BotID, msg *Message) *Link {
	if msg.From == nil || h.Hasher == nil || h.Store == nil {
		return nil
	}
	l, err := h.Store.LinkForIdentity(ctx, botID, msg.From.ID, h.Hasher)
	if err != nil {
		return nil
	}
	return &l
}

func (h *Handler) search(ctx context.Context, c Client, msg *Message, query string) Result {
	if query == "" {
		return h.say(ctx, c, msg, "Aramak için: /search <parça adı>")
	}
	if h.Catalog == nil {
		return h.say(ctx, c, msg, "Arama şu an kullanılamıyor.")
	}
	rows, err := h.Catalog.SearchTracks(ctx, query, 5)
	if err != nil {
		return h.say(ctx, c, msg, "Arama başarısız oldu.")
	}
	if len(rows) == 0 {
		return h.say(ctx, c, msg, "Sonuç bulunamadı.")
	}
	return h.say(ctx, c, msg, renderSearch(rows))
}

func renderSearch(results []TrackResult) string {
	var b strings.Builder
	b.WriteString("Sonuçlar:\n")
	for i, r := range results {
		fmt.Fprintf(&b, "%d. %s — %s", i+1, r.Title, r.Artist)
		if !r.HasRights {
			b.WriteString(" (hak yok)")
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// list renders the caller's own requests. An unlinked chat gets a prompt rather than an
// empty list, because "no requests" and "not linked" are different answers.
func (h *Handler) list(ctx context.Context, botID domain.BotID, c Client, msg *Message, title string,
	states []domain.RequestState) Result {
	userID := h.UserIDFor(ctx, botID, telegramUserIDOf(msg))
	if userID == "" {
		return h.say(ctx, c, msg, "Hesabınız bağlı değil. Web arayüzünden bağlantı kodunu alıp "+
			"/link <kod> yazın.")
	}
	if h.Lister == nil {
		return h.say(ctx, c, msg, "Talep listesi şu an kullanılamıyor.")
	}
	rows, err := h.Lister.ListOwnRequests(ctx, userID, states, 10)
	if err != nil {
		return h.say(ctx, c, msg, "Talepler okunamadı.")
	}
	return h.say(ctx, c, msg, title+"\n"+renderRequests(rows))
}

func renderRequests(rows []RequestSummary) string {
	if len(rows) == 0 {
		return "Kayıt yok."
	}
	var b strings.Builder
	for _, r := range rows {
		fmt.Fprintf(&b, "• %s — %s", r.Title, r.State)
		if r.Position > 0 {
			fmt.Fprintf(&b, " (sıra %d, ~%ds)", r.Position, r.ETASeconds)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (h *Handler) cancel(ctx context.Context, botID domain.BotID, c Client, msg *Message, arg string) Result {
	if arg == "" {
		return h.say(ctx, c, msg, "İptal için: /cancel <talep kimliği>")
	}
	userID := h.UserIDFor(ctx, botID, telegramUserIDOf(msg))
	if userID == "" {
		return h.say(ctx, c, msg, "Hesabınız bağlı değil.")
	}
	if h.Lister == nil {
		return h.say(ctx, c, msg, "İptal şu an kullanılamıyor.")
	}
	if err := h.Lister.CancelOwn(ctx, userID, arg); err != nil {
		// Never reveal whether the request exists but belongs to someone else.
		return h.say(ctx, c, msg, "Talep iptal edilemedi.")
	}
	return h.say(ctx, c, msg, "Talep iptal edildi.")
}

// handleCallback answers an inline-keyboard press. The callback data is an opaque
// token, not an id: the store resolves it scoped to this bot and user.
func (h *Handler) handleCallback(ctx context.Context, botID domain.BotID, c Client, q *CallbackQuery) Result {
	if c == nil {
		return Result{State: "failed"}
	}
	// Acknowledge immediately; heavy work belongs on the queue, and Telegram requires a
	// fast answerCallbackQuery.
	_ = c.AnswerCallback(ctx, q.ID, "")
	if q.Message == nil {
		return Result{State: "ignored"}
	}
	action, payload := splitCallback(q.Data)
	switch action {
	case "cancel":
		userID := h.UserIDFor(ctx, botID, q.From.ID)
		if userID == "" {
			return Result{State: "ignored"}
		}
		if h.Lister != nil {
			_ = h.Lister.CancelOwn(ctx, userID, payload)
		}
		return h.say(ctx, c, q.Message, "Talep iptal edildi.")
	case "refresh":
		return h.list(ctx, botID, c, q.Message, "Aktif talepleriniz:", []domain.RequestState{
			domain.RequestQueued, domain.RequestWaiting, domain.RequestProcessing,
			domain.RequestReady, domain.RequestDelivering})
	default:
		return Result{State: "ignored"}
	}
}

func splitCallback(data string) (action, payload string) {
	if i := strings.IndexByte(data, ':'); i > 0 {
		return data[:i], data[i+1:]
	}
	return data, ""
}

// UserIDFor resolves the platform user bound to a Telegram identity on this bot.
func (h *Handler) UserIDFor(ctx context.Context, botID domain.BotID, telegramUserID int64) string {
	if h.Hasher == nil || h.Store == nil {
		return ""
	}
	l, err := h.Store.LinkForIdentity(ctx, botID, telegramUserID, h.Hasher)
	if err != nil {
		return ""
	}
	return l.UserID
}

// telegramUserIDOf returns the sender's Telegram id, or 0 when absent.
func telegramUserIDOf(msg *Message) int64 {
	if msg == nil || msg.From == nil {
		return 0
	}
	return msg.From.ID
}
