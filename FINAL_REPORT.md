# AMDL Platform — Final Report

Specification: [MEGA_PROMPT.md](MEGA_PROMPT.md) · Status log: [IMPLEMENTATION_STATUS.md](IMPLEMENTATION_STATUS.md)
Location: `platform/` — an independent Go module (`github.com/kadirjohn/amdl-platform`)
plus a React SPA. No upstream `amdl` engine package was modified.

---

## 1. What was built

### Backend (Go)

| Package | Responsibility |
| --- | --- |
| `internal/db` | SQLite (WAL, `foreign_keys`, `busy_timeout` on every connection), embedded migrations + `schema_migrations`, transaction helper, integrity check, and every SQL query in the platform |
| `internal/domain` | Typed IDs, request/job/delivery/asset enums, records mirroring columns (never serialized directly) |
| `internal/ids` | crypto/rand typed identifiers (`trk_`, `req_`, `job_`, …) and opaque tokens |
| `internal/rbac` | Argon2id password hashing (PHC, rehash detection), role→permission map, `Principal.Can`, Download-Only preset |
| `internal/auth` | Sessions (hashed tokens), CSRF per session, invites, bootstrap owner, brute-force window, constant-time dummy verify |
| `internal/secrets` | AES-256-GCM vault with versioned envelope, keyed equality hashes, token masking |
| `internal/catalog` | Offline Apple URL parser, query classifier, Turkish/Unicode normalization, hashtag slugs, FTS5 search, asset logical key |
| `internal/requests` | Admission transaction: idempotency, dedup into one job, rights × preset × permission intersection, budgets, batches, cancel |
| `internal/queue` | Fair scheduler (priority → least-recently-served lane → enqueue seq → id), fencing leases, crash recovery, ETA |
| `internal/limits` / `internal/errorsx` | Fixed/adaptive cooldown math with overflow protection; HTTP/Telegram classification; Retry-After parsing |
| `internal/providers` | `Provider` contract, offline fixture provider (real synthetic WAV), narrow read-only AMDL diagnostics client |
| `internal/media` | Container sniffing, WAV header parsing, upload allowlist |
| `internal/storage/ephemeral` | Root-scoped (`os.OpenRoot`) staged writes with hashing, byte ceilings, path-escape/symlink rejection |
| `internal/delivery` | Hashed download grants, Range streaming, native Telegram delivery with cache hits, fallback |
| `internal/telegram` | Typed Bot API client, token redaction, in-memory `FakeServer` for tests |
| `internal/workers` | Acquisition pipeline, delivery outbox, limit engine, library publisher, janitor |
| `internal/events`, `maintenance`, `metrics`, `backup`, `api`, `app`, `seed` | SSE ledger, maintenance modes, dashboard/Prometheus, snapshots + restore-check, HTTP surface, wiring, demo catalog |

### Frontend (`web/`)
React 18 + TypeScript + Vite, one design system (light/dark, responsive). User:
Search, Track, MyRequests, Account. Admin: Dashboard, Queue, Requests, Deliveries,
Library, Rights, Users, Storage, Providers, Maintenance, Backups. Every page reads
real endpoints; there is no placeholder data.

### Infrastructure
`deploy/Dockerfile` (Node build → static Go binary → distroless non-root),
`deploy/compose.yml` (platform + nginx), `.env.example`, `nginx.conf`,
`Makefile`, `openapi.yaml`, six docs.

---

## 2. Verified scenarios (real evidence)

### Automated Go tests — `go test ./... -race` → **19/19 packages, 230 tests OK**

| Test | Proves |
| --- | --- |
| `TestT03_TwentyUsersOneJob` | 20 concurrent users, same asset → exactly **1** acquisition job, 20 requests, **0** provider calls at admission, exactly 1 provider open at acquisition, all 20 `ready` |
| `TestT02_Idempotency` | 50 concurrent identical submissions → 1 request row; 20 users sharing a key → 20 requests (per-user scoping) |
| `TestT09_CancelOneUserKeepsJob` | Cancel affects only the canceller; sponsorship moves; last watcher cancels the queued job |
| `TestScenario1_FirstRequestThenCacheHit` | Second user gets `local_ephemeral_hit` with **0** further provider calls and no second job |
| `TestEphemeralBytesAreRemovedAfterTTL` | After TTL with no leases: staging **0 files**, location `removed`, request history intact |
| `TestActiveLeaseKeepsFileAlive` | A live transfer keeps bytes past TTL; deleted after the lease finishes |
| `TestCacheHitNoUpload` / `TestCrossBotFileIDRejectedAndMarked` | Native cache hit sends `file_id` with no upload; another bot's `file_id` is refused and marked `missing` |
| `TestDeliveryRetriesOn429` / `TestDeliveryFallsBackToWebOnForbidden` / `TestDeliveryWithoutConsentDoesNotFallback` | Delivery-only retry honours `Retry-After`; 403 falls back only with consent; no consent → clean failure |
| `TestParseAppleURL*` | Accepts song/album/`?i=` links; rejects http, userinfo, ports, IP hosts, control chars, bad paths, host-suffix attacks |
| `TestNormalizeKeyTurkish` | `İstanbul`/`ISTANBUL`/`ı` all fold to `i`; display metadata preserved |
| Path/security tests | Traversal, symlink, oversize stream rejected; range parsing 200/206/416; chunked filename sanitization |
| DB tests | Migration replay, FK enforcement, active-job index ↔ `domain.ActiveJobStates()` parity, seeded permissions ↔ code parity |

