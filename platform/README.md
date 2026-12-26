# AMDL Platform

A multi-user web platform for **searching an authorized catalog, requesting tracks,
and receiving them through Telegram or a short-lived web download** — built as an
independent application layer (`platform/`) on top of the existing AMDL engine, which
it never modifies.

- **Backend:** Go, `net/http`, `database/sql`, SQLite (WAL), `log/slog`
- **Frontend:** React + TypeScript + Vite, same-origin API client, SSE
- **Storage model:** no persistent music archive by default. Bytes are prepared in a
  bounded temporary root, published with a TTL, and deleted once transfers finish.
- **Default delivery:** Telegram First + Web Fallback; also Telegram Only,
  Download Only, optional Local Library, optional Remote Web.

## Quick start (no external credentials)

```bash
cd platform
make build
PLATFORM_ENV=development \
PLATFORM_FIXTURE_PROVIDER_ENABLED=true \
PLATFORM_BOOTSTRAP_OWNER_USER=owner \
PLATFORM_BOOTSTRAP_OWNER_PASSWORD=owner-password-123 \
make seed            # loads 5 synthetic, explicitly-authorized tracks
make run             # serves API + SPA on :8080
```

Open <http://localhost:8080>, log in as `owner`, search for `Night`, open the track,
press **Talebi oluştur**, then **Taleplerim → İndir**. The fixture provider
synthesizes a real PCM WAV on demand; the download is genuine audio that passes
`file(1)`.

For the SPA dev server with hot reload:

```bash
cd web
npm ci
npm run dev          # http://localhost:5173, proxies /api to :8080
```

## Real AMDL engine

The platform can import an Apple Music **song** link and acquire its real ALAC/M4A
through an already authenticated AMDL engine. Apple credentials, protocol and DRM state
remain entirely in AMDL; the platform only calls its HTTP API.

```bash
PLATFORM_AMDL_ENGINE_ENABLED=true \
PLATFORM_AMDL_ENGINE_URL=http://127.0.0.1:54575 \
PLATFORM_AMDL_ENGINE_LIBRARY_ROOT=/absolute/path/to/AMDL/library \
PLATFORM_AMDL_ENGINE_GUEST_DOWNLOADS=true \
make run
```

- `PLATFORM_AMDL_ENGINE_URL` defaults to `http://127.0.0.1:18080`.
- `PLATFORM_AMDL_ENGINE_LIBRARY_ROOT` is required and must be the engine's actual output
  directory. The platform and engine must share that filesystem; every returned path is
  symlink-resolved and confined beneath this root before it is opened.
- `PLATFORM_AMDL_ENGINE_GUEST_DOWNLOADS` is a separate public-access opt-in. Without it,
  members can import links but guests cannot create catalog rows or download engine
  tracks. The admin **Public access** switch and each track's `allow_guest_download`
  rights still apply independently.
- Migration `007_amdl_engine.sql` adds the source-scoped `ALAC Lossless` profile. Existing
  fixture, upload and licensed-remote WAV behavior is unchanged.
- Migration `008_artwork.sql` stores Apple's authoritative artwork template. Older imports
  backfill it lazily on their next link search. Member and guest DTOs expose only a
  same-origin artwork endpoint; `internal/artwork` confines fetches to Apple's HTTPS CDN,
  checks redirects and image signatures, and caps responses at 4 MiB. The browser never
  contacts Apple's image CDN directly.
- If an engine record says `done` but its file was deleted externally, the provider issues
  one targeted audio reset for that song. It never resets the whole album or library.

This integration is distinct from `PLATFORM_AMDL_DIAGNOSTICS_ENABLED`, which only displays
engine health in the admin panel.

## What is actually implemented

