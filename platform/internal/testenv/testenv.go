// Package testenv builds a fully wired platform against a temporary SQLite database.
//
// It exists so integration and end-to-end tests exercise the *real* admission,
// scheduler, provider and storage code paths — never mocks of them. Secrets are
// synthetic; no network access happens.
package testenv

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/auth"
	"github.com/kadirjohn/amdl-platform/internal/catalog"
	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/delivery"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/events"
	"github.com/kadirjohn/amdl-platform/internal/ids"
	"github.com/kadirjohn/amdl-platform/internal/maintenance"
	"github.com/kadirjohn/amdl-platform/internal/metrics"
	"github.com/kadirjohn/amdl-platform/internal/providers"
	"github.com/kadirjohn/amdl-platform/internal/providers/fixture"
	"github.com/kadirjohn/amdl-platform/internal/queue"
	"github.com/kadirjohn/amdl-platform/internal/rbac"
	"github.com/kadirjohn/amdl-platform/internal/requests"
	"github.com/kadirjohn/amdl-platform/internal/storage/ephemeral"
	"github.com/kadirjohn/amdl-platform/internal/storage/objectstore"
	"github.com/kadirjohn/amdl-platform/internal/workers"
)

// Env is a wired platform instance for one test.
type Env struct {
	// Grants issues and validates web download grants for the delivery tests.
	Grants *delivery.GrantService
	// Events/Hub/EventStore are the live event pipeline for SSE tests.
	Events     *events.Emitter
	Hub        *events.Hub
	EventStore *events.Store

	T       *testing.T
	DB      *db.DB
	Prov    *fixture.Provider
	Sched   *queue.Scheduler
	Staging *ephemeral.Store
	Reqs    *requests.Service
	// Catalog, Fallback, Auth, Maintenance and Metrics back the HTTP surface that the
	// guest tests drive through a real handler.
	Catalog     *catalog.Service
	Fallback    *delivery.FallbackService
	Auth        *auth.Service
	Maintenance *maintenance.Service
	Metrics     *metrics.Service
	Acq         *workers.AcquisitionWorker
	Ephem       *workers.EphemeralPublisher
	// Remote is the object store when UseRemoteStore has wired one.
	Remote *objectstore.Store
	Wake   chan struct{}
	Now    func() time.Time
	Start  time.Time
	Logger *slog.Logger

	clock func() time.Time
}

// Options tune the environment.
type Options struct {
	// Clock lets a test drive time; defaults to a fixed base advancing in real time.
	Now func() time.Time
	// Seconds is the synthetic audio length.
	Seconds float64
	// Preset is the admin storage preset (default: telegram_first_web_fallback).
	Preset domain.Preset
	// LibraryEnabled turns the local library capability on.
	LibraryEnabled bool
}

