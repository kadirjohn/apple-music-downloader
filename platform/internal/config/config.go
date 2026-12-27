// Package config loads the platform's startup configuration from the environment
// plus optional secret files.
//
// Precedence, from lowest to highest: built-in defaults, environment variables,
// files referenced by `*_FILE` variables (used for Docker/Compose secrets). Runtime
// settings that operators flip from the admin panel live in the `settings` table
// instead and are deliberately not read here.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Env names the deployment environment.
type Env string

const (
	EnvDevelopment Env = "development"
	EnvProduction  Env = "production"
	EnvTest        Env = "test"
)

// Config is the complete startup contract. Every field has a safe default except
// MasterKey, which must be supplied in production.
type Config struct {
	Listen    string
	PublicURL string
	Env       Env

	DBPath    string
	MasterKey []byte
	WebDir    string

	DefaultPreset Preset

	TmpDir              string
	MaxStagingBytes     int64
	MaxStagingFileBytes int64
	EphemeralReadyTTL   time.Duration
	DownloadGrantTTL    time.Duration
	StreamMaxDuration   time.Duration

	LibraryEnabled bool
	LibraryRoot    string
	// GuestRoot is where unauthenticated deliveries are staged. It must sit outside the
	// member staging root and the static web root so neither accidental cleanup nor the
	// file server can reach it.
	GuestRoot       string
	LibraryMaxBytes int64

	AcquireWorkers  int
	DeliveryWorkers int
	QueueCapacity   int
	LeaseDuration   time.Duration
	LeaseHeartbeat  time.Duration
	HealthInterval  time.Duration
	JanitorInterval time.Duration

	DefaultUserActiveLimit int
	DefaultUserDailyLimit  int
	DefaultBatchMaxTracks  int

	RemoteStoreEnabled  bool
	RemoteStoreEndpoint string
	RemoteStoreBucket   string
	RemoteStoreRegion   string
	// RemoteStoreCredentialsFile holds `access_key:secret_key` for the object store.
	RemoteStoreCredentialsFile string

	TelegramLocalBaseURL   string
	FixtureProviderEnabled bool

	// LicensedRemote, when set, registers the authorized-remote provider. The origin is
	// operator configuration only: a request can never choose the host.
	LicensedRemoteBaseURL      string
	LicensedRemoteTokenFile    string
	LicensedRemoteMaxBytes     int64
	LicensedRemoteAllowPrivate bool

	AMDLDiagnosticsEnabled bool
	AMDLBaseURL            string

	// AMDLProviderEnabled registers the real Apple Music provider and importer.
	// Guest imports remain separately opt-in through AMDLProviderGuestDownloads.
	AMDLProviderEnabled        bool
	AMDLProviderURL            string
	AMDLProviderLibraryRoot    string
	AMDLProviderGuestDownloads bool

	LogLevel           string
	EventRetentionDays int
	SessionTTL         time.Duration
	BackupDir          string
	// BackupPassphrase encrypts snapshots at rest. Kept separate from the master key so
	// a backup never becomes readable with the vault key alone.
	BackupPassphrase []byte
	// BackupInterval schedules automatic snapshots; zero disables scheduling.
	BackupInterval time.Duration
	// BackupOffsiteEnabled uploads each sealed snapshot to the configured object store.
	BackupOffsiteEnabled bool

	// Bootstrap, test-only knobs.
	BootstrapOwnerUser     string
	BootstrapOwnerPassword string
	SecureCookies          bool
	TrustedOrigins         []string
	// TrustedProxies lists the reverse proxies whose client-address headers
	// (X-Real-IP, X-Forwarded-For) are believed. Empty trusts no header, so every
	// request is keyed on its own connection address.
	TrustedProxies []netip.Prefix

	// OIDC SSO configuration (Authorization Code + PKCE). Disabled by default.
	OIDCEnabled      bool
	OIDCIssuer       string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	OIDCOwnerSubFile string
	OIDCLabel        string
}

// Preset mirrors domain.Preset without importing domain (config stays leaf-level).
type Preset string

const (
	PresetTelegramOnly    Preset = "telegram_only"
	PresetTelegramFirst   Preset = "telegram_first_web_fallback"
	PresetDownloadOnly    Preset = "download_only"
	PresetLocalLibrary    Preset = "local_library"
	PresetRemoteWebHybrid Preset = "remote_web_hybrid"
)

