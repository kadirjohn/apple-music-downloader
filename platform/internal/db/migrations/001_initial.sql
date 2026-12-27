-- 001_initial: identity, rights, catalog, assets, queue, deliveries, ops.
--
-- Conventions:
--   * All timestamps are UTC epoch milliseconds (INTEGER).
--   * Enumerations are CHECK-constrained so a typo in Go cannot persist silently.
--   * "At most one" invariants use partial unique indexes, not app-level locking.
--   * Secrets are stored only as hashes (sessions, invites, grants) or AES-GCM
--     ciphertext (Telegram bot tokens, linked chat ids).

-- ---------------------------------------------------------------- identity --

CREATE TABLE roles (
    id   TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE
);

INSERT INTO roles (id, name) VALUES
    ('rol_user',      'user'),
    ('rol_moderator', 'moderator'),
    ('rol_operator',  'operator'),
    ('rol_admin',     'admin'),
    ('rol_owner',     'owner');

CREATE TABLE role_permissions (
    role_id        TEXT NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    permission_key TEXT NOT NULL,
    PRIMARY KEY (role_id, permission_key)
);

CREATE TABLE users (
    id                  TEXT PRIMARY KEY,
    username            TEXT NOT NULL,
    username_normalized TEXT NOT NULL UNIQUE,
    email               TEXT NOT NULL DEFAULT '',
    password_hash       TEXT NOT NULL,
    role_id             TEXT NOT NULL REFERENCES roles(id),
    status              TEXT NOT NULL DEFAULT 'enabled'
                        CHECK (status IN ('enabled','suspended','deleted')),
    allowed_modes_json  TEXT NOT NULL DEFAULT '',
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);

CREATE TABLE sessions (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash  TEXT NOT NULL UNIQUE,
    csrf_token  TEXT NOT NULL,
    expires_at  INTEGER NOT NULL,
    revoked_at  INTEGER,
    last_seen_at INTEGER NOT NULL,
    created_at  INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id, expires_at);

CREATE TABLE invites (
    id          TEXT PRIMARY KEY,
    token_hash  TEXT NOT NULL UNIQUE,
    role_id     TEXT NOT NULL REFERENCES roles(id),
    created_by  TEXT NOT NULL REFERENCES users(id),
    expires_at  INTEGER NOT NULL,
    consumed_at INTEGER,
    consumed_by TEXT REFERENCES users(id),
    note        TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL
);

CREATE TABLE user_limits (
    user_id              TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    daily_request_limit  INTEGER NOT NULL,
    max_active_requests  INTEGER NOT NULL,
    max_batch_tracks     INTEGER NOT NULL,
    updated_at           INTEGER NOT NULL
);

CREATE TABLE telegram_links (
    id                    TEXT PRIMARY KEY,
    user_id               TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    bot_id                TEXT NOT NULL,
    telegram_user_id_hash TEXT NOT NULL,
    private_chat_ciphertext TEXT NOT NULL,
    key_version           INTEGER NOT NULL,
    consented_at          INTEGER NOT NULL,
    revoked_at            INTEGER
);
CREATE UNIQUE INDEX telegram_links_active
    ON telegram_links(user_id, bot_id) WHERE revoked_at IS NULL;
CREATE UNIQUE INDEX telegram_links_bot_user
    ON telegram_links(bot_id, telegram_user_id_hash) WHERE revoked_at IS NULL;

CREATE TABLE telegram_link_tokens (
    id          TEXT PRIMARY KEY,
    token_hash  TEXT NOT NULL UNIQUE,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    bot_id      TEXT NOT NULL,
    expires_at  INTEGER NOT NULL,
    consumed_at INTEGER,
    created_at  INTEGER NOT NULL
);

-- ----------------------------------------------------------------- catalog --

CREATE TABLE providers (
    id                   TEXT NOT NULL PRIMARY KEY,
    kind                 TEXT NOT NULL,
    display_name         TEXT NOT NULL,
    enabled              INTEGER NOT NULL DEFAULT 1,
    paused               INTEGER NOT NULL DEFAULT 0,
    config_safe_json     TEXT NOT NULL DEFAULT '{}',
    credential_ref       TEXT NOT NULL DEFAULT '',
    created_at           INTEGER NOT NULL
);

