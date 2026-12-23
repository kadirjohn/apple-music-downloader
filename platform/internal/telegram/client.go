package telegram

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// CloudBaseURL is the only public Bot API base the platform will talk to.
const CloudBaseURL = "https://api.telegram.org"

// ClientConfig binds a typed client to one bot.
type ClientConfig struct {
	// BaseURL is either CloudBaseURL or an operator-configured internal local API.
	BaseURL string
	// Token is the bot token. It is used only in the request URL and is redacted
	// from every error.
	Token string
	// HTTPClient may be replaced in tests; defaults to a client with timeouts.
	HTTPClient *http.Client
	// MaxUploadBytes caps multipart bodies (50MB cloud / 2000MB local).
	MaxUploadBytes int64
}

// BotAPI is the real HTTP implementation of Client.
type BotAPI struct {
	base   string
	token  string
	client *http.Client
	maxUp  int64
}

// NewBotAPI validates the base URL and returns a client.
func NewBotAPI(cfg ClientConfig) (*BotAPI, error) {
	if cfg.Token == "" {
		return nil, ErrNotConfigured
	}
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = CloudBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("telegram: invalid base URL")
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Minute}
	}
	maxUp := cfg.MaxUploadBytes
	if maxUp <= 0 {
		// The cloud Bot API caps a new upload at 50 MB; a local Bot API server allows
		// up to 2000 MB. The caller selects the mode; this default is the cloud limit.
		maxUp = 50 << 20
	}
	if base == CloudBaseURL && maxUp > 50<<20 {
		// Never assume the cloud API accepts more than it documents.
		maxUp = 50 << 20
	}
	return &BotAPI{base: base, token: cfg.Token, client: hc, maxUp: maxUp}, nil
}

// BaseURL implements Client.
func (b *BotAPI) BaseURL() string { return b.base }

// botError is the Bot API envelope for failures.
type botError struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
	ErrorCode   int    `json:"error_code"`
	Parameters  struct {
		RetryAfter      int64 `json:"retry_after"`
		MigrateToChatID int64 `json:"migrate_to_chat_id"`
	} `json:"parameters"`
}

// classify converts a non-200 response into a typed *Error, never leaking the token.
func (b *BotAPI) classify(resp *http.Response, body []byte) error {
	var be botError
	_ = json.Unmarshal(body, &be)
	desc := be.Description
	if len(desc) > 256 {
		desc = desc[:256]
	}
	// Defensive: never allow the token to appear in a returned description.
	desc = strings.ReplaceAll(desc, b.token, "[redacted]")
	e := &Error{Code: resp.StatusCode, Description: desc}
	if e.Code == 0 {
		e.Code = be.ErrorCode
	}
	if be.Parameters.RetryAfter > 0 {
		e.RetryAfter = time.Duration(be.Parameters.RetryAfter) * time.Second
	}
	e.MigrateTo = be.Parameters.MigrateToChatID
	return e
}

func (b *BotAPI) endpoint(method string) string {
	return b.base + "/bot" + b.token + "/" + method
}

// call performs a JSON API call and decodes result into out.
func (b *BotAPI) call(ctx context.Context, method string, params url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.endpoint(method)+"?"+params.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return b.classify(resp, body)
	}
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return err
	}
	if !env.OK {
		return b.classify(resp, body)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}

// GetMe implements Client.
func (b *BotAPI) GetMe(ctx context.Context) (BotInfo, error) {
	var res struct {
		ID        int64  `json:"id"`
		IsBot     bool   `json:"is_bot"`
		Username  string `json:"username"`
		FirstName string `json:"first_name"`
	}
	if err := b.call(ctx, "getMe", url.Values{}, &res); err != nil {
		return BotInfo{}, err
	}
	return BotInfo{ID: res.ID, Username: res.Username, FirstName: res.FirstName, IsBot: res.IsBot}, nil
}

// GetChat implements Client.
func (b *BotAPI) GetChat(ctx context.Context, chatID string) (ChatInfo, error) {
	var res struct {
		ID       int64  `json:"id"`
		Type     string `json:"type"`
		Title    string `json:"title"`
		Username string `json:"username"`
	}
	if err := b.call(ctx, "getChat", url.Values{"chat_id": {chatID}}, &res); err != nil {
		return ChatInfo{}, err
	}
	return ChatInfo{ID: res.ID, Type: res.Type, Title: res.Title, Username: res.Username}, nil
}

