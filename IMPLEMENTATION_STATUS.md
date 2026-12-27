# AMDL Platform — Implementation Status

Spec: [MEGA_PROMPT.md](MEGA_PROMPT.md). Work happens in `platform/`, an independent Go
module (`github.com/kadirjohn/amdl-platform`) plus a React SPA. Upstream `amdl` engine
packages are untouched.

Branch: `platform/amdl-platform`.

## Completed

### Phase 0–1 — scaffolding, DB, identity, auth
- `platform/go.mod`; deps `modernc.org/sqlite`, `golang.org/x/crypto`, `golang.org/x/text`.
- `internal/db`: SQLite with `foreign_keys`, WAL, `busy_timeout` on every connection,
  embedded migrations + `schema_migrations`, tx helper, integrity check.
- Migrations `001_initial` (full schema, partial unique index for one active job per
  asset, FTS5), `002_seed_permissions` (generated from the Go permission map),
  `003_seed_delivery_policies` (5 presets, storage policy, default limit policy,
  quality profiles incl. the WAV profile the fixture provider produces, tag template).
- `internal/domain`, `internal/ids`, `internal/rbac` (Argon2id, permission map,
  Download-Only preset), `internal/secrets` (AES-GCM vault), `internal/auth`
  (sessions, CSRF, invites, bootstrap, throttle).
- `internal/catalog`: offline Apple URL parser, classifier, Unicode/Turkish
  normalisation, hashtag slugger, `LogicalKey`.

### Phase 2–4 — admission, queue, limits
- `internal/requests`: dedup admission under one serialised write transaction
  (idempotency lookup inside the lock), rights + destination policy intersection,
  per-user budgets, cache-hit / join / new-acquisition paths, cancel semantics.
- `internal/queue`: fair scheduler (priority → least-recently-served lane → enqueue
  seq → id), lease claim/heartbeat/fenced release, crash recovery, ETA estimator that
  reuses the same ordering.
- `internal/limits`: fixed/adaptive cooldown math, overflow-safe exponential backoff,
  policy validation; `internal/errorsx`: shared codes, HTTP/Telegram classification,
  Retry-After parsing.
- `internal/workers`: acquisition pipeline (claim → budget → stream → hash → sniff →
  profile check → publish), limit engine, crash/uncertain handling.
- `internal/storage/ephemeral`: root-scoped (`os.OpenRoot`) staged writes with hashing,
  hard byte ceilings, path-escape and symlink rejection.

### Verified
- `go build ./...`, `go vet ./...` clean.
- `go test ./... -race` green.
- Acceptance tests in `internal/testenv` (+`e2e_test.go`):
  - **T02** idempotency: 50 concurrent identical submissions → 1 request row; 20 users
    sharing a key → 20 requests (per-user scoping).
  - **T03** 20 concurrent users, same asset → exactly 1 acquisition job, 20 requests,
    0 provider calls at admission, exactly 1 provider open at acquisition, all 20
    requests `ready`.
  - **Scenario 1** first request `new_acquisition`; second user gets
    `local_ephemeral_hit` with zero further provider calls and no second job.
  - **T09** cancel only affects the cancelling user; sponsorship moves; last watcher
    cancels the queued job.
  - DB: migration replay, FK enforcement, active-job partial index ↔ domain parity,
    seeded permissions ↔ code parity.
  - Storage: path traversal, symlink, oversize stream, capacity accounting.
  - Catalog: Apple URL accept/reject table, Turkish Unicode, logical-key collisions.

### Bugs found and fixed
- Admission under concurrency failed with `SQLITE_BUSY`: modernc's driver cannot open
  an IMMEDIATE transaction, so deferred write transactions deadlocked. Admission now
  serialises its short write transaction with a mutex (no network I/O inside).
- Idempotency look-up was outside the write lock, so concurrent identical submissions
  each created a row. Moved inside the transaction.
- Publishing promoted watchers only from `processing`, but admission leaves them
  `queued`; requests stayed stuck. Promotes from all waiting states now.
- Turkish `ı`/`İ` were not folded to `i` in search keys.
- Profile/container mismatch surfaced as `integrity_failed` because the test seeded an
  AAC profile against WAV fixture bytes; the fixture profile now matches real bytes.

### Phase 5–6 — web delivery + Telegram
- `internal/delivery/web.go`: short-lived hashed download grants scoped to the
  session, rights re-checked on every use, transfer leases, correct 200/206/416
  Range handling, private/no-store headers, safe attachment filenames.
- `internal/telegram`: typed Bot API client (getMe/getChat/send*/file_id resend/
  copyMessage/getUpdates), token redaction in errors, in-memory `FakeServer`
  modelling per-bot file_id scoping, 429 retry_after and update offsets.
- `internal/delivery/telegram.go`: native delivery preferring a healthy same-bot
  file_id (no upload), marking stale references `missing`, caption builder bounded to
  1024 chars that keeps title/artist/identity and never emits URLs.

### Additional verified tests
- Web Range parsing table (200/206/suffix/clamped/inverted/multi-range/wrong unit),
  filename sanitisation.
- Telegram client vs fake: upload → file_id resend with zero further uploads,
  cross-bot file_id rejection, 429 classification, token never in errors, update
  offset.
- Native delivery: cache hit uses file_id with no upload; wrong-bot reference is
  refused and marked `missing`; caption stays ≤1024 runes with identity intact and no
  URLs.

### Bugs found and fixed (continued)
- Telegram wire types lacked JSON tags, so the fake and client disagreed on
  `update_id`; offsets silently never matched.
- `telegram_locations.last_verified_at` was scanned into a `*time.Time`, making every
  row read as "not found"; now scanned as a nullable epoch.

### Phase 7–9 — API, ops, CLI (built + exercised live)
- `internal/api`: full REST surface under `/api/platform/v1` — auth/me/login/logout/
  invite/password, catalog search|resolve|track|profiles, requests (create, batch,
  list, get, cancel, fallback, deliveries, download-grant), downloads (GET/HEAD with
  Range), me/limits, data-deletion, SSE `/events` with durable replay + heartbeat,
  and the admin routes (dashboard, queue pause/resume/cancel, requests, deliveries,
  users+limits+invites, tracks+tags, rights create/revoke, providers+limits+pause,
  storage policy/usage, maintenance, backups/restore-check, AMDL status). Middleware:
  request-id + structured access log, security headers/CSP, body limit, session auth,
  CSRF double-submit, per-route permissions, IDOR-safe 404s.
- `internal/events` (ledger + bounded fan-out hub), `internal/maintenance`,
  `internal/backup` (`VACUUM INTO` snapshot, integrity + FK check, isolated restore),
  `internal/metrics` (dashboard summary + Prometheus text), `internal/providers/amdl`
  (allow-listed read-only diagnostics), `internal/seed`, `internal/app` (wiring,
  recovery at startup, graceful shutdown), `cmd/platform` CLI.

### Live HTTP verification (real server, real SQLite, real bytes)
Started `platform serve` on 127.0.0.1:18099 against a seeded fixture catalog:
- `GET /healthz` → `{"status":"ok"}`; `GET /readyz` → `{"schema_version":3}`.
- login → session cookie + CSRF token; `GET /catalog/search?q=Gece` → 1 result
  (`Gece Yolu`, `Demo Sanatçı`) proving Turkish matching.
- `POST /requests` (Idempotency-Key set) → `new_acquisition`, ETA present.
- Worker acquired: `request.state=ready`, `active_delivery_mode=local_ephemeral`,
  `available_until` ~15 min ahead.
- `POST .../download-grant` → opaque URL; `GET /downloads/{grant}` → **200**, 176444
  bytes, `Content-Type: audio/wav`, identified by `file(1)` as PCM 16-bit stereo 44.1k.
- `Range: bytes=0-99` → **206** with `Content-Range: bytes 0-99/176444`; unsatisfiable
  range → **416**; no cookie → **401**; another user's request → **404**;
  mutation without CSRF → **403**.
- **Storage invariant proven**: after forcing TTL and grant expiry, the janitor
  deleted the file — staging = 0 bytes and `local_locations.availability=removed`.
- `platform backup` → encrypted-ready snapshot + manifest, `platform restore-check`
  → `ok:true`, `integrity_ok:true`, `foreign_keys_ok:true`, row counts match the
  manifest, snapshot mode `0600`.

### Bugs found and fixed (continued)
- FTS5 was declared contentless but keyed on a TEXT id; indexing failed with a
  datatype mismatch. Replaced with an external-content table on the tracks rowid plus
  insert/delete/update triggers, so the index cannot drift.
- Seeded rights policies collided on `UNIQUE(scope_key, version)`; each seeded track
  now gets its own `fixture:<external_id>` scope.
- Backup deleted its own snapshot after creating it, so restore could never validate;
  and the restore report claimed `ok:true` with `integrity_ok:false`. Snapshots are
  now retained and validation opens the real file in isolation.
- Maintenance state JSON leaked Go field names; tagged for the API.

### Phase 8 — React SPA (built, browser-tested)
- `web/`: Vite + React 18 + TS, typed same-origin API client with CSRF, auth context.
  User pages: Search (text/hashtag/ISRC/id/pasted link), Track (profiles with real
  availability, delivery preference, fallback consent), MyRequests (tabs, queue
  position/ETA, download, web fallback, cancel, live polling), Account (limits,
  password change). Admin pages: Dashboard (real metrics + chart), Queue
  (pause/resume/cancel), Requests, Deliveries, Library (tag editing), Rights (revoke),
  Users (role/status/invites), Storage (preset radio cards + usage), Providers
  (cooldown/budget/telemetry, pause/resume), Maintenance (4 modes), Backups (create +
  restore-check). One design system, light/dark, responsive, no placeholder data.
- **Playwright** against a live server: login → search → request → row reaches
  `Hazır` with a working `İndir`; admin dashboard renders real metrics; mobile
  viewport navigation works. All 3 pass.

### Phase 9 — Docker, docs, OpenAPI
- `deploy/Dockerfile` (Node build → static Go binary → distroless nonroot),
  `deploy/compose.yml` (platform + nginx proxy, non-root, read-only rootfs, tmpfs
  staging, metadata volume init), `.env.example`, `deploy/proxy/nginx.conf` (SSE
  buffering off, long download timeouts, only platform routes exposed).
- Docs: `README.md`, `docs/architecture.md` (7 ADRs), `operations.md`,
  `backup-restore.md`, `capacity.md`, `telegram-setup.md`, `openapi.yaml`, `Makefile`.

### Docker smoke test (real containers)
- Image builds; container runs as uid 65532 with a read-only root filesystem.
- Full journey **through the nginx proxy**: `/healthz` 200, SPA 200, login, fixture
  seed, search, request, grant, download → 176444-byte PCM WAV.
- Healthcheck (`platform serve --healthcheck`) reports healthy.

### Additional bugs found and fixed
- Container staging failed with `permission denied`: Compose tmpfs mounts are
  root-owned. Staging now verifies writability at startup with a clear error and the
  compose tmpfs uses a sticky (1777) mount while files stay 0600.
- Unclassified acquisition failures were reported as `provider_transient` with no
  logged cause; the real error is now always logged (this is how the tmpfs bug was
  found).
- A Telegram-first request with a prepared local file offered no download button,
  because the API only projected `active_delivery_mode` for web-destination requests.
- The track page preselected the first profile even when the source could not produce
  it (AAC profile vs WAV fixture), producing `integrity_failed`; it now preselects
  only available profiles, and migration 004 disables profiles the configured source
  cannot satisfy.
- Admin dashboard rendered a one-day chart as one huge bar; it now has a minimum bar
  height, a max width, and a textual per-day summary.

### Automated acceptance coverage now in the suite
T02 (idempotency), T03 (20 users → 1 job), T09 (cancel isolation), T21/T22 (native
publish + cache hit with 0 uploads), T23 (cross-bot `file_id` refused), T31–T34
(download, Range, shared file, TTL cleanup), plus storage lifecycle tests proving
bytes are removed after TTL and kept while a transfer lease is live.

### Delivery worker + fallback (built and tested)
- `internal/workers/deliver.go`: drains the delivery outbox independently of
  acquisition. Claims with a fenced lease, re-checks rights immediately before the
  external call, and classifies failures: 429/5xx → delivery-only retry honouring
  `Retry-After`; 403/400 → fallback when the request recorded consent; no consent →
  a clean, actionable failure. A successful acquisition is never re-run by a delivery
  failure.
- `internal/workers/native_sender.go`: resolves the bot client from the encrypted
  token store, picks the route target, builds the caption, persists a
  `remote_operations` intent before sending, then records the receipt.
- Fallback queues a **web acquisition for the same asset** and retries the delivery,
  keeping the original request id.

### Delivery tests (`internal/workers/deliver_test.go`)
- 429 → `retry_wait` with `Retry-After` honoured and zero provider calls.
- 403 with consent → asked for a web copy (`fallback_acquisition` retry), same request.
- 403 without consent → `failed`, no web file the user never agreed to.

## Remaining (next)
Live end-to-end delivery against a real Telegram bot — the only path that cannot be
exercised without credentials. Everything else is implemented and verified against
fixtures.

### Remote Web / Hybrid capability (built, tested, configurable)
- `internal/storage/objectstore`: SigV4-signed S3-compatible adapter (path-style,
  credential file, deterministic opaque keys, put/stat/open/delete, unsafe-key
  rejection, a bounded empty-body probe).
- `internal/workers/publish_remote.go`: publishes verified bytes, then HEAD-verifies
  the object's size before recording it healthy; registers the `storage_backends` row
  so the location's foreign key resolves.
- Admission honours the preset's capability order, so Remote Web is selected when the
  operator lists it — gated on `rights_policies.allow_remote_retention`, which stays a
  deliberate authorization rule.