CREATE TABLE tracks (
    id            TEXT PRIMARY KEY,
    title         TEXT NOT NULL,
    artist        TEXT NOT NULL,
    album         TEXT NOT NULL DEFAULT '',
    release_date  TEXT NOT NULL DEFAULT '',
    disc_number   INTEGER NOT NULL DEFAULT 0,
    track_number  INTEGER NOT NULL DEFAULT 0,
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    isrc          TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL DEFAULT 'active'
                  CHECK (status IN ('active','review','removed')),
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
);
CREATE INDEX tracks_title ON tracks(title);
CREATE INDEX tracks_artist ON tracks(artist, title);
CREATE INDEX tracks_isrc ON tracks(isrc) WHERE isrc <> '';

CREATE TABLE source_mappings (
    id                  TEXT PRIMARY KEY,
    track_id            TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    source_id           TEXT NOT NULL,
    source_kind         TEXT NOT NULL,
    external_id         TEXT NOT NULL,
    storefront_scope    TEXT NOT NULL DEFAULT '',
    canonical_url       TEXT NOT NULL DEFAULT '',
    source_revision     TEXT NOT NULL DEFAULT '',
    metadata_checked_at INTEGER,
    created_at          INTEGER NOT NULL
);
CREATE UNIQUE INDEX source_mappings_identity
    ON source_mappings(source_id, source_kind, external_id, storefront_scope);

CREATE TABLE track_aliases (
    track_id          TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    alias             TEXT NOT NULL,
    normalized_alias  TEXT NOT NULL,
    kind              TEXT NOT NULL DEFAULT 'name',
    PRIMARY KEY (track_id, normalized_alias, kind)
);
CREATE INDEX track_aliases_lookup ON track_aliases(normalized_alias);

CREATE TABLE quality_profiles (
    id                 TEXT PRIMARY KEY,
    code               TEXT NOT NULL,
    display_name       TEXT NOT NULL,
    expected_codec     TEXT NOT NULL DEFAULT '',
    expected_container TEXT NOT NULL DEFAULT '',
    quality_json       TEXT NOT NULL DEFAULT '{}',
    version            INTEGER NOT NULL DEFAULT 1,
    enabled            INTEGER NOT NULL DEFAULT 1,
    created_at         INTEGER NOT NULL
);
CREATE UNIQUE INDEX quality_profiles_code ON quality_profiles(code);

CREATE TABLE tags (
    id             TEXT PRIMARY KEY,
    label          TEXT NOT NULL,
    normalized_slug TEXT NOT NULL UNIQUE,
    origin         TEXT NOT NULL DEFAULT 'manual'
                   CHECK (origin IN ('auto','manual','import')),
    created_at     INTEGER NOT NULL
);

CREATE TABLE track_tags (
    track_id  TEXT NOT NULL REFERENCES tracks(id) ON DELETE CASCADE,
    tag_id    TEXT NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    is_primary INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (track_id, tag_id)
);
CREATE UNIQUE INDEX track_tags_one_primary
    ON track_tags(track_id) WHERE is_primary = 1;

CREATE TABLE tag_templates (
    id       TEXT PRIMARY KEY,
    name     TEXT NOT NULL,
    template TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    active   INTEGER NOT NULL DEFAULT 0
);

-- FTS5 over title/artist/album. It is an external-content table keyed on the
-- tracks table's INTEGER rowid (track ids are TEXT, so a contentless table could not
-- serve as the rowid). Triggers below keep it in sync for every write path.
-- `tags` and `aliases` are NOT indexed here: tag text lives in track_tags and is
-- searched through a separate lookup, and aliases are matched by normalized_slug.
CREATE VIRTUAL TABLE tracks_fts USING fts5(
    title, artist, album,
    content='tracks',
    content_rowid='rowid',
    tokenize='unicode61 remove_diacritics 2'
);

CREATE TRIGGER tracks_fts_ai AFTER INSERT ON tracks BEGIN
    INSERT INTO tracks_fts (rowid, title, artist, album)
    VALUES (new.rowid, new.title, new.artist, new.album);
END;

CREATE TRIGGER tracks_fts_ad AFTER DELETE ON tracks BEGIN
    INSERT INTO tracks_fts (tracks_fts, rowid, title, artist, album)
    VALUES ('delete', old.rowid, old.title, old.artist, old.album);
END;

CREATE TRIGGER tracks_fts_au AFTER UPDATE OF title, artist, album ON tracks BEGIN
    INSERT INTO tracks_fts (tracks_fts, rowid, title, artist, album)
    VALUES ('delete', old.rowid, old.title, old.artist, old.album);
    INSERT INTO tracks_fts (rowid, title, artist, album)
    VALUES (new.rowid, new.title, new.artist, new.album);
END;

