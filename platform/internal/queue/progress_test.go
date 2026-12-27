package queue

import (
	"sync"
	"testing"

	"github.com/kadirjohn/amdl-platform/internal/domain"
)

func TestProgressTrackerMonotonicAndConcurrent(t *testing.T) {
	t.Parallel()
	tr := NewProgressTracker()
	id := domain.JobID("job_prog_1")

	tr.Set(id, 0.4, "downloading")
	tr.Set(id, 0.2, "downloading") // same-stage regression ignored
	got, ok := tr.Get(id)
	if !ok || got.Fraction != 0.4 || got.Stage != "downloading" {
		t.Fatalf("got (%+v, %v), want (0.4 downloading, true)", got, ok)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			tr.Set(id, float64(n)/10.0, "decrypting")
			_, _ = tr.Get(id)
		}(i)
	}
	wg.Wait()

	tr.Delete(id)
	if _, ok := tr.Get(id); ok {
		t.Fatal("expected deleted job to be absent")
	}
}
