# Architecture and decision records

AMDL Platform is a single Go process that owns its own SQLite database, HTTP API,
scheduler and workers. It is a separate module (`platform/`) so it never imports the
AMDL engine's `internal/` packages; the engine stays a private operator tool.

## ADR-1 — SQLite for the first release

**Decision.** One SQLite database per deployment, WAL mode, `foreign_keys=ON`,
`busy_timeout` on every connection.

**Why.** The spec requires durable queues, leases and audit on a single server. SQLite
gives transactional dedup and lease compare-and-swap without an external service.
Admission transactions are short and contain no network I/O.

**Consequences.** Only one writer at a time. Admission serialises its write
transaction with a process mutex because the pure-Go driver cannot request an
`IMMEDIATE` transaction; the critical section is a fixed, small set of statements.
Moving to PostgreSQL later means porting `internal/db` and replacing the mutex with
`SELECT … FOR UPDATE`.

## ADR-2 — Separate API namespace

**Decision.** Every route lives under `/api/platform/v1`.

**Why.** The engine already serves `/api/v1`. A distinct prefix lets both run behind
one proxy without ambiguity and lets the SPA use `/api/…` for its own calls.

## ADR-3 — Ephemeral-first storage

**Decision.** The default deployment persists **no** audio. Files are written to a
bounded staging root, published with a TTL (`local_locations.available_until`), and
deleted by the janitor once no download grant or transfer lease references them.

**Why.** The product's promise is delivery, not archiving. Every location carries an
explicit availability state, and the janitor's rule is conservative: it never deletes
bytes a live transfer is reading.

## ADR-4 — Local Library is opt-in and separate

**Decision.** `PLATFORM_LIBRARY_ENABLED` plus a library-capable preset are both
required before any file is persisted. The library root is a private directory, file
names are opaque asset ids, and the quota is checked before each publish.

## ADR-5 — Telegram native delivery, not Telegram as a CDN

**Decision.** Telegram is used through its own messaging/media features: a `file_id`
issued to a bot is resent to that bot's targets, and the platform stores only
references (bot, chat, message, file id). It never scrapes channel history and never
proxies Telegram bytes as a web file store.

**Why.** Bot developer terms restrict using Telegram's cloud storage as an external
CDN, and guarantee no permanent file availability. A `file_id` is scoped to the bot
that received it: a different bot must use `copyMessage` or re-upload, and the
platform refuses to send another bot's `file_id`.

## ADR-6 — One authorization pipeline

**Decision.** A track is deliverable only when three things agree: the admin preset
(`storage_policy`), the account's permissions (`rbac`), and the rights policy
(`rights_policies`, checked again on every grant use and before publish).

**Why.** Hiding a button is not a security boundary. The intersection is computed
server-side and re-evaluated at the moment of delivery, so revoking a policy stops new
grants immediately even for requests admitted earlier.

## ADR-7 — Secrets outside the database

**Decision.** Bot tokens and linked Telegram chat ids are AES-256-GCM ciphertexts
whose key comes from a secret mount (`PLATFORM_MASTER_KEY_FILE`). Sessions, invites
and download grants are stored only as hashes.

**Why.** A stolen database or backup must not yield usable credentials or live
sessions. Ciphertexts carry a key version so keys can rotate.

## Data flow of one request

```text
POST /requests
  └─ admission transaction (serialised)
       rights check → destination policy → user budgets
       asset by logical key → existing live location?  → cache hit
                            → active job?               → join job
                            → new job + watcher          → queue
   worker claim (lease gen+token)
       budget reserve → provider.Open → hash+sized write → sniff → profile check
       publish (ephemeral / library / telegram) → asset ready → request ready
   user POST /requests/{id}/download-grant → GET /downloads/{token} (Range ok)
       transfer lease → janitor waits → bytes deleted after TTL + no leases
```