### Live HTTP run (real server, real SQLite, real bytes)
- `/healthz` → `{"status":"ok"}`; `/readyz` → `{"schema_version":4,"status":"ready"}`.
- Login → session cookie + CSRF. `GET /catalog/search?q=Gece` → `Gece Yolu`, `Demo Sanatçı`.
- `POST /requests` → `new_acquisition` with ETA → worker → `state:ready`,
  `active_delivery_mode:local_ephemeral`.
- `POST …/download-grant` → `GET /downloads/{token}` → **200**, 176444 bytes,
  `Content-Type: audio/wav`, `file(1)`: *RIFF WAVE, PCM 16-bit stereo 44100 Hz*.
- `Range: bytes=0-99` → **206** `Content-Range: bytes 0-99/176444`; bad range → **416**;
  no cookie → **401**; another user's request → **404**; no CSRF → **403**.
- Janitor after forced expiry → staging **0 bytes**, location `removed`.
- `platform backup` → snapshot + manifest; `platform restore-check` →
  `ok:true, integrity_ok:true, foreign_keys_ok:true`, row counts match, mode `0600`.

### Browser (Playwright against the live server) — **11/11 pass**, plus 8 Vitest

Login → search → request → row reaches `Hazır` with a working `İndir`; admin
dashboard renders real metrics; mobile viewport navigation works; SSE list updates;
admin storage and remote-store flows; Telegram onboarding rejects a bad token with an
actionable message.

New this phase: **admin uploads licensed audio** — the platform measures the real
bytes (container, size, duration, SHA-256) rather than trusting the filename; a
non-audio file is refused by container sniffing; and an uploaded file **downloads
byte-identical**, verified by SHA-256 comparison inside the test.

### Docker — builds and runs
Image builds and runs as **uid 65532** with a **read-only root filesystem**
(`ReadonlyRootfs=true`). Through the nginx proxy on :80: `/healthz` 200, status normal.

Re-verified this phase with **real licensed media**: the same 352,844-byte PCM WAV was
uploaded through `/admin/ingest/uploads` *inside the container*, requested, granted and
downloaded through nginx — **SHA-256 identical** (`d6a1578…cad`). `GET
/admin/storage/usage` reported exactly one 352,844-byte ephemeral location and zero
library bytes afterwards, and `make compose-down` removed the volume and network.

### Real-browser manual pass
Against a live server, uploaded a real 352,844-byte 44.1 kHz stereo PCM WAV through the
admin UI, requested it, and downloaded it: decoded facts matched and the SHA-256 was
identical. This pass is what caught the recoverability defect described in §6a.

---

## 3. Commands actually run

```text
make verify                                      PASS (vet + race + typecheck + build + compose config)
go test ./... -race                              OK — 19 packages, 230 tests
npx tsc --noEmit                                 OK
npm run build                                    OK — 229 KB JS / 70 KB gzip
npm test -- --run                                OK — 8 tests
npx playwright test (11 specs)                   11 passed
make compose-up                                  platform healthy (uid 65532, RO rootfs), proxy up
curl :80/healthz, upload, request, grant,
  download via proxy                             SHA-256 identical to the upload
make compose-down                                volume + network removed
platform migrate / seed-fixture / backup /
restore-check / serve --healthcheck              OK
```

Note: the Playwright suite creates real requests against the real database, and the
default quota is 20 requests/user/day. Run it on a clean database or it will (correctly)
start returning `429`.

---

## 4. Starting the project

```bash
cd platform
make build

# Option A: local, no container
PLATFORM_ENV=development PLATFORM_FIXTURE_PROVIDER_ENABLED=true \
PLATFORM_BOOTSTRAP_OWNER_USER=owner PLATFORM_BOOTSTRAP_OWNER_PASSWORD=owner-password-123 \
make seed && make run        # http://localhost:8080

# Option B: Docker
cp deploy/.env.example deploy/.env
head -c 32 /dev/urandom | base64 > deploy/secrets/platform_master_key
head -c 32 /dev/urandom | base64 > deploy/secrets/platform_backup_key
chmod 600 deploy/secrets/platform_*
make compose-up                       # http://localhost
```