- Admin panel `web/src/pages/admin/RemoteStore.tsx` + `/admin/storage/remote[/test]`
  endpoints: shows configuration, healthy object count and bytes, runs a live probe.
  Credentials never reach the browser.
- Tests: object-store verbs and signing against a fake S3, key safety, credential
  parsing, a direct publisher round trip, a full worker publish with digest match and
  read-back, and a Playwright spec driving the panel. **6/6 browser tests pass.**

### More defects found and fixed
- The publish path always chose ephemeral for web requests, so Local Library and
  Remote Web could never actually be used; it now walks the preset's capability order
  and checks a publisher exists.
- Remote publish failed on a foreign key because the backend row was never registered;
  the publisher now records it as part of the same transaction.

### Scheduled backups
`PLATFORM_BACKUP_INTERVAL` (e.g. `24h`) starts a scheduled snapshot loop on the same
recording path as manual backups, so the admin page shows real history. Each run is
independently restorable; verified by `TestScheduledBackupHistory`.

### Deployment-defaults and DTO defects found by re-verifying Docker
- The shipped `.env.example` pointed `PLATFORM_BACKUP_KEY_FILE` at a secret the
  Compose file never mounted, so a fresh stack refused to start (correct fail-closed
  behaviour, wrong defaults). The backup secret is now declared and mounted.
- `/admin/backups` leaked Go field names **and a server filesystem path** to the
  client, and returned a shape the admin UI could not read. It now returns a
  documented snake_case DTO with the path stripped; `TestBackupListDTOIsClientSafe`
  guards it.

### Offsite backup upload
`PLATFORM_BACKUP_OFFSITE_ENABLED` ships each sealed snapshot to the approved object
store after local verification and checks the remote size before stamping
`verified_at`. A failed upload or a size mismatch records a `failed` run with a stable
error code, so the admin page never implies a backup exists offsite when it does not.

### Local Bot API deployment (T44)
`deploy/compose.local-telegram.yml` runs the official `tdlib/telegram-bot-api` with
`--local`, no published host port, and a bounded tmpfs temp directory; only the small
key state volume persists, so the "no persistent server media" rule covers the daemon.
The client now clamps a cloud bot to the documented 50 MB upload ceiling even when a
larger limit is configured, so a misconfiguration cannot silently produce rejects.

### Local Bot API mode and Remote Web endpoints verified
- `TestLocalBotAPIBaseIsUsed`: every call is addressed to the configured internal base
  (token in the documented path form), so large-file delivery works against a
  self-hosted daemon.
- `TestCloudUploadLimitIsClamped`: a cloud bot refuses anything above the documented
  50 MB ceiling with a 413, even when a larger limit is configured.
- `internal/api/remote_admin_test.go`: the Remote Web panel reports a disabled state
  when unconfigured, a successful probe performs exactly one write, and an
  unreachable store yields `reachable:false` with a stable code rather than a 500.
  **No credential ever appears in a response** (asserted).

### Late defect found and fixed
- **Nil workspace crash in the delivery worker.** Without a master key no sender is
  constructed, and any native delivery dereferenced it — a panic in a background
  goroutine. It now records `telegram_not_configured` and moves the request to
  `needs_review` (`TestDeliveryWithoutSenderFailsCleanly`).

### User API verified over HTTP
New `internal/api/api_test.go` drives the real router:
- `/status` answers anonymously and contains no provider/account/token/password field.
- Empty paginated lists encode as `[]`, not `null` (what the SPA requires).
- The batch endpoint reports per-track failures with stable codes instead of dropping
  them.
- `/events` streams `id:`/`event:`/`data:` frames with `text/event-stream` and
  `Cache-Control: no-cache`, and a published event reaches the subscriber.

### Defects found and fixed
- **Panic on a nil service clock.** `requests.Service` dereferenced `s.Now` directly,
  so any construction without a clock crashed the batch path. A nil-safe `now()`
  accessor defaults to UTC wall time.
- **Self-inflicted regression caught by the suite:** while adding that accessor a
  blanket rename made `now()` call itself, overflowing the stack in three packages. The
  `-race` run surfaced it immediately and it was corrected before proceeding; the final
  tree is green.

### T44 verified against the real daemon
The local Bot API deployment was exercised for real, not just validated as config:
- **The overlay named a non-existent image.** `tdlib/telegram-bot-api` is not a
  published Docker image; the maintained one is `aiogram/telegram-bot-api`. The overlay
  would never have started. It now uses that image with its documented `TELEGRAM_*`
  environment interface and validates.
- Running the daemon: it starts, serves on the documented internal port, and the
  platform client addresses it and classifies its rejection as a typed error.
- **Retention policy confirmed on the live process (T44):** the persistent state
  volume holds only 2 key-state files totalling 4 KB — no media — and the bounded
  tmpfs scratch is empty, so the "no persistent server media" rule covers the daemon.

### OpenAPI contract brought back in sync
`openapi.yaml` documented 11 of the 68 implemented routes — a contract integrators
would build against and fail on. It now lists all 58 platform paths (58 paths / 68
method-path pairs) with summaries, security requirements and a shared error schema,
and `TestOpenAPIMatchesRouter` fails the build if the router and the contract ever
diverge in either direction. The three process-root probes (`/healthz`, `/readyz`,
`/metrics`) are intentionally excluded: they are operations endpoints, not part of the
public API namespace.

### Uncertain deliveries can now be resolved
The spec calls for `POST /admin/deliveries/{id}/reconcile`, and there was no route: an
`uncertain` send (a timed-out Telegram call the platform cannot adjudicate) stayed on
the operator list forever. Added:
- `db.ReconcileDelivery` — the only non-automatic path from sending/uncertain to a
  terminal state, because re-sending blindly could duplicate a message the user
  already has. A `delivered` outcome fulfils the request and settles the matching
  remote-operation intent.
- `POST /admin/deliveries/{id}/reconcile` (outcome must be `delivered` or
  `not_delivered`; a delivery in a terminal state is refused with `409`) and
  `GET /admin/operations/uncertain`.
- Both documented in `openapi.yaml`, so the drift test keeps them honest.
- `TestUncertainDeliveryReconcile`: reconciling as delivered fulfils the request, and a
  second attempt is refused.

### Driven by hand in a real browser (not just specs)
The goal requires opening the app and using it, so I did that against a live server:
- Logged in at `/login`, searched `Night`, opened the track, created a request, watched
  it reach `Hazır` over the live SSE channel, and pressed **İndir**. The browser saved
  `track-cs7dadoq66kyzjhzinifj6vpiq.wav`, **176444 bytes**, identified by `file(1)` as
  RIFF PCM 16-bit stereo 44.1 kHz — a real download from a real click.
- Opened the admin panel, checked the dashboard, storage usage, and changed the storage
  preset from Telegram First to Download Only. The server recorded
  `preset: download_only, version: 2, capabilities: [local_ephemeral]` and wrote an
  audit row.

**Four defects this manual pass found, none of which the specs caught:**
1. The track page showed the raw `needs_acquisition` enum instead of `Hazırlanacak` —
   `StateBadge` had no labels for profile states.
2. The dashboard showed an empty **"Mod:"** because `maintenance.State` had lost its
   JSON tags and serialised as `Mode`.
3. No preset card was selected on the storage page for the same reason:
   `StoragePolicyRow` serialised as `Preset`/`Version`. Its frontend type had been
   written to match the broken shape, so both sides were wrong together.
4. **Re-publishing an asset could never succeed.** The ephemeral path is derived from
   the asset id, so a retry (or re-preparation after cleanup) collided on
   `UNIQUE(root_ref, relative_path)` and the job failed with `publish_failed`.
   Publishing is now idempotent — it refreshes the existing row.

Regression tests were added for all four, including two Playwright specs that assert
the storage page shows its active preset and the dashboard shows its mode.

### Queue position and ETA verified directly
The hook flagged these as lacking evidence; they had none at the API level. Added:
- `internal/queue` had **no tests at all**. `eta_test.go` now pins `FairOrder`
  (priority → least-recently-served lane → enqueue seq → id, with a stable tie-break),
  the spec's worked round-robin example, `Summarize` percentiles, ETA monotonicity and
  range validity, the cooldown floor, and `Position`.
- `internal/testenv/position_test.go` asserts positions as the scheduler orders them,
  and that serving a user pushes their remaining work behind someone else's —
  the actual fairness property.
- **Proven over real HTTP**: with ingestion paused, three requests reported
  `pos=3/2/1`, `jobs_ahead=2/1/0`, `waiting_reason=queue` and increasing ETA ranges
  (80–105, 60–85, 40–65 seconds, confidence `low`). After resuming, all three completed.

### Defect this verification found
`ingest_paused` **refused new requests with 503** instead of accepting and queueing
them. The spec is explicit that this mode queues new work and waits; only `read_only`
and `full_maintenance` stop admission. The gate sat before the new-job branch, so a
fresh track could never be requested during a pause — which also made queue position
unobservable. Requests are now accepted and stay `queued` until resumption
(`TestIngestPausedAcceptsAndQueuesNewWork`), and the now-dead predicate was removed.

### The native upload path was missing entirely
`NativeSenderImpl` — the component that resolves a bot, picks a target and sends — had
**no test**, and testing it exposed that Telegram native delivery **could never perform
a first publish**: `NativeDeliverer.upload` was a stub returning
"native upload must be performed by the acquisition worker", and no such publisher
existed. Only cache hits against an already-populated `telegram_locations` table could
ever work. For a priority capability that is a serious gap, invisible because every
test used a stub sender.

Added `internal/workers/publish_telegram.go`: uploads the verified staged bytes with
`sendAudio` (music-player formats) or `sendDocument` (lossless originals), builds the
caption from the track, and records the receipt as a native location in the same
transaction as the asset state. Wired into the app — which also surfaced an ordering
bug where it was appended to the publisher list *after* the worker captured it.

Verified with the real components against the in-process Bot API:
first publish uploads once and records the receipt; a second delivery for the same
asset reuses the reference with **zero** further uploads; the caption carries the
title, artist and identity line and no URL or path.

Also fixed: `InsertTelegramLocation` inserted a duplicate row when the same message was
recorded twice; it now upserts on `(bot_id, chat_id, message_id)`.

### Fallback chain completed and verified live
Auditing for the same class of gap the missing native upload revealed found two more:
- **`FallbackService` had no `PrepareWeb` in the running app**, so a Telegram-first
  delivery failure could only ever report `unavailable` — it could never actually queue
  the web re-acquisition the spec requires. Now wired: it reuses an in-flight job when
  one exists and otherwise queues a web acquisition for the same asset.
- **A wired-but-unconfigured native publisher failed the whole job.** With a vault
  present the Telegram publisher runs, finds no route/target, and returned
  `sql: no rows in result set` — the job ended `publish_failed` and the verified bytes
  were discarded. It now degrades to keeping them as an ephemeral copy, so a
  Telegram-only request with no bot configured still completes and stays downloadable.
- Deduplicated the bot resolver, which was constructed twice with identical closures.

**Verified live**: a `telegram_only` request with no bot completed `ready` with an
ephemeral copy; a `telegram_first` request without a bot degraded to an ephemeral copy,
and `POST /requests/{id}/fallback` returned `fallback_location_reused` with a working
grant — downloading 176444 bytes of real PCM WAV through that path.
`TestTelegramWithoutTargetKeepsVerifiedBytes` pins the degradation.

### The limit engine never honoured its own cooldowns
`internal/workers/limits_engine.go` had **no tests**; testing it found that recorded
rate-limit state was silently ignored:
- When a provider scope had no admin policy row, `policyFor` returned a fallback policy
  with an **empty state**, so every cooldown, backoff counter and operator pause was
  written to the database and then never read. The provider kept being admitted straight
  through a 429 or an operator pause. `policyFor` now resolves the fallback policy's
  actual state row.
- Budget units were **committed before the provider call** (at admission, not at the
  call), so work abandoned in between — a lost lease, a panicking step — consumed quota
  for an operation that never happened. Commit moved to immediately before the call,
  with a release path.
- A paused provider left the user's request showing a bare `queued` with no reason.
  The acquisition worker now moves watchers to `waiting`, and `next_eligible_at` is
  omitted rather than emitted as a zero timestamp.

**Verified live**: with the provider paused, `POST /requests` returned 201 and the
request reported `waiting` / `provider_cooldown` with a real `next_eligible_at`, while
the job sat in `waiting_rate_limit` with `provider_paused:operator_pause`.

### The janitor could permanently orphan media on disk
`internal/workers/janitor.go` had **no tests**. Three real defects surfaced:
1. **Delete was attempted after the row was marked `removed`.** A failed file delete
   left media on disk with no row tracking it and nothing that would ever look for it —
   a permanent leak directly against the "no persistent media" guarantee. The bytes are
   now deleted first and the row updated only on success.
2. **No orphan sweep existed.** Bytes written by a crash between staging and commit (or
   a location deleted while its file survived) were invisible to cleanup forever. Added
   a bounded sweep over the staging root that removes files no non-removed location
   references, gated by an `OrphanGrace` window so an in-flight stage is never removed
   from under a worker.
3. **A negative file age made files immortal.** The sweep compares `now - mtime`
   against the grace window; when the file is newer than the process clock (skew, or a
   restored file with a future mtime) that difference is negative, and every such file
   was skipped forever. It now falls back to the filesystem's own age.

Tests cover expiry-and-removal, preserving the row when the delete fails, and
reclaiming orphaned bytes.

### Publishers tested directly — and one more real defect
The three storage publishers had only been exercised indirectly through the worker.
Testing them directly found that **re-publishing an ephemeral asset failed**: `Finalize`
copies the staged bytes to their published path and then removes the source, so a second
publish had nothing to read (`openat op_pub/payload.verified: no such file`). The
idempotence added earlier therefore only held when the source happened to still exist.
Publishing now skips the move when the destination is already present.