// New builds and seeds an environment.
func New(t *testing.T, opts Options) *Env {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, _, err := db.Open(ctx, filepath.Join(dir, "platform.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { d.Close() })

	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	now := opts.Now
	if now == nil {
		now = func() time.Time { return base }
	}
	staging, err := ephemeral.NewStore(filepath.Join(dir, "staging"), 1<<30, 1<<26)
	if err != nil {
		t.Fatalf("staging: %v", err)
	}
	prov := fixture.New(fixture.Options{Seconds: opts.Seconds})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	setPreset(t, d, opts.Preset, opts.LibraryEnabled)

	sched := queue.NewScheduler(d, logger)
	sched.Now = func() time.Time { return now() }
	sched.Lease = 90 * time.Second

	wake := make(chan struct{}, 1)
	eventStore := events.NewStore(d)
	hub := events.NewHub()
	emitter := &events.Emitter{Store: eventStore, Hub: hub}
	reqSvc := &requests.Service{
		DB: d, Now: now, QueueCap: 1000, Wake: func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		},
		Events:   emitter,
		Defaults: domain.UserLimits{DailyRequestLimit: 1000, MaxActiveRequests: 100, MaxBatchTracks: 50},
		Maintenance: func(ctx context.Context) (domain.MaintenanceMode, error) {
			return currentMaintenance(d)
		},
	}
	ephem := &workers.EphemeralPublisher{DB: d, Staging: staging, TTL: 15 * time.Minute, RootRef: "staging"}
	ephem.Now = now
	acq := &workers.AcquisitionWorker{
		DB: d, Logger: logger, Sched: sched,
		Providers: providers.NewRegistry(prov),
		Staging:   staging, Limits: workers.NewLimitEngine(d, logger, fixture.ID),
		Publishers:   []workers.Publisher{ephem},
		MaxFileBytes: 1 << 26, Now: now, Wake: wake, Events: emitter,
		Maintenance: func(ctx context.Context) (domain.MaintenanceMode, error) {
			return currentMaintenance(d)
		},
	}
	acq.Limits.Now = now
	acq.Limits.DefaultPolicy.DailyBudget = 1000

	grantSvc := &delivery.GrantService{DB: d, Staging: staging, Events: emitter, GrantTTL: 5 * time.Minute,
		MaxStream: 30 * time.Minute, Now: now}
	fallbackSvc := &delivery.FallbackService{DB: d, Now: now, Events: eventStore,
		PrepareWeb: func(ctx context.Context, req domain.Request) (bool, error) { return false, nil }}
	catalogSvc := catalog.NewService(d)
	catalogSvc.Now = now
	env := &Env{T: t, DB: d, Prov: prov, Sched: sched, Staging: staging, Reqs: reqSvc,
		Acq: acq, Ephem: ephem, Wake: wake, Now: now, Start: base, Logger: logger, Grants: grantSvc,
		Events: emitter, Hub: hub, EventStore: eventStore,
		Catalog: catalogSvc, Fallback: fallbackSvc,
		Auth:        auth.NewService(d, time.Hour, logger),
		Maintenance: &maintenance.Service{DB: d, Now: now},
		Metrics:     metrics.NewService(d)}
	env.clock = now
	return env
}

func setPreset(t *testing.T, d *db.DB, preset domain.Preset, library bool) {
	t.Helper()
	if preset == "" {
		preset = domain.PresetTelegramFirstWeb
	}
	sp, err := d.StoragePolicy(context.Background())
	if err != nil {
		t.Fatalf("storage policy: %v", err)
	}
	sp.Preset = preset
	sp.LibraryEnabled = library
	switch preset {
	case domain.PresetTelegramFirstWeb:
		sp.Capabilities = []domain.DeliveryMode{domain.ModeTelegramNative, domain.ModeLocalEphemeral}
		sp.AllowFallback = true
	case domain.PresetDownloadOnly:
		sp.Capabilities = []domain.DeliveryMode{domain.ModeLocalEphemeral}
	case domain.PresetTelegramOnly:
		sp.Capabilities = []domain.DeliveryMode{domain.ModeTelegramNative}
	case domain.PresetLocalLibrary:
		sp.Capabilities = []domain.DeliveryMode{domain.ModeLocalLibrary, domain.ModeLocalEphemeral}
		sp.LibraryEnabled = true
	case domain.PresetRemoteWebHybrid:
		sp.Capabilities = []domain.DeliveryMode{domain.ModeWebRemote, domain.ModeTelegramNative}
		sp.AllowFallback = true
	}
	if _, err := d.SetStoragePolicy(context.Background(), sp, 0); err != nil {
		t.Fatalf("set storage policy: %v", err)
	}
}

// CreateUser makes an account with the given role and returns its principal.
func (e *Env) CreateUser(username, role string) *rbac.Principal {
	e.T.Helper()
	ctx := context.Background()
	roleID, err := e.DB.RoleIDByName(ctx, role)
	if err != nil {
		e.T.Fatalf("role %s: %v", role, err)
	}
	perms, err := e.DB.PermissionsForRole(ctx, roleID)
	if err != nil {
		e.T.Fatalf("perms: %v", err)
	}
	u := domain.User{
		ID: domain.UserID(ids.New(ids.User)), Username: username,
		UsernameNormalized: db.NormalizeUsername(username), PasswordHash: "x", RoleID: roleID, Status: "enabled",
	}
	if err := e.DB.Tx(ctx, func(tx *sql.Tx) error {
		return db.CreateUser(ctx, tx, u, domain.UserLimits{DailyRequestLimit: 1000, MaxActiveRequests: 100, MaxBatchTracks: 50})
	}); err != nil {
		e.T.Fatalf("create user %s: %v", username, err)
	}
	return &rbac.Principal{UserID: string(u.ID), Username: username, Role: role, Permissions: perms}
}

// AddTrack seeds an approved track with an authorized fixture source.
func (e *Env) AddTrack(title, artist, externalID string, profile domain.ProfileID) domain.TrackID {
	e.T.Helper()
	ctx := context.Background()
	trackID := domain.TrackID(ids.New(ids.Track))
	mappingID := domain.SourceMappingID(ids.New(ids.SourceMapping))
	policyID := domain.RightsPolicyID(ids.New(ids.RightsPolicy))
	if profile == "" {
		profile = "prf_wav_pcm"
	}
	err := e.DB.Tx(ctx, func(tx *sql.Tx) error {
		if err := db.CreateTrack(ctx, tx, domain.Track{ID: trackID, Title: title, Artist: artist, Album: "Test Sessions", DurationMS: 1000}); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO source_mappings
			(id, track_id, source_id, source_kind, external_id, source_revision, canonical_url, created_at)
			VALUES (?, ?, ?, 'fixture', ?, 'rev1', '', 0)`,
			mappingID, trackID, fixture.ID, externalID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO rights_policies
			(id, scope_key, version, status, allowed_web, allowed_telegram,
			 allow_local_library_retention, allow_remote_retention, created_at)
			VALUES (?, ?, 1, 'approved', 1, 1, 1, 1, 0)`, policyID, "test:"+externalID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO track_rights (track_id, policy_id, approved_source_mapping_id, updated_at)
			VALUES (?, ?, ?, 0)`, trackID, policyID, mappingID); err != nil {
			return err
		}
		// Deterministic primary tag.
		tagID := domain.TagID(ids.New(ids.Tag))
		slug := catalog.SuggestedPrimaryTag(artist, title, string(trackID))
		if _, err := db.UpsertTag(ctx, tx, tagID, slug, slug, "auto"); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT id FROM tags WHERE normalized_slug = ?`, slug).Scan(&tagID); err != nil {
			return err
		}
		return db.SetPrimaryTag(ctx, tx, trackID, domain.TagID(tagID))
	})
	if err != nil {
		e.T.Fatalf("add track: %v", err)
	}
	return trackID
}