-- ------------------------------------------------------------------ rights --

CREATE TABLE rights_policies (
    id                             TEXT PRIMARY KEY,
    scope_key                      TEXT NOT NULL,
    version                        INTEGER NOT NULL,
    status                         TEXT NOT NULL
        CHECK (status IN ('pending','approved','revoked','expired')),
    source_authorization_ref       TEXT NOT NULL DEFAULT '',
    distribution_authorization_ref TEXT NOT NULL DEFAULT '',
    allowed_web                    INTEGER NOT NULL DEFAULT 0,
    allowed_telegram               INTEGER NOT NULL DEFAULT 0,
    allow_remote_retention         INTEGER NOT NULL DEFAULT 0,
    allow_local_library_retention  INTEGER NOT NULL DEFAULT 0,
    notes                          TEXT NOT NULL DEFAULT '',
    expires_at                     INTEGER,
    reviewed_by                    TEXT NOT NULL DEFAULT '',
    reviewed_at                    INTEGER,
    created_at                     INTEGER NOT NULL,
    UNIQUE (scope_key, version)
);

CREATE TABLE track_rights (
    track_id                  TEXT PRIMARY KEY REFERENCES tracks(id) ON DELETE CASCADE,
    policy_id                 TEXT NOT NULL REFERENCES rights_policies(id),
    approved_source_mapping_id TEXT NOT NULL REFERENCES source_mappings(id),
    updated_at                INTEGER NOT NULL
);

CREATE TABLE assets (
    id                 TEXT PRIMARY KEY,
    logical_key        TEXT NOT NULL UNIQUE,
    track_id           TEXT NOT NULL REFERENCES tracks(id),
    profile_id         TEXT NOT NULL REFERENCES quality_profiles(id),
    source_mapping_id  TEXT NOT NULL REFERENCES source_mappings(id),
    rights_policy_id   TEXT NOT NULL REFERENCES rights_policies(id),
    source_revision    TEXT NOT NULL DEFAULT '',
    recoverability     TEXT NOT NULL DEFAULT 'source_available'
                       CHECK (recoverability IN ('source_available','location_only')),
    actual_codec       TEXT NOT NULL DEFAULT '',
    container          TEXT NOT NULL DEFAULT '',
    sample_rate_hz     INTEGER NOT NULL DEFAULT 0,
    bit_depth          INTEGER NOT NULL DEFAULT 0,
    bitrate_kbps       INTEGER NOT NULL DEFAULT 0,
    channels           INTEGER NOT NULL DEFAULT 0,
    duration_ms        INTEGER NOT NULL DEFAULT 0,
    mime_type          TEXT NOT NULL DEFAULT '',
    bytes              INTEGER NOT NULL DEFAULT 0,
    sha256             TEXT NOT NULL DEFAULT '',
    state              TEXT NOT NULL DEFAULT 'pending'
                       CHECK (state IN ('pending','ready','unavailable','revoked')),
    created_at         INTEGER NOT NULL,
    verified_at        INTEGER
);
CREATE INDEX assets_track_profile ON assets(track_id, profile_id);

-- ----------------------------------------------------------------- storage --

CREATE TABLE storage_backends (
    id               TEXT PRIMARY KEY,
    kind             TEXT NOT NULL,
    display_name     TEXT NOT NULL,
    config_safe_json TEXT NOT NULL DEFAULT '{}',
    credential_ref   TEXT NOT NULL DEFAULT '',
    state            TEXT NOT NULL DEFAULT 'enabled',
    created_at       INTEGER NOT NULL
);

CREATE TABLE local_locations (
    id                  TEXT PRIMARY KEY,
    asset_id            TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    storage_kind        TEXT NOT NULL CHECK (storage_kind IN ('ephemeral','library')),
    root_ref            TEXT NOT NULL,
    relative_path       TEXT NOT NULL,
    staging_lease_id    TEXT,
    bytes               INTEGER NOT NULL,
    sha256              TEXT NOT NULL DEFAULT '',
    health_state        TEXT NOT NULL DEFAULT 'healthy'
                        CHECK (health_state IN ('healthy','unknown','suspect','missing','blocked','revoked')),
    availability        TEXT NOT NULL DEFAULT 'active'
                        CHECK (availability IN ('active','expired','removed')),
    available_until     INTEGER,
    retain_policy_id    TEXT,
    last_accessed_at    INTEGER,
    created_at          INTEGER NOT NULL,
    UNIQUE (root_ref, relative_path)
);
CREATE INDEX local_locations_asset ON local_locations(asset_id, storage_kind, availability);

