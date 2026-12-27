package queue

import (
	"context"
	"sort"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// ETA is the user-facing estimate for a not-yet-started request.
type ETA struct {
	LowSeconds  int64     `json:"low_seconds"`
	HighSeconds int64     `json:"high_seconds"`
	Confidence  string    `json:"confidence"` // low | medium | high
	UpdatedAt   time.Time `json:"updated_at"`
}

// DurationStats summarises recent acquisition durations.
type DurationStats struct {
	P50     time.Duration
	P90     time.Duration
	Samples int
}

// Summarize computes p50/p90 over recent durations. With no samples it returns a
// conservative baseline and zero samples so callers mark confidence low.
func Summarize(samples []time.Duration) DurationStats {
	const baseline = 20 * time.Second
	if len(samples) == 0 {
		return DurationStats{P50: baseline, P90: baseline * 2, Samples: 0}
	}
	sorted := append([]time.Duration(nil), samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	pick := func(p float64) time.Duration {
		idx := int(float64(len(sorted)-1) * p)
		return sorted[idx]
	}
	p50, p90 := pick(0.5), pick(0.9)
	if p50 <= 0 {
		p50 = baseline
	}
	if p90 < p50 {
		p90 = p50
	}
	return DurationStats{P50: p50, P90: p90, Samples: len(sorted)}
}

// Estimator plans ETA from live queue state plus recent durations.
type Estimator struct {
	Now func() time.Time
	// Workers is the number of concurrent acquisition workers (1 in the MVP).
	Workers int
	// DeliveryBuffer covers the trailing native/web handoff after acquisition.
	DeliveryBuffer time.Duration
}

// QueueInput is the data the estimator needs, gathered from one consistent read.
type QueueInput struct {
	// Eligible lists every schedulable job in fair order; the target job is inside.
	Eligible []db.EligibleJob
	// TargetJob is the job the request waits on.
	TargetJob db.EligibleJob
	// TargetFound is false when the target is running (no start ETA) or cancelled.
	TargetFound bool
	// Running is the number of acquisition workers currently busy.
	Running int
	// NextEligibleAt is a policy-imposed floor (cooldown/budget), zero when none.
	NextEligibleAt time.Time
	// Stats summarise the provider/profile duration history.
	Stats DurationStats
}

// Estimate returns the start-plus-work range for the target job.
//
// next_start = max(now, policy floor, worker-free time)
// eta_low   = wait + p50
// eta_high  = wait + p90 + delivery buffer
func (e Estimator) Estimate(in QueueInput) ETA {
	now := e.Now()
	workers := e.Workers
	if workers < 1 {
		workers = 1
	}
	FairOrder(in.Eligible)
	position := -1
	for i := range in.Eligible {
		if in.Eligible[i].Job.ID == in.TargetJob.Job.ID {
			position = i
			break
		}
	}
	confidence := "low"
	switch {
	case in.Stats.Samples >= 20:
		confidence = "high"
	case in.Stats.Samples >= 5:
		confidence = "medium"
	}

	var start time.Time
	switch {
	case position < 0 && !in.TargetFound:
		// Target already running: only the remaining work time matters.
		start = now
	default:
		// Concurrent workers: the target starts after ceil(position/workers) rounds,
		// but never before a worker frees up.
		batches := (position + workers) / workers
		wait := time.Duration(batches) * in.Stats.P50
		if in.Running >= workers {
			wait += in.Stats.P50
		}
		start = now.Add(wait)
		if !in.NextEligibleAt.IsZero() && in.NextEligibleAt.After(start) {
			start = in.NextEligibleAt
		}
		if start.Before(now) {
			start = now
		}
	}

	low := start.Sub(now) + in.Stats.P50
	high := start.Sub(now) + in.Stats.P90 + e.DeliveryBuffer
	if low < 0 {
		low = 0
	}
	if high < low {
		high = low
	}
	return ETA{
		LowSeconds:  int64(low / time.Second),
		HighSeconds: int64(high / time.Second),
		Confidence:  confidence,
		UpdatedAt:   now,
	}
}

// Position returns the 1-based fair position of the target job, or 0 when it is not
// waiting in the queue.
func Position(eligible []db.EligibleJob, targetID domain.JobID) int {
	FairOrder(eligible)
	for i := range eligible {
		if eligible[i].Job.ID == targetID {
			return i + 1
		}
	}
	return 0
}

// WaitingPosition reports a request's fair queue position (1-based) and estimated wait
// in seconds. It returns 0,0 when the request is not waiting on an eligible job — a
// cancelled, finished or currently-running request has no position to show.
//
// This lives here rather than in the HTTP layer so the bot, the API and any future
// surface compute position from one implementation.
func WaitingPosition(ctx context.Context, d *db.DB, reqID domain.RequestID, now time.Time) (int, int, error) {
	job, err := d.JobForRequest(ctx, reqID)
	if err != nil {
		return 0, 0, err
	}
	eligible, err := d.EligibleJobs(ctx, now, 1000)
	if err != nil {
		return 0, 0, err
	}
	pos := Position(eligible, job.ID)
	if pos == 0 {
		return 0, 0, nil
	}
	// Use the profile recorded on the request that owns this job so the estimate is
	// drawn from comparable acquisitions rather than every provider.
	profileID := ""
	if asset, aerr := d.AssetByID(ctx, job.AssetID); aerr == nil {
		profileID = string(asset.ProfileID)
	}
	samples, _ := d.RecentAcquisitionDurations(ctx, "", domain.ProfileID(profileID), 50)
	est := Estimator{Now: func() time.Time { return now }, Workers: 1, DeliveryBuffer: 5 * time.Second}
	var target db.EligibleJob
	for _, e := range eligible {
		if e.Job.ID == job.ID {
			target = e
			break
		}
	}
	eta := est.Estimate(QueueInput{Eligible: eligible, TargetJob: target,
		TargetFound: true, Stats: Summarize(samples)})
	return pos, int(eta.HighSeconds), nil
}
