// Package app wires every component into one process and owns its lifecycle.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/amdlengine"
	"github.com/kadirjohn/amdl-platform/internal/api"
	"github.com/kadirjohn/amdl-platform/internal/artwork"
	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/backup"
	"github.com/kadirjohn/amdl-platform/internal/cache"
	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/config"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/guest"
	"github.com/kadirjohn/amdl-platform/internal/guestadapter"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/ingest"
	"github.com/kadirjohn/amdl-platform/internal/limits"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/metrics"
	"github.com/kadirjohn/amdl-platform/internal/providers"
	"github.com/kadirjohn/amdl-platform/internal/providers/amdl"
	"github.com/kadirjohn/amdl-platform/internal/providers/fixture"
	"github.com/kadirjohn/amdl-platform/internal/providers/licensedremote"
	"github.com/kadirjohn/amdl-platform/internal/providers/upload"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/secrets"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/storage/objectstore"
	"github.com/kadirjohn/amdl-platform/internal/telegram"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// App is the assembled process.
type App struct {
	Cfg     config.Config
	Log     *slog.Logger
	DB      *db.DB
	Server  *api.Server
	httpSrv *http.Server
	staging *ephemeral.Store

	wake    chan struct{}
	acq     *workers.AcquisitionWorker
	deliver *workers.DeliveryWorker
	janitor *workers.Janitor
	health  *cache.Checker
	backups *backup.Service
	sched   *queue.Scheduler
	amdl    *amdl.Client

	// Telegram update processing.
	botHandler  *telegram.Handler
	botResolver *workers.VaultBotResolver
	tgStore     *telegram.Store

	closeOnce sync.Once
}