URLs: SPA `/`, API `/api/platform/v1`, SSE `/api/platform/v1/events`, health
`/healthz`, readiness `/readyz`, metrics `/metrics` (internal only).

---

## 5. Mode selector examples

| Preset | Capabilities | User experience |
| --- | --- | --- |
| **Telegram First + Web Fallback** (default) | `telegram_native` → `local_ephemeral` | Native send; on failure a web grant is offered, same request |
| **Telegram Only** | `telegram_native` | Bot/channel delivery only |
| **Download Only** | `local_ephemeral` | Web download, deleted after transfer + TTL |
| **Local Library** | `local_library` (opt-in) | Persistent private library, quota + retention |
| **Remote Web / Hybrid** | `web_remote`, `telegram_native` | Object store grant, optional native |

Select in **Admin → Depolama**; saving increments a policy version and applies to
new requests.

---

## 6. Credentials required for live integrations (and what is verified without them)

The only paths that cannot be exercised here need external secrets. Everything else is
verified against fixtures, the in-process Bot API fake, the real local Bot API daemon,
and a fake S3.

| Integration | Needed | Verified without it | Not verified |
| --- | --- | --- | --- |
| **Licensed media upload** | Nothing — verified end to end | Provider, streaming ingest (never buffered), container sniffing, profile match, rights gate, promote, request → publish → **byte-identical download** (host and container), `location_only` recoverability | Nothing |
| Telegram native delivery | BotFather token + a channel the bot may post to | Client protocol, receipts, cache-hit resend by `file_id`, 429 `retry_after`, 403 fallback, cross-bot `file_id` refusal, bot/target onboarding with `getMe`, token rotation identity guard | An actual message arriving in a real Telegram chat |
| **Bot commands and account linking** | A real bot token | Token minting from a web session, one-use redemption, replay refusal, TTL expiry, identity hashing, private-chat-only rule, poller resume, `retry_after` | A real user receiving `/link` in Telegram |
| Telegram local Bot API | `TELEGRAM_API_ID`/`TELEGRAM_API_HASH` from my.telegram.org | The daemon was **run for real**: it serves on the documented port, the client addresses it and classifies its rejections, and its persistent volume held only 2 key-state files (4 KB, no media) with an empty tmpfs scratch — T44 | Uploading a >50 MB file through it |
| Remote object store | S3-compatible endpoint + access key | SigV4 signing, put/stat/open/delete, deterministic keys, unsafe-key rejection, publish with size verification, admin probe, and that no credential reaches a response | Points against a real bucket |
| AMDL diagnostics | A reachable engine URL | Allow-listed read-only client | A live engine call |
| Apple Music catalog | Authorized API + token | Deliberately unused for public acquisition (rights model) | n/a |

Supplying a bot token and channel, or object-store keys, is enough to close the first
and third rows; no code change is required.

---

## 6a. Definition of Done — checklist

| DoD item | State | Evidence |
| --- | --- | --- |
| Independent `platform/` Go module and React app | done | `platform/go.mod`, `web/` |
| Local dev fixture, no external credentials | done | `internal/providers/fixture`, `make seed && make run` |
| Durable SQLite schema, migration and recovery | done | 4 migrations, `queue.Scheduler.Recover`, T01/T19/T20 |
| Stable track/asset identity, mapping, profiles, Unicode search, hashtags | done | `internal/catalog`, T04/T05/T06/T08 |
| Request dedup, idempotency, shared jobs, batch | done | `internal/requests`, T02/T03 |
| Fair queue, position, ETA, cancel/retry, maintenance | done | `internal/queue`, T09/T11/T12/T40 |
| Fixed/adaptive cooldown, budgets, metrics | done | `internal/limits`, T13/T15/T17/T18 |
| Permission model incl. Download Only | done | `internal/rbac` |
| Content rights and live grant checks | done | `delivery.GrantService.Prepare`, T38/T39 |
| Telegram ref registry, cache health, bot/channel config, native delivery | done | `internal/telegram`, `internal/cache`, T21–T26 |
| Mode selector: all five presets | done | `domain.Preset*`, storage admin page |
| Web fallback keeps the request, temp reuse, grant, stream, cleanup | done | `delivery/fallback.go`, T27–T29 |
| Default persistent media = 0 | done | T45 verified in Docker; T31–T34 |
| Optional Local Library quota/retention/health | done | `publish_library.go`, T35/T36 |
| Admin overview, queue, library, rights, accounts, Telegram, storage, users, logs, backup | done | 16 admin pages, incl. upload and assets |
| **Operator-supplied licensed media ingest** | **done** | `providers/upload`, `internal/ingest`, `POST /admin/ingest/uploads`; byte-identical round trip on host and in Docker |
| **Bot commands, account linking, update processing** | **done** | `telegram/{bot,links,poller}.go`; 8 tests incl. replay, TTL, group privacy |
| **Every endpoint in the spec exists** | **done** | 59/59 admin and 26/26 user routes; drift-tested against `openapi.yaml` |
| API contract + typed client + SSE | done | `openapi.yaml` (drift-tested), `web/src/api` |
| Encryption/redaction, auth/IDOR/SSRF/path/CSRF | done | `internal/secrets`, T37/T38/T41 |
| Metadata backup and isolated restore-check | done | `internal/backup`, T43 |
| Docker Compose, dev quick start, ops docs | done | `deploy/`, `docs/`, verified running |
| Unit, race, integration, UI/E2E tests | done | 230 Go tests under `-race`, 11 Playwright, 8 Vitest |
| **Live integration scope stated if not performed** | **done** | §6 above states it per integration |

