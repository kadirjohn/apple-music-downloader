// Package queue owns the durable, fair acquisition scheduler, its lease protocol,
// ETA estimation and crash recovery.
//
// Fairness is deterministic user round-robin with FIFO inside each user's lane: the
// job whose sponsor lane was served least recently wins, ties broken by enqueue
// sequence then job id. That ordering is defined once (db.EligibleJobs) and reused
// by the ETA estimator so the position shown to a user is the position the
// scheduler will honour.
package queue

import (
	"sort"

	"github.com/kadirjohn/amdl-platform/internal/db"
)

// FairOrder sorts eligible jobs into the exact order the scheduler will claim them:
// higher priority first, then the least-recently-served sponsor lane, then enqueue
// order, then id for a stable total order.
func FairOrder(jobs []db.EligibleJob) {
	sort.SliceStable(jobs, func(i, j int) bool {
		a, b := jobs[i], jobs[j]
		if a.Job.Priority != b.Job.Priority {
			return a.Job.Priority > b.Job.Priority
		}
		if a.LastServed != b.LastServed {
			return a.LastServed < b.LastServed
		}
		if a.Job.EnqueueSeq != b.Job.EnqueueSeq {
			return a.Job.EnqueueSeq < b.Job.EnqueueSeq
		}
		return a.Job.ID < b.Job.ID
	})
}

// RoundRobin reproduces the spec's worked example for documentation and tests:
// given per-user queues it returns the interleaved service order.
//
//	Alice: A1 A2 A3, Bob: B1 B2, Cem: C1 -> A1, B1, C1, A2, B2, A3
func RoundRobin(lanes [][]string) []string {
	var out []string
	idx := make([]int, len(lanes))
	for {
		progressed := false
		for lane := range lanes {
			if idx[lane] < len(lanes[lane]) {
				out = append(out, lanes[lane][idx[lane]])
				idx[lane]++
				progressed = true
			}
		}
		if !progressed {
			return out
		}
	}
}
