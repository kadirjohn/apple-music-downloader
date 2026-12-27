package queue

import (
	"sync"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

// JobProgress is ephemeral in-flight progress for a running acquisition job.
// It is never persisted: once a job completes or is released, its entry is removed.
type JobProgress struct {
	// Fraction is in [0, 1].
	Fraction float64
	// Stage is a stable UI token: "preparing", "resolving", "downloading", "decrypting", "packaging".
	Stage string
}

// ProgressTracker stores live in-flight progress for running acquisition jobs.
// A nil receiver is a safe no-op so unit tests without progress wiring need no setup.
type ProgressTracker struct {
	mu   sync.RWMutex
	jobs map[domain.JobID]JobProgress
}

// NewProgressTracker allocates an empty tracker.
func NewProgressTracker() *ProgressTracker {
	return &ProgressTracker{jobs: map[domain.JobID]JobProgress{}}
}

// Set records or updates the progress of an active job. Values are clamped to [0, 1].
func (t *ProgressTracker) Set(jobID domain.JobID, fraction float64, stage string) {
	if t == nil || jobID == "" {
		return
	}
	if fraction < 0 {
		fraction = 0
	}
	if fraction > 1 {
		fraction = 1
	}
	t.mu.Lock()
	if t.jobs == nil {
		t.jobs = map[domain.JobID]JobProgress{}
	}
	prev, ok := t.jobs[jobID]
	if ok && fraction < prev.Fraction && stage == prev.Stage {
		fraction = prev.Fraction
	}
	t.jobs[jobID] = JobProgress{Fraction: fraction, Stage: stage}
	t.mu.Unlock()
}

// Get returns the active progress for a job, if any.
func (t *ProgressTracker) Get(jobID domain.JobID) (JobProgress, bool) {
	if t == nil || jobID == "" {
		return JobProgress{}, false
	}
	t.mu.RLock()
	p, ok := t.jobs[jobID]
	t.mu.RUnlock()
	return p, ok
}

// Delete removes a finished or released job from the tracker.
func (t *ProgressTracker) Delete(jobID domain.JobID) {
	if t == nil || jobID == "" {
		return
	}
	t.mu.Lock()
	delete(t.jobs, jobID)
	t.mu.Unlock()
}