---

## 7. Storage and cleanup verification

The central promise — **no persistent media by default** — is proven two ways:

1. **Automated**: `TestEphemeralBytesAreRemovedAfterTTL` asserts the staging root holds
   0 files and the location is `removed` after TTL; `TestActiveLeaseKeepsFileAlive`
   asserts bytes survive a live transfer and disappear once it finishes.
2. **Live**: on the running server, after forcing TTL and grant expiry, `find` over the
   staging root returned nothing and `local_locations.availability = removed`, while
   the request history and audit rows remained.

---

## 8. Honest list of what remains

- **Live Telegram end-to-end** — the only path blocked on credentials. The fake covers
  protocol, receipts, 429/403, cache-hit behaviour and bot/target onboarding. The
  local Bot API daemon was started for real: the client addresses it correctly and its
  scratch-retention policy is verified (T44). What remains is a genuine bot token.
- **Acceptance scenarios**: all 48 are covered. T44 was verified against a real local
  Bot API daemon: its persistent volume held only 2 key-state files (4 KB, no media)
  and its bounded tmpfs scratch was empty.
- **Offsite backup upload** — implemented and verified (`PLATFORM_BACKUP_OFFSITE_ENABLED`
  uploads sealed snapshots and checks the remote size before stamping `verified_at`).
- **Live bot conversation** — the link flow, command dispatch and poller are covered
  against the in-memory Bot API and the database, but no real user has received
  `/link` in Telegram here. One bot token closes it; no code change is required.
- **Real S3 bucket** — SigV4, put/stat/open/delete and size verification are covered
  against an in-process object store. No request has reached AWS or a compatible
  service from here.

## 8b. Third pass — production MVP: licensed media, bot commands, full endpoint coverage

This pass was driven by an explicit gap list, not by failing tests. The method was to
diff the endpoint tables in MEGA_PROMPT.md §10.2/§10.3 against the routes actually
registered, then read each handler group for stubs. Passing tests were treated as no
evidence at all: every defect below was found by reading code or exercising the real UI.

**Gaps that were real functional absences, not missing polish:**

| Gap | Why it mattered |
| --- | --- |
| No upload provider or `/admin/ingest/uploads` | The only media source was a sine-tone generator. "Authorized media" could not be authored — the headline capability did not exist. |
| Telegram uploads buffered the whole file in RAM | A 2 GB local Bot API upload would have OOM-killed the container. This is the exact anti-pattern §8.2 forbids. |
| No bot update processing | The client could poll and the schema had link and update tables, but nothing consumed updates: no commands, no `/link`, no callbacks. |
| 25 admin + 3 user endpoints missing | Operators could not see assets, retry a job, review a policy, bulk-retag, clean storage, or read the audit log. |
| `.gitignore` absent | 4,800 `node_modules` files, a live database and build output would have been committed. Committed placeholder keys would then have been used as real encryption keys by anyone following the README. |

**Defects found while implementing, each now fixed and tested:**

1. **Ingest recorded a source no request could reach.** Writing a `source_mappings` row
   is not enough: admission builds assets from `track_rights.approved_source_mapping_id`.
   The first end-to-end run failed with `source_not_found` at the worker.
2. **Every publisher overwrote the honest recoverability value** with
   `source_available`. An upload-only asset was therefore advertised as rebuildable
   after cleanup, when no copy would remain anywhere — the precise failure §8.1.1
   exists to prevent. Recoverability is now derived from the source mapping, and two
   tests pin both directions.
3. **`Retry` violated `job_requests_one_active_per_request`** by attaching before
   detaching, so every retry failed.
4. **The access-log ring was a value field on `Server`**, which `NewServer` copies —
   `go vet` caught the copied mutex before it could race.
5. **The OpenAPI contract test could not see my new route** because it only scanned
   `mux.HandleFunc`; the route was silently exempt from "documented exactly". Fixed by
   registering it normally, which then correctly flagged it as undocumented.
6. **`ChatInfo` had no JSON tags**, so `chat.type` never decoded and the
   private-chat-only rule could not have worked against the real API.
