-- Guest workspace schema.
--
-- This database is *not* the platform database. It lives next to it as
-- `platform.guest.db` so a snapshot of the main metadata database never carries a
-- visitor's session, pasted link or request — which is what the public-access spec
-- requires of the backup path.
--
-- Nothing here identifies a person: `token_hash` is a SHA-256 of a random token whose
-- plaintext exists only in the visitor's HttpOnly cookie. No media bytes, pasted URL
-- or Telegram file reference is ever written here.
--
-- Foreign keys into the main database (tracks, profiles, users) are deliberately NOT
-- declared: a guest row must be able to outlive nothing, and the main database is the
-- sole authority for catalog, rights and settings. Ownership and liveness are checked
-- in Go against the live catalog on every use.

PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;

-- One browser profile's short-lived identity. `generation` comes from the access
-- settings: opening guest mode bumps it, closing guest mode bumps it again, so a
-- cookie minted before a close/reopen cycle can never be revived.
CREATE TABLE IF NOT EXISTS guest_sessions (
    id           TEXT PRIMARY KEY,
    token_hash   TEXT NOT NULL UNIQUE,
    csrf_hash    TEXT NOT NULL,
    generation   INTEGER NOT NULL,
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    revoked_at   INTEGER
);
CREATE INDEX IF NOT EXISTS guest_sessions_expiry ON guest_sessions(expires_at);

-- One guest's claim on one (track, profile). `job_id` points at the acquisition job in
-- the main database; this side owns only the visitor-visible lifecycle.
CREATE TABLE IF NOT EXISTS guest_requests (
    id             TEXT PRIMARY KEY,
    session_id     TEXT NOT NULL REFERENCES guest_sessions(id) ON DELETE CASCADE,
    track_id       TEXT NOT NULL,
    profile_id     TEXT NOT NULL,
    asset_id       TEXT NOT NULL DEFAULT '',
    job_id         TEXT NOT NULL DEFAULT '',
    sponsor        TEXT NOT NULL,
    state          TEXT NOT NULL
                   CHECK (state IN ('queued','ready','expired','failed','cancelled')),
    generation     INTEGER NOT NULL,
    -- Stable path segment under the guest staging root; unique per delivery attempt so
    -- a new preparation cannot be deleted by an older job's cleanup.
    storage_key    TEXT NOT NULL,
    file_bytes     INTEGER NOT NULL DEFAULT 0,
    file_sha256    TEXT NOT NULL DEFAULT '',
    file_name      TEXT NOT NULL DEFAULT '',
    mime_type      TEXT NOT NULL DEFAULT '',
    error_code     TEXT NOT NULL DEFAULT '',
    ready_at       INTEGER,
    ready_until    INTEGER,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    finished_at    INTEGER
);
CREATE INDEX IF NOT EXISTS guest_requests_session ON guest_requests(session_id, state);
CREATE INDEX IF NOT EXISTS guest_requests_ready ON guest_requests(state, ready_until);
CREATE INDEX IF NOT EXISTS guest_requests_job ON guest_requests(job_id);

-- Idempotency per session: the same key with the same body yields the same request;
-- the same key with a different body is a conflict.
CREATE TABLE IF NOT EXISTS guest_idempotency (
    session_id     TEXT NOT NULL REFERENCES guest_sessions(id) ON DELETE CASCADE,
    key_hash       TEXT NOT NULL,
    body_hash      TEXT NOT NULL,
    request_id     TEXT NOT NULL REFERENCES guest_requests(id) ON DELETE CASCADE,
    expires_at     INTEGER NOT NULL,
    PRIMARY KEY (session_id, key_hash)
);

-- A minted download permission. Only the hash is stored; the token appears once in the
-- JSON response and is immediately discarded by the client.
CREATE TABLE IF NOT EXISTS guest_grants (
    id           TEXT PRIMARY KEY,
    token_hash   TEXT NOT NULL UNIQUE,
    session_id   TEXT NOT NULL REFERENCES guest_sessions(id) ON DELETE CASCADE,
    request_id   TEXT NOT NULL REFERENCES guest_requests(id) ON DELETE CASCADE,
    generation   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    revoked_at   INTEGER,
    opened_at    INTEGER,
    created_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS guest_grants_request ON guest_grants(request_id);

-- One live HTTP transfer. `completed` is set only when the sent ranges provably cover
-- [0, size): a HEAD, a 416 or a narrow 206 must not count as a finished delivery.
CREATE TABLE IF NOT EXISTS guest_transfers (
    id           TEXT PRIMARY KEY,
    grant_id     TEXT NOT NULL REFERENCES guest_grants(id) ON DELETE CASCADE,
    request_id   TEXT NOT NULL REFERENCES guest_requests(id) ON DELETE CASCADE,
    started_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    finished_at  INTEGER,
    bytes_sent   INTEGER NOT NULL DEFAULT 0,
    completed    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS guest_transfers_request ON guest_transfers(request_id, finished_at);

-- Which byte ranges of one request's file have been delivered. The key is the *request*,
-- not the transfer: a browser that resumes after a dropped connection mints a fresh grant
-- and a fresh transfer, but the bytes it already received are still delivered. Merging on
-- write means overlapping ranges are never counted twice.
CREATE TABLE IF NOT EXISTS guest_transfer_ranges (
    transfer_id TEXT NOT NULL REFERENCES guest_requests(id) ON DELETE CASCADE,
    start_byte  INTEGER NOT NULL,
    end_byte    INTEGER NOT NULL, -- inclusive
    PRIMARY KEY (transfer_id, start_byte)
);

-- Bounded network counters: cookie clearing must not reset the network budget.
CREATE TABLE IF NOT EXISTS guest_counters (
    scope_key    TEXT NOT NULL,
    window_start INTEGER NOT NULL,
    count        INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (scope_key, window_start)
);
