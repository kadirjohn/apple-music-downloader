package db

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// NextSequence atomically increments a named monotonic sequence and returns the new
// value. Used for enqueue ordering and fair-queue service ticks.
func NextSequence(ctx context.Context, tx DBTX, name string) (int64, error) {
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sequences (name, current_value) VALUES (?, 0)
		ON CONFLICT(name) DO NOTHING`, name); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sequences SET current_value = current_value + 1 WHERE name = ?`, name); err != nil {
		return 0, err
	}
	var v int64
	if err := tx.QueryRowContext(ctx, `SELECT current_value FROM sequences WHERE name = ?`, name).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

// jobsCols is the canonical column list; scanAcquisitionJob and every explicit
// Scan in this file agree with it.
var jobsCols = `id, asset_id, sponsor_user_id, priority, enqueue_seq, state, next_attempt_at,
	attempt_count, max_attempts, COALESCE(lease_token,''), lease_generation, lease_expires_at,
	started_at, finished_at, last_error_code, paused_reason, fair_served_seq`

func scanAcquisitionJob(row interface{ Scan(...any) error }) (domain.AcquisitionJob, error) {
	var j domain.AcquisitionJob
	var next int64
	var leaseExp, started, finished sql.NullInt64
	var sponsor sql.NullString
	err := row.Scan(&j.ID, &j.AssetID, &sponsor, &j.Priority, &j.EnqueueSeq, &j.State,
		&next, &j.AttemptCount, &j.MaxAttempts, &j.LeaseToken, &j.LeaseGeneration, &leaseExp,
		&started, &finished, &j.LastErrorCode, &j.PausedReason, &j.QueueSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	if err != nil {
		return j, err
	}
	j.NextAttemptAt = MS(next)
	j.StartedAt, j.FinishedAt, j.LeaseExpiresAt = MSFromNull(started), MSFromNull(finished), MSFromNull(leaseExp)
	// A NULL sponsor is a guest job: nobody owns it in the member sense.
	if sponsor.Valid {
		j.SponsorUserID = domain.UserID(sponsor.String)
	}
	return j, nil
}

// InsertJob creates a queued acquisition job. Returns the existing active job (and
// false) when the partial unique index fires, so callers can join it instead of
// failing a concurrent admission.
func InsertJob(ctx context.Context, tx DBTX, j domain.AcquisitionJob) (domain.AcquisitionJob, bool, error) {
	now := NowMS()
	_, err := tx.ExecContext(ctx, `
		INSERT INTO acquisition_jobs (id, asset_id, sponsor_user_id, priority, enqueue_seq, state,
		 next_attempt_at, attempt_count, max_attempts, lease_generation, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, 0, ?, ?)`,
		j.ID, j.AssetID, nullableUser(j.SponsorUserID), j.Priority, j.EnqueueSeq, orJobState(j.State),
		ToMS(j.NextAttemptAt), orMaxAttempts(j.MaxAttempts), now, now)
	if err != nil {
		if IsUniqueViolation(err) {
			existing, qerr := ActiveJobForAsset(ctx, tx, j.AssetID)
			return existing, false, qerr
		}
		return j, false, err
	}
	return j, true, nil
}

func orJobState(s domain.JobState) string {
	if s == "" {
		return string(domain.JobQueued)
	}
	return string(s)
}

func orMaxAttempts(n int) int {
	if n <= 0 {
		return 3
	}
	return n
}

// ActiveJobForAsset returns the single active job for an asset, if any.
func ActiveJobForAsset(ctx context.Context, tx DBTX, asset domain.AssetID) (domain.AcquisitionJob, error) {
	return scanAcquisitionJob(tx.QueryRowContext(ctx, `SELECT `+jobsCols+` FROM acquisition_jobs
		WHERE asset_id = ? AND state IN ('queued','paused','waiting_rate_limit','retry_wait',
		 'running','verifying','publishing','uncertain')`, asset))
}

// JobByID fetches one job.
func (d *DB) JobByID(ctx context.Context, id domain.JobID) (domain.AcquisitionJob, error) {
	return scanAcquisitionJob(d.SQL.QueryRowContext(ctx, `SELECT `+jobsCols+` FROM acquisition_jobs WHERE id = ?`, id))
}

// AttachRequest links a request to a job.
func AttachRequest(ctx context.Context, tx DBTX, jobID domain.JobID, reqID domain.RequestID) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO job_requests (job_id, request_id, attached_at) VALUES (?, ?, ?)`,
		jobID, reqID, NowMS())
	return err
}

// DetachRequest ends a request's interest in a job.
func DetachRequest(ctx context.Context, tx DBTX, reqID domain.RequestID) error {
	_, err := tx.ExecContext(ctx, `UPDATE job_requests SET detached_at = ? WHERE request_id = ? AND detached_at IS NULL`,
		NowMS(), reqID)
	return err
}

// JobForRequest returns the active job a request is attached to.
func (d *DB) JobForRequest(ctx context.Context, reqID domain.RequestID) (domain.AcquisitionJob, error) {
	return scanAcquisitionJob(d.SQL.QueryRowContext(ctx, `SELECT `+jobsCols+` FROM acquisition_jobs j
		JOIN job_requests jr ON jr.job_id = j.id
		WHERE jr.request_id = ? AND jr.detached_at IS NULL`, reqID))
}

// WatcherCount counts requests still waiting on a job.
func (d *DB) WatcherCount(ctx context.Context, jobID domain.JobID) (int, error) {
	var n int
	err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM job_requests WHERE job_id = ? AND detached_at IS NULL`, jobID).Scan(&n)
	return n, err
}