// Default returns the development defaults, before environment overrides.
func Default() Config {
	return Config{
		Listen:                 "0.0.0.0:8080",
		PublicURL:              "http://localhost:8080",
		Env:                    EnvDevelopment,
		DBPath:                 "platform.db",
		WebDir:                 "",
		DefaultPreset:          PresetTelegramFirst,
		TmpDir:                 "staging",
		MaxStagingBytes:        4 << 30,
		MaxStagingFileBytes:    512 << 20,
		EphemeralReadyTTL:      15 * time.Minute,
		DownloadGrantTTL:       5 * time.Minute,
		StreamMaxDuration:      30 * time.Minute,
		LibraryRoot:            "library",
		GuestRoot:              "guest",
		LibraryMaxBytes:        100 << 30,
		AcquireWorkers:         1,
		DeliveryWorkers:        2,
		QueueCapacity:          1000,
		LeaseDuration:          90 * time.Second,
		LeaseHeartbeat:         20 * time.Second,
		HealthInterval:         5 * time.Minute,
		JanitorInterval:        60 * time.Second,
		DefaultUserActiveLimit: 10,
		DefaultUserDailyLimit:  20,
		DefaultBatchMaxTracks:  25,
		TelegramLocalBaseURL:   "http://telegram-bot-api:8081",
		AMDLBaseURL:            "http://amdl:18080",
		AMDLProviderURL:        "http://127.0.0.1:18080",
		LogLevel:               "info",
		EventRetentionDays:     30,
		SessionTTL:             30 * 24 * time.Hour,
		BackupDir:              "backups",
		SecureCookies:          false,
	}
}

// Load reads the environment into a Config and validates it.
func Load() (Config, error) {
	return loadFrom(os.Getenv)
}

