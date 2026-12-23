// Package telegram implements the official Bot API adapter: typed client, bot/target
// management, update handling and native media delivery.
package telegram

import (
	"context"
	"errors"
	"strconv"
	"time"
)

// BotInfo identifies a bot from getMe. The numeric ID is the stable identity; the
// username can change and must never be used as a key.
type BotInfo struct {
	ID        int64
	Username  string
	FirstName string
	IsBot     bool
}

// ChatInfo describes a chat from getChat.
type ChatInfo struct {
	ID              int64  `json:"id"`
	Type            string `json:"type"` // private | group | supergroup | channel
	Title           string `json:"title,omitempty"`
	Username        string `json:"username,omitempty"`
	MigrateToChatID int64  `json:"migrate_to_chat_id,omitempty"`
}

// IDString renders the chat id the way the Bot API takes it in a parameter.
func (c ChatInfo) IDString() string { return strconv.FormatInt(c.ID, 10) }

// Receipt is the outcome of a native send. Only MessageID is returned by copyMessage.
type Receipt struct {
	ChatID       string
	MessageID    int64
	FileID       string
	FileUniqueID string
	MediaKind    string // audio | document
	SizeBytes    int64
}

// AudioInput is a file to send with sendAudio.
type AudioInput struct {
	Filename    string
	ContentType string
	Reader      ReadSeekCloser
	SizeBytes   int64
	DurationSec int
	Title       string
	Performer   string
	Caption     string
}

// DocumentInput is a file to send with sendDocument (FLAC and other formats).
type DocumentInput struct {
	Filename    string
	ContentType string
	Reader      ReadSeekCloser
	SizeBytes   int64
	Caption     string
}

// ReadSeekCloser is what multipart upload needs.
type ReadSeekCloser interface {
	Read(p []byte) (int, error)
	Seek(offset int64, whence int) (int64, error)
	Close() error
}

// Target is a resolved delivery destination.
type Target struct {
	ChatID   string
	ThreadID int64
	Purpose  string
}

// FileIDRef is a native cache reference used to resend without upload.
type FileIDRef struct {
	FileID string
	Kind   string
}

// Client is the Bot API surface the platform uses. Implementations must never be
// handed credentials by callers; the client is constructed already bound to a bot.
type Client interface {
	BaseURL() string
	GetMe(ctx context.Context) (BotInfo, error)
	GetChat(ctx context.Context, chatID string) (ChatInfo, error)
	SendAudio(ctx context.Context, target Target, in AudioInput) (Receipt, error)
	SendDocument(ctx context.Context, target Target, in DocumentInput) (Receipt, error)
	SendAudioByFileID(ctx context.Context, target Target, ref FileIDRef, caption string) (Receipt, error)
	SendDocumentByFileID(ctx context.Context, target Target, ref FileIDRef, caption string) (Receipt, error)
	CopyMessage(ctx context.Context, target Target, sourceChatID string, sourceMessageID int64) (int64, error)
	SendMessage(ctx context.Context, target Target, text string) error
	AnswerCallback(ctx context.Context, callbackID, text string) error
	GetUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]Update, error)
}

// Update is the subset of a Bot API update we consume. JSON tags let the in-memory
// fake server and the real client speak the same wire format.
type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message,omitempty"`
	CallbackQuery *CallbackQuery `json:"callback_query,omitempty"`
}

// Message is the subset of a Telegram message we consume.
type Message struct {
	MessageID int64    `json:"message_id"`
	Chat      ChatInfo `json:"chat"`
	From      *User    `json:"from,omitempty"`
	Text      string   `json:"text,omitempty"`
}

// User is a Telegram user.
type User struct {
	ID        int64  `json:"id"`
	Username  string `json:"username,omitempty"`
	FirstName string `json:"first_name,omitempty"`
	IsBot     bool   `json:"is_bot,omitempty"`
}

// CallbackQuery is an inline keyboard press.
type CallbackQuery struct {
	ID      string   `json:"id"`
	From    User     `json:"from"`
	Data    string   `json:"data,omitempty"`
	Message *Message `json:"message,omitempty"`
}

// Errors returned by the client (mapped to stable codes by errorx).
var (
	ErrNotConfigured = errors.New("telegram: client not configured")
	ErrBotMismatch   = errors.New("telegram: file_id belongs to a different bot")
)

// Error is a classified Bot API failure.
type Error struct {
	Code        int    // HTTP status or Bot API error_code
	Description string // redacted, bounded
	RetryAfter  time.Duration
	MigrateTo   int64
}

func (e *Error) Error() string { return "telegram: bot api error" }