// Admit creates a request for the principal.
func (e *Env) Admit(p *rbac.Principal, trackID domain.TrackID, profile domain.ProfileID,
	pref domain.DeliveryPreference, idemKey string) (requests.Outcome, error) {
	return e.AdmitConsent(p, trackID, profile, pref, idemKey, false)
}

// AdmitConsent is Admit with an explicit fallback-consent flag.
func (e *Env) AdmitConsent(p *rbac.Principal, trackID domain.TrackID, profile domain.ProfileID,
	pref domain.DeliveryPreference, idemKey string, fallback bool) (requests.Outcome, error) {
	if profile == "" {
		profile = "prf_wav_pcm"
	}
	return e.Reqs.Create(context.Background(), requests.AdmissionRequest{
		UserID: domain.UserID(p.UserID), Principal: p, TrackID: trackID, ProfileID: profile,
		Preference: pref, IdempotencyKey: idemKey, FallbackAllowed: fallback,
	})
}

// RunAcquisitionOnce pumps the worker until it has no work left or fails.
func (e *Env) RunAcquisitionOnce() {
	e.T.Helper()
	for i := 0; i < 50; i++ {
		done, err := e.Acq.Step(context.Background())
		if err != nil {
			e.T.Fatalf("acquire: %v", err)
		}
		if !done {
			return
		}
	}
	e.T.Fatal("acquisition did not settle")
}

// JobState returns the single job state for an asset (fails if none).
func (e *Env) JobState(assetID domain.AssetID) domain.JobState {
	e.T.Helper()
	var id string
	if err := e.DB.SQL.QueryRow(`SELECT id FROM acquisition_jobs WHERE asset_id = ? ORDER BY created_at DESC LIMIT 1`, assetID).Scan(&id); err != nil {
		e.T.Fatalf("job for %s: %v", assetID, err)
	}
	job, err := e.DB.JobByID(context.Background(), domain.JobID(id))
	if err != nil {
		e.T.Fatalf("job: %v", err)
	}
	return job.State
}

