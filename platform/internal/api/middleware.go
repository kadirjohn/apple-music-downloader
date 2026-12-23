package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
)

type ctxKey int

const (
	ctxRequestID ctxKey = iota
	ctxPrincipal
	ctxSession
)

// SessionCookie is the session cookie name.
const SessionCookie = "platform_session"

// CSRFHeader is the double-submit header for mutations.
const CSRFHeader = "X-CSRF-Token"

func requestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(ctxRequestID).(string)
	return id
}

func principalFrom(ctx context.Context) *rbac.Principal {
	p, _ := ctx.Value(ctxPrincipal).(*rbac.Principal)
	return p
}

func sessionFrom(ctx context.Context) *auth.Session {
	s, _ := ctx.Value(ctxSession).(*auth.Session)
	return s
}

// withRequestID assigns a request id and emits a structured access log.
func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ids.New(ids.HTTPRequest)
		ctx := context.WithValue(r.Context(), ctxRequestID, id)
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r.WithContext(ctx))
		elapsed := time.Since(start).Milliseconds()
		s.log.Info("http",
			"request_id", id, "method", r.Method, "path", r.URL.Path,
			"status", sw.status, "elapsed_ms", elapsed)
		// Bounded in-memory tail for the admin logs endpoint. Paths only — no headers,
		// cookies, query strings or bodies — so the ring cannot leak a credential.
		s.recordAccess(logEntry{
			RequestID: id, Method: r.Method, Path: r.URL.Path,
			Status: sw.status, ElapsedMS: elapsed, At: start.UTC(),
		})
	})
}

// logEntry is one retained access-log row.
type logEntry struct {
	RequestID string    `json:"request_id"`
	Method    string    `json:"method"`
	Path      string    `json:"path"`
	Status    int       `json:"status"`
	ElapsedMS int64     `json:"elapsed_ms"`
	At        time.Time `json:"at"`
}

// accessRing holds the most recent access entries. A fixed-size ring keeps memory
// bounded regardless of traffic; logs are not durable, which is stated on the endpoint.
type accessRing struct {
	mu   sync.Mutex
	buf  []logEntry
	next int
	full bool
}

func (r *accessRing) add(e logEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.buf == nil {
		r.buf = make([]logEntry, 500)
	}
	r.buf[r.next] = e
	r.next++
	if r.next == len(r.buf) {
		r.next = 0
		r.full = true
	}
}

// tail returns up to limit entries, newest first.
func (r *accessRing) tail(limit int) []logEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 || limit > len(r.buf) {
		limit = len(r.buf)
	}
	size := r.next
	if r.full {
		size = len(r.buf)
	}
	out := make([]logEntry, 0, min(limit, size))
	for i := 0; i < size && i < limit; i++ {
		idx := r.next - 1 - i
		if idx < 0 {
			idx += len(r.buf)
		}
		if r.buf[idx].RequestID == "" {
			continue
		}
		out = append(out, r.buf[idx])
	}
	return out
}

func (s *Server) recordAccess(e logEntry) { s.access.add(e) }

// recentLogs returns the newest retained access entries.
func (s *Server) recentLogs(limit int) []logEntry { return s.access.tail(limit) }

type statusWriter struct {
	http.ResponseWriter
	status  int
	written bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.written {
		w.status = code
		w.written = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.written = true
	return w.ResponseWriter.Write(b)
}

// Flush forwards to the underlying writer (SSE needs it).
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// limitBody caps the request body size for JSON endpoints.
func limitBody(max int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, max)
			next.ServeHTTP(w, r)
		})
	}
}

// authenticate resolves the session cookie to a principal on every request.
// Unauthenticated requests proceed; requireAuth rejects them where needed.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(SessionCookie)
		if err != nil || cookie.Value == "" {
			next.ServeHTTP(w, r)
			return
		}
		p, sess, err := s.Auth.Authenticate(r.Context(), cookie.Value)
		if err != nil {
			// Stale or revoked session: clear the cookie so the SPA returns to login.
			s.clearSessionCookie(w)
			next.ServeHTTP(w, r)
			return
		}
		ctx := context.WithValue(r.Context(), ctxPrincipal, p)
		ctx = context.WithValue(ctx, ctxSession, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireAuth rejects anonymous requests.
func requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if principalFrom(r.Context()) == nil {
			writeError(w, r, http.StatusUnauthorized, "unauthenticated", humanMessage("unauthenticated"))
			return
		}
		next(w, r)
	}
}

// requirePerm enforces a permission key on a handler.
func requirePerm(perm rbac.Permission, next http.HandlerFunc) http.HandlerFunc {
	return requireAuth(func(w http.ResponseWriter, r *http.Request) {
		p := principalFrom(r.Context())
		if !p.Can(perm) {
			writeError(w, r, http.StatusForbidden, "forbidden", humanMessage("forbidden"))
			return
		}
		next(w, r)
	})
}

// requireCSRF enforces the double-submit CSRF token on state-changing methods.
func requireCSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		// API clients authenticate with a session cookie, so a same-site cookie plus a
		// matching header token is required for every mutation.
		sess := sessionFrom(r.Context())
		if sess == nil {
			next.ServeHTTP(w, r)
			return
		}
		header := r.Header.Get(CSRFHeader)
		if header == "" || subtleCompare(header, sess.CSRF) == false {
			writeError(w, r, http.StatusForbidden, "csrf_failed", "CSRF doğrulaması başarısız.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// subtleCompare is a constant-time string compare.
func subtleCompare(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// securityHeaders sets defensive response headers for every route.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		next.ServeHTTP(w, r)
	})
}

// clientKey derives a coarse throttle key from the remote address.
func clientKey(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}

var _ = slog.Default

// recoverPanics converts a handler panic into a 500 with the standard error envelope.
// Without it a single nil dereference drops the connection with no response, and the
// client cannot distinguish a server bug from a network failure — which also made
// missing wiring invisible in tests.
func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("handler panic",
					"request_id", requestIDFrom(r.Context()), "path", r.URL.Path,
					"panic", fmt.Sprint(rec))
				writeError(w, r, http.StatusInternalServerError, "internal_error",
					humanMessage("internal_error"))
			}
		}()
		next.ServeHTTP(w, r)
	})
}