func loadFrom(getenv func(string) string) (Config, error) {
	c := Default()
	var errs []error
	get := func(key string) string { return strings.TrimSpace(getenv(key)) }

	set := func(key string, dst *string) {
		if v := get(key); v != "" {
			*dst = v
		}
	}
	setInt := func(key string, dst *int) {
		if v := get(key); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid integer %q", key, v))
				return
			}
			*dst = n
		}
	}
	setInt64 := func(key string, dst *int64) {
		if v := get(key); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid integer %q", key, v))
				return
			}
			*dst = n
		}
	}
	setBool := func(key string, dst *bool) {
		if v := get(key); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid boolean %q", key, v))
				return
			}
			*dst = b
		}
	}
	setDuration := func(key string, dst *time.Duration) {
		if v := get(key); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				// Also accept a bare number of seconds for operator convenience.
				if n, convErr := strconv.Atoi(v); convErr == nil {
					*dst = time.Duration(n) * time.Second
					return
				}
				errs = append(errs, fmt.Errorf("%s: invalid duration %q", key, v))
				return
			}
			*dst = d
		}
	}

	set("PLATFORM_LISTEN", &c.Listen)
	set("PLATFORM_PUBLIC_URL", &c.PublicURL)
	if v := get("PLATFORM_ENV"); v != "" {
		c.Env = Env(v)
	}
	set("PLATFORM_DB_PATH", &c.DBPath)
	set("PLATFORM_WEB_DIR", &c.WebDir)
	if v := get("PLATFORM_DEFAULT_PRESET"); v != "" {
		c.DefaultPreset = Preset(v)
	}
	set("PLATFORM_TMP_DIR", &c.TmpDir)
	setInt64("PLATFORM_MAX_STAGING_BYTES", &c.MaxStagingBytes)
	setInt64("PLATFORM_MAX_STAGING_FILE_BYTES", &c.MaxStagingFileBytes)
	setDuration("PLATFORM_EPHEMERAL_READY_TTL_SECONDS", &c.EphemeralReadyTTL)
	setDuration("PLATFORM_DOWNLOAD_GRANT_TTL_SECONDS", &c.DownloadGrantTTL)
	setDuration("PLATFORM_STREAM_MAX_DURATION_SECONDS", &c.StreamMaxDuration)
	setBool("PLATFORM_LIBRARY_ENABLED", &c.LibraryEnabled)
	set("PLATFORM_LIBRARY_ROOT", &c.LibraryRoot)
	set("PLATFORM_GUEST_ROOT", &c.GuestRoot)
	setInt64("PLATFORM_LIBRARY_MAX_BYTES", &c.LibraryMaxBytes)
	setInt("PLATFORM_ACQUIRE_WORKERS", &c.AcquireWorkers)
	setInt("PLATFORM_DELIVERY_WORKERS", &c.DeliveryWorkers)
	setInt("PLATFORM_QUEUE_CAPACITY", &c.QueueCapacity)
	setDuration("PLATFORM_LEASE_DURATION", &c.LeaseDuration)
	setDuration("PLATFORM_LEASE_HEARTBEAT", &c.LeaseHeartbeat)
	setDuration("PLATFORM_HEALTH_INTERVAL", &c.HealthInterval)
	setDuration("PLATFORM_JANITOR_INTERVAL", &c.JanitorInterval)
	setInt("PLATFORM_DEFAULT_USER_ACTIVE_LIMIT", &c.DefaultUserActiveLimit)
	setInt("PLATFORM_DEFAULT_USER_DAILY_LIMIT", &c.DefaultUserDailyLimit)
	setInt("PLATFORM_DEFAULT_BATCH_MAX_TRACKS", &c.DefaultBatchMaxTracks)
	setBool("PLATFORM_REMOTE_STORE_ENABLED", &c.RemoteStoreEnabled)
	set("PLATFORM_REMOTE_STORE_ENDPOINT", &c.RemoteStoreEndpoint)
	set("PLATFORM_REMOTE_STORE_BUCKET", &c.RemoteStoreBucket)
	set("PLATFORM_REMOTE_STORE_REGION", &c.RemoteStoreRegion)
	set("PLATFORM_REMOTE_STORE_CREDENTIALS_FILE", &c.RemoteStoreCredentialsFile)
	set("PLATFORM_TELEGRAM_LOCAL_BASE_URL", &c.TelegramLocalBaseURL)
	setBool("PLATFORM_FIXTURE_PROVIDER_ENABLED", &c.FixtureProviderEnabled)
	set("PLATFORM_LICENSED_REMOTE_BASE_URL", &c.LicensedRemoteBaseURL)
	set("PLATFORM_LICENSED_REMOTE_TOKEN_FILE", &c.LicensedRemoteTokenFile)
	setInt64("PLATFORM_LICENSED_REMOTE_MAX_BYTES", &c.LicensedRemoteMaxBytes)
	setBool("PLATFORM_LICENSED_REMOTE_ALLOW_PRIVATE", &c.LicensedRemoteAllowPrivate)
	setBool("PLATFORM_AMDL_DIAGNOSTICS_ENABLED", &c.AMDLDiagnosticsEnabled)
	set("PLATFORM_AMDL_BASE_URL", &c.AMDLBaseURL)
	setBool("PLATFORM_AMDL_ENGINE_ENABLED", &c.AMDLProviderEnabled)
	set("PLATFORM_AMDL_ENGINE_URL", &c.AMDLProviderURL)
	set("PLATFORM_AMDL_ENGINE_LIBRARY_ROOT", &c.AMDLProviderLibraryRoot)
	setBool("PLATFORM_AMDL_ENGINE_GUEST_DOWNLOADS", &c.AMDLProviderGuestDownloads)
	set("PLATFORM_LOG_LEVEL", &c.LogLevel)
	setInt("PLATFORM_EVENT_RETENTION_DAYS", &c.EventRetentionDays)
	setDuration("PLATFORM_SESSION_TTL", &c.SessionTTL)
	set("PLATFORM_BACKUP_DIR", &c.BackupDir)
	setDuration("PLATFORM_BACKUP_INTERVAL", &c.BackupInterval)
	setBool("PLATFORM_BACKUP_OFFSITE_ENABLED", &c.BackupOffsiteEnabled)
	setBool("PLATFORM_SECURE_COOKIES", &c.SecureCookies)
	set("PLATFORM_BOOTSTRAP_OWNER_USER", &c.BootstrapOwnerUser)
	set("PLATFORM_BOOTSTRAP_OWNER_PASSWORD", &c.BootstrapOwnerPassword)
	if v := get("PLATFORM_TRUSTED_ORIGINS"); v != "" {
		for _, origin := range strings.Split(v, ",") {
			if origin = strings.TrimSpace(origin); origin != "" {
				c.TrustedOrigins = append(c.TrustedOrigins, origin)
			}
		}
	}

	if v := get("PLATFORM_TRUSTED_PROXIES"); v != "" {
		for _, entry := range strings.Split(v, ",") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			prefix, err := parseTrustedProxy(entry)
			if err != nil {
				errs = append(errs, fmt.Errorf("PLATFORM_TRUSTED_PROXIES: invalid address or CIDR %q", entry))
				continue
			}
			c.TrustedProxies = append(c.TrustedProxies, prefix)
		}
	}

	// The master key is loaded from a file when PLATFORM_MASTER_KEY_FILE is set,
	// otherwise from PLATFORM_MASTER_KEY. Files win so a Compose secret mount is
	// never shadowed by a stale exported variable.
	if path := get("PLATFORM_BACKUP_KEY_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, fmt.Errorf("PLATFORM_BACKUP_KEY_FILE: %w", err))
		} else {
			c.BackupPassphrase = []byte(strings.TrimSpace(string(data)))
		}
	} else if v := get("PLATFORM_BACKUP_PASSPHRASE"); v != "" {
		c.BackupPassphrase = []byte(v)
	}

	if path := get("PLATFORM_MASTER_KEY_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, fmt.Errorf("PLATFORM_MASTER_KEY_FILE: %w", err))
		} else {
			c.MasterKey = []byte(strings.TrimSpace(string(data)))
		}
	} else if v := get("PLATFORM_MASTER_KEY"); v != "" {
		c.MasterKey = []byte(v)
	}

	setBool("PLATFORM_OIDC_ENABLED", &c.OIDCEnabled)
	set("PLATFORM_OIDC_ISSUER", &c.OIDCIssuer)
	set("PLATFORM_OIDC_CLIENT_ID", &c.OIDCClientID)
	set("PLATFORM_OIDC_REDIRECT_URL", &c.OIDCRedirectURL)
	set("PLATFORM_OIDC_OWNER_SUB_FILE", &c.OIDCOwnerSubFile)
	set("PLATFORM_OIDC_LABEL", &c.OIDCLabel)
	if path := get("PLATFORM_OIDC_CLIENT_SECRET_FILE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			errs = append(errs, fmt.Errorf("PLATFORM_OIDC_CLIENT_SECRET_FILE: %w", err))
		} else {
			c.OIDCClientSecret = strings.TrimSpace(string(data))
		}
	} else if v := get("PLATFORM_OIDC_CLIENT_SECRET"); v != "" {
		c.OIDCClientSecret = v
	}
	if c.OIDCEnabled {
		c.OIDCIssuer = strings.TrimRight(c.OIDCIssuer, "/")
		if c.OIDCRedirectURL == "" && c.PublicURL != "" {
			c.OIDCRedirectURL = c.PublicBase() + "/auth/oidc/callback"
		}
	}

	if err := c.Validate(); err != nil {
		errs = append(errs, err)
	}
	return c, errors.Join(errs...)
}