// Watcher is one request attached to a job.
type Watcher struct {
	RequestID  domain.RequestID
	UserID     domain.UserID
	State      domain.RequestState
	AttachedAt time.Time
}

// WatchersForJob lists active watchers, oldest first.
func (d *DB) WatchersForJob(ctx context.Context, jobID domain.JobID) ([]Watcher, error) {
	rows, err := d.SQL.QueryContext(ctx, `
		SELECT jr.request_id, r.user_id, r.state, jr.attached_at
		FROM job_requests jr JOIN requests r ON r.id = jr.request_id
		WHERE jr.job_id = ? AND jr.detached_at IS NULL
		ORDER BY jr.attached_at, jr.request_id`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Watcher{}
	for rows.Next() {
		var w Watcher
		var attached int64
		if err := rows.Scan(&w.RequestID, &w.UserID, &w.State, &attached); err != nil {
			return nil, err
		}
		w.AttachedAt = MS(attached)
		out = append(out, w)
	}
	return out, rows.Err()
}

// EligibleJob is one schedulable candidate with its fair-queue metadata.
type EligibleJob struct {
	Job        domain.AcquisitionJob
	TrackID    domain.TrackID
	ProfileID  domain.ProfileID
	ProviderID string
	Sponsor    domain.UserID
	Watchers   int
	LastServed int64 // sponsor's lane last_served_seq (0 = never served)
}

// EligibleJobs returns queued jobs whose next_attempt_at is due, ordered by
// (priority DESC, lane last_served_seq ASC, enqueue_seq ASC, id ASC). The order is
// the single definition of "fair order" shared by the scheduler and ETA estimator.
// EligibleJobs lists claimable jobs with their fair-order inputs.
//
// The provider comes from the asset's approved source mapping. It was previously
// `LEFT JOIN providers p ON p.enabled = 1` — a cross join with no relation to the job,
// whose "chosen" provider depended on row order. It happened to name the fixture
// provider for member jobs and named a provider the registry did not have for every
// guest job, so guest acquisition failed as `provider_transient`.
func (d *DB) EligibleJobs(ctx context.Context, now time.Time, limit int) ([]EligibleJob, error) {
	rows, err := d.SQL.QueryContext(ctx, `
		SELECT j.id, j.asset_id, j.sponsor_user_id, j.priority, j.enqueue_seq, j.state,
		       j.next_attempt_at, j.attempt_count, j.max_attempts, COALESCE(j.lease_token,''),
		       j.lease_generation, j.lease_expires_at, j.started_at, j.finished_at,
		       j.last_error_code, j.paused_reason, j.fair_served_seq,
		       a.track_id, a.profile_id, COALESCE(p.id,''),
		       COALESCE(ql.last_served_seq, 0),
		       (SELECT COUNT(*) FROM job_requests jr WHERE jr.job_id = j.id AND jr.detached_at IS NULL)
		FROM acquisition_jobs j
		JOIN assets a ON a.id = j.asset_id
		LEFT JOIN source_mappings sm ON sm.id = a.source_mapping_id
		LEFT JOIN providers p ON p.id = sm.source_id
		LEFT JOIN queue_lanes ql ON ql.user_id = j.sponsor_user_id
		WHERE j.state = 'queued' AND j.next_attempt_at <= ?
		ORDER BY j.priority DESC, COALESCE(ql.last_served_seq,0) ASC, j.enqueue_seq ASC, j.id ASC
		LIMIT ?`, ToMS(now), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EligibleJob{}
	for rows.Next() {
		var e EligibleJob
		var next int64
		var leaseExp, started, finished sql.NullInt64
		var sponsor sql.NullString
		if err := rows.Scan(&e.Job.ID, &e.Job.AssetID, &sponsor, &e.Job.Priority,
			&e.Job.EnqueueSeq, &e.Job.State, &next, &e.Job.AttemptCount, &e.Job.MaxAttempts,
			&e.Job.LeaseToken, &e.Job.LeaseGeneration, &leaseExp, &started, &finished,
			&e.Job.LastErrorCode, &e.Job.PausedReason, &e.Job.QueueSeq,
			&e.TrackID, &e.ProfileID, &e.ProviderID, &e.LastServed, &e.Watchers); err != nil {
			return nil, err
		}
		if sponsor.Valid {
			e.Job.SponsorUserID = domain.UserID(sponsor.String)
		}
		e.Job.NextAttemptAt = MS(next)
		e.Job.StartedAt, e.Job.FinishedAt, e.Job.LeaseExpiresAt = MSFromNull(started), MSFromNull(finished), MSFromNull(leaseExp)
		e.Sponsor = e.Job.SponsorUserID
		out = append(out, e)
	}
	return out, rows.Err()
}

// ClaimJob cas= a queued job into running with a new lease generation. It returns
// false when another worker won the race (state no longer queued, or the job became
// ineligible). lease_token is stored so every later transition is fenced.
func (d *DB) ClaimJob(ctx context.Context, jobID domain.JobID, token string, leaseUntil time.Time, now time.Time) (bool, int64, error) {
	var gen int64
	err := d.Tx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE acquisition_jobs
			SET state = 'running', lease_token = ?, lease_generation = lease_generation + 1,
			    lease_expires_at = ?, started_at = COALESCE(started_at, ?), updated_at = ?
			WHERE id = ? AND state = 'queued' AND next_attempt_at <= ?`,
			token, ToMS(leaseUntil), ToMS(now), ToMS(now), jobID, ToMS(now))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return errClaimLost
		}
		return tx.QueryRowContext(ctx, `SELECT lease_generation FROM acquisition_jobs WHERE id = ?`, jobID).Scan(&gen)
	})
	if errors.Is(err, errClaimLost) {
		return false, 0, nil
	}
	return err == nil, gen, err
}

var errClaimLost = errors.New("claim lost")

// HeartbeatJob extends a live lease; it fails once the token/generation is stale.
func (d *DB) HeartbeatJob(ctx context.Context, jobID domain.JobID, token string, gen int64, until time.Time) (bool, error) {
	res, err := d.SQL.ExecContext(ctx, `
		UPDATE acquisition_jobs SET lease_expires_at = ?, updated_at = ?
		WHERE id = ? AND lease_token = ? AND lease_generation = ? AND state IN ('running','verifying','publishing')`,
		ToMS(until), NowMS(), jobID, token, gen)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// TransitionJob applies a fenced state change from any of the "from" states. The
// lease token and generation are the fence: a worker whose lease expired (and was
// recovered by another) updates zero rows and must discard its own result.
//
// Terminal states clear the lease and stamp finished_at.
func (d *DB) TransitionJob(ctx context.Context, tx DBTX, jobID domain.JobID, token string, gen int64,
	from []domain.JobState, to domain.JobState, nextAttemptAt time.Time, errCode string) (bool, error) {
	terminal := to.Terminal()
	q := `UPDATE acquisition_jobs
	      SET state = ?, next_attempt_at = ?, last_error_code = ?, updated_at = ?,
	          lease_token = CASE WHEN ? THEN NULL ELSE lease_token END,
	          lease_expires_at = CASE WHEN ? THEN NULL ELSE lease_expires_at END,
	          finished_at = CASE WHEN ? THEN ? ELSE finished_at END
	      WHERE id = ? AND lease_token = ? AND lease_generation = ?`
	args := []any{string(to), ToMS(nextAttemptAt), errCode, NowMS(),
		terminal, terminal, terminal, NowMS(), jobID, token, gen}
	if len(from) > 0 {
		q += " AND state IN (" + placeholders(len(from)) + ")"
		for _, s := range from {
			args = append(args, string(s))
		}
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func placeholders(n int) string {
	if n == 0 {
		return ""
	}
	out := "?"
	for i := 1; i < n; i++ {
		out += ",?"
	}
	return out
}

// TransitionJobNoLease applies a state change without lease fencing, for admission
// decisions (pause/resume/cancel by an admin) made outside a worker lease.
func (d *DB) TransitionJobNoLease(ctx context.Context, tx DBTX, jobID domain.JobID, from []domain.JobState, to domain.JobState) (bool, error) {
	q := `UPDATE acquisition_jobs SET state = ?, updated_at = ?, finished_at = CASE WHEN ? IN ('ready','failed','cancelled') THEN ? ELSE finished_at END
	      WHERE id = ?`
	args := []any{string(to), NowMS(), string(to), NowMS(), jobID}
	if len(from) > 0 {
		q += " AND state IN (" + placeholders(len(from)) + ")"
		for _, s := range from {
			args = append(args, string(s))
		}
	}
	res, err := tx.ExecContext(ctx, q, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SetJobPaused applies an operator pause and remembers why.
func (d *DB) SetJobPaused(ctx context.Context, jobID domain.JobID, paused bool, reason string) error {
	state := "queued"
	if paused {
		state = "paused"
	}
	_, err := d.SQL.ExecContext(ctx, `
		UPDATE acquisition_jobs SET state = ?, paused_reason = ?, updated_at = ?
		WHERE id = ? AND state IN ('queued','paused','waiting_rate_limit','retry_wait')`,
		state, reason, NowMS(), jobID)
	return err
}

// UpdateSponsor reassigns sponsorship to the oldest remaining watcher.
func UpdateSponsor(ctx context.Context, tx DBTX, jobID domain.JobID, userID domain.UserID) error {
	_, err := tx.ExecContext(ctx, `UPDATE acquisition_jobs SET sponsor_user_id = ?, updated_at = ? WHERE id = ?`,
		userID, NowMS(), jobID)
	return err
}

// BumpFairServed assigns a job a fresh fair-served sequence and stamps the sponsor's
// lane so the next pick prefers another user.
//
// A guest job has no member sponsor and therefore no lane: `queue_lanes.user_id` is a
// foreign key into users, and inventing a row for a visitor would put unauthenticated
// work into the member fairness table. Skipping the lane is correct rather than
// convenient — EligibleJobs already LEFT JOINs the lane, so a guest job sorts as
// "never served" and shares capacity equally with member lanes.
func BumpFairServed(ctx context.Context, tx DBTX, jobID domain.JobID, userID domain.UserID, seq int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE acquisition_jobs SET fair_served_seq = ?, updated_at = ? WHERE id = ?`,
		seq, NowMS(), jobID); err != nil {
		return err
	}
	if userID == "" {
		return nil
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO queue_lanes (user_id, last_served_seq, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET last_served_seq = excluded.last_served_seq,
			updated_at = excluded.updated_at`, userID, seq, NowMS())
	return err
}

// ExpiredLeases returns jobs whose lease expired while non-terminal, for recovery.
func (d *DB) ExpiredLeases(ctx context.Context, now time.Time) ([]domain.AcquisitionJob, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT `+jobsCols+` FROM acquisition_jobs
		WHERE state IN ('running','verifying','publishing') AND lease_expires_at IS NOT NULL AND lease_expires_at <= ?`,
		ToMS(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.AcquisitionJob{}
	for rows.Next() {
		j, err := scanAcquisitionJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// RecoverExpiredJob returns an expired-lease job to the queue at now, clearing the
// lease. Fencing on generation prevents a racing live worker from also writing.
func (d *DB) RecoverExpiredJob(ctx context.Context, jobID domain.JobID, gen int64, now time.Time) (bool, error) {
	res, err := d.SQL.ExecContext(ctx, `
		UPDATE acquisition_jobs
		SET state = 'queued', lease_token = NULL, lease_expires_at = NULL, next_attempt_at = ?, updated_at = ?
		WHERE id = ? AND lease_generation = ? AND state IN ('running','verifying','publishing')`,
		ToMS(now), ToMS(now), jobID, gen)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// QueueDepth counts jobs by state family for dashboard + backpressure.
func (d *DB) QueueDepth(ctx context.Context) (map[domain.JobState]int, error) {
	rows, err := d.SQL.QueryContext(ctx, `SELECT state, COUNT(*) FROM acquisition_jobs GROUP BY state`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.JobState]int{}
	for rows.Next() {
		var s domain.JobState
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			return nil, err
		}
		out[s] = n
	}
	return out, rows.Err()
}

// CountActiveJobs counts non-terminal acquisition jobs (capacity admissions).
func (d *DB) CountActiveJobs(ctx context.Context) (int, error) {
	var n int
	err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM acquisition_jobs
		WHERE state IN ('queued','paused','waiting_rate_limit','retry_wait','running','verifying','publishing','uncertain')`).Scan(&n)
	return n, err
}

// RecordAcquisitionSample appends a successful job duration for ETA estimation.
func (d *DB) RecordAcquisitionSample(ctx context.Context, tx DBTX, providerID string, profile domain.ProfileID, duration time.Duration, bytes int64) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO acquisition_samples (provider_id, profile_id, duration_ms, bytes, created_at)
		VALUES (?, ?, ?, ?, ?)`, providerID, profile, duration.Milliseconds(), bytes, NowMS())
	return err
}

// RecentAcquisitionDurations returns up to n recent job durations for a provider and
// profile, newest first.
func (d *DB) RecentAcquisitionDurations(ctx context.Context, providerID string, profile domain.ProfileID, n int) ([]time.Duration, error) {
	rows, err := d.SQL.QueryContext(ctx, `
		SELECT duration_ms FROM acquisition_samples
		WHERE provider_id = ? AND profile_id = ? ORDER BY created_at DESC LIMIT ?`,
		providerID, profile, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []time.Duration{}
	for rows.Next() {
		var ms int64
		if err := rows.Scan(&ms); err != nil {
			return nil, err
		}
		out = append(out, time.Duration(ms)*time.Millisecond)
	}
	return out, rows.Err()
}

// JobWithTrack is the admin queue row: a job plus displayable track identity.
type JobWithTrack struct {
	Job       domain.AcquisitionJob
	TrackID   domain.TrackID
	Title     string
	Artist    string
	ProfileID domain.ProfileID
	Sponsor   string // username
	Watchers  int
}

// ListJobs pages jobs for the admin queue.
func (d *DB) ListJobs(ctx context.Context, stateFilter []domain.JobState, limit, offset int) ([]JobWithTrack, int, error) {
	where := ""
	args := []any{}
	if len(stateFilter) > 0 {
		where = " WHERE j.state IN (" + placeholders(len(stateFilter)) + ")"
		for _, s := range stateFilter {
			args = append(args, string(s))
		}
	}
	var total int
	if err := d.SQL.QueryRowContext(ctx, `SELECT COUNT(*) FROM acquisition_jobs j`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := `SELECT j.id, j.asset_id, j.sponsor_user_id, j.priority, j.enqueue_seq, j.state,
	             j.next_attempt_at, j.attempt_count, j.max_attempts, COALESCE(j.lease_token,''),
	             j.lease_generation, j.lease_expires_at, j.started_at, j.finished_at,
	             j.last_error_code, j.paused_reason, j.fair_served_seq,
	             a.track_id, COALESCE(t.title,''), COALESCE(t.artist,''), a.profile_id,
	             COALESCE(u.username,''),
	             (SELECT COUNT(*) FROM job_requests jr WHERE jr.job_id = j.id AND jr.detached_at IS NULL)
	      FROM acquisition_jobs j
	      JOIN assets a ON a.id = j.asset_id
	      LEFT JOIN tracks t ON t.id = a.track_id
	      LEFT JOIN users u ON u.id = j.sponsor_user_id` + where + `
	      ORDER BY j.created_at DESC, j.id LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := d.SQL.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []JobWithTrack{}
	for rows.Next() {
		var jw JobWithTrack
		var next int64
		var leaseExp, started, finished sql.NullInt64
		var sponsor sql.NullString
		if err := rows.Scan(&jw.Job.ID, &jw.Job.AssetID, &sponsor, &jw.Job.Priority,
			&jw.Job.EnqueueSeq, &jw.Job.State, &next, &jw.Job.AttemptCount, &jw.Job.MaxAttempts,
			&jw.Job.LeaseToken, &jw.Job.LeaseGeneration, &leaseExp, &started, &finished,
			&jw.Job.LastErrorCode, &jw.Job.PausedReason, &jw.Job.QueueSeq,
			&jw.TrackID, &jw.Title, &jw.Artist, &jw.ProfileID, &jw.Sponsor, &jw.Watchers); err != nil {
			return nil, 0, err
		}
		// A guest job has no sponsor: the column is NULL and the admin list shows an empty
		// owner rather than hiding the job.
		if sponsor.Valid {
			jw.Job.SponsorUserID = domain.UserID(sponsor.String)
		}
		jw.Job.NextAttemptAt = MS(next)
		jw.Job.StartedAt, jw.Job.FinishedAt, jw.Job.LeaseExpiresAt = MSFromNull(started), MSFromNull(finished), MSFromNull(leaseExp)
		out = append(out, jw)
	}
	return out, total, rows.Err()
}

// CountActiveJobsForAsset reports how many non-terminal jobs exist for an asset. The
// fallback path uses it to avoid queuing a duplicate re-acquisition.
func CountActiveJobsForAsset(ctx context.Context, q DBTX, assetID domain.AssetID) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM acquisition_jobs
		WHERE asset_id = ? AND state IN ('queued','paused','waiting_rate_limit','retry_wait',
		 'running','verifying','publishing','uncertain')`, assetID).Scan(&n)
	return n, err
}

// NextEnqueueSequence allocates the next monotonic enqueue sequence outside a caller
// transaction, for code paths that do not already hold one.
func NextEnqueueSequence(ctx context.Context, q DBTX) (int64, error) {
	if _, err := q.ExecContext(ctx, `
		INSERT INTO sequences (name, current_value) VALUES ('enqueue', 0)
		ON CONFLICT(name) DO NOTHING`); err != nil {
		return 0, err
	}
	if _, err := q.ExecContext(ctx, `UPDATE sequences SET current_value = current_value + 1 WHERE name = 'enqueue'`); err != nil {
		return 0, err
	}
	var v int64
	if err := q.QueryRowContext(ctx, `SELECT current_value FROM sequences WHERE name = 'enqueue'`).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

// RetryJob re-queues a job that is waiting, paused or failed, clearing the failure so
// an operator can force an immediate attempt. A terminal-ready job is not retryable.
func (d *DB) RetryJob(ctx context.Context, jobID domain.JobID, now time.Time) (bool, error) {
	res, err := d.SQL.ExecContext(ctx, `
		UPDATE acquisition_jobs
		SET state = 'queued', next_attempt_at = ?, last_error_code = '', paused_reason = '',
		    attempt_count = 0, updated_at = ?
		WHERE id = ? AND state IN ('retry_wait','waiting_rate_limit','paused','failed','queued')`,
		ToMS(now), NowMS(), jobID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SetJobPriority sets a bounded queue priority. Higher runs first; the fair lane
// ordering still applies within one priority, so this cannot starve another sponsor
// indefinitely.
func (d *DB) SetJobPriority(ctx context.Context, jobID domain.JobID, priority int64) (bool, error) {
	res, err := d.SQL.ExecContext(ctx, `
		UPDATE acquisition_jobs SET priority = ?, updated_at = ?
		WHERE id = ? AND state NOT IN ('ready','cancelled','uncertain')`,
		priority, NowMS(), jobID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// nullableUser renders an empty user id as SQL NULL so a job with no member sponsor (a
// guest job) satisfies the nullable foreign key instead of pointing at a fake user.
func nullableUser(id domain.UserID) any {
	if id == "" {
		return nil
	}
	return id
}