// New builds the app, opening the database and running bootstrap.
func New(ctx context.Context, cfg config.Config, log *slog.Logger) (*App, error) {
	if log == nil {
		log = slog.Default()
	}
	d, mig, err := db.Open(ctx, cfg.DBPath)
	if err != nil {
		return nil, err
	}
	log.Info("database ready", "schema_version", mig.Version, "applied", mig.Applied)

	vault, err := secrets.NewVault(cfg.MasterKey, 1)
	if err != nil && cfg.Env == config.EnvProduction {
		return nil, err
	}

	authSvc := auth.NewService(d, cfg.SessionTTL, log)
	authSvc.SetDefaultLimits(domain.UserLimits{
		DailyRequestLimit: cfg.DefaultUserDailyLimit,
		MaxActiveRequests: cfg.DefaultUserActiveLimit,
		MaxBatchTracks:    cfg.DefaultBatchMaxTracks,
	})
	if ok, err := authSvc.Bootstrap(ctx, cfg.BootstrapOwnerUser, cfg.BootstrapOwnerPassword); err != nil {
		return nil, fmt.Errorf("bootstrap owner: %w", err)
	} else if ok {
		log.Info("bootstrap owner created")
	}

	var oidcClient *auth.OIDCClient
	if cfg.OIDCEnabled {
		oidcClient, err = auth.NewOIDCClient(auth.OIDCConfig{
			Issuer:       cfg.OIDCIssuer,
			ClientID:     cfg.OIDCClientID,
			ClientSecret: cfg.OIDCClientSecret,
			RedirectURL:  cfg.OIDCRedirectURL,
			Label:        cfg.OIDCLabel,
			OwnerSubFile: cfg.OIDCOwnerSubFile,
		})
		if err != nil {
			return nil, fmt.Errorf("configure oidc: %w", err)
		}
		log.Info("oidc sso enabled", "issuer", oidcClient.Issuer(), "client_id", cfg.OIDCClientID)
	}

	staging, err := ephemeral.NewStore(cfg.TmpDir, cfg.MaxStagingBytes, cfg.MaxStagingFileBytes)
	if err != nil {
		return nil, err
	}

	wake := make(chan struct{}, 1)
	wakeFn := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}

	eventStore := events.NewStore(d)
	hub := events.NewHub()
	emitter := &events.Emitter{Store: eventStore, Hub: hub}
	maintSvc := &maintenance.Service{DB: d, Now: utcNow}
	// Maintenance changes are public information (the status banner) and must reach
	// every connected client without a reload.
	maintSvc.OnChange = func(ctx context.Context, st maintenance.State) {
		ev := events.AdminEvent("maintenance_changed", "settings", "maintenance",
			`{"mode":"`+string(st.Mode)+`","version":`+itoa(st.Version)+`}`)
		ev.AudienceScope = "public"
		if err := d.Tx(ctx, func(tx *sql.Tx) error {
			var err error
			ev, err = emitter.Record(ctx, tx, ev)
			return err
		}); err == nil {
			emitter.PublishAll(events.Pending{ev})
		}
	}
	sched := queue.NewScheduler(d, log)
	sched.Lease = cfg.LeaseDuration

	reqSvc := &requests.Service{
		DB: d, Now: utcNow, QueueCap: cfg.QueueCapacity, Wake: wakeFn,
		Defaults: domain.UserLimits{
			DailyRequestLimit: cfg.DefaultUserDailyLimit,
			MaxActiveRequests: cfg.DefaultUserActiveLimit,
			MaxBatchTracks:    cfg.DefaultBatchMaxTracks,
		},
		Maintenance: func(ctx context.Context) (domain.MaintenanceMode, error) {
			st, err := maintSvc.Current(ctx)
			return st.Mode, err
		},
	}

	// Providers: the fixture source is available only in development/test or when
	// explicitly enabled; production fails closed. The upload provider is always
	// registered — it serves bytes an operator supplied and holds no remote credential.
	fixtureEnabled := cfg.FixtureProviderEnabled || cfg.Env != config.EnvProduction
	uploadProvider := upload.New(staging)
	provList := []providers.Provider{fixture.Guarded(fixtureEnabled), uploadProvider}
	var engineImporter *amdlengine.Importer
	var engineClient *amdlengine.Client
	if cfg.AMDLProviderEnabled {
		var clientErr error
		engineClient, clientErr = amdlengine.NewClient(cfg.AMDLProviderURL, nil)
		if clientErr != nil {
			return nil, clientErr
		}
		engineProvider, providerErr := amdlengine.NewProvider(amdlengine.ProviderConfig{
			Client: engineClient, LibraryRoot: cfg.AMDLProviderLibraryRoot,
		})
		if providerErr != nil {
			return nil, providerErr
		}
		provList = append(provList, engineProvider)
		engineImporter = amdlengine.NewImporter(d, engineClient, cfg.AMDLProviderGuestDownloads)
	}
	// The authorized-remote source is optional: it exists only when an operator names an
	// origin they hold a license for.
	if cfg.LicensedRemoteBaseURL != "" {
		token := ""
		if cfg.LicensedRemoteTokenFile != "" {
			raw, terr := os.ReadFile(cfg.LicensedRemoteTokenFile)
			if terr != nil {
				return nil, fmt.Errorf("read licensed remote token: %w", terr)
			}
			token = strings.TrimSpace(string(raw))
		}
		lr, lerr := licensedremote.New(licensedremote.Config{
			BaseURL: cfg.LicensedRemoteBaseURL, Token: token,
			MaxBytes: cfg.LicensedRemoteMaxBytes, AllowPrivate: cfg.LicensedRemoteAllowPrivate,
		})
		if lerr != nil {
			return nil, lerr
		}
		provList = append(provList, lr)
		log.Info("licensed remote provider enabled", "origin", cfg.LicensedRemoteBaseURL)
	}
	registry := providers.NewRegistry(provList...)

	limitEngine := workers.NewLimitEngine(d, log, fixture.ID)
	limitEngine.Now = utcNow

	// Publishers for the storage capabilities the process can serve.
	ephem := &workers.EphemeralPublisher{DB: d, Staging: staging, TTL: cfg.EphemeralReadyTTL, RootRef: "staging"}
	ephem.Now = utcNow
	publishers := []workers.Publisher{ephem}
	var (
		libraryStore *ephemeral.Store
		objectStore  delivery.ObjectStore
	)
	if cfg.LibraryEnabled {
		lib, err := workers.NewLibraryPublisher(d, cfg.LibraryRoot, cfg.LibraryMaxBytes, cfg.MaxStagingFileBytes)
		if err != nil {
			return nil, err
		}
		// The library publisher copies verified bytes out of staging, so it needs the
		// same store the acquisition worker wrote them to. Leaving it nil made every
		// library placement fail with "publisher has no staging store configured".
		lib.Staging = staging
		lib.Now = utcNow
		publishers = append(publishers, lib)
		// Grants read library bytes from the library root, so the delivery layer needs
		// a store rooted there rather than at staging.
		libraryStore, err = ephemeral.NewStore(cfg.LibraryRoot, cfg.LibraryMaxBytes, cfg.MaxStagingFileBytes)
		if err != nil {
			return nil, err
		}
	}
	if cfg.RemoteStoreEnabled {
		ak, sk, err := objectstore.LoadCredentials(cfg.RemoteStoreCredentialsFile)
		if err != nil {
			return nil, err
		}
		osStore, err := objectstore.New(objectstore.Config{
			Endpoint: cfg.RemoteStoreEndpoint, Bucket: cfg.RemoteStoreBucket,
			Region: cfg.RemoteStoreRegion, AccessKey: ak, SecretKey: sk,
		})
		if err != nil {
			return nil, err
		}
		remote := &workers.RemotePublisher{DB: d, Staging: staging, Store: osStore,
			BackendID: "s3_primary", BucketRef: cfg.RemoteStoreBucket, Now: utcNow}
		publishers = append(publishers, remote)
		// Grants stream remote objects straight from the store; without this the
		// Remote Web capability could publish bytes and never deliver them.
		objectStore = osStore
	}

	// Native first-publish: uploads verified bytes and records the file_id that later
	// deliveries reuse. Only meaningful with a vault (bot tokens) present.
	var botResolver *workers.VaultBotResolver
	if vault != nil {
		botResolver = &workers.VaultBotResolver{DB: d, Vault: vault,
			LocalBaseURL: cfg.TelegramLocalBaseURL,
			NewClient: func(token, baseURL string) (telegram.Client, error) {
				return telegram.NewBotAPI(telegram.ClientConfig{BaseURL: baseURL, Token: token,
					MaxUploadBytes: 2000 << 20})
			}}
	}
	if botResolver != nil {
		publishers = append(publishers, &workers.TelegramPublisher{
			DB: d, Staging: staging, Bots: botResolver,
			Targets: &workers.RouteTargetResolver{DB: d}, Now: utcNow,
		})
	}

	guestRoot := cfg.GuestRoot
	if guestRoot == "" {
		guestRoot = filepath.Join(filepath.Dir(cfg.DBPath), "guest")
	}
	guestWS, err := guest.Open(filepath.Join(filepath.Dir(cfg.DBPath), "platform.guest.db"))
	if err != nil {
		return nil, fmt.Errorf("guest workspace: %w", err)
	}
	// Guest workspace: a separate SQLite file beside the platform database, so a backup
	// snapshot of member metadata can never contain a visitor's session or request.
	guestSrc := &guestadapter.Main{DB: d, Now: utcNow,
		LibraryEnabled: func() bool { return cfg.LibraryEnabled }}
	if cfg.AMDLProviderGuestDownloads {
		guestSrc.Importer = engineImporter
	}
	guestStore := guest.New(guestWS, guestSrc, utcNow)
	guestPublisher := &guestadapter.GuestPublisher{
		DB: d, Guests: guestStore, Root: guestRoot, MemberStaging: staging, Now: utcNow,
		ReadyTTL: func() time.Duration {
			settings, serr := d.AccessSettings(context.Background())
			if serr != nil || settings.GuestReadyTTLSeconds <= 0 {
				return 10 * time.Minute
			}
			return time.Duration(settings.GuestReadyTTLSeconds) * time.Second
		},
	}

	progressTracker := queue.NewProgressTracker()
	acq := &workers.AcquisitionWorker{
		DB: d, Logger: log, Sched: sched, Providers: registry, Staging: staging,
		Limits: limitEngine, Publishers: publishers, MaxFileBytes: cfg.MaxStagingFileBytes,
		GuestPublisher: guestPublisher, Progress: progressTracker,
		EphemeralTTL: cfg.EphemeralReadyTTL, Events: emitter, Now: utcNow, Wake: wake,
		Maintenance: func(ctx context.Context) (domain.MaintenanceMode, error) {
			st, err := maintSvc.Current(ctx)
			return st.Mode, err
		},
	}

	grantSvc := &delivery.GrantService{DB: d, Staging: staging, Library: libraryStore,
		Objects: objectStore, Events: emitter, GrantTTL: cfg.DownloadGrantTTL, MaxStream: cfg.StreamMaxDuration, Now: utcNow}

	fallbackSvc := &delivery.FallbackService{DB: d, Now: utcNow, Events: eventStore,
		// A failed native delivery must be able to produce a web copy from the
		// authorized source. Without this the request could only ever report
		// "unavailable" — it could never actually fall back.
		PrepareWeb: func(ctx context.Context, req domain.Request) (bool, error) {
			existing, err := db.CountActiveJobsForAsset(ctx, d.SQL, req.AssetID)
			if err != nil {
				return false, err
			}
			if existing > 0 {
				// A re-acquisition is already queued; the caller retries shortly.
				return true, nil
			}
			seq, err := db.NextEnqueueSequence(ctx, d.SQL)
			if err != nil {
				return false, err
			}
			if err := d.QueueFallbackAcquisition(ctx, req, domain.JobID(ids.New(ids.Job)), seq, utcNow()); err != nil {
				return false, err
			}
			return true, nil
		}}

	backupSvc, err := backup.NewService(d, cfg.BackupDir, buildVersion())
	if err != nil {
		return nil, err
	}
	backupSvc.Passphrase = cfg.BackupPassphrase
	if cfg.BackupOffsiteEnabled {
		if ak, sk, err := objectstore.LoadCredentials(cfg.RemoteStoreCredentialsFile); err == nil {
			if osStore, err := objectstore.New(objectstore.Config{
				Endpoint: cfg.RemoteStoreEndpoint, Bucket: cfg.RemoteStoreBucket,
				Region: cfg.RemoteStoreRegion, AccessKey: ak, SecretKey: sk,
			}); err == nil {
				backupSvc.Offsite = &backup.ObjectOffsite{Store: osStore, Prefix: "backups"}
			}
		} else {
			return nil, err
		}
	}

	var amdlClient *amdl.Client
	if cfg.AMDLDiagnosticsEnabled {
		amdlClient, err = amdl.New(cfg.AMDLBaseURL)
		if err != nil {
			return nil, err
		}
	}

	var tgStore *telegram.Store
	if vault != nil {
		tgStore = telegram.NewStore(d)
	}
	catalogSvc := catalog.NewService(d)
	catalogSvc.LibraryEnabled = func() bool { return cfg.LibraryEnabled }
	catalogSvc.Importer = engineImporter
	apiServer := api.NewServer(api.Server{
		DB: d, Auth: authSvc, OIDC: oidcClient, Catalog: catalogSvc, Artwork: artwork.NewService(d, nil), Requests: reqSvc,
		Grants: grantSvc, Fallback: fallbackSvc, Events: eventStore, Hub: hub,
		Maintenance: maintSvc, Metrics: metrics.NewService(d), Limits: limitEngine,
		Backups: backupSvc, Staging: staging, AMDL: amdlClient, Engine: engineClient, Log: log, Now: utcNow,
		WebDir: cfg.WebDir, SecureCookies: cfg.SecureCookies || cfg.IsProduction(),
		TrustedProxies:  cfg.TrustedProxies,
		WakeAcquisition: wakeFn, TelegramStore: tgStore, Vault: vault,
		PublicBase: cfg.PublicBase(), GuestLinks: cfg.AMDLProviderGuestDownloads,
		Guests: guestStore, GuestMain: guestSrc, GuestFiles: guestPublisher, Progress: progressTracker,
		Ingest: &ingest.Service{DB: d, Staging: staging, MaxBytes: cfg.MaxStagingFileBytes, Now: utcNow},
	})

	janitor := &workers.Janitor{DB: d, Staging: staging, Now: utcNow, Logger: log,
		Guests: guestStore, GuestRoot: guestRoot}
	healthChecker := &cache.Checker{DB: d, Staging: staging, Now: utcNow, Logger: log, Batch: 200}

	// Delivery pipeline: resolves the bot client, target and caption, then sends.
	var sender workers.NativeSender
	if botResolver != nil {
		deliverer := &delivery.NativeDeliverer{DB: d, Now: utcNow,
			Client: func(botID domain.BotID) (delivery.TelegramSender, error) {
				return botResolver.Client(ctx, botID)
			}}
		sender = &workers.NativeSenderImpl{DB: d, Bots: botResolver,
			Targets: &workers.RouteTargetResolver{DB: d}, Deliverer: deliverer, Now: utcNow, Logger: log}
	}
	deliveryWake := make(chan struct{}, 1)
	deliverer := &workers.DeliveryWorker{DB: d, Events: emitter, Logger: log, Sender: sender,
		Fallback: fallbackSvc, Now: utcNow, Wake: deliveryWake}

	if cfg.RemoteStoreEnabled {
		if ak, sk, err := objectstore.LoadCredentials(cfg.RemoteStoreCredentialsFile); err == nil {
			if osStore, err := objectstore.New(objectstore.Config{
				Endpoint: cfg.RemoteStoreEndpoint, Bucket: cfg.RemoteStoreBucket,
				Region: cfg.RemoteStoreRegion, AccessKey: ak, SecretKey: sk,
			}); err == nil {
				apiServer.WithRemoteStore(osStore, cfg.RemoteStoreEndpoint, cfg.RemoteStoreBucket, cfg.RemoteStoreRegion)
			}
		}
	}
	apiServer.TelegramStore = tgStore
	apiServer.Vault = vault
	if cfg.TelegramLocalBaseURL == "" {
		cfg.TelegramLocalBaseURL = "http://telegram-bot-api:8081"
	}
	apiServer.WithTelegram(tgStore, vault, func(token, baseURL string) (telegram.Client, error) {
		return telegram.NewBotAPI(telegram.ClientConfig{BaseURL: baseURL, Token: token, MaxUploadBytes: 2000 << 20})
	}, cfg.TelegramLocalBaseURL)

	// Bot update processing: one poller per enabled bot. Without this the bot answers
	// nothing — commands, /link and delivery status all depend on it.
	var botHandler *telegram.Handler
	if tgStore != nil && vault != nil && botResolver != nil {
		botHandler = &telegram.Handler{
			Store:    tgStore,
			Catalog:  &BotCatalog{Catalog: catalog.NewService(d)},
			Requests: &BotRequests{DB: d, Requests: reqSvc, Catalog: catalog.NewService(d), Wake: wake},
			Lister:   &BotRequests{DB: d, Requests: reqSvc, Catalog: catalog.NewService(d), Wake: wake},
			Hasher:   vault.HashKeyed,
			Sealer: func(v string) (string, int, error) {
				sealed, err := vault.Seal(v)
				return sealed, vault.KeyVersion(), err
			},
			WebBaseURL: cfg.PublicURL,
			Now:        utcNow,
		}
	}

	a := &App{
		Cfg: cfg, Log: log, DB: d, Server: apiServer, staging: staging, wake: wake,
		acq: acq, deliver: deliverer, janitor: janitor, health: healthChecker,
		sched: sched, amdl: amdlClient, backups: backupSvc,
		botHandler: botHandler, botResolver: botResolver, tgStore: tgStore,
	}
	_ = vault
	_ = io.Discard
	return a, nil
}