| Area | Where |
| --- | --- |
| Auth (Argon2id, sessions, CSRF, RBAC, invites) | `internal/auth`, `internal/rbac` |
| Catalog identity, Apple URL parsing, Unicode search, hashtags | `internal/catalog` |
| Request admission, dedup, idempotency, batches, cancel | `internal/requests` |
| Durable fair scheduler, leases, recovery, ETA | `internal/queue` |
| Fixed/adaptive cooldowns, Retry-After, rolling budget | `internal/limits`, `internal/errorsx` |
| Acquisition worker, publishing, janitor | `internal/workers` |
| Real AMDL engine import/acquisition bridge | `internal/amdlengine` |
| Authoritative artwork import and same-origin image proxy | `internal/artwork` |
| Web grants + Range streaming | `internal/delivery` |
| Telegram Bot API client, cache-hit re-delivery, captions | `internal/telegram`, `internal/delivery` |
| Maintenance modes, events/SSE, metrics, backups | `internal/maintenance`, `internal/events`, `internal/metrics`, `internal/backup` |
| HTTP API + SPA + admin panel | `internal/api`, `web/` |
| Public (guest) access, device archive | `internal/guest`, `internal/guestadapter`, `web/src/guest` |

## Public access

A single administrator switch decides whether visitors need an account. It is stored as
one row (`public_access`) with optimistic versioning, and guest mode is *derived* — there
is no second flag that could disagree with it:

```
login_required = true   →  /public redirects to sign-in
login_required = false  →  /public serves only tracks with allow_guest_download = 1
```

`allow_guest_download` is a **separate column from member rights**. Widening what members
may download never widens what the public may download, and revoking public access leaves
members untouched.

- **Routes:** `/public` (catalog + queue), `/public/device` (this browser's archive),
  `/admin/access` (the switch, the share link, the advanced budgets).
- **API:** `GET|PUT /api/platform/v1/admin/settings/access` and the `/guest/*` family.
- **Identity:** an opaque token, stored only as a SHA-256 hash, carried in an HttpOnly
  cookie scoped to `/api/platform/v1/guest`. A monotonic guest *generation* is bumped on
  every access write, so closing public access invalidates every open session and grant.
- **Isolation:** guests live in their **own SQLite file** (`platform.guest.db`) beside the
  member database, so a member backup snapshot never carries visitor data. Guest jobs are
  sponsored by a NULL user and publish through a publisher that can only reach the guest
  root — no library, object store or Telegram path is reachable from that branch.
- **The device archive** (`IndexedDB`, database `amdl-guest-v1`) holds real bytes, not
  URLs. Metadata and Blob are written in one transaction, so a record can never point at a
  missing file. A second download reads from IndexedDB and contacts no server. The only
  ceiling is 64 MiB per file, and hitting it costs the browser copy, never the download.

To try it: sign in, open **Yönetim → Erişim**, turn *Girişsiz indirme* on, choose how long it stays open and save. The
share link is shown on the same screen and only the tracks marked for guest download
appear on it.

## Tests

```bash
make test          # Go unit + integration
make test-race     # race detector over the whole module
make web-typecheck # TypeScript
make e2e           # Playwright against a running server
```

The Go suite exercises real SQLite, the real scheduler and real media bytes. It
covers 20 concurrent users deduplicating into one acquisition, idempotency under
concurrency, cancellation isolation, cache hits with zero provider calls,
cross-bot `file_id` rejection, Turkish Unicode search, path traversal and symlink
rejection, and the storage invariant that no bytes survive TTL expiry.

The guest suites (`internal/testenv/guest_*_test.go`, `web/e2e/guest-*.spec.ts`) are
behavioural rather than presentational: they assert the file's bytes and SHA-256, that a
partial range is *not* a delivery, that a guest job writes no member location under any of
the five delivery presets, and that the second download issues zero API calls. Each was
confirmed to fail when the behaviour it protects was deliberately broken.

## Docker

```bash
cp deploy/.env.example deploy/.env
head -c 32 /dev/urandom | base64 > deploy/secrets/platform_master_key
head -c 32 /dev/urandom | base64 > deploy/secrets/platform_backup_key
chmod 600 deploy/secrets/platform_*
make compose-up
```

Both key files are required and are never committed — see
[`deploy/secrets/README.md`](deploy/secrets/README.md).

The stack runs `platform` (non-root, read-only root filesystem, tmpfs staging) behind
an nginx reverse proxy that exposes only the platform API/UI and disables buffering
for SSE and downloads.

See `docs/` for architecture decisions, operations, backup/restore and capacity notes.