7. **No panic recovery.** A nil service dropped the connection with no response.
8. **Flaky poller test** cancelled as soon as the first update persisted, then asserted
   both had. Now waits for both; passes 5 consecutive `-race` runs.

**Verification for this pass:** 19 Go packages under `-race` (230 tests), 11 Playwright
specs, 8 Vitest, `make verify` green, Docker stack built and exercised through nginx
with a byte-identical upload→download round trip, and a manual browser pass over the
upload, assets and Telegram-linking pages.

## 8a. Second pass — additional scenarios, three more core defects fixed

Scenarios added since the first report: **T04, T05, T06, T08, T11, T12, T13, T15,
T17, T18, T19, T35, T36, T40**, plus read-only admission refusal, full-maintenance
worker stop, library quota and library-disable checks, and an ETA/ordering
consistency test.

**Defects found by those tests and fixed:**

1. **The fair queue never rotated.** `ClaimNext` ordered candidates by each sponsor
   lane's `last_served_seq` but never updated it, so a single user's backlog kept
   winning and other users were starved — precisely what the fairness requirement
   exists to prevent. The scheduler now stamps a fresh `fair_served` sequence on both
   the job and the sponsor's lane when it claims.
2. **Budget reservation was not atomic.** Under 20 concurrent reservations it surfaced
   `SQLITE_BUSY` instead of admitting exactly the budget. Reservations are now
   serialised; T18 passes repeatedly under `-race`.
3. **List endpoints returned `null`, not `[]`,** for empty collections, which left the
   new admin Telegram page stuck on a loading skeleton. 24 queries now return
   initialized slices.

Also fixed: `read_only` maintenance did not refuse new requests; every all-web job was
forced to ephemeral storage, overriding the operator's Local Library choice; a nil
staging store in the library publisher panicked instead of erroring; two buttons shared
one accessible name.

**Telegram admin onboarding** is now exposed (`bots`, `targets`, `rotate-token`,
`verify`) and tested over HTTP and in a real browser. Token rotation verifies the
replacement resolves to the same bot id and returns `409 bot_mismatch` otherwise.

**Totals after the third pass:** see §8b — 19/19 Go packages under `-race` (230 tests),
11 Playwright specs, 8 Vitest, Docker verified end to end.

## 9. Defects found and fixed during the work

SQLite `SQLITE_BUSY` under concurrent admission; idempotency lookup outside the write
lock; watchers never promoted after publish; Turkish `ı`/`İ` not folded; contentless
FTS5 keyed on a TEXT id; seed policy uniqueness collision; backups deleting their own
snapshot and reporting `ok:true` with `integrity_ok:false`; Telegram wire types missing
JSON tags; `last_verified_at` scanned into `*time.Time`; container tmpfs ownership;
unclassified acquisition errors hiding their cause; Telegram-first requests without a
download button; profile preselecting a container the source cannot produce.

---

## 10. Left running

A clean instance is running for inspection:

```text
http://127.0.0.1:18099      SPA + API
login: owner / owner-password-123
data:  /tmp/amdl-live        (DB, staging, library, master key)
```

It has the fixture catalog and **one real uploaded file** (a 352,844-byte 44.1 kHz
stereo PCM WAV, `recoverability=location_only`) attached to the first demo track, so
the upload and assets pages can be tried immediately.

Stop it with `lsof -ti :18099 | xargs kill`. To start fresh instead:

```bash
cd platform && make build && make seed && make run
```

---

## 11. Final polish pass — UI redesign and production readiness

### Defects found before the redesign

1. **Invite acceptance was entirely broken.** Every invite returned HTTP 500.
   `invites.consumed_by` references `users`, and `ConsumeInvite` stamped the invite with
   the literal string `"pending"` before the account existed. No test covered it — the
   only path by which a non-owner account can be created. Fixed by reading the invite
   without consuming it, creating the user, then consuming — all in one transaction, so a
   failed signup leaves the invite usable. Both cases now tested.
2. **A duplicate username returned 500** instead of a usable error; now `409`.
3. **`limits.Policy` serialised with Go field names**, so the providers page guessed at
   its own API contract. Now snake_case with tests.

### UI

The previous frontend was functional but read as an admin tool. It is now a design
system plus rebuilt screens.

| Aspect | Before | After |
| --- | --- | --- |
| Theme | OS default only | Two first-class palettes, dark default, toggle persists |
| Icons | None | 26 inline SVG icons, no dependency |
| Raw enums | `waiting_rate_limit`, `resolution_kind`, `telegram_first_web_fallback` visible | Every enum mapped; unmapped codes are de-underscored, never printed raw |
| Mobile tables | Overflowed horizontally | Collapse to labelled rows under 720px |
| Mobile nav | "Yönetim" clipped off-screen | Header wraps to two rows; all four items reachable |
| Empty / error / loading | A line of grey text | Purposeful empty states, announced alerts, skeleton shapes matching the layout |
| Dashboard | Numbers and a bar strip | Real data, chart with tooltips, budget meter, grouped findings |

