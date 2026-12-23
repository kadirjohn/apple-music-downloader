-- 006_guest_jobs: a shared acquisition job may belong to no member at all.
--
-- A guest request rides the same acquisition job, scheduler, provider budget and worker
-- as a member request — that is what keeps one fair pipeline. But `sponsor_user_id` was
-- NOT NULL REFERENCES users(id), so a guest job had no way to exist without inventing a
-- user row. Creating a synthetic account per visitor (or one shared "guest" account)
-- would pollute the member count, the members' history and the default roles, which the
-- public-access spec forbids.
--
-- SQLite cannot drop a constraint in place, so the table is rebuilt with the sponsor
-- nullable. A NULL sponsor means "unauthenticated surface" and nothing else: every
-- member code path writes a real user id, and the fair scheduler already tolerates a
-- null lane because `LEFT JOIN queue_lanes` on a NULL key yields no row.
--
-- The helper views the admin queue uses join users with a LEFT JOIN, so a guest job
-- renders with an empty owner rather than disappearing.

CREATE TABLE acquisition_jobs_new (
    id               TEXT PRIMARY KEY,
    asset_id         TEXT NOT NULL REFERENCES assets(id),
    sponsor_user_id  TEXT REFERENCES users(id),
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

INSERT INTO acquisition_jobs_new
    (id, asset_id, sponsor_user_id, priority, enqueue_seq, state, next_attempt_at,
     attempt_count, max_attempts, lease_token, lease_generation, lease_expires_at,
     started_at, finished_at, last_error_code, paused_reason, fair_served_seq,
     created_at, updated_at)
SELECT id, asset_id, sponsor_user_id, priority, enqueue_seq, state, next_attempt_at,
       attempt_count, max_attempts, lease_token, lease_generation, lease_expires_at,
       started_at, finished_at, last_error_code, paused_reason, fair_served_seq,
       created_at, updated_at
FROM acquisition_jobs;

DROP TABLE acquisition_jobs;
ALTER TABLE acquisition_jobs_new RENAME TO acquisition_jobs;

-- Keep the predicates identical to their originals: at most one active job per asset,
-- one due-index for claiming, and a sponsor index that now tolerates NULL.
CREATE UNIQUE INDEX acquisition_one_active_per_asset
    ON acquisition_jobs(asset_id)
    WHERE state IN ('queued','paused','waiting_rate_limit','retry_wait',
                    'running','verifying','publishing','uncertain');
CREATE INDEX acquisition_due ON acquisition_jobs(state, next_attempt_at);
CREATE INDEX acquisition_sponsor ON acquisition_jobs(sponsor_user_id);