// mediaResult is the subset of a Message returned by a send.
func (b *BotAPI) decodeSend(body []byte, kind string) (Receipt, error) {
	var env struct {
		OK     bool `json:"ok"`
		Result struct {
			MessageID int64 `json:"message_id"`
			Chat      struct {
				ID int64 `json:"id"`
			} `json:"chat"`
			Audio *struct {
				FileID       string `json:"file_id"`
				FileUniqueID string `json:"file_unique_id"`
				FileSize     int64  `json:"file_size"`
			} `json:"audio"`
			Document *struct {
				FileID       string `json:"file_id"`
				FileUniqueID string `json:"file_unique_id"`
				FileSize     int64  `json:"file_size"`
			} `json:"document"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return Receipt{}, err
	}
	r := Receipt{ChatID: strconv.FormatInt(env.Result.Chat.ID, 10), MessageID: env.Result.MessageID, MediaKind: kind}
	if env.Result.Audio != nil {
		r.FileID, r.FileUniqueID, r.SizeBytes = env.Result.Audio.FileID, env.Result.Audio.FileUniqueID, env.Result.Audio.FileSize
	}
	if env.Result.Document != nil {
		r.FileID, r.FileUniqueID, r.SizeBytes = env.Result.Document.FileID, env.Result.Document.FileUniqueID, env.Result.Document.FileSize
	}
	return r, nil
}

// SendAudio implements Client.
func (b *BotAPI) SendAudio(ctx context.Context, target Target, in AudioInput) (Receipt, error) {
	fields := map[string]string{"chat_id": target.ChatID, "title": in.Title, "performer": in.Performer}
	if in.Caption != "" {
		fields["caption"] = in.Caption
	}
	if in.DurationSec > 0 {
		fields["duration"] = strconv.Itoa(in.DurationSec)
	}
	return b.upload(ctx, "sendAudio", fields, "audio", in.Filename, in.ContentType, in.Reader, in.SizeBytes, "audio")
}

// SendDocument implements Client.
func (b *BotAPI) SendDocument(ctx context.Context, target Target, in DocumentInput) (Receipt, error) {
	fields := map[string]string{"chat_id": target.ChatID}
	if in.Caption != "" {
		fields["caption"] = in.Caption
	}
	return b.upload(ctx, "sendDocument", fields, "document", in.Filename, in.ContentType, in.Reader, in.SizeBytes, "document")
}

func (b *BotAPI) upload(ctx context.Context, method string, fields map[string]string,
	field, filename, contentType string, reader ReadSeekCloser, size int64, kind string) (Receipt, error) {
	if b.maxUp > 0 && size > b.maxUp {
		return Receipt{}, &Error{Code: http.StatusRequestEntityTooLarge,
			Description: fmt.Sprintf("file %d exceeds upload limit %d", size, b.maxUp)}
	}
	if _, err := reader.Seek(0, io.SeekStart); err != nil {
		return Receipt{}, err
	}
	// Stream the multipart body instead of assembling it in memory. A local Bot API
	// upload may be up to 2 GB; buffering it would OOM the container, which is exactly
	// the anti-pattern §8.2 forbids. The writer below emits the prologue and each part
	// as the HTTP client pulls it, and the file is streamed straight from the staged
	// file handle.
	body := newMultipartBody(fields, field, filename, contentType, reader, size)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint(method), body)
	if err != nil {
		return Receipt{}, err
	}
	req.Header.Set("Content-Type", body.contentType())
	// ContentLength lets the server and any proxy size the request up front; without it
	// the whole body would be sent chunked.
	if n, ok := body.contentLength(); ok {
		req.ContentLength = n
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return Receipt{}, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return Receipt{}, b.classify(resp, respBody)
	}
	return b.decodeSend(respBody, kind)
}

// multipartBody streams a multipart/form-data body with one file part without ever
// holding the file in memory. It implements io.ReadCloser so http.Client can stream it
// and so the underlying file is released on error paths.
type multipartBody struct {
	fields       map[string]string
	field        string
	filename     string
	contentType_ string
	file         io.Reader
	size         int64
	boundary     string

	state    int
	part     io.Reader // current source for the prologue segment
	prologue []byte
	closing  []byte
	written  int64
}

func newMultipartBody(fields map[string]string, field, filename, contentType string,
	file io.Reader, size int64) *multipartBody {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// A predictable boundary is not a security hole on its own, but a failing CSPRNG
		// means the process is in an undefined state; use a stable marker rather than a
		// zero boundary.
		copy(b[:], []byte("amdlplatformbnd"))
	}
	boundary := hex.EncodeToString(b[:])

	// The prologue holds the text fields and the file part's header. The file's bytes are
	// never written here — only its header — so its size does not matter.
	var head bytes.Buffer
	mw := multipart.NewWriter(&head)
	_ = mw.SetBoundary(boundary)
	for k, v := range fields {
		if v != "" {
			_ = mw.WriteField(k, v)
		}
	}
	if _, err := mw.CreatePart(multipartHeader(field, filename, contentType)); err != nil {
		return nil
	}
	return &multipartBody{
		fields: fields, field: field, filename: filename, contentType_: contentType,
		file: file, size: size, boundary: boundary,
		prologue: head.Bytes(),
		closing:  []byte("\r\n--" + boundary + "--\r\n"),
	}
}

func (m *multipartBody) contentType() string {
	return "multipart/form-data; boundary=" + m.boundary
}

// contentLength reports the exact body length: the field prologue when it is known,
// the file size if the caller supplied it, and the closing delimiter.
func (m *multipartBody) contentLength() (int64, bool) {
	if m.size < 0 {
		return 0, false
	}
	return int64(len(m.prologue)) + m.size + int64(len(m.closing)), true
}

// Read streams prologue, file and closing delimiter in order.
func (m *multipartBody) Read(p []byte) (int, error) {
	for {
		switch m.state {
		case 0:
			m.part, m.state = bytes.NewReader(m.prologue), 1
		case 1:
			if len(p) > 0 {
				n, err := m.part.Read(p)
				if n > 0 {
					return n, nil
				}
				if err == io.EOF {
					m.part, m.state = m.file, 2
					continue
				}
				return 0, err
			}
		case 2:
			n, err := m.part.Read(p)
			if n > 0 {
				m.written += int64(n)
				return n, nil
			}
			if err == io.EOF {
				if m.size >= 0 && m.written != m.size {
					return 0, fmt.Errorf("telegram: file length mismatch: streamed %d, expected %d", m.written, m.size)
				}
				m.part, m.state = bytes.NewReader(m.closing), 3
				continue
			}
			return 0, err
		case 3:
			n, err := m.part.Read(p)
			if n > 0 {
				return n, nil
			}
			if err == io.EOF {
				m.state = 4
			}
			return 0, err
		default:
			return 0, io.EOF
		}
	}
}

// Close releases the file handle. It is called by http.Client on both the success and
// the error path.
func (m *multipartBody) Close() error {
	if c, ok := m.file.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

var _ = hex.EncodeToString

// SendAudioByFileID implements Client (native cache hit, no upload).
func (b *BotAPI) SendAudioByFileID(ctx context.Context, target Target, ref FileIDRef, caption string) (Receipt, error) {
	params := url.Values{"chat_id": {target.ChatID}, "audio": {ref.FileID}}
	if caption != "" {
		params.Set("caption", caption)
	}
	return b.sendByFileID(ctx, "sendAudio", params, "audio")
}

// SendDocumentByFileID implements Client.
func (b *BotAPI) SendDocumentByFileID(ctx context.Context, target Target, ref FileIDRef, caption string) (Receipt, error) {
	params := url.Values{"chat_id": {target.ChatID}, "document": {ref.FileID}}
	if caption != "" {
		params.Set("caption", caption)
	}
	return b.sendByFileID(ctx, "sendDocument", params, "document")
}

func (b *BotAPI) sendByFileID(ctx context.Context, method string, params url.Values, kind string) (Receipt, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.endpoint(method)+"?"+params.Encode(), nil)
	if err != nil {
		return Receipt{}, err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return Receipt{}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return Receipt{}, b.classify(resp, body)
	}
	return b.decodeSend(body, kind)
}

// CopyMessage implements Client. Only the new message id is returned by Telegram.
func (b *BotAPI) CopyMessage(ctx context.Context, target Target, sourceChatID string, sourceMessageID int64) (int64, error) {
	var res struct {
		MessageID int64 `json:"message_id"`
	}
	err := b.call(ctx, "copyMessage", url.Values{
		"chat_id":      {target.ChatID},
		"from_chat_id": {sourceChatID},
		"message_id":   {strconv.FormatInt(sourceMessageID, 10)},
	}, &res)
	return res.MessageID, err
}

// SendMessage implements Client.
func (b *BotAPI) SendMessage(ctx context.Context, target Target, text string) error {
	params := url.Values{"chat_id": {target.ChatID}, "text": {text}, "disable_web_page_preview": {"true"}}
	return b.call(ctx, "sendMessage", params, nil)
}

// AnswerCallback implements Client.
func (b *BotAPI) AnswerCallback(ctx context.Context, callbackID, text string) error {
	return b.call(ctx, "answerCallbackQuery", url.Values{"callback_query_id": {callbackID}, "text": {text}}, nil)
}

// GetUpdates implements Client (long polling).
func (b *BotAPI) GetUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]Update, error) {
	params := url.Values{
		"timeout": {strconv.Itoa(int(timeout.Seconds()))},
		"offset":  {strconv.FormatInt(offset, 10)},
	}
	var raw []struct {
		UpdateID int64 `json:"update_id"`
		Message  *struct {
			MessageID int64  `json:"message_id"`
			Text      string `json:"text"`
			Chat      struct {
				ID       int64  `json:"id"`
				Type     string `json:"type"`
				Title    string `json:"title"`
				Username string `json:"username"`
			} `json:"chat"`
			From *struct {
				ID        int64  `json:"id"`
				Username  string `json:"username"`
				FirstName string `json:"first_name"`
				IsBot     bool   `json:"is_bot"`
			} `json:"from"`
		} `json:"message"`
		CallbackQuery *struct {
			ID   string `json:"id"`
			Data string `json:"data"`
			From struct {
				ID        int64  `json:"id"`
				Username  string `json:"username"`
				FirstName string `json:"first_name"`
			} `json:"from"`
		} `json:"callback_query"`
	}
	if err := b.call(ctx, "getUpdates", params, &raw); err != nil {
		return nil, err
	}
	out := make([]Update, 0, len(raw))
	for _, u := range raw {
		up := Update{UpdateID: u.UpdateID}
		if u.Message != nil {
			m := &Message{MessageID: u.Message.MessageID, Text: u.Message.Text,
				Chat: ChatInfo{ID: u.Message.Chat.ID, Type: u.Message.Chat.Type,
					Title: u.Message.Chat.Title, Username: u.Message.Chat.Username}}
			if u.Message.From != nil {
				m.From = &User{ID: u.Message.From.ID, Username: u.Message.From.Username,
					FirstName: u.Message.From.FirstName, IsBot: u.Message.From.IsBot}
			}
			up.Message = m
		}
		if u.CallbackQuery != nil {
			up.CallbackQuery = &CallbackQuery{ID: u.CallbackQuery.ID, Data: u.CallbackQuery.Data,
				From: User{ID: u.CallbackQuery.From.ID, Username: u.CallbackQuery.From.Username,
					FirstName: u.CallbackQuery.From.FirstName}}
		}
		out = append(out, up)
	}
	return out, nil
}

// IsRateLimited reports whether err is a 429 with a retry delay.
func IsRateLimited(err error) (time.Duration, bool) {
	var e *Error
	if errors.As(err, &e) && e.Code == http.StatusTooManyRequests {
		return e.RetryAfter, true
	}
	return 0, false
}

// multipartHeader builds the multipart part header for a file field.
func multipartHeader(field, filename, contentType string) textproto.MIMEHeader {
	h := make(textproto.MIMEHeader, 2)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filename))
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	h.Set("Content-Type", contentType)
	return h
}