CREATE TABLE object_locations (
    id                TEXT PRIMARY KEY,
    asset_id          TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    backend_id        TEXT NOT NULL REFERENCES storage_backends(id),
    bucket_ref        TEXT NOT NULL,
    object_key        TEXT NOT NULL,
    version_id        TEXT NOT NULL DEFAULT '',
    bytes             INTEGER NOT NULL,
    sha256            TEXT NOT NULL DEFAULT '',
    health_state      TEXT NOT NULL DEFAULT 'unknown'
                      CHECK (health_state IN ('healthy','unknown','suspect','missing','blocked','revoked')),
    last_verified_at  INTEGER,
    last_error_code   TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    UNIQUE (backend_id, bucket_ref, object_key)
);

CREATE TABLE staging_leases (
    id             TEXT PRIMARY KEY,
    job_id         TEXT,
    relative_dir   TEXT NOT NULL,
    owner_token    TEXT NOT NULL,
    reserved_bytes INTEGER NOT NULL DEFAULT 0,
    state          TEXT NOT NULL DEFAULT 'active'
                   CHECK (state IN ('active','released','cleanup_pending','removed')),
    created_at     INTEGER NOT NULL,
    expires_at     INTEGER NOT NULL
);
CREATE INDEX staging_leases_state ON staging_leases(state, expires_at);

-- --------------------------------------------------------------- telegram --

CREATE TABLE telegram_bots (
    id                  TEXT PRIMARY KEY,
    telegram_bot_user_id TEXT NOT NULL UNIQUE,
    username            TEXT NOT NULL,
    display_name        TEXT NOT NULL,
    token_ciphertext    TEXT NOT NULL,
    key_version         INTEGER NOT NULL,
    api_mode            TEXT NOT NULL DEFAULT 'cloud'
                        CHECK (api_mode IN ('cloud','local_bot_api')),
    update_mode         TEXT NOT NULL DEFAULT 'polling'
                        CHECK (update_mode IN ('polling','webhook')),
    webhook_secret_hash TEXT NOT NULL DEFAULT '',
    status              TEXT NOT NULL DEFAULT 'active'
                        CHECK (status IN ('active','auth_required','disabled')),
    enabled             INTEGER NOT NULL DEFAULT 0,
    last_validated_at   INTEGER,
    created_at          INTEGER NOT NULL
);

CREATE TABLE telegram_targets (
    id               TEXT PRIMARY KEY,
    bot_id           TEXT NOT NULL REFERENCES telegram_bots(id) ON DELETE CASCADE,
    chat_id          TEXT NOT NULL,
    chat_type        TEXT NOT NULL DEFAULT 'channel',
    thread_id        INTEGER,
    display_name     TEXT NOT NULL DEFAULT '',
    purpose          TEXT NOT NULL DEFAULT 'native_media'
                     CHECK (purpose IN ('native_media','notifications','dm')),
    enabled          INTEGER NOT NULL DEFAULT 1,
    rights_scope     TEXT NOT NULL DEFAULT '',
    last_verified_at INTEGER,
    last_error_code  TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL
);
CREATE UNIQUE INDEX telegram_targets_identity
    ON telegram_targets(bot_id, chat_id, COALESCE(thread_id, 0), purpose);

CREATE TABLE telegram_routes (
    id                    TEXT PRIMARY KEY,
    scope_key             TEXT NOT NULL DEFAULT '',
    destination_target_id TEXT NOT NULL REFERENCES telegram_targets(id) ON DELETE CASCADE,
    priority              INTEGER NOT NULL DEFAULT 100,
    enabled               INTEGER NOT NULL DEFAULT 1,
    version               INTEGER NOT NULL DEFAULT 1,
    created_at            INTEGER NOT NULL
);

CREATE TABLE telegram_locations (
    id               TEXT PRIMARY KEY,
    asset_id         TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    bot_id           TEXT NOT NULL REFERENCES telegram_bots(id) ON DELETE CASCADE,
    source_target_id TEXT REFERENCES telegram_targets(id),
    chat_id          TEXT NOT NULL,
    message_id       INTEGER NOT NULL,
    media_kind       TEXT NOT NULL CHECK (media_kind IN ('audio','document')),
    file_id          TEXT NOT NULL,
    file_unique_id   TEXT NOT NULL,
    health_state     TEXT NOT NULL DEFAULT 'unknown'
                     CHECK (health_state IN ('healthy','unknown','suspect','missing','blocked','revoked')),
    last_verified_at INTEGER,
    failures         INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    UNIQUE (bot_id, chat_id, message_id)
);
CREATE INDEX telegram_locations_asset_bot ON telegram_locations(asset_id, bot_id, health_state);