Automated visual audit over **19 pages at 1280px and 390px**: zero horizontal overflow,
zero raw enums, zero unexpected alerts. Screenshots are in
[`platform/docs/screenshots/`](platform/docs/screenshots/).

### Functional gaps closed

- **`providers/licensedremote`** — listed in the spec, and `licensed_remote` was already
  accepted as a source kind *and counted as durable*, but nothing implemented it: such an
  asset would claim recoverability and then fail at acquisition. Implemented with SSRF
  guards (operator-configured origin only, relative keys only, private/loopback/plain-http
  refused, cross-host redirects refused, ceiling enforced while streaming). 8 tests.
- **AMDL diagnostics** had no test behind its read-only/redacted promise. 4 tests now
  prove only fixed `GET /api/v1/*` routes are reachable and that a private engine
  returning secrets cannot leak them.

### Production readiness

- Clean Docker install from an empty state: build, start, seed, upload a real WAV,
  request, download — **byte-identical through the nginx proxy**.
- **Restart policy corrected to `always`.** `unless-stopped` left the platform down behind
  a 502 after an abrupt exit. Process death inside the container now recovers with no
  operator action, while an explicit stop is still honoured.
- Docker Desktop `AutoStart` enabled, so the stack returns after a reboot.

### Final verification

```text
go test -race ./...                 OK — 22 packages
npx tsc --noEmit                    OK
npm run build                       OK — 255 KB JS / 77 KB gzip
npm test -- --run                   OK — 11 tests
npx playwright test                 OK — 11 passed
make verify                         PASS
docker compose up (clean)           healthy, upload→download byte-identical
```

### Running now

A live instance is serving at **http://127.0.0.1:18099**, verified with independent
requests: `/healthz` 200 (three times, ~1ms), `/readyz` ready, SPA and assets 200, and a
full flow — login 200 → search 200 → request → grant → **download 200, 176,444 bytes,
`file(1)`: RIFF WAVE PCM 16-bit stereo 44.1 kHz**. Login is `owner` /
`owner-password-123`.

### Still requiring credentials

Unchanged and stated per integration in §6: a real Telegram chat and a real S3/R2 bucket.
Both are covered against the fake Bot API and an in-process object store; supplying a bot
token or bucket credentials closes them with no code change.

## 12. Independent re-audit — the previous "zero problems" verdict was wrong

Section 11 reported "zero horizontal overflow, zero raw enums, zero unexpected alerts"
over 19 pages. That claim was measured truthfully but **was not evidence of a usable
UI**: a flex child with no basis collapses to `0px` while the document still fits the
viewport. Independent browser review found real defects behind those green numbers.

### What the measurement missed

The search-results row is a flex box of cover + title + tag + status + icon. At 390px the
cover (44px), internal tag (99px) and badge (105px) consumed the row and `.track-row
.meta` computed to **width 0**. Every song title was invisible, and the ellipsis showed a
synthetic hashtag (`#second_artis…`) where the artist belonged. The overflow check passed
the whole time. Responsive evidence now asserts the **content boxes** of what a user must
read — title width, non-empty text, no hashtag in the artist line — not just that the
document fits.

### Defects fixed in this pass