// Run starts background workers and the HTTP server, blocking until ctx is done.
func (a *App) Run(ctx context.Context) error {
	// Repair leases left by a previous crash before serving traffic.
	if n, err := a.sched.Recover(ctx); err != nil {
		a.Log.Error("lease recovery", "error", err)
	} else if n > 0 {
		a.Log.Info("recovered expired leases", "count", n)
	}
	if n, err := a.janitor.RunOnce(ctx); err != nil {
		a.Log.Error("startup cleanup", "error", err)
	} else if n > 0 {
		a.Log.Info("startup cleanup removed files", "count", n)
	}

	var wg sync.WaitGroup
	start := func(name string, fn func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn(ctx)
		}()
	}
	start("acquire", a.acq.Run)
	start("deliver", a.deliver.Run)
	start("scheduler-recovery", func(ctx context.Context) { runEvery(ctx, 30*time.Second, func() { _, _ = a.sched.Recover(ctx) }) })
	start("cache-health", func(ctx context.Context) {
		a.health.Run(ctx, a.Cfg.HealthInterval)
	})
	if a.Cfg.BackupInterval > 0 && a.backups != nil {
		// Scheduled metadata snapshots. Each run is recorded, so the admin backup page
		// shows real history rather than a claim that backups happen.
		start("backup-schedule", func(ctx context.Context) {
			runEvery(ctx, a.Cfg.BackupInterval, func() {
				if _, err := a.backups.Create(ctx, "scheduled", "scheduler"); err != nil {
					a.Log.Error("scheduled backup", "error", err)
				}
			})
		})
	}
	start("janitor", func(ctx context.Context) {
		runEvery(ctx, a.Cfg.JanitorInterval, func() { _, _ = a.janitor.RunOnce(ctx) })
	})
	// One poller per enabled bot with polling mode. Each resumes from the last persisted
	// update id, so a restart does not replay old commands or resend replies.
	if a.botHandler != nil && a.tgStore != nil {
		if bots, err := a.tgStore.ListBots(ctx); err == nil {
			for _, b := range bots {
				if !b.Enabled || b.Status != "active" || b.UpdateMode != "polling" {
					continue
				}
				botID := b.ID
				poller := &telegram.Poller{
					Store: a.tgStore, Handler: a.botHandler, Logger: a.Log,
					ClientFor: a.botResolver.Client, Timeout: 30 * time.Second,
				}
				a.Log.Info("telegram polling started", "bot", botID, "username", b.Username)
				start("telegram-poll-"+string(botID), func(ctx context.Context) { poller.Run(ctx, botID) })
			}
		}
	}

	a.httpSrv = &http.Server{
		Addr:              a.Cfg.Listen,
		Handler:           a.Server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// SSE and downloads are long-lived; no WriteTimeout.
	}
	errCh := make(chan error, 1)
	start("http", func(ctx context.Context) {
		a.Log.Info("http listening", "addr", a.Cfg.Listen, "env", a.Cfg.Env)
		if err := a.httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	})

	select {
	case <-ctx.Done():
	case err := <-errCh:
		a.Log.Error("http server", "error", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := a.httpSrv.Shutdown(shutdownCtx); err != nil {
		a.Log.Warn("http shutdown", "error", err)
	}
	wg.Wait()
	a.Close()
	return nil
}

// Close releases resources exactly once.
func (a *App) Close() {
	a.closeOnce.Do(func() {
		if a.DB != nil {
			if err := a.DB.Close(); err != nil {
				a.Log.Warn("db close", "error", err)
			}
		}
	})
}

func runEvery(ctx context.Context, interval time.Duration, fn func()) {
	if interval <= 0 {
		interval = time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}

func utcNow() time.Time { return time.Now().UTC() }

// itoa renders an int64 without importing fmt for one call site.
func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// buildVersion reads a build stamp if present.
func buildVersion() string {
	if v := os.Getenv("PLATFORM_BUILD_VERSION"); v != "" {
		return v
	}
	return "dev"
}

// Ensure the Unused imports remain referenced.
var _ = sql.ErrNoRows
var _ = limits.ModeFixed
var _ = filepath.Separator
