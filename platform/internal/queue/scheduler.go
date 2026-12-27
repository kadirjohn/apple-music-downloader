package queue

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
	"github.com/kadirjohn/amdl-platform/internal/ids"
)

// Claim is a leased job handed to a worker. Every subsequent write must present
// Token and Generation so a worker that lost its lease cannot commit stale results.
type Claim struct {
	Job     db.EligibleJob
	Token   string
	Gen     int64
	Expires time.Time
}

// Scheduler claims due jobs in fair order and fences them with leases.
type Scheduler struct {
	DB     *db.DB
	Logger *slog.Logger
	Now    func() time.Time
	Lease  time.Duration
	// Next eligible guard: the operator maintenance mode blocks all new claims.
	BlockClaims func(ctx context.Context) (bool, string, error)
	// MaxConcurrent bounds in-flight acquisitions (one worker by default).
	MaxConcurrent int
}

// NewScheduler builds a scheduler with sane defaults.
func NewScheduler(d *db.DB, logger *slog.Logger) *Scheduler {
	return &Scheduler{
		DB: d, Logger: logger,
		Now:           func() time.Time { return time.Now().UTC() },
		Lease:         90 * time.Second,
		MaxConcurrent: 1,
	}
}

// ClaimNext claims the next eligible job, or returns nil when the queue is empty or
// admission is blocked. The claim is conditional on the job still being queued at
// the same instant, so two workers can never both win (tested with 20 concurrent
// claims).
func (s *Scheduler) ClaimNext(ctx context.Context) (*Claim, error) {
	now := s.Now()
	if s.BlockClaims != nil {
		blocked, reason, err := s.BlockClaims(ctx)
		if err != nil {
			return nil, err
		}
		if blocked {
			s.debug("claims blocked", "reason", reason)
			return nil, nil
		}
	}
	candidates, err := s.DB.EligibleJobs(ctx, now, 16)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	FairOrder(candidates)
	for _, cand := range candidates {
		token := ids.RandomToken(24)
		expires := now.Add(s.Lease)
		ok, gen, err := s.DB.ClaimJob(ctx, cand.Job.ID, token, expires, now)
		if err != nil {
			return nil, err
		}
		if !ok {
			// Lost the race; try the next candidate.
			continue
		}
		// Record that this sponsor's lane was just served, so the next claim prefers
		// a different user. Without this the fair order never rotates and one user's
		// batch would monopolise the worker.
		if err := s.markLaneServed(ctx, cand.Job.SponsorUserID, cand.Job.ID); err != nil {
			return nil, err
		}
		return &Claim{Job: cand, Token: token, Gen: gen, Expires: expires}, nil
	}
	return nil, nil
}

// markLaneServed bumps the sponsor's queue lane to a fresh monotonic sequence and
// stamps it on the job. EligibleJobs orders by the lane's last_served_seq, so this is
// what implements round-robin between users.
func (s *Scheduler) markLaneServed(ctx context.Context, sponsor domain.UserID, jobID domain.JobID) error {
	return s.DB.Tx(ctx, func(tx *sql.Tx) error {
		seq, err := db.NextSequence(ctx, tx, "fair_served")
		if err != nil {
			return err
		}
		return db.BumpFairServed(ctx, tx, jobID, sponsor, seq)
	})
}

// Heartbeat extends a live lease; false means the worker lost ownership and must
// discard its progress before doing any external side effect.
func (s *Scheduler) Heartbeat(ctx context.Context, c *Claim) (bool, error) {
	until := s.Now().Add(s.Lease)
	ok, err := s.DB.HeartbeatJob(ctx, c.Job.Job.ID, c.Token, c.Gen, until)
	if ok {
		c.Expires = until
	}
	return ok, err
}

// Release returns a claimed job to the queue at a later attempt time (retry) or to a
// fenced terminal state. It is the worker's single write path.
func (s *Scheduler) Release(ctx context.Context, c *Claim, to domain.JobState, nextAttempt time.Time, errCode string, from ...domain.JobState) (bool, error) {
	if len(from) == 0 {
		from = []domain.JobState{domain.JobRunning, domain.JobVerifying, domain.JobPublishing}
	}
	var ok bool
	err := s.DB.Tx(ctx, func(tx *sql.Tx) error {
		var e error
		ok, e = s.DB.TransitionJob(ctx, tx, c.Job.Job.ID, c.Token, c.Gen, from, to, nextAttempt, errCode)
		return e
	})
	return ok, err
}

// Recover repairs leases left behind by a crashed or killed process. It runs at
// startup and periodically. Fencing on generation means a still-live worker is never
// overwritten: only leases whose deadline actually passed are reclaimed.
func (s *Scheduler) Recover(ctx context.Context) (int, error) {
	now := s.Now()
	expired, err := s.DB.ExpiredLeases(ctx, now)
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, job := range expired {
		// A publishing job may have produced an external side effect: park it as
		// uncertain for controlled reconciliation instead of blindly requeueing.
		if job.State == domain.JobPublishing {
			ok, err := s.DB.RecoverToUncertain(ctx, job.ID, job.LeaseGeneration, now)
			if err != nil {
				return recovered, err
			}
			if ok {
				recovered++
				s.info("job released as uncertain", "job", job.ID)
			}
			continue
		}
		ok, err := s.DB.RecoverExpiredJob(ctx, job.ID, job.LeaseGeneration, now)
		if err != nil {
			return recovered, err
		}
		if ok {
			recovered++
			s.info("expired lease requeued", "job", job.ID)
		}
	}
	return recovered, nil
}

// LaneFairnessSnapshot returns the deterministic service order for the admin queue
// view and for tests.
func (s *Scheduler) LaneFairnessSnapshot(ctx context.Context) ([]db.EligibleJob, error) {
	jobs, err := s.DB.EligibleJobs(ctx, s.Now(), 1000)
	if err != nil {
		return nil, err
	}
	FairOrder(jobs)
	return jobs, nil
}

// ErrLeaseLost is returned by worker helpers when the lease was reclaimed.
var ErrLeaseLost = errors.New("queue: lease lost")

func (s *Scheduler) debug(msg string, args ...any) {
	if s.Logger != nil {
		s.Logger.Debug(msg, args...)
	}
}

func (s *Scheduler) info(msg string, args ...any) {
	if s.Logger != nil {
		s.Logger.Info(msg, args...)
	}
}