| # | Defect | Root cause | Verification |
| --- | --- | --- | --- |
| 1 | Mobile search rows hid every song title | `.meta` had `flex: 1` with a `0` basis, so secondary items took all width | Row becomes a two-column grid under 720px; tags dropped (they lead with a synthetic `artist_title_hash` tag that repeats the visible title) |
| 2 | Reading order said "status, then song" | Badges were reordered with CSS `order` while the DOM kept the badge first | Markup order restored; grid areas place the badge below the title. E2E asserts title precedes badge in the DOM |
| 3 | `/invite?token=…` landed on `/login` | No `/invite` route existed; a catch-all redirected and `RequireAuth` bounced it. The backend worked fine, so the product's **only** path to a non-owner account was unreachable from the UI | New `AcceptInvite` page outside `RequireAuth`. Removed the route and the new E2E fails |
| 4 | The owner showed as role `user` in the admin list | `value={roleLabel(u.role)}` matches no option (options carry raw values), so `selectedIndex` went to `-1` and the browser displayed option 1. Option text was also the raw enum | `value` is the raw role, text is `roleLabel`; E2E asserts `owner` → "Sahip" |
| 5 | Download button only for `local_ephemeral` | Frontend hardcoded one mode, and the **server** only queried ephemeral locations, so a library placement reported no availability at all | Snapshot now reports both storage families; button follows `availability.grant_endpoint`. E2E compares rendered buttons against the API's own list |
| 6 | **Every library placement failed permanently** | `app.go` registered `LibraryPublisher` without its staging store → `publisher has no staging store configured`, job → `retry_wait` | Family wired; test fails when the fixture stops wiring it |
| 7 | Library files were unreadable by grants | `GrantService` opened every location through the staging root; library files live under another root. Only worked when the roots coincided | `GrantService.Library` store; mutation makes `Prepare` return `ErrLocationExpired` |
| 8 | The catalog advertised `local_library` with no library root | `modesFor` consulted rights only, never the running configuration | `platformModes` narrows to what the process can deliver |
| 9 | Request row truncation made "Gece Yolu" read "GY" | Title had no flex basis beside the badge | Title claims a basis; badge wraps beneath on phones |
| 10 | An expired file offered only "İptal" | A `ready` request whose bytes were cleaned up still looked fulfilled-capable | Row says the file is gone and links to re-prepare |
| 11 | "İndirme bağlantısı 9 dk 28 sn **önce** geçersiz olacak" | A past-tense helper used for a future deadline | `expiresIn` helper: "Dosya sunucuda 9 dk 28 sn daha kalacak" |
| 12 | Maintenance mode and storage presets were unreachable by keyboard | Click-only `div`s with no role; the storage cards were also unlocalized English ("Local Library") beside a localized header ("Yerel kütüphane") | Both now `role="radio"` with focus and Space/Enter, matching the pattern already used on the track page |
| 13 | A maintenance reason could never be cleared | The field never showed the current value and fell back to it on save | Field loads the current text and sends exactly what was typed |
| 14 | Two different limits shared one vague message | `active_limit_reached` and `daily_limit_reached` both mapped to "Talep limitine ulaşıldı." — one is relieved by finishing work, the other by waiting a day | Split into distinct codes with actionable Turkish text and a regression test |

### Verification for this pass

```text
go vet ./...                        OK
go test -race ./...                 OK — 22 packages
npx tsc --noEmit                    OK
npm run build                       OK — 260 KB JS / 78 KB gzip
npx vitest run                      OK — 11 tests
npx playwright test                 OK — 17 passed
```

New regression coverage: `responsive.spec.ts` (mobile readability + DOM order + download
button), `invite.spec.ts` (signup without a session, single-use reuse, role display,
password confirmation), `library_wiring_test.go`, `snapshot_test.go`, `modes_test.go`,
`errors_test.go`, `invite_test.go` (preview). Each fix was checked by reverting it and
confirming the test fails; two tests were found weak that way and rewritten.

### Method note

Several of these were only visible by **looking at a screenshot** of a populated page at
390px. The earlier automated pass measured what was easy to measure. The lesson applied
here: assert the property the user depends on (the title is readable), not a proxy
adjacent to it (the page does not scroll sideways).

## 13. Fourth pass — Remote Web delivery, admin operations, test isolation

### 1. Remote Web now delivers end to end

The capability could publish bytes and never hand them to a user: `GrantService` opened
every location through a local root, and the request snapshot only queried local storage,
so a `web_remote` asset reported no availability and could not be downloaded at all.

Now:
- `GrantService` streams from the approved object store. A grant records `location_kind =
  'object'`; `Prepare` re-checks rights and object health on every use, inserts the same
  transfer lease, and the object is ranged **at the store** — a player seeking does not
  refetch the whole file.
- The snapshot reports `web_remote` with a working `grant_endpoint` when a healthy object
  location exists.
- `app.go` wires the object store into the grant service only when Remote Web is
  configured; without it the grant fails closed rather than panicking.

Evidence, against a fake path-style S3 that now answers real `Range` requests:

```text
TestRemoteWebDeliversByteIdenticalFile   publish → request → grant → download, SHA-256 identical, RIFF payload
TestRemoteWebHonoursRangeAtTheStore      206, exactly 100 bytes, bytes 100–199 of the stored object
TestRemoteWebWithoutStoreFailsClosed     no store ⇒ no grant, no panic
```

Reverting the remote prepare made the first fail with `asset is no longer available`;
sending an empty range instead of the requested one made the second fail with "the store
never served a ranged GET". Both mutations were checked and reverted.

### 2. Admin Requests list showed nothing

`ListRequests` delegated an empty user id to `ListRequestsByUser`, which always filters,
producing `WHERE user_id = ''`. 10 requests existed; the panel showed **total=0**. Now an
empty id means "every user", and a real id still filters. The Go test reproduces the
exact symptom, and the E2E test fails when the bug is reintroduced.

### 3. Missing admin operations completed

The API supported all three; no screen called them.

- **Provider limits** — cooldown mode (fixed/adaptive) and daily quota are editable, along
  with interval, transient waits and concurrency. Saving sends the version it read, so a
  concurrent change is rejected rather than silently overwritten. *A real defect surfaced
  here:* the save targeted `provider_id` (`fixture`) while the displayed policy lives
  under scope `default`, so every save returned 409. The editor now targets
  `policy.scope_id`.