// CountJobs counts acquisition jobs rows in total.
func (e *Env) CountJobs() int {
	e.T.Helper()
	var n int
	if err := e.DB.SQL.QueryRow(`SELECT COUNT(*) FROM acquisition_jobs`).Scan(&n); err != nil {
		e.T.Fatal(err)
	}
	return n
}

// CountRequests counts requests for a track.
func (e *Env) CountRequests(trackID domain.TrackID) int {
	e.T.Helper()
	var n int
	if err := e.DB.SQL.QueryRow(`SELECT COUNT(*) FROM requests WHERE track_id = ?`, trackID).Scan(&n); err != nil {
		e.T.Fatal(err)
	}
	return n
}

// PrincipalByID rebuilds a principal from a stored user id.
func (e *Env) PrincipalByID(uid string) *rbac.Principal {
	e.T.Helper()
	ctx := context.Background()
	u, err := e.DB.UserByID(ctx, domain.UserID(uid))
	if err != nil {
		e.T.Fatalf("user %s: %v", uid, err)
	}
	perms, err := e.DB.PermissionsForRole(ctx, u.RoleID)
	if err != nil {
		e.T.Fatalf("perms: %v", err)
	}
	role, err := e.DB.RoleName(ctx, u.RoleID)
	if err != nil {
		e.T.Fatalf("role: %v", err)
	}
	return &rbac.Principal{UserID: uid, Username: u.Username, Role: role, Permissions: perms}
}

// JobLastError returns the recorded error code of the newest job for an asset.
func (e *Env) JobLastError(assetID domain.AssetID) string {
	e.T.Helper()
	var code string
	if err := e.DB.SQL.QueryRow(`SELECT last_error_code FROM acquisition_jobs WHERE asset_id = ? ORDER BY created_at DESC LIMIT 1`, assetID).Scan(&code); err != nil {
		e.T.Fatalf("job error: %v", err)
	}
	return code
}

// SetClock advances the environment's notion of time (test hook).
func (e *Env) SetClock(now func() time.Time) {
	e.Now = now
	e.clock = now
	e.Reqs.Now = now
	e.Acq.Now = now
	e.Grants.Now = now
	e.Ephem.Now = now
}

// CreateSessionFor mints a real session row and returns its raw token, so delivery
// tests authenticate exactly as the HTTP layer does.
func (e *Env) CreateSessionFor(t *testing.T, p *rbac.Principal) domain.SessionID {
	t.Helper()
	ctx := context.Background()
	svc := auth.NewService(e.DB, time.Hour, e.Logger)
	_, _, _, sid, err := svc.NewSession(ctx, domain.UserID(p.UserID))
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	return sid
}

// GrantService returns the wired grant service.
func (e *Env) GrantService() *delivery.GrantService { return e.Grants }

// InsertDelivery enqueues a delivery job for a request (test hook).
func (e *Env) InsertDelivery(t *testing.T, reqID domain.RequestID, assetID domain.AssetID, kind domain.DestinationKind) domain.DeliveryID {
	t.Helper()
	id := domain.DeliveryID(ids.New(ids.Delivery))
	if err := e.DB.Tx(context.Background(), func(tx *sql.Tx) error {
		return db.InsertDeliveryJob(context.Background(), tx, domain.DeliveryJob{
			ID: id, RequestID: reqID, AssetID: assetID, DestinationKind: kind,
			State: domain.DeliveryQueued, OperationID: string(ids.New(ids.RemoteOp)),
			NextAttemptAt: e.Now(),
		})
	}); err != nil {
		t.Fatalf("insert delivery: %v", err)
	}
	return id
}

// NextSequence exposes the monotonic enqueue sequence for test scenarios.
func (e *Env) NextSequence(ctx context.Context, name string) (int64, error) {
	var seq int64
	err := e.DB.Tx(ctx, func(tx *sql.Tx) error {
		s, err := db.NextSequence(ctx, tx, name)
		seq = s
		return err
	})
	return seq, err
}

