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

## What is actually implemented

| Area | Where |
| --- | --- |
| Auth (Argon2id, sessions, CSRF, RBAC, invites) | `internal/auth`, `internal/rbac` |
| Catalog identity, Apple URL parsing, Unicode search, hashtags | `internal/catalog` |
| Request admission, dedup, idempotency, batches, cancel | `internal/requests` |
| Durable fair scheduler, leases, recovery, ETA | `internal/queue` |
| Fixed/adaptive cooldowns, Retry-After, rolling budget | `internal/limits`, `internal/errorsx` |
| Acquisition worker, publishing, janitor | `internal/workers` |
| Web grants + Range streaming | `internal/delivery` |
| Telegram Bot API client, cache-hit re-delivery, captions | `internal/telegram`, `internal/delivery` |
| Maintenance modes, events/SSE, metrics, backups | `internal/maintenance`, `internal/events`, `internal/metrics`, `internal/backup` |
| HTTP API + SPA + admin panel | `internal/api`, `web/` |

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
