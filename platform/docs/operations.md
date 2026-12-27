# Operations

## Startup

```
platform serve      # API, scheduler, acquisition worker, janitor
platform migrate    # apply schema migrations and exit
platform seed-fixture   # development/test only: synthetic catalog
platform create-owner   # bootstrap the first owner from PLATFORM_BOOTSTRAP_OWNER_*
```

Startup repairs leases left by an unclean shutdown before serving traffic: expired
`running`/`verifying` jobs return to the queue, expired `publishing` jobs become
`uncertain` for controlled reconciliation (an external side effect may have happened).

## Health and readiness

| Endpoint | Meaning |
| --- | --- |
| `/healthz` | Process is alive |
| `/readyz` | Database integrity check passes and migrations are applied |
| `/metrics` | Prometheus text (internal network only) |
| `/api/platform/v1/status` | Public, sanitized mode and enabled delivery capabilities |

A provider cooldown degrades service but does not fail liveness: cached and
library assets stay deliverable while new acquisitions wait.

## Maintenance modes

| Mode | New acquisitions | Ready delivery | Search |
| --- | --- | --- | --- |
| `normal` | yes | yes | yes |
| `ingest_paused` | queued, not started | yes | yes |
| `read_only` | refused | yes | yes |
| `full_maintenance` | paused | paused | status only |

Set from **Admin → Bakım**. The change increments a version and is audited.

## Storage and cleanup

- `PLATFORM_TMP_DIR` is a bounded scratch root (tmpfs in the container). The service
  user must be able to create it; `internal/storage/ephemeral` verifies writability at
  startup and fails fast with a clear message otherwise.
- A published ephemeral location has `available_until`. The janitor deletes a file
  only when the TTL has passed **and** no unexpired grant and no active transfer lease
  reference it.
- **Invariant:** once all transfers finish and the TTL elapses, total persistent audio
  on the server is zero. The admin dashboard shows live staging bytes and location
  counts.

## Logs

Structured JSON (`timestamp`, `level`, `msg`, `request_id`, …). Tokens, cookies,
download grants, private paths and Telegram credentials are redacted. Each HTTP request
logs a request id that is also returned in `X-Request-Id`.

## Secrets

`PLATFORM_MASTER_KEY_FILE` must be an external secret mount, never committed and never
placed in the same backup as the database. Bot tokens are write-only in the API.