CREATE TABLE telegram_updates (
    bot_id             TEXT NOT NULL,
    update_id          INTEGER NOT NULL,
    received_at        INTEGER NOT NULL,
    processed_at       INTEGER,
    safe_event_kind    TEXT NOT NULL DEFAULT '',
    processing_state   TEXT NOT NULL DEFAULT 'pending'
                       CHECK (processing_state IN ('pending','processed','ignored','failed')),
    PRIMARY KEY (bot_id, update_id)
);

CREATE TABLE telegram_callback_tokens (
    token       TEXT PRIMARY KEY,
    bot_id      TEXT NOT NULL,
    user_id     TEXT NOT NULL,
    chat_id     TEXT NOT NULL,
    action      TEXT NOT NULL,
    payload     TEXT NOT NULL DEFAULT '',
    expires_at  INTEGER NOT NULL,
    consumed_at INTEGER
);

-- ------------------------------------------------- requests / queue / jobs --

CREATE TABLE delivery_policies (
    id                        TEXT PRIMARY KEY,
    name                      TEXT NOT NULL,
    mode_preset               TEXT NOT NULL,
    ordered_capabilities_json TEXT NOT NULL,
    allow_fallback            INTEGER NOT NULL DEFAULT 1,
    version                   INTEGER NOT NULL DEFAULT 1,
    enabled                   INTEGER NOT NULL DEFAULT 1,
    created_at                INTEGER NOT NULL
);

CREATE TABLE request_batches (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title        TEXT NOT NULL DEFAULT '',
    total_tracks INTEGER NOT NULL,
    created_at   INTEGER NOT NULL
);

CREATE TABLE requests (
    id                      TEXT PRIMARY KEY,
    user_id                 TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    track_id                TEXT NOT NULL REFERENCES tracks(id),
    asset_id                TEXT NOT NULL REFERENCES assets(id),
    rights_policy_id        TEXT NOT NULL REFERENCES rights_policies(id),
    destination_kind        TEXT NOT NULL CHECK (destination_kind IN ('telegram','web')),
    destination_ref         TEXT NOT NULL DEFAULT '',
    delivery_policy_id      TEXT NOT NULL,
    delivery_policy_version INTEGER NOT NULL,
    delivery_preference     TEXT NOT NULL,
    fallback_allowed        INTEGER NOT NULL DEFAULT 0,
    state                   TEXT NOT NULL
                            CHECK (state IN ('queued','waiting','processing','ready','delivering',
                                             'fulfilled','needs_review','failed','cancelled','denied')),
    priority                INTEGER NOT NULL DEFAULT 0,
    batch_id                TEXT REFERENCES request_batches(id),
    sequence_number         INTEGER NOT NULL DEFAULT 0,
    first_request_for_user  INTEGER NOT NULL DEFAULT 1,
    resolution_kind         TEXT NOT NULL,
    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL,
    cancelled_at            INTEGER,
    fulfilled_at            INTEGER
);
CREATE INDEX requests_user ON requests(user_id, created_at DESC);
CREATE INDEX requests_user_state ON requests(user_id, state);
CREATE INDEX requests_asset ON requests(asset_id, state);

CREATE TABLE request_keys (
    user_id              TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idempotency_key_hash TEXT NOT NULL,
    request_body_hash    TEXT NOT NULL,
    request_id           TEXT NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
    expires_at           INTEGER NOT NULL,
    PRIMARY KEY (user_id, idempotency_key_hash)
);

CREATE TABLE request_batch_items (
    batch_id        TEXT NOT NULL REFERENCES request_batches(id) ON DELETE CASCADE,
    request_id      TEXT NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
    sequence_number INTEGER NOT NULL,
    PRIMARY KEY (batch_id, request_id)
);

CREATE TABLE sequences (
    name          TEXT PRIMARY KEY,
    current_value INTEGER NOT NULL
);
INSERT INTO sequences (name, current_value) VALUES ('enqueue', 0), ('fair_served', 0), ('batch_item', 0);