Direct coverage now asserts, per publisher:
- **ephemeral** — records a live location with the exact TTL, the published bytes are
  readable at the recorded path at the expected size, and a republish leaves exactly one
  active location;
- **library** — writes under the private root at an opaque asset-derived path, records
  the matching digest, leaves no `.part` file, and the bytes equal the staged payload;
- **remote** — records an object location only after the store confirms the object at
  the expected size, and registers the `storage_backends` row so the foreign key
  resolves.

### Offsite upload did not verify itself
`internal/backup/offsite.go` had no direct test. Probing it found that `Upload`
returned the remote object's size but **never compared it** to the local file, despite
its doc comment saying the caller would — so a truncated or partially uploaded snapshot
would be reported as a successful offsite backup and stamped `verified_at`. The
comparison now lives in the uploader, where it cannot be forgotten.

Verified end to end on a live server after the change: backup → `restore-check` reports
`ok, integrity, foreign keys` all true, and a request still downloads 176444 bytes of
real PCM WAV.

### Docker re-verified after the recent fixes
The stack was rebuilt and re-run after the publisher, janitor, limit-engine and offsite
changes, since none of those had been exercised in a container:
- Both services up, `platform` healthy, image built from the current tree.
- Full journey through the nginx proxy: login → seed → search → request → grant →
  download, returning a real **176444-byte PCM WAV**.
- **Storage guarantee re-proven in-container**: with a short TTL, staging went from
  176,444 bytes to **0** (0 locations, 0 reserved), the metadata volume held only
  `platform.db`, and `grep RIFF` over the database found **no audio magic** anywhere;
  every location row was `expired` or `removed`.
- TTL values restored to their documented defaults afterwards and the Compose file
  re-validated.

### Admin authorization verified — and a panic path closed
Six admin endpoints had no HTTP-level test, so the role boundaries of the admin surface
were unverified. Writing them found a **crash**: `handleAdminProviders` dereferenced a
nil `Limits` service, and the server had **no panic recovery at all**, so the panic
dropped the connection with no response — a client could not distinguish a server bug
from a network failure, and missing wiring stayed invisible.

Fixed:
- `recoverPanics` middleware converts any handler panic into the standard 500 envelope
  and logs it with the request id.
- Optional services (`Metrics`, `Maintenance`, `Limits`, `Staging`) are nil-guarded, so a
  partially wired server answers `503 not_ready` instead of panicking.
- `RecordLimitOutcome` now ensures its `limit_policies` row exists before writing state,
  so a scope that was never configured cannot have its cooldown silently dropped by the
  foreign key.

`internal/api/admin_authz_test.go` now proves the boundary end to end:
- a plain **user** is refused on twelve admin routes and on a mutation;
- an **operator** may read the queue and providers but not users or storage policy;
- an **admin** reaches dashboard/users/storage but is refused the owner-only backups
  route and secret rotation;
- an **anonymous** caller gets 401.

Where my first expectations were wrong, the code was right and the test changed: rights
review is granted at moderator level and inherited by operator, and backups are
deliberately owner-only.

### Current totals
`go build`/`go vet`/`gofmt` clean; **17/17 Go packages pass** (also under `-race`),
**181 tests**; **8/8 Playwright** and **8 Vitest** tests; TypeScript and SPA build
clean; Docker stack builds and runs healthy; local Bot API daemon exercised with its
retention policy verified.

### Remaining scenarios closed
**T07** rights-scope isolation (distinct scopes never share an asset; revoking one
leaves the other usable), **T25** caption limit under pathological Unicode (see defect
below), **T26** unusable native reference demoted and skipped, **T27** no consent means
no fallback, **T30** Telegram-only asset with no origin is reported unavailable rather
than retried forever, **T37** traversal/symlink/oversize rejection, **T42** SSE
reconnect replay is exact, **T43** backup round trip preserves schema/references/policy
and leaves the live DB untouched (also with an in-flight lease), **T45** Docker default
profile persists **no** audio bytes.

### Defects found and fixed
- **Caption overflow.** Only tags were trimmed, so a long title/album produced a
  caption of 1226 runes against Telegram's 1024 limit — the message would have been
  rejected by the API. `BuildCaption` now budgets every field, reserves the identity
  line first, and truncates on rune boundaries.
- **Admission emitted no event.** A client that connected after submitting saw only
  the final transition. `Create` now records `request_created` in the admission
  transaction and publishes it after commit (T42 exposed this).

### Backup encryption (spec §12.4)
- `internal/backup/crypt.go`: AES-256-GCM over HKDF-SHA256, fresh salt per backup,
  1 MiB authenticated chunks (bounded memory for any database size), explicit chunk
  count in the authenticated header, and a sealed plaintext digest so truncation and
  append attempts are both detected.
- The passphrase is a **separate secret** from `PLATFORM_MASTER_KEY`
  (`PLATFORM_BACKUP_KEY_FILE` / `PLATFORM_BACKUP_PASSPHRASE`) so losing the vault key
  never strands a backup and a stolen backup never yields the vault key. The plaintext
  snapshot is removed immediately after sealing.
- `restore-check` decrypts into an isolated directory; a wrong passphrase fails.
- Verified through the real CLI: the stored file begins with `AMLDBK1`, not
  `SQLite format 3`, and `restore-check` reports `ok, encrypted, integrity, fk` all
  true with 5 tracks recovered.

**T28/T29** were the last fallback cases. T28 exposed another real defect: with a
Telegram destination and **no native publisher configured**, the acquisition discarded
its verified bytes and the job failed — even though those bytes could serve the web
fallback. The worker now keeps them as an ephemeral copy, so fallback reuses them with
zero extra provider calls (T28), and only queues a new acquisition when nothing usable
exists (T29). An earlier test asserting the old "no local copy" behaviour was updated
to assert the better one.

### Vitest component tests
`web/src/__tests__/components.test.tsx` (8 tests): state-badge labels and tones,
`role="alert"` on errors, the busy marker on skeletons, empty states, and the byte and
duration formatters. `vite.config.ts` now scopes Vitest to `src/**` so it does not try
to execute the Playwright specs.

### OpenAPI contract brought back in sync
`openapi.yaml` documented 11 of the 68 implemented routes — a contract integrators
would build against and fail on. It now lists all 58 platform paths (58 paths / 68
method-path pairs) with summaries, security requirements and a shared error schema,
and `TestOpenAPIMatchesRouter` fails the build if the router and the contract ever
diverge in either direction. The three process-root probes (`/healthz`, `/readyz`,
`/metrics`) are intentionally excluded: they are operations endpoints, not part of the
public API namespace.

### Uncertain deliveries can now be resolved
The spec calls for `POST /admin/deliveries/{id}/reconcile`, and there was no route: an
`uncertain` send (a timed-out Telegram call the platform cannot adjudicate) stayed on
the operator list forever. Added:
- `db.ReconcileDelivery` — the only non-automatic path from sending/uncertain to a
  terminal state, because re-sending blindly could duplicate a message the user
  already has. A `delivered` outcome fulfils the request and settles the matching
  remote-operation intent.
- `POST /admin/deliveries/{id}/reconcile` (outcome must be `delivered` or
  `not_delivered`; a delivery in a terminal state is refused with `409`) and
  `GET /admin/operations/uncertain`.
- Both documented in `openapi.yaml`, so the drift test keeps them honest.
- `TestUncertainDeliveryReconcile`: reconciling as delivered fulfils the request, and a
  second attempt is refused.

### Driven by hand in a real browser (not just specs)
The goal requires opening the app and using it, so I did that against a live server:
- Logged in at `/login`, searched `Night`, opened the track, created a request, watched
  it reach `Hazır` over the live SSE channel, and pressed **İndir**. The browser saved
  `track-cs7dadoq66kyzjhzinifj6vpiq.wav`, **176444 bytes**, identified by `file(1)` as
  RIFF PCM 16-bit stereo 44.1 kHz — a real download from a real click.
- Opened the admin panel, checked the dashboard, storage usage, and changed the storage
  preset from Telegram First to Download Only. The server recorded
  `preset: download_only, version: 2, capabilities: [local_ephemeral]` and wrote an
  audit row.

**Four defects this manual pass found, none of which the specs caught:**
1. The track page showed the raw `needs_acquisition` enum instead of `Hazırlanacak` —
   `StateBadge` had no labels for profile states.
2. The dashboard showed an empty **"Mod:"** because `maintenance.State` had lost its
   JSON tags and serialised as `Mode`.
3. No preset card was selected on the storage page for the same reason:
   `StoragePolicyRow` serialised as `Preset`/`Version`. Its frontend type had been
   written to match the broken shape, so both sides were wrong together.
4. **Re-publishing an asset could never succeed.** The ephemeral path is derived from
   the asset id, so a retry (or re-preparation after cleanup) collided on
   `UNIQUE(root_ref, relative_path)` and the job failed with `publish_failed`.
   Publishing is now idempotent — it refreshes the existing row.

Regression tests were added for all four, including two Playwright specs that assert
the storage page shows its active preset and the dashboard shows its mode.

### Queue position and ETA verified directly
The hook flagged these as lacking evidence; they had none at the API level. Added:
- `internal/queue` had **no tests at all**. `eta_test.go` now pins `FairOrder`
  (priority → least-recently-served lane → enqueue seq → id, with a stable tie-break),
  the spec's worked round-robin example, `Summarize` percentiles, ETA monotonicity and
  range validity, the cooldown floor, and `Position`.
- `internal/testenv/position_test.go` asserts positions as the scheduler orders them,
  and that serving a user pushes their remaining work behind someone else's —
  the actual fairness property.
- **Proven over real HTTP**: with ingestion paused, three requests reported
  `pos=3/2/1`, `jobs_ahead=2/1/0`, `waiting_reason=queue` and increasing ETA ranges
  (80–105, 60–85, 40–65 seconds, confidence `low`). After resuming, all three completed.

### Defect this verification found
`ingest_paused` **refused new requests with 503** instead of accepting and queueing
them. The spec is explicit that this mode queues new work and waits; only `read_only`
and `full_maintenance` stop admission. The gate sat before the new-job branch, so a
fresh track could never be requested during a pause — which also made queue position
unobservable. Requests are now accepted and stay `queued` until resumption
(`TestIngestPausedAcceptsAndQueuesNewWork`), and the now-dead predicate was removed.

### The native upload path was missing entirely
`NativeSenderImpl` — the component that resolves a bot, picks a target and sends — had
**no test**, and testing it exposed that Telegram native delivery **could never perform
a first publish**: `NativeDeliverer.upload` was a stub returning
"native upload must be performed by the acquisition worker", and no such publisher
existed. Only cache hits against an already-populated `telegram_locations` table could
ever work. For a priority capability that is a serious gap, invisible because every
test used a stub sender.

Added `internal/workers/publish_telegram.go`: uploads the verified staged bytes with
`sendAudio` (music-player formats) or `sendDocument` (lossless originals), builds the
caption from the track, and records the receipt as a native location in the same
transaction as the asset state. Wired into the app — which also surfaced an ordering
bug where it was appended to the publisher list *after* the worker captured it.

Verified with the real components against the in-process Bot API:
first publish uploads once and records the receipt; a second delivery for the same
asset reuses the reference with **zero** further uploads; the caption carries the
title, artist and identity line and no URL or path.

Also fixed: `InsertTelegramLocation` inserted a duplicate row when the same message was
recorded twice; it now upserts on `(bot_id, chat_id, message_id)`.

### Fallback chain completed and verified live
Auditing for the same class of gap the missing native upload revealed found two more:
- **`FallbackService` had no `PrepareWeb` in the running app**, so a Telegram-first
  delivery failure could only ever report `unavailable` — it could never actually queue
  the web re-acquisition the spec requires. Now wired: it reuses an in-flight job when
  one exists and otherwise queues a web acquisition for the same asset.
- **A wired-but-unconfigured native publisher failed the whole job.** With a vault
  present the Telegram publisher runs, finds no route/target, and returned
  `sql: no rows in result set` — the job ended `publish_failed` and the verified bytes
  were discarded. It now degrades to keeping them as an ephemeral copy, so a
  Telegram-only request with no bot configured still completes and stays downloadable.
- Deduplicated the bot resolver, which was constructed twice with identical closures.

**Verified live**: a `telegram_only` request with no bot completed `ready` with an
ephemeral copy; a `telegram_first` request without a bot degraded to an ephemeral copy,
and `POST /requests/{id}/fallback` returned `fallback_location_reused` with a working
grant — downloading 176444 bytes of real PCM WAV through that path.
`TestTelegramWithoutTargetKeepsVerifiedBytes` pins the degradation.

### The limit engine never honoured its own cooldowns
`internal/workers/limits_engine.go` had **no tests**; testing it found that recorded
rate-limit state was silently ignored:
- When a provider scope had no admin policy row, `policyFor` returned a fallback policy
  with an **empty state**, so every cooldown, backoff counter and operator pause was
  written to the database and then never read. The provider kept being admitted straight
  through a 429 or an operator pause. `policyFor` now resolves the fallback policy's
  actual state row.
- Budget units were **committed before the provider call** (at admission, not at the
  call), so work abandoned in between — a lost lease, a panicking step — consumed quota
  for an operation that never happened. Commit moved to immediately before the call,
  with a release path.
- A paused provider left the user's request showing a bare `queued` with no reason.
  The acquisition worker now moves watchers to `waiting`, and `next_eligible_at` is
  omitted rather than emitted as a zero timestamp.

**Verified live**: with the provider paused, `POST /requests` returned 201 and the
request reported `waiting` / `provider_cooldown` with a real `next_eligible_at`, while
the job sat in `waiting_rate_limit` with `provider_paused:operator_pause`.

### The janitor could permanently orphan media on disk
`internal/workers/janitor.go` had **no tests**. Three real defects surfaced:
1. **Delete was attempted after the row was marked `removed`.** A failed file delete
   left media on disk with no row tracking it and nothing that would ever look for it —
   a permanent leak directly against the "no persistent media" guarantee. The bytes are
   now deleted first and the row updated only on success.
