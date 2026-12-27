package api

import (
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/amdlengine"
	"github.com/kadirjohn/amdl-platform/internal/artwork"
	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/backup"
	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/ingest"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/metrics"
	"github.com/kadirjohn/amdl-platform/internal/providers/amdl"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/secrets"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/storage/objectstore"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// Server wires the API handlers to services. Every dependency is an interface-typed
// service or a concrete store; handlers never reach outside these fields.
type Server struct {
	DB            *db.DB
	Auth          *auth.Service
	OIDC          *auth.OIDCClient
	Catalog       *catalog.Service
	Artwork       *artwork.Service
	Requests      *requests.Service
	Grants        *delivery.GrantService
	Fallback      *delivery.FallbackService
	Events        *events.Store
	Hub           *events.Hub
	Maintenance   *maintenance.Service
	Metrics       *metrics.Service
	Limits        *workers.LimitEngine
	Backups       *backup.Service
	Staging       *ephemeral.Store
	Ingest        *ingest.Service
	AMDL          *amdl.Client
	Engine        *amdlengine.Client
	Log           *slog.Logger
	Now           func() time.Time
	WebDir        string
	SecureCookies bool
	// TrustedProxies are the reverse proxies whose X-Real-IP / X-Forwarded-For
	// headers name the client. Requests from any other address are keyed on the
	// connection itself, so a direct caller cannot pick its own throttle identity.
	TrustedProxies []netip.Prefix
	// WakeAcquisition nudges the acquisition worker after an operator action.
	WakeAcquisition func()
	// RemoteStore is the optional object store backing the Remote Web capability.
	RemoteStore       *objectstore.Store
	RemoteEndpoint    string
	RemoteBucket      string
	RemoteRegion      string
	RemoteConfigKnown bool
	// Guests is the workspace for unauthenticated visitors; GuestMain is its narrow
	// view of the platform database and GuestFiles the publisher that owns its bytes.
	Guests     GuestWorkspace
	GuestMain  GuestCatalog
	GuestFiles GuestFileStore
	// GuestLinks reports whether a visitor may bring a new song by its Apple Music link.
	// It only describes the deployment to the operator; GuestMain decides.
	GuestLinks bool
	// Progress reports live in-flight progress for running acquisition jobs.
	Progress *queue.ProgressTracker
	// PublicBase is the canonical origin for shareable links. It is deliberately not
	// derived from the request Host: a proxied request's Host is attacker-controlled.
	PublicBase string

	// TelegramStore, Vault and the client factory drive bot/target onboarding.
	TelegramStore     *telegram.Store
	Vault             *secrets.Vault
	telegramClient    func(token, baseURL string) (telegram.Client, error)
	telegramLocalBase string

	log    *slog.Logger
	access *accessRing
}

// NewServer constructs the server.
func NewServer(deps Server) *Server {
	tmp := deps
	s := &tmp
	if s.Log == nil {
		s.Log = slog.Default()
	}
	s.log = s.Log
	if s.Now == nil {
		s.Now = func() time.Time { return time.Now().UTC() }
	}
	if s.access == nil {
		s.access = &accessRing{}
	}
	return s
}

// Handler assembles the full middleware chain and routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Health + internal metrics.
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /metrics", s.handleMetrics)

	// Auth.
	mux.HandleFunc("GET /api/platform/v1/auth/providers", s.handleAuthProviders)
	mux.HandleFunc("GET /api/platform/v1/auth/oidc/start", s.handleOIDCStart)
	mux.HandleFunc("GET /auth/oidc/login", s.handleOIDCStart)
	mux.HandleFunc("GET /auth/oidc/callback", s.handleOIDCCallback)
	// Server-to-server IdP events; authenticated by HMAC, exempt from cookie CSRF.
	mux.HandleFunc("POST "+OIDCBackchannelPath, s.handleOIDCBackchannel)
	mux.HandleFunc("POST /api/platform/v1/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/platform/v1/auth/logout", requireAuth(s.handleLogout))
	mux.HandleFunc("GET /api/platform/v1/auth/me", s.handleMe)
	mux.HandleFunc("POST /api/platform/v1/auth/invite/accept", s.handleAcceptInvite)
	mux.HandleFunc("GET /api/platform/v1/auth/invite", s.handleInvitePreview)
	mux.HandleFunc("POST /api/platform/v1/auth/password/change", requireAuth(s.handleChangePassword))

	// Guest (unauthenticated) surface. These are registered individually rather than in
	// a group so the contract test can see each documented path literally.
	mux.HandleFunc("POST /api/platform/v1/guest/session", s.handleGuestSession)
	mux.HandleFunc("POST /api/platform/v1/guest/search", s.withGuest(true, s.handleGuestSearch))
	mux.HandleFunc("GET /api/platform/v1/guest/tracks/{track_id}", s.withGuest(false, s.handleGuestTrack))
	mux.HandleFunc("GET /api/platform/v1/guest/tracks/{track_id}/artwork", s.withGuest(false, s.handleGuestTrackArtwork))
	mux.HandleFunc("POST /api/platform/v1/guest/requests", s.withGuest(true, s.handleGuestCreateRequest))
	mux.HandleFunc("GET /api/platform/v1/guest/requests", s.withGuest(false, s.handleGuestListRequests))
	mux.HandleFunc("GET /api/platform/v1/guest/requests/{request_id}", s.withGuest(false, s.handleGuestGetRequest))
	mux.HandleFunc("POST /api/platform/v1/guest/requests/{request_id}/cancel", s.withGuest(true, s.handleGuestCancelRequest))
	mux.HandleFunc("POST /api/platform/v1/guest/requests/{request_id}/download-grant", s.withGuest(true, s.handleGuestGrant))
	mux.HandleFunc("GET /api/platform/v1/guest/downloads/{grant}", s.handleGuestDownload)
	mux.HandleFunc("HEAD /api/platform/v1/guest/downloads/{grant}", s.handleGuestDownload)

	// Admin access settings.
	mux.HandleFunc("GET /api/platform/v1/admin/settings/access",
		requirePerm(rbac.PermAdminUsersManage, s.handleAdminAccessGet))
	mux.HandleFunc("PUT /api/platform/v1/admin/settings/access",
		requirePerm(rbac.PermAdminUsersManage, s.handleAdminAccessPut))

	// Public status and catalog.
	mux.HandleFunc("GET /api/platform/v1/status", s.handleStatus)
	mux.HandleFunc("GET /api/platform/v1/catalog/search", requirePerm(rbac.PermCatalogRead, s.handleSearch))
	mux.HandleFunc("POST /api/platform/v1/catalog/resolve", requirePerm(rbac.PermCatalogRead, s.handleResolve))
	mux.HandleFunc("GET /api/platform/v1/catalog/tracks/{track_id}", requirePerm(rbac.PermCatalogRead, s.handleTrack))
	mux.HandleFunc("GET /api/platform/v1/catalog/tracks/{track_id}/artwork", requirePerm(rbac.PermCatalogRead, s.handleTrackArtwork))
	mux.HandleFunc("GET /api/platform/v1/catalog/tracks/{track_id}/profiles", requirePerm(rbac.PermCatalogRead, s.handleTrackProfiles))

	// Requests.
	mux.HandleFunc("POST /api/platform/v1/requests", requirePerm(rbac.PermRequestsCreate, s.handleCreateRequest))
	mux.HandleFunc("POST /api/platform/v1/requests/batch", requirePerm(rbac.PermRequestsCreate, s.handleCreateBatch))
	mux.HandleFunc("GET /api/platform/v1/requests", requirePerm(rbac.PermRequestsReadOwn, s.handleListRequests))
	mux.HandleFunc("GET /api/platform/v1/requests/{request_id}", requirePerm(rbac.PermRequestsReadOwn, s.handleGetRequest))
	mux.HandleFunc("POST /api/platform/v1/requests/{request_id}/cancel", requirePerm(rbac.PermRequestsCancelOwn, s.handleCancelRequest))
	mux.HandleFunc("POST /api/platform/v1/requests/{request_id}/fallback", requirePerm(rbac.PermRequestsCreate, s.handleFallback))
	mux.HandleFunc("GET /api/platform/v1/requests/{request_id}/deliveries", requirePerm(rbac.PermRequestsReadOwn, s.handleRequestDeliveries))
	mux.HandleFunc("POST /api/platform/v1/requests/{request_id}/download-grant", requirePerm(rbac.PermDeliveryWeb, s.handleDownloadGrant))

	// Downloads.
	mux.HandleFunc("GET /api/platform/v1/downloads/{grant}", s.handleDownload)
	mux.HandleFunc("HEAD /api/platform/v1/downloads/{grant}", s.handleDownload)

	// Account.
	mux.HandleFunc("GET /api/platform/v1/me/limits", requireAuth(s.handleMyLimits))
	mux.HandleFunc("POST /api/platform/v1/me/data-deletion-request", requireAuth(s.handleDataDeletion))

	// Events (SSE).
	mux.HandleFunc("GET /api/platform/v1/events", requireAuth(s.handleSSE))

	// Admin.
	s.adminRoutes(mux)
	s.ingestRoutes(mux)
	s.telegramAccountRoutes(mux)
	s.publicActionRoutes(mux)
	s.adminReadRoutes(mux)
	s.adminLibraryRoutes(mux)
	s.telegramRoutes(mux)
	s.remoteRoutes(mux)
	s.deliveryRoutes(mux)
	s.featureRoutes(mux)

	// SPA + static.
	mux.Handle("/", s.spaHandler())

	return s.withRequestID(securityHeaders(s.authenticate(requireCSRF(limitBody(1 << 20)(mux)))))
}

// spaHandler serves the built SPA, falling back to index.html only for non-API paths.
func (s *Server) spaHandler() http.Handler {
	if s.WebDir == "" {
		return http.NotFoundHandler()
	}
	fs := http.FileServer(http.Dir(s.WebDir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAPIPath(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		// A built file's name changes with its content, so a browser may keep it for good.
		// Everything else names those files and must be asked for again after an update.
		cache := "no-cache"
		if f, err := http.Dir(s.WebDir).Open(r.URL.Path); err == nil {
			f.Close()
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				cache = "public, max-age=31536000, immutable"
			}
		} else if strings.HasPrefix(r.URL.Path, "/assets/") {
			// A tab open since before an update. A page in place of its script would only
			// hide what happened.
			http.NotFound(w, r)
			return
		} else {
			// Missing static file -> index.html so client routing works.
			r.URL.Path = "/"
		}
		w.Header().Set("Cache-Control", cache)
		fs.ServeHTTP(w, r)
	})
}

func isAPIPath(p string) bool {
	return len(p) >= 4 && (p[:4] == "/api" || p == "/healthz" || p == "/readyz" || p == "/metrics")
}