// ClaimOrder claims jobs one at a time and returns them in the order the scheduler
// actually served them, releasing each immediately so the next claim sees the
// updated lane state. Used by fairness tests.
func (e *Env) ClaimOrder(t *testing.T, n int) []db.EligibleJob {
	t.Helper()
	ctx := context.Background()
	var out []db.EligibleJob
	for i := 0; i < n; i++ {
		claim, err := e.Sched.ClaimNext(ctx)
		if err != nil {
			t.Fatalf("claim %d: %v", i, err)
		}
		if claim == nil {
			break
		}
		out = append(out, claim.Job)
		if ok, err := e.Sched.Release(ctx, claim, domain.JobReady, e.Now(), "", domain.JobRunning); err != nil || !ok {
			t.Fatalf("release %d: %v (ok=%v)", i, err, ok)
		}
	}
	return out
}

// SetMaintenance switches the platform's maintenance mode for a test.
func (e *Env) SetMaintenance(t *testing.T, mode domain.MaintenanceMode) {
	t.Helper()
	svc := &maintenance.Service{DB: e.DB, Now: e.Now, OnChange: func(ctx context.Context, st maintenance.State) {
		ev := events.AdminEvent("maintenance_changed", "settings", "maintenance",
			`{"mode":"`+string(st.Mode)+`"}`)
		ev.AudienceScope = "public"
		if err := e.DB.Tx(ctx, func(tx *sql.Tx) error {
			var err error
			ev, err = e.Events.Record(ctx, tx, ev)
			return err
		}); err == nil {
			e.Events.PublishAll(events.Pending{ev})
		}
	}}
	if _, err := svc.Set(context.Background(), mode, "", "", "test", nil, 0); err != nil {
		t.Fatalf("maintenance: %v", err)
	}
}

// SetPreset switches the storage preset for a test.
func (e *Env) SetPreset(t *testing.T, preset domain.Preset, library bool) {
	t.Helper()
	setPreset(t, e.DB, preset, library)
}

// currentMaintenance reads the live maintenance mode from the database.
func currentMaintenance(d *db.DB) (domain.MaintenanceMode, error) {
	svc := &maintenance.Service{DB: d, Now: func() time.Time { return time.Now().UTC() }}
	st, err := svc.Current(context.Background())
	return st.Mode, err
}

// UseLibraryPublisher swaps the acquisition worker's publishers for a library-capable
// set, so library-mode tests exercise the real publisher against a temp root. A
// *workers.LibraryPublisher also gets its staging store wired and is handed to the
// grant service, mirroring how the real application composes them: a library that can
// write but not serve (or vice versa) is the bug this avoids reintroducing.
func (e *Env) UseLibraryPublisher(t *testing.T, lib workers.Publisher) {
	t.Helper()
	e.Acq.Publishers = []workers.Publisher{e.Ephem, lib}
	if lp, ok := lib.(*workers.LibraryPublisher); ok {
		if lp.Staging == nil {
			lp.Staging = e.Staging
		}
		store, err := ephemeral.NewStore(lp.Root, 1<<30, 1<<26)
		if err != nil {
			t.Fatalf("library store: %v", err)
		}
		e.Grants.Library = store
	}
}

// UseRemoteStore wires the Remote Web capability end to end against a fake object
// store: the acquisition worker publishes into it and the grant service streams from
// it. Without this the capability can publish bytes and never deliver them, which is
// exactly the state the platform shipped in.
func (e *Env) UseRemoteStore(t *testing.T, srvURL string) *objectstore.Store {
	t.Helper()
	store, err := objectstore.New(objectstore.Config{
		Endpoint: srvURL, Bucket: "test-bucket", Region: "auto",
		AccessKey: "test-key", SecretKey: "test-secret",
	})
	if err != nil {
		t.Fatalf("object store: %v", err)
	}
	remote := &workers.RemotePublisher{DB: e.DB, Staging: e.Staging, Store: store,
		BackendID: "s3_primary", BucketRef: "test-bucket", Now: e.Now}
	e.Acq.Publishers = []workers.Publisher{e.Ephem, remote}
	e.Grants.Objects = store
	e.Remote = store
	return store
}