2. **No orphan sweep existed.** Bytes written by a crash between staging and commit (or
   a location deleted while its file survived) were invisible to cleanup forever. Added
   a bounded sweep over the staging root that removes files no non-removed location
   references, gated by an `OrphanGrace` window so an in-flight stage is never removed
   from under a worker.
3. **A negative file age made files immortal.** The sweep compares `now - mtime`
   against the grace window; when the file is newer than the process clock (skew, or a
   restored file with a future mtime) that difference is negative, and every such file
   was skipped forever. It now falls back to the filesystem's own age.

Tests cover expiry-and-removal, preserving the row when the delete fails, and
reclaiming orphaned bytes.

### Publishers tested directly — and one more real defect
The three storage publishers had only been exercised indirectly through the worker.
Testing them directly found that **re-publishing an ephemeral asset failed**: `Finalize`
copies the staged bytes to their published path and then removes the source, so a second
publish had nothing to read (`openat op_pub/payload.verified: no such file`). The
idempotence added earlier therefore only held when the source happened to still exist.
Publishing now skips the move when the destination is already present.

Direct coverage now asserts, per publisher:
- **ephemeral** — records a live location with the exact TTL, the published bytes are
  readable at the recorded path at the expected size, and a republish leaves exactly one
  active location;
- **library** — writes under the private root at an opaque asset-derived path, records
  the matching digest, leaves no `.part` file, and the bytes equal the staged payload;
- **remote** — records an object location only after the store confirms the object at
  the expected size, and registers the `storage_backends` row so the foreign key
  resolves.

### Offsite upload did not verify itself
`internal/backup/offsite.go` had no direct test. Probing it found that `Upload`
returned the remote object's size but **never compared it** to the local file, despite
its doc comment saying the caller would — so a truncated or partially uploaded snapshot
would be reported as a successful offsite backup and stamped `verified_at`. The
comparison now lives in the uploader, where it cannot be forgotten.

Verified end to end on a live server after the change: backup → `restore-check` reports
`ok, integrity, foreign keys` all true, and a request still downloads 176444 bytes of
real PCM WAV.

### Docker re-verified after the recent fixes
The stack was rebuilt and re-run after the publisher, janitor, limit-engine and offsite
changes, since none of those had been exercised in a container:
- Both services up, `platform` healthy, image built from the current tree.
- Full journey through the nginx proxy: login → seed → search → request → grant →
  download, returning a real **176444-byte PCM WAV**.
- **Storage guarantee re-proven in-container**: with a short TTL, staging went from
  176,444 bytes to **0** (0 locations, 0 reserved), the metadata volume held only
  `platform.db`, and `grep RIFF` over the database found **no audio magic** anywhere;
  every location row was `expired` or `removed`.
- TTL values restored to their documented defaults afterwards and the Compose file
  re-validated.

### Admin authorization verified — and a panic path closed
Six admin endpoints had no HTTP-level test, so the role boundaries of the admin surface
were unverified. Writing them found a **crash**: `handleAdminProviders` dereferenced a
nil `Limits` service, and the server had **no panic recovery at all**, so the panic
dropped the connection with no response — a client could not distinguish a server bug
from a network failure, and missing wiring stayed invisible.

Fixed:
- `recoverPanics` middleware converts any handler panic into the standard 500 envelope
  and logs it with the request id.
- Optional services (`Metrics`, `Maintenance`, `Limits`, `Staging`) are nil-guarded, so a
  partially wired server answers `503 not_ready` instead of panicking.
- `RecordLimitOutcome` now ensures its `limit_policies` row exists before writing state,
  so a scope that was never configured cannot have its cooldown silently dropped by the
  foreign key.

`internal/api/admin_authz_test.go` now proves the boundary end to end:
- a plain **user** is refused on twelve admin routes and on a mutation;
- an **operator** may read the queue and providers but not users or storage policy;
- an **admin** reaches dashboard/users/storage but is refused the owner-only backups
  route and secret rotation;
- an **anonymous** caller gets 401.

Where my first expectations were wrong, the code was right and the test changed: rights
review is granted at moderator level and inherited by operator, and backups are
deliberately owner-only.

### Current totals
`go build`/`go vet`/`gofmt` clean; **16/16 Go packages pass** (also under `-race`),
**119 tests**; **5/5 Playwright** and **8 Vitest** tests; TypeScript typecheck and SPA
build clean; Docker stack verified end to end.

### Live event stream end to end (push, not polling)
This closed a real defect: the SSE endpoint existed and replayed correctly, but
**nothing ever published to it** — the acquisition and delivery workers wrote no
events, so the UI could only poll.

- `internal/events/emit.go`: an `Emitter` that records events inside the state-change
  transaction and fans them out **only after commit**, so a subscriber can never see a
  transition whose event was rolled back.
- The acquisition worker now emits a `request_updated` event per watcher when a file
  becomes ready (or native delivery starts); the delivery worker emits on fulfilment.
- `web/src/api/events.ts`: an `EventSource` client with cursor-based reconnect, a
  resync callback when the id jumps, and bounded polling only if the stream cannot
  connect. `MyRequests` uses it and shows a `canlı` badge while connected.