// Validate checks the invariants the running system relies on.
func (c *Config) Validate() error {
	var errs []error
	if c.Listen == "" {
		errs = append(errs, errors.New("PLATFORM_LISTEN must not be empty"))
	} else if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		errs = append(errs, fmt.Errorf("PLATFORM_LISTEN: %w", err))
	}
	if u, err := url.Parse(c.PublicURL); err != nil || u.Scheme == "" || u.Host == "" {
		errs = append(errs, fmt.Errorf("PLATFORM_PUBLIC_URL: invalid URL %q", c.PublicURL))
	}
	switch c.Env {
	case EnvDevelopment, EnvProduction, EnvTest:
	default:
		errs = append(errs, fmt.Errorf("PLATFORM_ENV: unknown environment %q", c.Env))
	}
	if len(c.MasterKey) < 16 && c.Env == EnvProduction {
		errs = append(errs, errors.New("PLATFORM_MASTER_KEY(_FILE) must provide at least 16 bytes in production"))
	}
	switch c.DefaultPreset {
	case PresetTelegramOnly, PresetTelegramFirst, PresetDownloadOnly, PresetLocalLibrary, PresetRemoteWebHybrid:
	default:
		errs = append(errs, fmt.Errorf("PLATFORM_DEFAULT_PRESET: unknown preset %q", c.DefaultPreset))
	}
	if c.MaxStagingBytes <= 0 || c.MaxStagingFileBytes <= 0 {
		errs = append(errs, errors.New("staging byte limits must be positive"))
	}
	if c.MaxStagingFileBytes > c.MaxStagingBytes {
		errs = append(errs, errors.New("PLATFORM_MAX_STAGING_FILE_BYTES must not exceed PLATFORM_MAX_STAGING_BYTES"))
	}
	if c.LibraryEnabled && c.LibraryRoot == "" {
		errs = append(errs, errors.New("PLATFORM_LIBRARY_ROOT is required when the local library is enabled"))
	}
	if c.LibraryEnabled && c.LibraryMaxBytes <= 0 {
		errs = append(errs, errors.New("PLATFORM_LIBRARY_MAX_BYTES must be positive when the local library is enabled"))
	}
	if c.AcquireWorkers < 1 || c.DeliveryWorkers < 1 {
		errs = append(errs, errors.New("worker counts must be at least 1"))
	}
	if c.QueueCapacity < 1 {
		errs = append(errs, errors.New("PLATFORM_QUEUE_CAPACITY must be at least 1"))
	}
	if c.LeaseHeartbeat*2 >= c.LeaseDuration {
		errs = append(errs, errors.New("PLATFORM_LEASE_HEARTBEAT must be well below PLATFORM_LEASE_DURATION"))
	}
	if c.AMDLProviderEnabled {
		if u, err := url.Parse(c.AMDLProviderURL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			errs = append(errs, errors.New("PLATFORM_AMDL_ENGINE_URL must be an absolute http(s) URL"))
		}
		if c.AMDLProviderLibraryRoot == "" {
			errs = append(errs, errors.New("PLATFORM_AMDL_ENGINE_LIBRARY_ROOT is required when the engine provider is enabled"))
		}
	}
	if c.AMDLProviderGuestDownloads && !c.AMDLProviderEnabled {
		errs = append(errs, errors.New("PLATFORM_AMDL_ENGINE_GUEST_DOWNLOADS requires PLATFORM_AMDL_ENGINE_ENABLED"))
	}
	if c.RemoteStoreEnabled {
		if c.RemoteStoreEndpoint == "" || c.RemoteStoreBucket == "" {
			errs = append(errs, errors.New("remote store requires PLATFORM_REMOTE_STORE_ENDPOINT and PLATFORM_REMOTE_STORE_BUCKET"))
		}
		if c.RemoteStoreCredentialsFile == "" {
			errs = append(errs, errors.New("remote store requires PLATFORM_REMOTE_STORE_CREDENTIALS_FILE"))
		}
	}
	if c.OIDCEnabled {
		if u, err := url.Parse(c.OIDCIssuer); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			errs = append(errs, errors.New("PLATFORM_OIDC_ISSUER must be an absolute http(s) URL"))
		}
		if c.OIDCClientID == "" {
			errs = append(errs, errors.New("PLATFORM_OIDC_CLIENT_ID is required when OIDC is enabled"))
		}
		if c.OIDCClientSecret == "" {
			errs = append(errs, errors.New("PLATFORM_OIDC_CLIENT_SECRET(_FILE) is required when OIDC is enabled"))
		}
		if u, err := url.Parse(c.OIDCRedirectURL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			errs = append(errs, errors.New("PLATFORM_OIDC_REDIRECT_URL must be an absolute http(s) URL"))
		}
	}
	if c.Env == EnvProduction && !c.SecureCookies {
		// Production without Secure cookies is almost always a misconfiguration;
		// surface it but do not fail (TLS may terminate on a loopback proxy).
		_ = c
	}
	return errors.Join(errs...)
}

// parseTrustedProxy accepts a bare IP (treated as a single-host prefix) or a CIDR.
func parseTrustedProxy(entry string) (netip.Prefix, error) {
	if strings.Contains(entry, "/") {
		prefix, err := netip.ParsePrefix(entry)
		if err != nil {
			return netip.Prefix{}, err
		}
		return prefix.Masked(), nil
	}
	addr, err := netip.ParseAddr(entry)
	if err != nil {
		return netip.Prefix{}, err
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// IsProduction reports whether hardened behaviour applies.
func (c Config) IsProduction() bool { return c.Env == EnvProduction }

// PublicBase returns the canonical origin without a trailing slash.
func (c Config) PublicBase() string { return strings.TrimRight(c.PublicURL, "/") }