CREATE TABLE acquisition_jobs (
    id               TEXT PRIMARY KEY,
    asset_id         TEXT NOT NULL REFERENCES assets(id),
    sponsor_user_id  TEXT NOT NULL REFERENCES users(id),
    priority         INTEGER NOT NULL DEFAULT 0,
    enqueue_seq      INTEGER NOT NULL,
    state            TEXT NOT NULL
                     CHECK (state IN ('queued','paused','waiting_rate_limit','retry_wait',
                                      'running','verifying','publishing','uncertain',
                                      'ready','failed','cancelled')),
    next_attempt_at  INTEGER NOT NULL,
    attempt_count    INTEGER NOT NULL DEFAULT 0,
    max_attempts     INTEGER NOT NULL DEFAULT 3,
    lease_token      TEXT,
    lease_generation INTEGER NOT NULL DEFAULT 0,
    lease_expires_at INTEGER,
    started_at       INTEGER,
    finished_at      INTEGER,
    last_error_code  TEXT NOT NULL DEFAULT '',
    paused_reason    TEXT NOT NULL DEFAULT '',
    fair_served_seq  INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
-- At most one active job per asset. Keep this predicate in step with
-- domain.ActiveJobStates().
CREATE UNIQUE INDEX acquisition_one_active_per_asset
    ON acquisition_jobs(asset_id)
    WHERE state IN ('queued','paused','waiting_rate_limit','retry_wait',
                    'running','verifying','publishing','uncertain');
CREATE INDEX acquisition_due ON acquisition_jobs(state, next_attempt_at);
CREATE INDEX acquisition_sponsor ON acquisition_jobs(sponsor_user_id);

CREATE TABLE job_requests (
    job_id      TEXT NOT NULL REFERENCES acquisition_jobs(id) ON DELETE CASCADE,
    request_id  TEXT NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
    attached_at INTEGER NOT NULL,
    detached_at INTEGER,
    PRIMARY KEY (job_id, request_id)
);
CREATE INDEX job_requests_request ON job_requests(request_id);
CREATE UNIQUE INDEX job_requests_one_active_per_request
    ON job_requests(request_id) WHERE detached_at IS NULL;

CREATE TABLE queue_lanes (
    user_id         TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    last_served_seq INTEGER NOT NULL DEFAULT 0,
    updated_at      INTEGER NOT NULL
);

CREATE TABLE acquisition_samples (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    provider_id       TEXT NOT NULL,
    profile_id        TEXT NOT NULL,
    duration_ms       INTEGER NOT NULL,
    bytes             INTEGER NOT NULL DEFAULT 0,
    created_at        INTEGER NOT NULL
);
CREATE INDEX acquisition_samples_provider ON acquisition_samples(provider_id, profile_id, created_at DESC);

CREATE TABLE delivery_jobs (
    id               TEXT PRIMARY KEY,
    request_id       TEXT NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
    asset_id         TEXT NOT NULL REFERENCES assets(id),
    destination_kind TEXT NOT NULL CHECK (destination_kind IN ('telegram','web')),
    target_ref       TEXT NOT NULL DEFAULT '',
    state            TEXT NOT NULL
                     CHECK (state IN ('queued','sending','succeeded','retry_wait','uncertain','failed','cancelled')),
    operation_id     TEXT NOT NULL,
    next_attempt_at  INTEGER NOT NULL,
    attempt_count    INTEGER NOT NULL DEFAULT 0,
    lease_token      TEXT,
    lease_generation INTEGER NOT NULL DEFAULT 0,
    lease_expires_at INTEGER,
    receipt_id       TEXT NOT NULL DEFAULT '',
    last_error_code  TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
CREATE UNIQUE INDEX delivery_jobs_operation ON delivery_jobs(operation_id);
CREATE INDEX delivery_jobs_due ON delivery_jobs(state, next_attempt_at);
CREATE INDEX delivery_jobs_request ON delivery_jobs(request_id);

CREATE TABLE remote_operations (
    id                     TEXT PRIMARY KEY,
    operation_id           TEXT NOT NULL UNIQUE,
    kind                   TEXT NOT NULL,
    target_id              TEXT NOT NULL DEFAULT '',
    asset_id               TEXT NOT NULL DEFAULT '',
    state                  TEXT NOT NULL
                           CHECK (state IN ('pending','in_flight','succeeded','failed','uncertain')),
    request_started_at     INTEGER NOT NULL,
    receipt_json_sanitized TEXT NOT NULL DEFAULT '',
    last_error_code        TEXT NOT NULL DEFAULT '',
    updated_at             INTEGER NOT NULL
);

CREATE TABLE download_grants (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_id    TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    request_id    TEXT NOT NULL REFERENCES requests(id) ON DELETE CASCADE,
    asset_id      TEXT NOT NULL REFERENCES assets(id),
    location_kind TEXT NOT NULL CHECK (location_kind IN ('ephemeral','library','object')),
    location_id   TEXT NOT NULL,
    token_hash    TEXT NOT NULL UNIQUE,
    expires_at    INTEGER NOT NULL,
    revoked_at    INTEGER,
    created_at    INTEGER NOT NULL
);
CREATE INDEX download_grants_request ON download_grants(request_id, expires_at);

CREATE TABLE download_leases (
    id                    TEXT PRIMARY KEY,
    grant_id              TEXT NOT NULL REFERENCES download_grants(id) ON DELETE CASCADE,
    local_location_id     TEXT,
    active_until          INTEGER NOT NULL,
    transfer_started_at   INTEGER NOT NULL,
    transfer_finished_at  INTEGER,
    bytes_sent            INTEGER NOT NULL DEFAULT 0,
    completed             INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX download_leases_location ON download_leases(local_location_id, transfer_finished_at);

-- ------------------------------------------------------------- telemetry --

CREATE TABLE events (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    event_type     TEXT NOT NULL,
    entity_kind    TEXT NOT NULL,
    entity_id      TEXT NOT NULL,
    actor_user_id  TEXT NOT NULL DEFAULT '',
    audience_scope TEXT NOT NULL,
    payload_json   TEXT NOT NULL DEFAULT '{}',
    created_at     INTEGER NOT NULL
);
CREATE INDEX events_audience ON events(audience_scope, id);
CREATE INDEX events_entity ON events(entity_kind, entity_id, id);
CREATE INDEX events_created ON events(created_at);

CREATE TABLE audit_log (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_user_id TEXT NOT NULL DEFAULT '',
    action        TEXT NOT NULL,
    resource_type TEXT NOT NULL,
    resource_id   TEXT NOT NULL DEFAULT '',
    diff_redacted TEXT NOT NULL DEFAULT '{}',
    outcome       TEXT NOT NULL DEFAULT 'ok',
    request_id    TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL
);
CREATE INDEX audit_created ON audit_log(created_at);

CREATE TABLE limit_policies (
    id                       TEXT PRIMARY KEY,
    scope_type               TEXT NOT NULL CHECK (scope_type IN ('provider','account','service')),
    scope_id                 TEXT NOT NULL,
    daily_budget             INTEGER NOT NULL DEFAULT 0,
    window_seconds           INTEGER NOT NULL DEFAULT 86400,
    min_interval_seconds     INTEGER NOT NULL DEFAULT 0,
    fixed_cooldown_seconds   INTEGER NOT NULL DEFAULT 0,
    transient_base_wait_seconds INTEGER NOT NULL DEFAULT 60,
    transient_max_wait_seconds  INTEGER NOT NULL DEFAULT 3600,
    success_hold_down_seconds   INTEGER NOT NULL DEFAULT 0,
    mode                     TEXT NOT NULL DEFAULT 'fixed' CHECK (mode IN ('fixed','adaptive')),
    max_attempts             INTEGER NOT NULL DEFAULT 3,
    max_concurrent           INTEGER NOT NULL DEFAULT 1,
    version                  INTEGER NOT NULL DEFAULT 1,
    updated_at               INTEGER NOT NULL,
    UNIQUE (scope_type, scope_id)
);

CREATE TABLE limit_state (
    policy_id                  TEXT PRIMARY KEY REFERENCES limit_policies(id) ON DELETE CASCADE,
    next_allowed_at            INTEGER NOT NULL DEFAULT 0,
    cooldown_until             INTEGER NOT NULL DEFAULT 0,
    consecutive_transient_count INTEGER NOT NULL DEFAULT 0,
    paused_reason              TEXT NOT NULL DEFAULT '',
    updated_at                 INTEGER NOT NULL
);

CREATE TABLE limit_events (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    provider_id     TEXT NOT NULL,
    account_id      TEXT NOT NULL DEFAULT '',
    service_class   TEXT NOT NULL DEFAULT '',
    job_id          TEXT NOT NULL DEFAULT '',
    outcome         TEXT NOT NULL,
    http_status     INTEGER NOT NULL DEFAULT 0,
    requested_at    INTEGER NOT NULL,
    finished_at     INTEGER,
    retry_after_ms  INTEGER,
    cooldown_until  INTEGER,
    safe_error_code TEXT NOT NULL DEFAULT ''
);
CREATE INDEX limit_events_provider ON limit_events(provider_id, requested_at DESC);

CREATE TABLE usage_ledger (
    id            TEXT PRIMARY KEY,
    scope_id      TEXT NOT NULL,
    operation_id  TEXT NOT NULL UNIQUE,
    unit_kind     TEXT NOT NULL DEFAULT 'operation',
    units         INTEGER NOT NULL DEFAULT 1,
    reserved_at   INTEGER NOT NULL,
    committed_at  INTEGER,
    released_at   INTEGER
);
CREATE INDEX usage_ledger_scope ON usage_ledger(scope_id, reserved_at);

CREATE TABLE daily_metrics (
    utc_day                 TEXT NOT NULL,
    scope_type              TEXT NOT NULL,
    scope_id                TEXT NOT NULL,
    request_count           INTEGER NOT NULL DEFAULT 0,
    unique_ingest_count     INTEGER NOT NULL DEFAULT 0,
    successful_ingest_count INTEGER NOT NULL DEFAULT 0,
    cache_hit_count         INTEGER NOT NULL DEFAULT 0,
    joined_count            INTEGER NOT NULL DEFAULT 0,
    error_count             INTEGER NOT NULL DEFAULT 0,
    bytes_transferred       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (utc_day, scope_type, scope_id)
);

CREATE TABLE health_checks (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    target_kind     TEXT NOT NULL,
    target_id       TEXT NOT NULL,
    checked_at      INTEGER NOT NULL,
    status          TEXT NOT NULL,
    duration_ms     INTEGER NOT NULL DEFAULT 0,
    safe_error_code TEXT NOT NULL DEFAULT ''
);
CREATE INDEX health_checks_target ON health_checks(target_kind, target_id, checked_at DESC);

CREATE TABLE maintenance_state (
    singleton_id   INTEGER PRIMARY KEY CHECK (singleton_id = 1),
    mode           TEXT NOT NULL DEFAULT 'normal'
                   CHECK (mode IN ('normal','ingest_paused','read_only','full_maintenance')),
    reason_public  TEXT NOT NULL DEFAULT '',
    reason_private TEXT NOT NULL DEFAULT '',
    set_by         TEXT NOT NULL DEFAULT '',
    since          INTEGER NOT NULL,
    until_optional INTEGER,
    version        INTEGER NOT NULL DEFAULT 1
);
INSERT INTO maintenance_state (singleton_id, mode, since, version) VALUES (1, 'normal', 0, 1);

CREATE TABLE backup_runs (
    id              TEXT PRIMARY KEY,
    kind            TEXT NOT NULL,
    state           TEXT NOT NULL
                    CHECK (state IN ('running','succeeded','failed','verified')),
    destination_ref TEXT NOT NULL DEFAULT '',
    checksum        TEXT NOT NULL DEFAULT '',
    bytes           INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    finished_at     INTEGER,
    verified_at     INTEGER,
    error_code      TEXT NOT NULL DEFAULT '',
    manifest_json   TEXT NOT NULL DEFAULT '{}'
);

CREATE TABLE settings (
    key        TEXT PRIMARY KEY,
    value_json TEXT NOT NULL,
    version    INTEGER NOT NULL DEFAULT 1,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL
);

CREATE TABLE storage_policy (
    singleton_id              INTEGER PRIMARY KEY CHECK (singleton_id = 1),
    preset                    TEXT NOT NULL,
    ordered_capabilities_json TEXT NOT NULL,
    allow_fallback            INTEGER NOT NULL DEFAULT 1,
    fallback_consent_required INTEGER NOT NULL DEFAULT 1,
    ephemeral_ttl_seconds     INTEGER NOT NULL DEFAULT 900,
    grant_ttl_seconds         INTEGER NOT NULL DEFAULT 300,
    library_enabled           INTEGER NOT NULL DEFAULT 0,
    library_retention_days    INTEGER NOT NULL DEFAULT 0,
    version                   INTEGER NOT NULL DEFAULT 1,
    updated_by                TEXT NOT NULL DEFAULT '',
    updated_at                INTEGER NOT NULL
);

CREATE TABLE data_deletion_requests (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    reason        TEXT NOT NULL DEFAULT '',
    state         TEXT NOT NULL DEFAULT 'pending'
                  CHECK (state IN ('pending','completed','rejected')),
    created_at    INTEGER NOT NULL,
    completed_at  INTEGER
);

CREATE TABLE rate_limit_attempts (
    scope_key     TEXT NOT NULL,
    window_start  INTEGER NOT NULL,
    count         INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (scope_key, window_start)
);
