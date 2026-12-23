package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// FakeServer is an in-memory Bot API used by tests. It models the behaviours the
// platform depends on:
//
//   - file_ids are issued per bot; a file_id from bot A is rejected by bot B;
//   - a resent file_id produces a new message without re-uploading bytes;
//   - 429 responses carry parameters.retry_after;
//   - update ids are delivered once then confirmable via offset.
//
// It is never used in production paths.
type FakeServer struct {
	srv *httptest.Server

	mu      sync.Mutex
	bots    map[string]*fakeBot // by token
	files   map[string]fakeFile // file_id -> file
	updates []Update
	nextUpd int64
	nextMsg int64
	// FailNext injects a failure for the next matching method.
	failNext map[string]*Error

	// Counters for assertions.
	Uploads     atomic.Int64
	FileIDSends atomic.Int64
	Copies      atomic.Int64
	Messages    atomic.Int64
}

type fakeBot struct {
	ID       int64
	Username string
	// Inbox records messages the bot "sent" (chat -> message ids).
	Sent []fakeMessage
}

type fakeFile struct {
	BotID  int64
	FileID string
	Size   int64
	Kind   string
	ChatID int64
}

type fakeMessage struct {
	ChatID    int64
	MessageID int64
	FileID    string
	Kind      string
}

// NewFakeServer starts a fake Bot API.
func NewFakeServer() *FakeServer {
	f := &FakeServer{bots: map[string]*fakeBot{}, files: map[string]fakeFile{}, failNext: map[string]*Error{}, nextMsg: 100}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	return f
}

// URL is the base URL to hand to NewBotAPI.
func (f *FakeServer) URL() string { return f.srv.URL }

// Close shuts the server down.
func (f *FakeServer) Close() { f.srv.Close() }

// AddBot registers a bot token.
func (f *FakeServer) AddBot(token string, id int64, username string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bots[token] = &fakeBot{ID: id, Username: username}
}

// PushUpdate queues an update for getUpdates.
func (f *FakeServer) PushUpdate(u Update) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextUpd++
	u.UpdateID = f.nextUpd
	f.updates = append(f.updates, u)
}

// FailNext makes the next call to method return the given error.
func (f *FakeServer) FailNext(method string, e *Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failNext[method] = e
}

// SentCount returns how many messages a bot sent to a chat.
func (f *FakeServer) SentCount(token string, chatID int64) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	b := f.bots[token]
	if b == nil {
		return 0
	}
	n := 0
	for _, m := range b.Sent {
		if m.ChatID == chatID {
			n++
		}
	}
	return n
}

func (f *FakeServer) handle(w http.ResponseWriter, r *http.Request) {
	// Path is /bot<token>/<method>.
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2)
	if len(parts) != 2 || !strings.HasPrefix(parts[0], "bot") {
		http.Error(w, "bad path", http.StatusNotFound)
		return
	}
	token := strings.TrimPrefix(parts[0], "bot")
	method := parts[1]

	f.mu.Lock()
	bot := f.bots[token]
	fail := f.failNext[method]
	if fail != nil {
		delete(f.failNext, method)
	}
	f.mu.Unlock()
	if fail != nil {
		writeErr(w, fail)
		return
	}
	if bot == nil {
		writeErr(w, &Error{Code: http.StatusUnauthorized, Description: "Unauthorized"})
		return
	}

	switch method {
	case "getMe":
		writeOK(w, map[string]any{"id": bot.ID, "is_bot": true, "username": bot.Username, "first_name": bot.Username})
	case "getChat":
		chatID, _ := strconv.ParseInt(r.URL.Query().Get("chat_id"), 10, 64)
		writeOK(w, map[string]any{"id": chatID, "type": "channel", "title": "Fake Channel"})
	case "sendAudio", "sendDocument":
		f.handleSend(w, r, bot, method == "sendAudio")
	case "copyMessage":
		f.handleCopy(w, r, bot)
	case "sendMessage":
		chatID, _ := strconv.ParseInt(r.URL.Query().Get("chat_id"), 10, 64)
		f.Messages.Add(1)
		f.record(bot, chatID, "text", "")
		writeOK(w, map[string]any{"message_id": f.allocMsg(), "chat": map[string]any{"id": chatID}})
	case "answerCallbackQuery":
		writeOK(w, true)
	case "getUpdates":
		f.handleUpdates(w, r)
	default:
		writeErr(w, &Error{Code: 400, Description: "method not supported by fake"})
	}
}

