package queue

import (
	"testing"
	"time"

	"github.com/kadirjohn/amdl-platform/internal/db"
	"github.com/kadirjohn/amdl-platform/internal/domain"
)

func job(id string, seq int64) db.EligibleJob {
	return db.EligibleJob{Job: domain.AcquisitionJob{ID: domain.JobID(id), EnqueueSeq: seq}}
}

// FairOrder must be a total order: priority, then least-recently-served lane, then
// enqueue sequence, then id. The scheduler and the ETA estimator both rely on it.
func TestFairOrder(t *testing.T) {
	t.Parallel()
	jobs := []db.EligibleJob{
		{Job: domain.AcquisitionJob{ID: "b1", EnqueueSeq: 2}, LastServed: 5},
		{Job: domain.AcquisitionJob{ID: "a1", EnqueueSeq: 1}, LastServed: 9},
		{Job: domain.AcquisitionJob{ID: "c1", EnqueueSeq: 3}, LastServed: 1},
		{Job: domain.AcquisitionJob{ID: "p1", EnqueueSeq: 9, Priority: 5}, LastServed: 99},
	}
	FairOrder(jobs)
	// Highest priority first, then the least-served lane, then enqueue order.
	want := []string{"p1", "c1", "b1", "a1"}
	for i, id := range want {
		if string(jobs[i].Job.ID) != id {
			t.Fatalf("position %d = %s, want %s (order %v)", i, jobs[i].Job.ID, id, jobIDs(jobs))
		}
	}
}

// Equal inputs must not reorder: the tie-break is the id, so the result is stable.
func TestFairOrderStableTieBreak(t *testing.T) {
	t.Parallel()
	jobs := []db.EligibleJob{
		{Job: domain.AcquisitionJob{ID: "z", EnqueueSeq: 1}, LastServed: 0},
		{Job: domain.AcquisitionJob{ID: "a", EnqueueSeq: 1}, LastServed: 0},
	}
	FairOrder(jobs)
	if jobs[0].Job.ID != "a" || jobs[1].Job.ID != "z" {
		t.Fatalf("tie-break not by id: %v", jobIDs(jobs))
	}
}

// The spec's worked example: Alice has a backlog, Bob and Cem one each.
func TestRoundRobinExample(t *testing.T) {
	t.Parallel()
	got := RoundRobin([][]string{
		{"A1", "A2", "A3", "A4", "A5"},
		{"B1", "B2"},
		{"C1"},
	})
	want := []string{"A1", "B1", "C1", "A2", "B2", "A3", "A4", "A5"}
	if len(got) != len(want) {
		t.Fatalf("length %d, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("position %d = %s, want %s (%v)", i, got[i], want[i], got)
		}
	}
}

// Summarize must never invert the percentiles and must flag a small sample honestly.
func TestSummarize(t *testing.T) {
	t.Parallel()
	empty := Summarize(nil)
	if empty.Samples != 0 || empty.P50 <= 0 || empty.P90 < empty.P50 {
		t.Fatalf("baseline: %+v", empty)
	}
	many := make([]time.Duration, 100)
	for i := range many {
		many[i] = time.Duration(i+1) * time.Second
	}
	st := Summarize(many)
	if st.Samples != 100 || st.P50 > st.P90 {
		t.Fatalf("percentiles: %+v", st)
	}
}

// ETA ranges must be ordered, non-negative, and grow with queue position.
func TestEstimateMonotonic(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	est := Estimator{Now: func() time.Time { return at }, Workers: 1, DeliveryBuffer: 2 * time.Second}
	stats := Summarize([]time.Duration{
		10 * time.Second, 12 * time.Second, 14 * time.Second, 16 * time.Second, 20 * time.Second,
	})
	jobs := []db.EligibleJob{job("a", 1), job("b", 2), job("c", 3), job("d", 4)}
	prev := ETA{}
	for i := range jobs {
		got := est.Estimate(QueueInput{Eligible: jobs, TargetJob: jobs[i], TargetFound: true, Stats: stats})
		if got.LowSeconds < 0 || got.HighSeconds < got.LowSeconds {
			t.Fatalf("jobs[%d]: inverted or negative range %+v", i, got)
		}
		if i > 0 && got.LowSeconds < prev.LowSeconds {
			t.Fatalf("ETA went backwards at %d: %+v after %+v", i, got, prev)
		}
		if got.Confidence == "" {
			t.Fatalf("jobs[%d]: missing confidence", i)
		}
		prev = got
	}
	// Five samples is "medium", not "high".
	if prev.Confidence != "medium" {
		t.Fatalf("confidence with 5 samples = %s, want medium", prev.Confidence)
	}
}

// A provider cooldown floor pushes the start time out, and is reported honestly.
func TestEstimateHonoursNextEligible(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	est := Estimator{Now: func() time.Time { return at }, Workers: 1}
	stats := Summarize(nil)
	j := job("a", 1)
	base := est.Estimate(QueueInput{Eligible: []db.EligibleJob{j}, TargetJob: j, TargetFound: true, Stats: stats})
	delayed := est.Estimate(QueueInput{Eligible: []db.EligibleJob{j}, TargetJob: j, TargetFound: true,
		Stats: stats, NextEligibleAt: at.Add(10 * time.Minute)})
	if delayed.LowSeconds <= base.LowSeconds {
		t.Fatalf("cooldown floor not applied: base=%+v delayed=%+v", base, delayed)
	}
}

// Position is 1-based and 0 when the job is not waiting.
func TestPosition(t *testing.T) {
	t.Parallel()
	jobs := []db.EligibleJob{job("a", 1), job("b", 2), job("c", 3)}
	FairOrder(jobs)
	if got := Position(jobs, "c"); got != 3 {
		t.Fatalf("Position(c) = %d, want 3", got)
	}
	if got := Position(jobs, "missing"); got != 0 {
		t.Fatalf("Position(missing) = %d, want 0", got)
	}
}

func jobIDs(jobs []db.EligibleJob) []string {
	out := make([]string, len(jobs))
	for i, j := range jobs {
		out[i] = string(j.Job.ID)
	}
	return out
}