- Tests: `TestAcquisitionPublishesToSubscribers` (event arrives on the live channel),
  `TestEventAudienceIsScoped` (a user never sees another user's event),
  `TestEventReplayFromCursor` (cursor replay is exact), plus
  `e2e/live-updates.spec.ts` driving the real browser.

### Security and lifecycle scenarios (T38, T39, T41, T14, T16, T20, T24)
- **T38 IDOR**: a second user cannot cancel another's request (`ErrNotOwner`), cannot
  mint a grant for it (`ErrGrantForbidden`), and a grant token presented from a
  different session is refused while the rightful session succeeds.
- **T39 revocation**: flipping a rights policy to `revoked` blocks the next grant
  immediately, even though the bytes still exist.
- Expired grants are refused while their file is still on disk.
- **T41 redaction**: no user event payload contains the staging root, an absolute
  path, a `file_id` or a token.
- **T14**: a Telegram 429 carries `retry_after` and is a delivery-only concern — no
  provider call is made.
- **T16**: the daily budget counts within one UTC day and resets at the boundary.
- **T20**: a job whose lease expires during `publishing` becomes `uncertain` (not
  requeued), because an external side effect may have occurred.
- **T24**: a duplicate Telegram `update_id` is rejected by the unique key.
- 20 concurrent `ClaimNext` calls produce exactly one winner.

### Maintenance events + Docker re-verification
- `maintenance.OnChange` was declared but never wired, so mode changes never reached
  subscribers. It now records a `public`-audience `maintenance_changed` event and
  publishes it after commit; verified by `TestMaintenanceChangeIsPublished`.
- Re-ran the full Docker stack after all changes: image builds, `platform` is healthy
  with a read-only rootfs, `/healthz` and `/readyz` respond, the SPA loads, the public
  `/status` reports mode and enabled delivery modes, and the end-to-end journey
  (login → seed → search → request → grant → download) still returns a real PCM WAV
  through the nginx proxy with the dashboard reporting live staging bytes.

### OpenAPI contract brought back in sync
`openapi.yaml` documented 11 of the 68 implemented routes — a contract integrators
would build against and fail on. It now lists all 58 platform paths (58 paths / 68
method-path pairs) with summaries, security requirements and a shared error schema,
and `TestOpenAPIMatchesRouter` fails the build if the router and the contract ever
diverge in either direction. The three process-root probes (`/healthz`, `/readyz`,
`/metrics`) are intentionally excluded: they are operations endpoints, not part of the
public API namespace.

### Uncertain deliveries can now be resolved
The spec calls for `POST /admin/deliveries/{id}/reconcile`, and there was no route: an
`uncertain` send (a timed-out Telegram call the platform cannot adjudicate) stayed on
the operator list forever. Added:
- `db.ReconcileDelivery` — the only non-automatic path from sending/uncertain to a
  terminal state, because re-sending blindly could duplicate a message the user
  already has. A `delivered` outcome fulfils the request and settles the matching
  remote-operation intent.
- `POST /admin/deliveries/{id}/reconcile` (outcome must be `delivered` or
  `not_delivered`; a delivery in a terminal state is refused with `409`) and
  `GET /admin/operations/uncertain`.
- Both documented in `openapi.yaml`, so the drift test keeps them honest.
- `TestUncertainDeliveryReconcile`: reconciling as delivered fulfils the request, and a
  second attempt is refused.

### Driven by hand in a real browser (not just specs)
The goal requires opening the app and using it, so I did that against a live server:
- Logged in at `/login`, searched `Night`, opened the track, created a request, watched
  it reach `Hazır` over the live SSE channel, and pressed **İndir**. The browser saved
  `track-cs7dadoq66kyzjhzinifj6vpiq.wav`, **176444 bytes**, identified by `file(1)` as
  RIFF PCM 16-bit stereo 44.1 kHz — a real download from a real click.
- Opened the admin panel, checked the dashboard, storage usage, and changed the storage
  preset from Telegram First to Download Only. The server recorded
  `preset: download_only, version: 2, capabilities: [local_ephemeral]` and wrote an
  audit row.

**Four defects this manual pass found, none of which the specs caught:**
1. The track page showed the raw `needs_acquisition` enum instead of `Hazırlanacak` —
   `StateBadge` had no labels for profile states.
2. The dashboard showed an empty **"Mod:"** because `maintenance.State` had lost its
   JSON tags and serialised as `Mode`.
3. No preset card was selected on the storage page for the same reason:
   `StoragePolicyRow` serialised as `Preset`/`Version`. Its frontend type had been
   written to match the broken shape, so both sides were wrong together.
4. **Re-publishing an asset could never succeed.** The ephemeral path is derived from
   the asset id, so a retry (or re-preparation after cleanup) collided on
   `UNIQUE(root_ref, relative_path)` and the job failed with `publish_failed`.
   Publishing is now idempotent — it refreshes the existing row.

Regression tests were added for all four, including two Playwright specs that assert
the storage page shows its active preset and the dashboard shows its mode.

### Queue position and ETA verified directly
The hook flagged these as lacking evidence; they had none at the API level. Added:
- `internal/queue` had **no tests at all**. `eta_test.go` now pins `FairOrder`
  (priority → least-recently-served lane → enqueue seq → id, with a stable tie-break),
  the spec's worked round-robin example, `Summarize` percentiles, ETA monotonicity and
  range validity, the cooldown floor, and `Position`.
- `internal/testenv/position_test.go` asserts positions as the scheduler orders them,
  and that serving a user pushes their remaining work behind someone else's —
  the actual fairness property.
- **Proven over real HTTP**: with ingestion paused, three requests reported
  `pos=3/2/1`, `jobs_ahead=2/1/0`, `waiting_reason=queue` and increasing ETA ranges
  (80–105, 60–85, 40–65 seconds, confidence `low`). After resuming, all three completed.

### Defect this verification found
`ingest_paused` **refused new requests with 503** instead of accepting and queueing
them. The spec is explicit that this mode queues new work and waits; only `read_only`
and `full_maintenance` stop admission. The gate sat before the new-job branch, so a
fresh track could never be requested during a pause — which also made queue position
unobservable. Requests are now accepted and stay `queued` until resumption
(`TestIngestPausedAcceptsAndQueuesNewWork`), and the now-dead predicate was removed.

### The native upload path was missing entirely
`NativeSenderImpl` — the component that resolves a bot, picks a target and sends — had
**no test**, and testing it exposed that Telegram native delivery **could never perform
a first publish**: `NativeDeliverer.upload` was a stub returning
"native upload must be performed by the acquisition worker", and no such publisher
existed. Only cache hits against an already-populated `telegram_locations` table could
ever work. For a priority capability that is a serious gap, invisible because every
test used a stub sender.

Added `internal/workers/publish_telegram.go`: uploads the verified staged bytes with
`sendAudio` (music-player formats) or `sendDocument` (lossless originals), builds the
caption from the track, and records the receipt as a native location in the same
transaction as the asset state. Wired into the app — which also surfaced an ordering
bug where it was appended to the publisher list *after* the worker captured it.

Verified with the real components against the in-process Bot API:
first publish uploads once and records the receipt; a second delivery for the same
asset reuses the reference with **zero** further uploads; the caption carries the
title, artist and identity line and no URL or path.

Also fixed: `InsertTelegramLocation` inserted a duplicate row when the same message was
recorded twice; it now upserts on `(bot_id, chat_id, message_id)`.

### Fallback chain completed and verified live
Auditing for the same class of gap the missing native upload revealed found two more:
- **`FallbackService` had no `PrepareWeb` in the running app**, so a Telegram-first
  delivery failure could only ever report `unavailable` — it could never actually queue
  the web re-acquisition the spec requires. Now wired: it reuses an in-flight job when
  one exists and otherwise queues a web acquisition for the same asset.
- **A wired-but-unconfigured native publisher failed the whole job.** With a vault
  present the Telegram publisher runs, finds no route/target, and returned
  `sql: no rows in result set` — the job ended `publish_failed` and the verified bytes
  were discarded. It now degrades to keeping them as an ephemeral copy, so a
  Telegram-only request with no bot configured still completes and stays downloadable.
- Deduplicated the bot resolver, which was constructed twice with identical closures.

**Verified live**: a `telegram_only` request with no bot completed `ready` with an
ephemeral copy; a `telegram_first` request without a bot degraded to an ephemeral copy,
and `POST /requests/{id}/fallback` returned `fallback_location_reused` with a working
grant — downloading 176444 bytes of real PCM WAV through that path.
`TestTelegramWithoutTargetKeepsVerifiedBytes` pins the degradation.

### The limit engine never honoured its own cooldowns
`internal/workers/limits_engine.go` had **no tests**; testing it found that recorded
rate-limit state was silently ignored:
- When a provider scope had no admin policy row, `policyFor` returned a fallback policy
  with an **empty state**, so every cooldown, backoff counter and operator pause was
  written to the database and then never read. The provider kept being admitted straight
  through a 429 or an operator pause. `policyFor` now resolves the fallback policy's
  actual state row.
- Budget units were **committed before the provider call** (at admission, not at the
  call), so work abandoned in between — a lost lease, a panicking step — consumed quota
  for an operation that never happened. Commit moved to immediately before the call,
  with a release path.
- A paused provider left the user's request showing a bare `queued` with no reason.
  The acquisition worker now moves watchers to `waiting`, and `next_eligible_at` is
  omitted rather than emitted as a zero timestamp.

**Verified live**: with the provider paused, `POST /requests` returned 201 and the
request reported `waiting` / `provider_cooldown` with a real `next_eligible_at`, while
the job sat in `waiting_rate_limit` with `provider_paused:operator_pause`.

### The janitor could permanently orphan media on disk
`internal/workers/janitor.go` had **no tests**. Three real defects surfaced:
1. **Delete was attempted after the row was marked `removed`.** A failed file delete
   left media on disk with no row tracking it and nothing that would ever look for it —
   a permanent leak directly against the "no persistent media" guarantee. The bytes are
   now deleted first and the row updated only on success.
2. **No orphan sweep existed.** Bytes written by a crash between staging and commit (or
   a location deleted while its file survived) were invisible to cleanup forever. Added
   a bounded sweep over the staging root that removes files no non-removed location
   references, gated by an `OrphanGrace` window so an in-flight stage is never removed
   from under a worker.
3. **A negative file age made files immortal.** The sweep compares `now - mtime`
   against the grace window; when the file is newer than the process clock (skew, or a
   restored file with a future mtime) that difference is negative, and every such file
   was skipped forever. It now falls back to the filesystem's own age.

Tests cover expiry-and-removal, preserving the row when the delete fails, and
reclaiming orphaned bytes.

### Publishers tested directly — and one more real defect
The three storage publishers had only been exercised indirectly through the worker.
Testing them directly found that **re-publishing an ephemeral asset failed**: `Finalize`
copies the staged bytes to their published path and then removes the source, so a second
publish had nothing to read (`openat op_pub/payload.verified: no such file`). The
idempotence added earlier therefore only held when the source happened to still exist.
Publishing now skips the move when the destination is already present.

Direct coverage now asserts, per publisher:
- **ephemeral** — records a live location with the exact TTL, the published bytes are
  readable at the recorded path at the expected size, and a republish leaves exactly one
  active location;
- **library** — writes under the private root at an opaque asset-derived path, records
  the matching digest, leaves no `.part` file, and the bytes equal the staged payload;
- **remote** — records an object location only after the store confirms the object at
  the expected size, and registers the `storage_backends` row so the foreign key
  resolves.

### Offsite upload did not verify itself
`internal/backup/offsite.go` had no direct test. Probing it found that `Upload`
returned the remote object's size but **never compared it** to the local file, despite
its doc comment saying the caller would — so a truncated or partially uploaded snapshot
would be reported as a successful offsite backup and stamped `verified_at`. The
comparison now lives in the uploader, where it cannot be forgotten.

Verified end to end on a live server after the change: backup → `restore-check` reports
`ok, integrity, foreign keys` all true, and a request still downloads 176444 bytes of
real PCM WAV.

### Docker re-verified after the recent fixes
The stack was rebuilt and re-run after the publisher, janitor, limit-engine and offsite
changes, since none of those had been exercised in a container:
- Both services up, `platform` healthy, image built from the current tree.
- Full journey through the nginx proxy: login → seed → search → request → grant →
  download, returning a real **176444-byte PCM WAV**.
- **Storage guarantee re-proven in-container**: with a short TTL, staging went from
  176,444 bytes to **0** (0 locations, 0 reserved), the metadata volume held only
  `platform.db`, and `grep RIFF` over the database found **no audio magic** anywhere;
  every location row was `expired` or `removed`.
- TTL values restored to their documented defaults afterwards and the Compose file
  re-validated.

### Admin authorization verified — and a panic path closed
Six admin endpoints had no HTTP-level test, so the role boundaries of the admin surface
were unverified. Writing them found a **crash**: `handleAdminProviders` dereferenced a
nil `Limits` service, and the server had **no panic recovery at all**, so the panic
dropped the connection with no response — a client could not distinguish a server bug
from a network failure, and missing wiring stayed invisible.

Fixed:
- `recoverPanics` middleware converts any handler panic into the standard 500 envelope
  and logs it with the request id.
- Optional services (`Metrics`, `Maintenance`, `Limits`, `Staging`) are nil-guarded, so a
  partially wired server answers `503 not_ready` instead of panicking.
- `RecordLimitOutcome` now ensures its `limit_policies` row exists before writing state,
  so a scope that was never configured cannot have its cooldown silently dropped by the
  foreign key.

`internal/api/admin_authz_test.go` now proves the boundary end to end:
- a plain **user** is refused on twelve admin routes and on a mutation;
- an **operator** may read the queue and providers but not users or storage policy;
- an **admin** reaches dashboard/users/storage but is refused the owner-only backups
  route and secret rotation;
- an **anonymous** caller gets 401.

Where my first expectations were wrong, the code was right and the test changed: rights
review is granted at moderator level and inherited by operator, and backups are
deliberately owner-only.

### Current totals
`go build`/`go vet`/`gofmt` clean; **15/15 Go packages pass** (also under `-race`),
including **37 integration scenarios** in `internal/testenv` and the worker, cache,
delivery, telegram and API suites; **5/5 Playwright tests pass** against a live server;
Docker Compose stack builds, runs healthy and completes the user journey.

### Telegram admin onboarding (built, tested over HTTP and in the browser)
- `internal/telegram/store.go`: bot/target/route persistence with no token in any
  returned type.
- `internal/api/admin_telegram.go`: `POST/GET bots`, `PATCH bots/{id}`,
  `POST bots/{id}/rotate-token`, `GET/POST targets`,
  `POST targets/{id}/verify`. Onboarding calls `getMe` before storing, encrypts the
  token, and returns only bot identity. Target creation resolves `getChat` for the
  stable numeric id and refuses a migrated group (`migrate_to_chat_id`).
  **Rotation verifies the replacement token resolves to the same bot id** and
  returns `409 bot_mismatch` otherwise — a `file_id` is bot-scoped, so a different
  bot must be a new record.
- Admin UI page `web/src/pages/admin/Telegram.tsx` (bot onboarding, enable/disable,
  target creation with route toggle, verification status).
- Tests: `internal/api/telegram_admin_test.go` (token never echoed; cross-bot rotation
  refused with 409; invalid token creates nothing; CSRF required) and
  `internal/telegram/store_test.go` (ciphertext at rest, duplicate bot refused,
  target/route lifecycle). New Playwright spec `e2e/telegram.spec.ts` drives the page
  in a real browser: **4/4 browser tests pass.**

### Further defects found and fixed
- **List endpoints returned `null` instead of `[]`** for empty collections, which made
  the admin Telegram page render a permanent loading skeleton. 24 list queries across
  the store layer now return initialized slices.
- Two "Ekle" buttons on one page had identical accessible names; each now carries a
  distinct `aria-label`, which also makes the flow testable and screen-reader clear.

### Cache health checker (spec §9.11)
- `internal/cache/health.go`: bounded, low-frequency re-verification of media
  locations. A file that disappeared is marked `missing` **only on positive evidence**
  (`os.ErrNotExist`); permission or I/O errors are `suspect` so a transient fault never
  discards a usable file. A Telegram reference unverified for a week becomes
  `suspect`, never `missing` — Telegram offers no message-existence guarantee and only
  a failed send proves a reference is gone.
- Wired into the app as its own loop on `PLATFORM_HEALTH_INTERVAL`, capped per pass so
  a scan can never consume the delivery budget.
- Tests: deleted file detected as `missing`; healthy file untouched; stale native
  reference becomes `suspect`.

### OpenAPI contract brought back in sync
`openapi.yaml` documented 11 of the 68 implemented routes — a contract integrators
would build against and fail on. It now lists all 58 platform paths (58 paths / 68
method-path pairs) with summaries, security requirements and a shared error schema,
and `TestOpenAPIMatchesRouter` fails the build if the router and the contract ever
diverge in either direction. The three process-root probes (`/healthz`, `/readyz`,
`/metrics`) are intentionally excluded: they are operations endpoints, not part of the
public API namespace.

### Uncertain deliveries can now be resolved
The spec calls for `POST /admin/deliveries/{id}/reconcile`, and there was no route: an
`uncertain` send (a timed-out Telegram call the platform cannot adjudicate) stayed on
the operator list forever. Added:
- `db.ReconcileDelivery` — the only non-automatic path from sending/uncertain to a
  terminal state, because re-sending blindly could duplicate a message the user
  already has. A `delivered` outcome fulfils the request and settles the matching
  remote-operation intent.
- `POST /admin/deliveries/{id}/reconcile` (outcome must be `delivered` or
  `not_delivered`; a delivery in a terminal state is refused with `409`) and
  `GET /admin/operations/uncertain`.
- Both documented in `openapi.yaml`, so the drift test keeps them honest.
- `TestUncertainDeliveryReconcile`: reconciling as delivered fulfils the request, and a
  second attempt is refused.

### Driven by hand in a real browser (not just specs)
The goal requires opening the app and using it, so I did that against a live server:
- Logged in at `/login`, searched `Night`, opened the track, created a request, watched
  it reach `Hazır` over the live SSE channel, and pressed **İndir**. The browser saved
  `track-cs7dadoq66kyzjhzinifj6vpiq.wav`, **176444 bytes**, identified by `file(1)` as
  RIFF PCM 16-bit stereo 44.1 kHz — a real download from a real click.
- Opened the admin panel, checked the dashboard, storage usage, and changed the storage
  preset from Telegram First to Download Only. The server recorded
  `preset: download_only, version: 2, capabilities: [local_ephemeral]` and wrote an
  audit row.

**Four defects this manual pass found, none of which the specs caught:**
1. The track page showed the raw `needs_acquisition` enum instead of `Hazırlanacak` —
   `StateBadge` had no labels for profile states.
2. The dashboard showed an empty **"Mod:"** because `maintenance.State` had lost its
   JSON tags and serialised as `Mode`.
3. No preset card was selected on the storage page for the same reason:
   `StoragePolicyRow` serialised as `Preset`/`Version`. Its frontend type had been
   written to match the broken shape, so both sides were wrong together.
4. **Re-publishing an asset could never succeed.** The ephemeral path is derived from
   the asset id, so a retry (or re-preparation after cleanup) collided on
   `UNIQUE(root_ref, relative_path)` and the job failed with `publish_failed`.
   Publishing is now idempotent — it refreshes the existing row.

Regression tests were added for all four, including two Playwright specs that assert
the storage page shows its active preset and the dashboard shows its mode.

### Queue position and ETA verified directly
The hook flagged these as lacking evidence; they had none at the API level. Added:
- `internal/queue` had **no tests at all**. `eta_test.go` now pins `FairOrder`
  (priority → least-recently-served lane → enqueue seq → id, with a stable tie-break),
  the spec's worked round-robin example, `Summarize` percentiles, ETA monotonicity and
  range validity, the cooldown floor, and `Position`.
- `internal/testenv/position_test.go` asserts positions as the scheduler orders them,
  and that serving a user pushes their remaining work behind someone else's —
  the actual fairness property.
- **Proven over real HTTP**: with ingestion paused, three requests reported
  `pos=3/2/1`, `jobs_ahead=2/1/0`, `waiting_reason=queue` and increasing ETA ranges
  (80–105, 60–85, 40–65 seconds, confidence `low`). After resuming, all three completed.

### Defect this verification found
`ingest_paused` **refused new requests with 503** instead of accepting and queueing
them. The spec is explicit that this mode queues new work and waits; only `read_only`
and `full_maintenance` stop admission. The gate sat before the new-job branch, so a
fresh track could never be requested during a pause — which also made queue position
unobservable. Requests are now accepted and stay `queued` until resumption
(`TestIngestPausedAcceptsAndQueuesNewWork`), and the now-dead predicate was removed.

### The native upload path was missing entirely
`NativeSenderImpl` — the component that resolves a bot, picks a target and sends — had
**no test**, and testing it exposed that Telegram native delivery **could never perform
a first publish**: `NativeDeliverer.upload` was a stub returning
"native upload must be performed by the acquisition worker", and no such publisher
existed. Only cache hits against an already-populated `telegram_locations` table could
ever work. For a priority capability that is a serious gap, invisible because every
test used a stub sender.

Added `internal/workers/publish_telegram.go`: uploads the verified staged bytes with
`sendAudio` (music-player formats) or `sendDocument` (lossless originals), builds the
caption from the track, and records the receipt as a native location in the same
transaction as the asset state. Wired into the app — which also surfaced an ordering
bug where it was appended to the publisher list *after* the worker captured it.

Verified with the real components against the in-process Bot API:
first publish uploads once and records the receipt; a second delivery for the same
asset reuses the reference with **zero** further uploads; the caption carries the
title, artist and identity line and no URL or path.

Also fixed: `InsertTelegramLocation` inserted a duplicate row when the same message was
recorded twice; it now upserts on `(bot_id, chat_id, message_id)`.

### Fallback chain completed and verified live
Auditing for the same class of gap the missing native upload revealed found two more:
- **`FallbackService` had no `PrepareWeb` in the running app**, so a Telegram-first
  delivery failure could only ever report `unavailable` — it could never actually queue
  the web re-acquisition the spec requires. Now wired: it reuses an in-flight job when
  one exists and otherwise queues a web acquisition for the same asset.
- **A wired-but-unconfigured native publisher failed the whole job.** With a vault
  present the Telegram publisher runs, finds no route/target, and returned
  `sql: no rows in result set` — the job ended `publish_failed` and the verified bytes
  were discarded. It now degrades to keeping them as an ephemeral copy, so a
  Telegram-only request with no bot configured still completes and stays downloadable.
- Deduplicated the bot resolver, which was constructed twice with identical closures.

**Verified live**: a `telegram_only` request with no bot completed `ready` with an
ephemeral copy; a `telegram_first` request without a bot degraded to an ephemeral copy,
and `POST /requests/{id}/fallback` returned `fallback_location_reused` with a working
grant — downloading 176444 bytes of real PCM WAV through that path.
`TestTelegramWithoutTargetKeepsVerifiedBytes` pins the degradation.

### The limit engine never honoured its own cooldowns
`internal/workers/limits_engine.go` had **no tests**; testing it found that recorded
rate-limit state was silently ignored:
- When a provider scope had no admin policy row, `policyFor` returned a fallback policy
  with an **empty state**, so every cooldown, backoff counter and operator pause was
  written to the database and then never read. The provider kept being admitted straight
  through a 429 or an operator pause. `policyFor` now resolves the fallback policy's
  actual state row.
- Budget units were **committed before the provider call** (at admission, not at the
  call), so work abandoned in between — a lost lease, a panicking step — consumed quota
  for an operation that never happened. Commit moved to immediately before the call,
  with a release path.
- A paused provider left the user's request showing a bare `queued` with no reason.
  The acquisition worker now moves watchers to `waiting`, and `next_eligible_at` is
  omitted rather than emitted as a zero timestamp.

**Verified live**: with the provider paused, `POST /requests` returned 201 and the
request reported `waiting` / `provider_cooldown` with a real `next_eligible_at`, while
the job sat in `waiting_rate_limit` with `provider_paused:operator_pause`.

### The janitor could permanently orphan media on disk
`internal/workers/janitor.go` had **no tests**. Three real defects surfaced:
1. **Delete was attempted after the row was marked `removed`.** A failed file delete
   left media on disk with no row tracking it and nothing that would ever look for it —
   a permanent leak directly against the "no persistent media" guarantee. The bytes are
   now deleted first and the row updated only on success.
2. **No orphan sweep existed.** Bytes written by a crash between staging and commit (or
   a location deleted while its file survived) were invisible to cleanup forever. Added
   a bounded sweep over the staging root that removes files no non-removed location
   references, gated by an `OrphanGrace` window so an in-flight stage is never removed
   from under a worker.
3. **A negative file age made files immortal.** The sweep compares `now - mtime`
   against the grace window; when the file is newer than the process clock (skew, or a
   restored file with a future mtime) that difference is negative, and every such file
   was skipped forever. It now falls back to the filesystem's own age.

Tests cover expiry-and-removal, preserving the row when the delete fails, and
reclaiming orphaned bytes.

### Publishers tested directly — and one more real defect
The three storage publishers had only been exercised indirectly through the worker.
Testing them directly found that **re-publishing an ephemeral asset failed**: `Finalize`
copies the staged bytes to their published path and then removes the source, so a second
publish had nothing to read (`openat op_pub/payload.verified: no such file`). The
idempotence added earlier therefore only held when the source happened to still exist.
Publishing now skips the move when the destination is already present.

Direct coverage now asserts, per publisher:
- **ephemeral** — records a live location with the exact TTL, the published bytes are
  readable at the recorded path at the expected size, and a republish leaves exactly one
  active location;
- **library** — writes under the private root at an opaque asset-derived path, records
  the matching digest, leaves no `.part` file, and the bytes equal the staged payload;
- **remote** — records an object location only after the store confirms the object at
  the expected size, and registers the `storage_backends` row so the foreign key
  resolves.

### Offsite upload did not verify itself
`internal/backup/offsite.go` had no direct test. Probing it found that `Upload`
returned the remote object's size but **never compared it** to the local file, despite
its doc comment saying the caller would — so a truncated or partially uploaded snapshot
would be reported as a successful offsite backup and stamped `verified_at`. The
comparison now lives in the uploader, where it cannot be forgotten.

Verified end to end on a live server after the change: backup → `restore-check` reports
`ok, integrity, foreign keys` all true, and a request still downloads 176444 bytes of
real PCM WAV.

### Docker re-verified after the recent fixes
The stack was rebuilt and re-run after the publisher, janitor, limit-engine and offsite
changes, since none of those had been exercised in a container:
- Both services up, `platform` healthy, image built from the current tree.
- Full journey through the nginx proxy: login → seed → search → request → grant →
  download, returning a real **176444-byte PCM WAV**.
- **Storage guarantee re-proven in-container**: with a short TTL, staging went from
  176,444 bytes to **0** (0 locations, 0 reserved), the metadata volume held only
  `platform.db`, and `grep RIFF` over the database found **no audio magic** anywhere;
  every location row was `expired` or `removed`.
- TTL values restored to their documented defaults afterwards and the Compose file
  re-validated.

### Admin authorization verified — and a panic path closed
Six admin endpoints had no HTTP-level test, so the role boundaries of the admin surface
were unverified. Writing them found a **crash**: `handleAdminProviders` dereferenced a
nil `Limits` service, and the server had **no panic recovery at all**, so the panic
dropped the connection with no response — a client could not distinguish a server bug
from a network failure, and missing wiring stayed invisible.

Fixed:
- `recoverPanics` middleware converts any handler panic into the standard 500 envelope
  and logs it with the request id.
- Optional services (`Metrics`, `Maintenance`, `Limits`, `Staging`) are nil-guarded, so a
  partially wired server answers `503 not_ready` instead of panicking.
- `RecordLimitOutcome` now ensures its `limit_policies` row exists before writing state,
  so a scope that was never configured cannot have its cooldown silently dropped by the
  foreign key.

`internal/api/admin_authz_test.go` now proves the boundary end to end:
- a plain **user** is refused on twelve admin routes and on a mutation;
- an **operator** may read the queue and providers but not users or storage policy;
- an **admin** reaches dashboard/users/storage but is refused the owner-only backups
  route and secret rotation;
- an **anonymous** caller gets 401.

Where my first expectations were wrong, the code was right and the test changed: rights
review is granted at moderator level and inherited by operator, and backups are
deliberately owner-only.

### Current totals
`go build`/`go vet`/`gofmt` clean; **15/15 Go packages pass**, including under
`-race`; **4/4 Playwright tests pass** against a live server.

### Continued work — more acceptance scenarios and two core fixes

New automated scenarios (`internal/testenv/acceptance_test.go`,
`maintenance_test.go`, `internal/workers/library_test.go`):
**T04** same title/distinct source ids, **T05** canonical URL variants, **T06** same
track/different profile, **T08** tag collision + Turkish metadata, **T11** fair
round-robin, **T12** delayed job does not block, **T13** Retry-After honoured,
**T15** auth failure → review, **T17** cache hit spends no budget, **T18** budget is
atomic under 20 concurrent claims, **T19** lease expiry fences the stale worker,
**T35** Local Library persists + serves hits with 0 provider calls, **T36** preset
switch keeps existing locations, **T40** ingest pause still delivers ready assets,
plus read-only refusal, full-maintenance worker stop, and library quota/disable
checks.

**Two real defects these tests exposed (both fixed):**

1. **The fair queue never rotated.** `ClaimNext` ordered by each sponsor lane's
   `last_served_seq` but never bumped it, so one user's backlog kept winning and other
   users were starved — the exact failure the fairness requirement exists to prevent.
   The scheduler now stamps a fresh `fair_served` sequence on both the job and the
   sponsor's lane at claim time.
2. **Budget reservation was not atomic.** Under 20 concurrent reservations the
   read-then-write transaction surfaced `SQLITE_BUSY` instead of admitting exactly the
   budget. It is now serialised, and T18 passes repeatedly under `-race`.

Also fixed: `read_only` maintenance did not refuse new requests (only `full_
maintenance` did); any all-web job was forced to ephemeral storage, overriding the
operator's Local Library choice; a null staging store in the library publisher caused
a panic instead of an error.

### Production-readiness audit (current phase)

Method: diffed the endpoint tables in MEGA_PROMPT.md §10.2/§10.3 against the routes
actually registered in `internal/api/*.go`, then read each handler group for stubs and
wiring gaps. Passing tests were *not* treated as evidence a feature exists.

**Admin endpoints in the spec but not implemented (25 of 59):**

| Area | Missing | Impact |
| --- | --- | --- |
| Assets | `GET /assets`, `GET /assets/{id}`, `POST /assets/{id}/check-health`, `POST /assets/{id}/reconcile`, `POST /assets/{id}/restore` | Admin cannot see or repair the actual media locations — the Library page shows tags but not "which file, in which mode, is recoverable". §8.1.1 requires exactly that view. |
| Upload | `POST /ingest/uploads` | No way to ingest a licensed file at all. Without it the only media source is the fixture. |
| Source mappings | `POST /tracks/{id}/source-mappings` | No way to attach a verified source to a track. |
| Tags | `POST /tags/bulk-preview`, `POST /tags/bulk-apply` | Bulk retagging documented but absent. |
| Queue | `POST /queue/{id}/retry`, `POST /queue/{id}/priority` | Operators can pause/resume/cancel but not retry or re-prioritise. |
| Requests/deliveries | `GET /admin/requests/{id}`, `GET /admin/deliveries/{id}` | List-only; no detail view. |
| Rights | `PATCH /rights/policies/{id}` | Policies can be created and revoked but not reviewed/edited. |
| Providers | `GET /providers/{id}`, `GET /providers/{id}/events` | List only. |
| Telegram | `POST /targets/{id}/test`, `GET|PUT /routes`, `POST /import-review` | Routing and target testing missing. |
| Storage | `POST /storage/cleanup-preview`, `POST /storage/cleanup` | Manual retention cleanup absent. |
| Observability | `GET /logs`, `GET /audit`, `GET /metrics/summary` | Audit log and metrics summary are read but never exposed. |
| Users | `GET /users/{id}` | Detail view missing. |

**User endpoints missing (3 of 26):** `POST /requests/{id}/retry`,
`POST /requests/{id}/deliveries`, `POST /me/telegram/link`, `POST /me/telegram/unlink`.

**Functional gaps confirmed by reading code, not missing routes:**

1. **No real media source.** The only registered provider was `fixture`, which
   synthesises a sine tone. There is no upload provider, so "authorized media" was
   never actually authorable.
2. **Telegram upload buffers the whole file in RAM.** `internal/telegram/client.go`
   copied the entire file into a `bytes.Buffer` before sending — the exact anti-pattern
   §8.2 forbids. A 2 GB local-Bot-API upload would OOM the container.
3. **No bot update processing.** The client can `getUpdates` and the fake server can
   serve them, but nothing consumes updates: no polling loop, no command handlers, no
   `/link` flow, no callback handling. `telegram_links` and `telegram_link_tokens`
   tables exist and are unused.
4. **No upload provider**, therefore uploads cannot reach the acquisition worker.

#### Media acquisition — DONE

`POST /admin/ingest/uploads` implemented, plus the provider that makes it reachable.

- **`internal/providers/upload`** — an authorized source backed by files an operator
  supplied. `Resolve` stats the file and sniffs only its header; `Open` streams it.
  It never claims a SHA-256 it has verified itself, so the worker's integrity check is
  computed from the bytes actually read.
- **`internal/ingest`** — streams the multipart body straight into the staging root with
  a hard byte ceiling and hashing (`os.File` → `ephemeral.Write`), sniffs the real
  container, refuses anything that is not WAV/FLAC/M4A/MP3/OGG, refuses a file whose
  container contradicts the named profile, then `Promote`s it to `source/<xx>/<token>.audio`
  and records the mapping + asset with `recoverability=location_only`.
- **Rights gate.** An upload cannot create permission: the track must already carry an
  approved, unexpired policy. This is enforced in the service, not the handler.
- **`ephemeral.Store.Promote`** — root-scoped rename with a bounded streaming
  cross-device fallback; never buffers the file.

**Two defects found while building it:**

1. **The upload was invisible to admission.** Recording a `source_mappings` row is not
   enough — admission builds every asset from `track_rights.approved_source_mapping_id`,
   so the upload was correctly ingesting bytes that *no request could ever reach*. The
   first end-to-end run failed with `source_not_found` at the worker. Ingest now points
   the track at the uploaded mapping inside one transaction.
2. **Leftover staging on every refusal path.** A rejected container or oversize stream
   had to remove the partial file; each refusal path now does, and the tests assert
   staging is empty afterwards.

Verified by `internal/testenv/upload_test.go` (real 16-bit PCM WAV → upload → request →
worker → published bytes compared byte-for-byte with the uploaded file) and
`internal/api/ingest_test.go` (multipart over HTTP incl. 403 for a plain user, 403
without CSRF, 415 for non-audio).

#### Telegram upload streaming — DONE

`internal/telegram/client.go` copied the whole file into a `bytes.Buffer` before sending,
so a 2 GB Local Bot API upload would have buffered the entire file in RAM. Replaced with
a `multipartBody` `io.ReadCloser` that emits the field prologue, streams the file from
its staged handle, then the closing delimiter, and sets `ContentLength` so the request is
not sent chunked.

`stream_upload_test.go` proves it: a 6 MiB source is pulled in many small reads while the
request is in flight, the server receives framing + file, and a declared-vs-actual length
mismatch is rejected rather than published with a wrong size.

#### Telegram link + bot commands — DONE

The bot could `getUpdates` but nothing consumed updates: no polling loop, no commands, no
`/link`. `telegram_links`, `telegram_link_tokens` and `telegram_updates` were fully
designed in the schema and completely unused.

- **`telegram/links.go`** — one-use link tokens (SHA-256 at rest, 8-minute TTL, consumed
  in one transaction so two redemptions cannot both win), identity linking with the
  Telegram user id stored as a keyed hash and the private chat id sealed by the vault,
  unlink, and the update ledger (`RecordUpdate` → `processing_state`) that makes
  at-least-once polling safe.
- **`telegram/bot.go`** — command dispatch: `/start` (incl. the `link_<token>` deep-link
  form), `/link`, `/help`, `/privacy`, `/search`, `/queue`, `/status`, `/myrequests`,
  `/cancel`, plus inline-keyboard callbacks. Personal commands are **ignored outside the
  private chat**, so one person's history can never be posted into a group.
- **`telegram/poller.go`** — long polling per bot, resuming from the last persisted
  update id (not replaying the backlog and re-sending replies), with Telegram's
  `retry_after` taking precedence over our backoff.
- **`app/botbridge.go`** — real catalog/requests adapters. Admission from the bot is
  scoped to the linked user and never sets fallback consent, which only the user can give.
- **`POST /me/telegram/link`** and **`/me/telegram/unlink`** implemented. The token is
  minted only from an authenticated web session — if the bot could mint one, anyone who
  found it could bind an identity to somebody else's account.

**Tests (8 new):** link flow incl. replay and consumed-token refusal, TTL expiry,
unlinked-chat sees nothing (and the lister is never consulted), linked user sees only
their own rows, group commands ignored *and no reply sent*, replayed update is
idempotent, poller processes + resumes without replay, poller honours `retry_after`.
The group-privacy guard was mutation-tested: removing it makes the test leak "Song" into
a group and fail.

#### Things this phase caught that were already broken

- The OpenAPI contract test only scanned `mux.HandleFunc(...)`, so my upload route —
  registered with `mux.Handle(...)` — was silently exempt from the "documented exactly"
  rule. It is now a plain `HandleFunc` and the route was added to `openapi.yaml`.
- `telegram.ChatInfo` had no JSON tags, so `chat.type` never decoded and the group-vs-
  private check could not have worked against the real API.

#### Endpoint audit — all 59 admin + 26 user endpoints now exist

The spec diff went from **25 admin + 3 user endpoints missing** to **0**. New surface:

| Group | Added |
| --- | --- |
| Assets | `GET /assets`, `GET /assets/{id}`, `POST check-health`, `POST reconcile`, `POST restore` — the §8.1.1 view of which file exists in which mode and whether it can be rebuilt |
| Upload | `POST /ingest/uploads` (see above) |
| Mappings | `POST /tracks/{id}/source-mappings` with real Apple URL validation |
| Tags | `POST /tags/bulk-preview`, `POST /tags/bulk-apply` |
| Queue | `POST /queue/{id}/retry`, `POST /queue/{id}/priority` (bounded ±100 so the fair lane cannot be permanently starved) |
| Detail views | `GET /users/{id}`, `/requests/{id}`, `/deliveries/{id}`, `/providers/{id}`, `/providers/{id}/events` |
| Rights | `PATCH /rights/policies/{id}` — produces a **new version**, never rewrites history |
| Telegram | `POST /targets/{id}/test`, `GET|PUT /routes`, `POST /import-review` |
| Storage | `POST /storage/cleanup-preview`, `POST /storage/cleanup` — preview counts protected locations separately from removable ones |
| Observability | `GET /audit`, `GET /logs`, `GET /metrics/summary` |
| User | `POST /requests/{id}/retry`, `POST /requests/{id}/deliveries`, `GET|POST /me/telegram[/link|/unlink]` |

**Defects this batch exposed:**

1. **`Retry` violated `job_requests_one_active_per_request`.** Attaching the request to a
   new job without detaching it from the old one hit the unique index and failed every
   retry. Caught by the first test written against it.
2. **`go vet` caught a copied mutex.** I added the access-log ring as a value field on
   `Server`, but `NewServer` copies the struct — every write would have raced on a
   detached mutex. It is a pointer now.
3. **The asset reconcile path used an enum that does not exist** (`AssetMissing`); the
   real state is `AssetUnavailable`.
4. **Cleanup ordering:** bytes must be deleted before the location row is marked removed,
   otherwise the janitor can never find the orphaned file again. The cleanup endpoint
   follows the same order the janitor does.

**Tests added:** retry re-queues and reuses the request row (and refuses another user's
request, and refuses a live one); redelivery refuses before the asset is ready and
refuses a mode the policy does not permit; operator retry clears the failure and is not
allowed on a ready job; priority actually changes claim order.

#### Browser verification (real UI, live server)

Ran the built SPA against a live server on `127.0.0.1:18099` and walked the flows:

- **Login → upload → request → download.** Selected a track, uploaded a real
  352,844-byte 44.1 kHz stereo PCM WAV through `/admin/upload`, saw the measured facts
  echoed back (container, 344.6 KB, 2 s, SHA-256), requested the track, and downloaded
  the result. **The downloaded file's SHA-256 matched the uploaded file exactly**
  (`d6a1578…cad`), and `file(1)` confirms real RIFF PCM audio. This is the first time
  the platform has round-tripped a real, non-synthetic file.
- **Assets page** shows state, format, size and recoverability, with working
  health/reconcile/restore actions.
- **Telegram link page** correctly reports "no bot configured" and offers the mint
  flow when a bot exists. Minting a one-use token through the API produced a valid
  deep link and `/link <token>` command.

**Defect found only because of the browser pass:** the Assets page showed
"Kaynaktan" (recoverable from source) for an asset the upload page had just labelled
"Yalnızca konumdan". Every publisher was hardcoding
`SetAssetRecoverability(..., source_available)` after publishing, silently overwriting
the honest value ingest had set. So the platform would have promised a web fallback for
a file that no longer existed anywhere once staging was cleaned — the exact failure
§8.1.1 exists to prevent.

Fixed by deriving recoverability from the source mapping instead of asserting it:
a durable remote source, or a durable library/remote copy, is `source_available`;
an upload or a Telegram-only copy is `location_only`. Two tests pin both directions, so
the value is a real distinction rather than a constant.

**Operational note:** two server processes ended up bound to the same port during this
pass, and the stale binary served requests, making a fix look ineffective. The cleanup
now uses `lsof -ti :18099 | xargs kill`. Worth remembering when verifying restarts.

#### Git hygiene — DONE

`platform/` had 5,014 untracked files, of which 4,800 were `node_modules` plus a live
`platform.db` and `web/dist` build output. A `platform/.gitignore` now covers:

- runtime data: `*.db`, `*-wal`, `*-shm`, `/data/`, `/bin/`, staging/library roots;
- secrets: `.env` (with `!.env.example` re-included), `*.key`, `*.pem`, `*credentials*`,
  `secrets/*` except the README that documents how to create them;
- build output: `web/node_modules/`, `web/dist/`, coverage, Playwright reports,
  `*.tsbuildinfo`, Go test artifacts;
- editor and OS noise.

Untracked file count went **5,014 → 209**, and every remaining file is source, docs,
config or a template.

**Secret cleanup.** Two files under `deploy/secrets/` (`platform_master_key`,
`platform_backup_key`) were placeholder-shaped values that would have been committed and
then silently used as real encryption keys by anyone following the README. They are
deleted and replaced with `deploy/secrets/README.md` showing the generation commands;
the README's setup block now generates both keys. `make compose-up` gained a
`compose-secrets` prerequisite that names the missing file and the command to fix it,
instead of Docker failing with `source path does not exist`.

#### Docker verification — DONE

`make compose-up` built and started the stack; `platform` reported **healthy** with
`ReadonlyRootfs=true` and `User=65532` (distroless non-root), and `proxy` served on :80.

Through the proxy (not the container's internal port):

- `/healthz` → 200, `/api/platform/v1/status` → normal;
- seeded the fixture catalog, then **uploaded the same 352,844-byte WAV through
  `/admin/ingest/uploads` inside the container** — measured bytes, duration and SHA-256
  identical to the host run;
- requested it, took a grant, and downloaded it: **SHA-256 matched exactly**
  (`d6a1578…cad`) with nginx in the path;
- `GET /admin/storage/usage` reported exactly one 352,844-byte ephemeral location and
  zero library bytes — no stray copy;
- `make compose-down` removed the volume and network cleanly.

**Test flake found and fixed:** `TestPollerProcessesAndPersistsUpdates` cancelled the
poller as soon as the *first* update was persisted, then asserted both were. Under
`-race` the loop sometimes had not reached the second one. It now waits for both, with
a 5 s deadline, and passes 5 consecutive `-race` runs.

### Final polish pass — UI redesign, licensed remote, production readiness

#### Defects found before any UI work

1. **Invite acceptance was completely broken.** Every invite returned HTTP 500:
   `invites.consumed_by` has a foreign key to `users`, and `ConsumeInvite` stamped the
   invite *before* the account existed, passing the literal string `"pending"`. No test
   covered the flow — it is the only way a non-owner account can exist. Fixed by
   `db.PeekInvite` (read without consuming) + `ConsumeInvite` after the user is created,
   both inside one transaction, so a failed signup leaves the invite usable.
2. **A duplicate username returned 500 instead of a usable error.** The error had no
   sentinel. `auth.ErrUsernameTaken` now maps to `409 username_taken`.
3. **`limits.Policy` serialised with Go field names.** The admin providers page parsed
   `policy.Mode` by guessing; the wire format is now a documented snake_case contract
   with JSON tags.

#### UI redesign

The frontend was a functional admin tool: plain tables, one flat nav, and raw backend
enums leaking to users. It is now a design system plus rebuilt screens.

- **`styles/tokens.css`** — one token layer (type scale, 4px spacing, radii, motion) and
  two first-class palettes. Dark is the default because a music library is an evening
  surface; light follows the OS and an explicit toggle that persists.
- **`styles/components.css`** — cards, forms with focus rings, status pills, tabs,
  meters, charts, skeletons and empty states, all reading tokens.
- **`components/icons.tsx`** — 26 inline SVG icons; no icon dependency.
- **`ui.tsx`** — every backend enum now maps through `stateLabel` / `resolutionLabel` /
  `modeLabel` / `maintenanceLabel` / `roleLabel` / `presetLabel`. An unmapped code is
  de-underscored and capitalised, so `waiting_rate_limit` can never reach a badge.
- **Screens rebuilt:** login, search (with suggestions and "continue where you left
  off"), track detail (radio-card quality picker, delivery modes), my requests (live
  badge, queue position and ETA, per-row actions), Telegram linking (explains itself,
  copy command, deep link), admin dashboard (real data, chart with tooltips), queue
  (filters, retry/priority actions), providers (budget meter, cooldown stats).

**Mobile:** admin tables collapse to labelled rows via `table.responsive` instead of
overflowing; the header becomes two rows so all four nav items stay reachable.
Verified with a scripted pass over 19 pages at 1280px and 390px: **zero horizontal
overflow, zero raw enums, zero unexpected alerts.**

#### Functional gaps closed

- **`providers/licensedremote`** — the spec lists this package and `licensed_remote` was
  already accepted as a source kind *and treated as durable*, but no provider
  implemented it: an asset mapped to it would have claimed recoverability and then
  failed at acquisition. Now implemented with SSRF guards: the origin is
  operator-configured only, relative keys only, private/loopback/plain-http refused
  unless explicitly allowed, cross-host redirects refused, byte ceiling enforced at read
  time. 8 tests.
- **AMDL diagnostics** had no test behind its "read-only, allow-listed, redacted"
  promise. 4 tests now prove only `GET /api/v1/*` fixed routes are reachable and that a
  private engine returning secrets cannot leak them.

#### Production readiness

- Clean Docker install from an empty state: build, start, seed, upload a real WAV,
  request, download **byte-identical through the nginx proxy**.
- **Restart policy corrected to `always`.** `unless-stopped` left the service down behind
  a 502 after an abrupt exit. Verified that process death inside the container now brings
  it back healthy with no operator action, and that an explicit stop is still honoured.
- Docker Desktop `AutoStart` enabled so the stack returns after a reboot.

### Re-audit pass — mobile readability, invite entry point, library delivery

The section above reported an automated audit with "zero problems". That measurement was
correct but insufficient: it checked document overflow, not whether content had width.
Independent browser review at 390px with populated results showed the song titles at
**0px** while the overflow check still passed. Fourteen defects were found and fixed; the
full table is §12 of [FINAL_REPORT.md](FINAL_REPORT.md).

Highlights:

- Mobile search and request rows now keep the title readable (two-column grid under
  720px); the status badge sits below it, and DOM order matches the visual order.
- `/invite?token=…` now opens a real signup screen. Previously it redirected to `/login`,
  making the only path to a non-owner account unreachable.
- The admin user list showed every account as `user`; the select's `value` was a display
  label that matched no option.
- **Library delivery works end to end.** `LibraryPublisher` was registered without its
  staging store (every placement failed permanently), grants opened library files through
  the staging root, and the request snapshot only queried ephemeral locations — so the
  feature existed, wrote nothing, and could not have been downloaded.
- Server now distinguishes the active-request cap from the daily cap.

Evidence: `go vet` clean, 22 packages under `-race`, 11 Vitest, 17 Playwright,
`tsc --noEmit` clean, build OK. Every fix was validated by reverting it and watching the
new test fail.

### Fourth pass — Remote Web delivery, admin operations, isolated test runs

- **Remote Web delivers.** Grants stream from the object store with Range honoured at the
  store; the request snapshot reports `web_remote`; the store is wired only when
  configured and fails closed otherwise. Three tests, two mutation-checked.
- **Admin Requests list fixed.** An unfiltered call produced `WHERE user_id = ''` and
  showed nothing; an empty id now means every user.
- **Three missing admin operations built** — provider cooldown/quota, per-user quotas,
  and track + rights creation. Building them exposed a scope bug (saves went to the
  provider id instead of the policy's scope, so every write 409'd).
- **`make e2e` is self-contained**: own server, temp database and port, seeded, torn down.
  It no longer touches the operator's data; verified across repeated runs.

### Fifth pass — Public access and the local-first guest experience

The public page is a second product surface, not a differently-coloured copy of the member
app: `/public` carries no member chrome, `/public/device` is a browser archive, and
`/admin/access` is one switch plus the link to share.

**What was built.** One `login_required` row (`public_access`, optimistic versioning) with
guest mode derived as `!login_required`. A separate `allow_guest_download` column on the
rights policy, so widening member access can never widen public access. A guest workspace
in its **own SQLite file** so member backups never carry visitor data. Opaque tokens
(SHA-256 at rest, HttpOnly cookie), a generation counter that invalidates every session and
grant when access is closed, and a guest publisher that has no reachable path to the
library, the object store or Telegram.

**Defects found by driving the real server, not by reading code:**

- A guest admission failed with `FOREIGN KEY constraint failed` because `sponsor_user_id`
  was NOT NULL; a `"guest"` sentinel user would have polluted member counts, so the column
  became nullable and guest jobs carry NULL.
- `BumpFairServed` inserted a `queue_lanes` row for the empty sponsor, breaking the same
  FK. Guest jobs now skip the lane write.
- `destinationMode` iterated `job_requests`, which a guest job has none of, and fell
  through to `provider_transient`.
- `EligibleJobs` joined `providers ON p.enabled = 1` — a cross join naming an arbitrary
  provider. Now joined through `source_mappings`.
- The publisher `alternates` loop could overwrite the guest choice when names matched,
  writing two locations for one job. Guest publish now returns early into a function with
  no access to member publishers.
- `RecordRange` keyed coverage per *transfer*, but each grant opens a new transfer, so a
  resumed download never reached completeness. Keyed on the request instead.
- Guest sibling counts were queried inside a main-DB transaction; the two databases are
  separate files. Moved to the guest store.
- `AdmitGuest` used the policy id where the member path uses the scope key, so the same
  track produced two jobs. Both paths now share one `LogicalKey`.
- CSRF rotated on every session resume, staling the page's token. Only the session
  endpoint rotates now.
- `/public` rendered the full search UI while access was closed, and an `useEffect` keyed
  on the `requests` array polled ~30 times/second and tripped the rate limit. The gate
  branches on an error code, and polling is keyed on a derived boolean.
- 54px of horizontal overflow at 768/390/320 came from the fixed sheet's `right: 0` plus
  scrollbar width; `overflow-x: clip` on the shell fixed it. Measured 0 at
  320/360/390/430/768/1280/1440, light and dark.
- The detail sheet rendered as a fixed dialog on desktop; the `mobile-sheet` class was
  applied unconditionally. Now scoped to `max-width: 880px`.
- A long placeholder was cut mid-word on phones because the paste button kept its label.
  The label collapses to its glyph below 880px; the input grew from ~120px to 169px.

**Verification.** `go test ./...` green (no failures), `go vet` clean, `gofmt` clean,
`tsc --noEmit` clean, Vitest 11, Playwright **36 passed** via `make e2e` on the throwaway
instance. Three deliberate mutations each failed the test written to catch it: binding the
guest to a member publisher (all five presets failed), counting a partial range as
delivery (two tests failed), and making the second download hit the network (the local
archive test failed with the exact unexpected call). All were reverted and re-verified.

A real download produced 176,444 bytes, SHA-256
`056393f60b357e317f883e2fc42b775b1a5786ea3031f693df609cd44ab996dc`, stored as a Blob in
IndexedDB; the second copy, downloaded with every `/api/**` request aborted, matched byte
for byte with zero API calls.

**Known gaps.** `npm run lint` cannot run: the script invokes `eslint`, which is neither a
dependency nor configured. This predates this work and was left alone rather than changing
the toolchain silently. `make verify-changed` also runs `apps/desktop`, whose pixel tests
fail on a clean HEAD; nothing under `apps/desktop` was touched here.

### Sixth pass — audit fixes: concurrent delivery, mobile download, repeat download

An independent audit over `946888ce` reported three failures that the existing tests had
let through. All three reproduced exactly as described before any change was made:

| Order | Result before the fix |
| --- | --- |
| Member first | job ready; member ready; **guest queued, grant 409** |
| Guest first | job ready; member queued, **"asset is no longer available"**; guest ready |
| One guest, empty queue | reported `queue_position: 2` |

**Why it happened.** Member and guest admission share one job per asset key, which is what
makes one provider call serve both. But `publish` branched on the job's *sponsor*: a
guest-sponsored job returned into `publishGuest`, which never touched member state, and a
member-sponsored job promoted all watchers without writing a guest copy. Whichever
audience arrived second starved until its own TTL.

**The fix.** The shared job is right and was kept. `publish` now writes the guest copy
first — the member publishers *move* the staged file, so reading it afterwards failed with
ENOENT — and the guest branch only takes a job exclusively when no member is waiting
(`hasMemberWatchers`). Both audiences land in one transaction.

**Mobile download.** The sheet's single action always called `startDownload`, so with a file
already prepared it re-POSTed the request instead of collecting it; the working button sat
behind the scrim, unusable on a phone. The sheet is now bound to the track's request and
offers one state-appropriate action (İndir / Dosyayı al / İptal / Cihazdan indir), with the
queue position, ETA and expiry shown.

**Repeat download.** The idempotency key was `web:track:profile:revision` — a constant per
track. Once a request expired, every later click replayed that dead record and the visitor
could never download the song again. The key is now a per-attempt intent, held while the
attempt is in flight and released once the server has it.

**Defects found while fixing the above, none reported by the audit:**

- A concurrent-reader race (`TestConcurrentReadersRaceCleanup`, ~2 failures in 20 runs on
  unmodified code): the first completed delivery deleted the file while a second valid
  grant had not opened its transfer yet, handing that reader a 410. Cleanup now also waits
  for grants that have never started a transfer.
- `PATCH /admin/rights/policies/{id}` inserted a new version but never repointed
  `track_rights`, so **every rights edit was inert**: the screen reported success and the
  catalog kept serving the old answer. Found by toggling the new guest control and watching
  the visitor's search results not change. `ReviseRightsPolicy` now inserts and repoints in
  one transaction.
- The guest download location was absent from `nginx.conf`, so guest transfers fell through
  to buffered proxying — spooling whole tracks to a temp file — and the grant token in the
  path was logged.
- A pasted Apple Music URL was written to the address bar and browser history by
  `setParams({ q })`. The query now stays in component state; a legacy `?q=` link is read
  once and the URL cleared with `replace`.
- Anonymous `/` sent visitors to `/login` even with guest access open, and the sign-in page
  had no way back to the catalog.
- The rights screen had no guest control at all despite the backend supporting it.

**Verification.** `go test -race ./...`, `go vet`, `gofmt`, `tsc --noEmit`, Vitest 11, and
Playwright **39 passed**. A real guest download through local nginx produced 176,444 bytes,
SHA-256 `056393f6…ab996dc`, and the nginx log contained zero `/guest/downloads/` entries.

Every new regression test was confirmed to fail on the old code: the shared-job tests (both
orders), the queue-position test, the mobile sheet test, and the rights-revision tests.

### Seventh pass — real AMDL engine bridge (working tree, not committed)

- `internal/amdlengine` now imports authoritative song metadata over the engine HTTP API,
  creates the local track/mapping/rights rows atomically, submits or adopts engine jobs,
  waits with acquisition-lease heartbeats, and streams the finished file through the
  existing provider/publisher/delivery pipeline. Apple credentials and DRM stay in AMDL.
- Engine paths are accepted only beneath `PLATFORM_AMDL_ENGINE_LIBRARY_ROOT` after symlink
  resolution. A stale `done` record whose file was deleted gets one song-scoped audio reset,
  not an album/library reset.
- Migration `007_amdl_engine.sql` adds the ALAC/M4A profile and comma-separated source
  allowlists. Existing fixture, upload and licensed-remote WAV profiles keep their IDs.
  Member and guest admission reject cross-source profiles.
- Unknown Apple **song** links can be imported by members when the engine is enabled.
  Guest import is separately opt-in with `PLATFORM_AMDL_ENGINE_GUEST_DOWNLOADS`; public
  access and per-track guest rights remain independent fail-closed gates.
- The admin profile endpoint accepts `source_id`; the upload page asks for upload-compatible
  profiles, preventing the new ALAC profile from becoming the default for WAV uploads.
- Album, artist and playlist links remain outside this bridge; the verified flow is one
  Apple Music song link.

**Verification.** `go test ./...`, `go vet ./...`, targeted `go test -race` for the engine,
catalog, guest adapter and workers, TypeScript, Vitest 11, production Vite build, and
Playwright **42/42** all pass. The first browser run caught the upload-profile regression;
after the source-aware fix, the complete suite passed.

A real anonymous download through the liquid public UI used
`https://music.apple.com/us/song/irresistible/1562043822`. The engine's targeted reset job
`job_f930c6333f83bc606e303532e51a331a` completed 1/1 track. The browser received
`Blair St. Clair - Irresistable.m4a` (19,415,400 bytes); `file(1)` identified both the
browser copy and engine output as Apple iTunes ALAC/AAC M4A, and their SHA-256 hashes match:
`034cbf311d60f459e001d4c6f1a91a52916510a56d757e082a2a739641972a2e`.

The isolated verification instance is `http://127.0.0.1:8080/public`, with runtime state in
`/tmp/amdl-engine-ui.OIWADy`. These integration changes are intentionally uncommitted and
unpushed pending separate approval.

### Eighth pass — authoritative album artwork (working tree, not committed)

- The engine lookup already returned Apple's real `artwork_url`; the platform dropped it.
  Migration `008_artwork.sql` now stores that authoritative template on the canonical track.
  New imports persist it and older imports backfill it lazily on their next member/guest link
  search. Backfill is best-effort and never hides an otherwise valid older track.
- `internal/artwork` proxies the image same-origin. It allows only HTTPS Apple `mzstatic.com`
  hosts, validates redirects, fills `{w}x{h}` templates (640px WebP by default), preserves
  pre-signed URLs verbatim, caps responses at 4 MiB and verifies JPEG/PNG/WebP signatures.
  Remote URLs and signed queries are absent from client DTOs and error logs.
- Member artwork requires `PermCatalogRead`; guest artwork repeats the guest session and
  `TrackCandidate.Eligible` checks. DTOs expose only the relative same-origin endpoint.
- `Cover` renders the real image in public results/detail and member search/detail, retains
  the liquid progress overlay, and restores the previous initials fallback on image error.
- OpenAPI documents both artwork routes. Proxy, backfill, DTO and image-error regression
  tests were added.

**Verification.** Full `go test ./...`, `go vet ./...`, targeted race tests, TypeScript,
Vitest **12**, production build and Playwright **42/42** pass. Against the real engine and
the previous import, migration 008 applied and lazy backfill populated the cover. Public
row and panel images both completed at **640×640**. Member and guest endpoints returned
**200 image/webp**, 19,850 bytes; the member proxy bytes matched a direct Apple CDN fetch
with SHA-256 `45a2c3648216a42e03614b69d06a0da7e8468ec5df55f970af6c965f5e8de1fd`.
One transient upstream 502 was observed during the first live attempt; the next real fetch
returned 200. Safe upstream status/signature logging was added without logging remote URLs.

### Ninth pass — public-readiness audit (source review; no code changes)

The real engine download and artwork paths were re-checked, then the public surface was
audited with negative HTTP tests, SQLite inspection, an independent code review, and the
already-green `make -C platform verify` / Playwright 42/42 suites. The verdict is: **good
local demo, not ready for anonymous internet exposure**.

Release-blocking findings:

- Five concurrent imports of one previously unseen song produced four HTTP 500 responses
  and one success; server logs showed `SQLITE_BUSY`. `amdlengine/importer.go` uses a
  deferred read-then-write `DB.Tx`; `db/open.go` already documents the lock-upgrade hazard
  and provides `WriteTx` for this pattern.
- Cookieless guest GETs mint session rows through `ResumeOrIssue` without the session
  budget applied to `POST /guest/session`; five fresh clients created five rows. This is a
  public database-growth/DoS path.
- Migration `006_guest_jobs.sql` drops `acquisition_jobs` while foreign keys are enabled;
  `job_requests` has `ON DELETE CASCADE`. A minimal SQLite repro deleted the child row
  (1 → 0). A real v5 database upgrade still needs a backup-copy verification before shipping.
- Guest download grants are bearer URLs and `PrepareGrant` does not validate the current
  access generation. Rights are re-checked on every GET/HEAD, but an old grant can survive
  a close/reopen cycle for its bounded TTL if the old cookie is not used to revoke it.
- Worker failure and member-cancel paths do not propagate terminal state to the separate
  guest database; queued guest requests can remain stuck and consume quota.
- With engine guest downloads enabled, anonymous song import creates approved rights and
  automatically opts the track into guest delivery. This is an explicit opt-in, but it is
  unsafe for an internet-public instance using the operator's real Apple account.
- The verified ALAC file is reported as `m4a`/AAC: the worker discards the sniffed codec,
  stores the container as `ActualCodec`, and checks only `ExpectedContainer`.

Additional public/deployment risks confirmed in code: proxy clients share one rate-limit
identity because `clientKey` ignores nginx's `X-Real-IP`; the shipped Compose file loads a
development/fixture/bootstrap example env; the guest janitor omits the live-grant guard used
by HTTP cleanup; provider timeout/heartbeat settings are not fully wired; guest quota checks
have a check-then-act race; artwork has no server-side cache; only single-song links and
local-catalog text search are implemented.

The access fail-closed check passed for new sessions: closing access made a fresh guest
session return 403, and the original open setting was restored afterward (access version 3).
`/healthz` and `/readyz` remained 200 with schema version 8. The next implementation pass
should add regression tests for each finding before fixing them, starting with concurrency,
session minting, migration safety, grant generation, guest failure propagation, and codec
verification.