func (f *FakeServer) handleSend(w http.ResponseWriter, r *http.Request, bot *fakeBot, audio bool) {
	kind := "document"
	field := "document"
	if audio {
		kind, field = "audio", "audio"
	}
	// A resend by file_id arrives as a URL query parameter.
	if fileID := r.URL.Query().Get(field); fileID != "" {
		f.mu.Lock()
		file, ok := f.files[fileID]
		f.mu.Unlock()
		if !ok {
			writeErr(w, &Error{Code: http.StatusBadRequest, Description: "Bad Request: invalid file_id"})
			return
		}
		if file.BotID != bot.ID {
			// The real API rejects a file_id issued to another bot.
			writeErr(w, &Error{Code: http.StatusBadRequest, Description: "Bad Request: wrong file identifier/HTTP URL specified"})
			return
		}
		f.FileIDSends.Add(1)
		chatID, _ := strconv.ParseInt(r.URL.Query().Get("chat_id"), 10, 64)
		f.mu.Lock()
		msg := fakeMessage{ChatID: chatID, MessageID: f.allocMsgLocked(), FileID: fileID, Kind: kind}
		bot.Sent = append(bot.Sent, msg)
		f.mu.Unlock()
		writeOK(w, mediaResult(msg, file))
		return
	}

	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeErr(w, &Error{Code: http.StatusBadRequest, Description: "Bad Request: no multipart"})
		return
	}
	file, hdr, err := r.FormFile(field)
	if err != nil {
		writeErr(w, &Error{Code: http.StatusBadRequest, Description: "Bad Request: no file"})
		return
	}
	defer file.Close()
	h := sha256.New()
	n, _ := io.Copy(h, file)
	sum := hex.EncodeToString(h.Sum(nil))
	f.Uploads.Add(1)
	fileID := fmt.Sprintf("file_%d_%s", bot.ID, sum[:12])
	chatID, _ := strconv.ParseInt(r.FormValue("chat_id"), 10, 64)
	f.mu.Lock()
	f.files[fileID] = fakeFile{BotID: bot.ID, FileID: fileID, Size: n, Kind: kind, ChatID: chatID}
	msg := fakeMessage{ChatID: chatID, MessageID: f.allocMsgLocked(), FileID: fileID, Kind: kind}
	bot.Sent = append(bot.Sent, msg)
	f.mu.Unlock()
	_ = hdr
	writeOK(w, mediaResult(msg, fakeFile{BotID: bot.ID, FileID: fileID, Size: n, Kind: kind}))
}

func mediaResult(m fakeMessage, file fakeFile) map[string]any {
	media := map[string]any{
		"file_id":        file.FileID,
		"file_unique_id": "uniq_" + file.FileID,
		"file_size":      file.Size,
	}
	out := map[string]any{
		"message_id": m.MessageID,
		"chat":       map[string]any{"id": m.ChatID},
	}
	if m.Kind == "audio" {
		out["audio"] = media
	} else {
		out["document"] = media
	}
	return out
}

func (f *FakeServer) handleCopy(w http.ResponseWriter, r *http.Request, bot *fakeBot) {
	f.Copies.Add(1)
	fromChat, _ := strconv.ParseInt(r.URL.Query().Get("from_chat_id"), 10, 64)
	msgID, _ := strconv.ParseInt(r.URL.Query().Get("message_id"), 10, 64)
	f.mu.Lock()
	// Copying from a chat the bot never sent to is a permission error.
	allowed := false
	for _, m := range bot.Sent {
		if m.ChatID == fromChat && m.MessageID == msgID {
			allowed = true
			break
		}
	}
	f.mu.Unlock()
	if !allowed {
		writeErr(w, &Error{Code: http.StatusBadRequest, Description: "Bad Request: message to copy not found"})
		return
	}
	writeOK(w, map[string]any{"message_id": f.allocMsg()})
}

func (f *FakeServer) handleUpdates(w http.ResponseWriter, r *http.Request) {
	offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Update
	for _, u := range f.updates {
		if offset == 0 || u.UpdateID >= offset {
			out = append(out, u)
		}
	}
	if out == nil {
		out = []Update{}
	}
	writeOK(w, out)
}

func (f *FakeServer) record(bot *fakeBot, chatID int64, kind, fileID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bot.Sent = append(bot.Sent, fakeMessage{ChatID: chatID, MessageID: f.allocMsgLocked(), Kind: kind, FileID: fileID})
}

func (f *FakeServer) allocMsg() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.allocMsgLocked()
}

func (f *FakeServer) allocMsgLocked() int64 {
	f.nextMsg++
	return f.nextMsg
}

func writeOK(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func writeErr(w http.ResponseWriter, e *Error) {
	code := e.Code
	if code < 400 {
		code = http.StatusBadRequest
	}
	params := map[string]any{}
	if e.RetryAfter > 0 {
		params["retry_after"] = int64(e.RetryAfter / time.Second)
	}
	if e.MigrateTo != 0 {
		params["migrate_to_chat_id"] = e.MigrateTo
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": false, "error_code": code, "description": e.Description, "parameters": params,
	})
}

// NewFakeClient returns a Client bound to the fake server for a token.
func (f *FakeServer) NewFakeClient(token string) *BotAPI {
	c, _ := NewBotAPI(ClientConfig{BaseURL: f.URL(), Token: token, HTTPClient: f.srv.Client()})
	return c
}

// Ensure the fake satisfies the interface at compile time.
var _ = context.Background

// Server exposes the underlying httptest server so tests can share its TLS client.
func (f *FakeServer) Server() *httptest.Server { return f.srv }