- **User quotas** — daily, active and batch caps editable per account, verified to survive
  a reload.
- **New track and rights record** — both creatable from the panel. The track form states
  that a rights record is still required, instead of leaving a silent dead end. The rights
  form exposes all four permissions including remote retention, which the table had also
  been omitting. The status badge stopped leaking the raw `approved` enum.

### 4. Tests run on isolated databases

`make e2e` previously ran against whatever server was up — the operator's database. A run
consumed the per-user quota, filled the active-request cap, left test rows in the history,
and a fresh database failed six tests because the suite depended on pre-existing data.

It now builds the binary, starts its own server on a free port with a temporary
database, staging, library and master key, seeds the fixture catalogue, runs Playwright
against it, and removes everything on exit. Verified across repeated runs: the live
database stayed at exactly 10 requests.

### Verification

```text
gofmt -l internal/ cmd/            clean
go vet ./...                       OK
go test -race ./...                OK — 22 packages
npx tsc --noEmit                   OK
npx vitest run                     OK — 11 tests
make e2e                           OK — 22 passed, isolated instance
```

Still credential-gated and unchanged (§6): a real Telegram chat and a real S3/R2 bucket.
Remote Web is now proven against a spec-faithful fake; a real bucket exercises the same
code path over the wire.

## Public Access Mode (fifth phase)

A visitor can be given the catalog without an account, and still get a file that works
with the network unplugged.

**The switch.** One `login_required` row with optimistic versioning; guest mode is
`!login_required`, derived rather than stored, so the two can never disagree. Public
availability is a separate `allow_guest_download` column on the rights policy — widening
what members may download never widens what the public may download.

**Isolation.** Guests live in their own SQLite file (`platform.guest.db`), so a member
backup snapshot never carries visitor rows. Guest jobs are sponsored by NULL and publish
through a branch that can only reach the guest root; the member publishers are not in
scope. Verified under all five delivery presets, and by deliberately wiring the guest to a
member publisher and watching every preset fail.

**The device archive.** `amdl-guest-v1` holds real bytes. Metadata and Blob are written in
one transaction, so a record can never point at a missing file; a hollow record is dropped
on access instead of handing back an empty file. The 64 MiB ceiling costs the browser copy,
never the download.

**Evidence.**

| Check | Result |
| --- | --- |
| `go test ./...` | green |
| `go vet` / `gofmt` | clean |
| `go test -race` | green |
| `tsc --noEmit` / Vitest | clean / 11 passed |
| `make e2e` (throwaway instance) | 36 passed |
| Overflow at 320/360/390/430/768/1280/1440, both themes | 0 px |
| First download | 176,444 B, SHA-256 `056393f6…ab996dc` |
| Second download, `/api/**` blocked | identical bytes, 0 API calls |

Three mutations were run to prove the tests bite, and reverted: a guest published to member
storage, a partial range counted as delivery, and a network call added to the local
download. Each failed the test written for it.

**Not verified here:** a real Telegram chat and a real S3/R2 bucket remain
credential-gated and unchanged from the previous phase.

## Audit fixes (sixth phase)

An independent audit of `946888ce` found that the concurrency and download work was
incomplete. Every reported failure reproduced before being fixed.

**Concurrent delivery.** Member and guest share one job per asset key, so one provider call
serves both — but the publish step branched on the job's *sponsor*, so whichever audience
arrived second was never served. A member-first pair left the visitor queued with a 409; a
guest-first pair left the member with "asset is no longer available". Publish now writes
both copies in one transaction, guest first because the member publisher moves the staged
file.

**Mobile.** The sheet's only button re-requested a prepared file instead of collecting it,
and the working button sat behind the modal scrim. One state-aware action replaced it.

**Repeat downloads.** A constant idempotency key meant an expired request could never be
replaced; the visitor could not download that track again. Keys are now per attempt.

**Also found and fixed:** a concurrent-reader 410 race (pre-existing, ~10% of runs); rights
edits that were silently inert because the new policy version was never bound to the
track; guest downloads buffered by nginx with their grant token logged; pasted Apple Music
URLs written into browser history; anonymous `/` going to sign-in with guest access open.

| Check | Result |
| --- | --- |
| `go test -race ./...` | green |
| `go vet` / `gofmt` / `git diff --check` | clean |
| `tsc --noEmit` / Vitest | clean / 11 passed |
| `make e2e` | 39 passed |
| Guest download through local nginx | 176,444 B, SHA-256 `056393f6…ab996dc` |
| nginx log for `/guest/downloads/` | 0 entries |

Regression tests for each fix were confirmed to fail against the pre-fix code.

**Not exercised:** multiple quality profiles are not selectable because the seeded catalog
enables exactly one, so a multi-profile chooser would be untested UI. The chosen
`profile_id` does flow through request, transfer and archive key.
