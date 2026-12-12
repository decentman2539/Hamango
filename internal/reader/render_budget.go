package reader

import (
	"context"
	"errors"
	"sync"
)

type renderPriority int

const (
	foreground renderPriority = iota
	backfill
	speculative
)

var errBusy = errors.New("thumbnail renderer busy")

type renderJob struct {
	done chan struct{}
	data []byte
	err  error
}

type renderBudget struct {
	slots   chan struct{}
	mu      sync.Mutex
	jobs    map[string]*renderJob
	pending int
	idle    chan struct{}
}

func newRenderBudget(n int) *renderBudget {
	return &renderBudget{slots: make(chan struct{}, n), jobs: make(map[string]*renderJob)}
}

// Only foreground work queues for slots. Background work starts when idle,
// one image at a time. Empty keys are unversioned and cannot share results.
func (b *renderBudget) run(ctx context.Context, key string, priority renderPriority, generate func() ([]byte, error)) ([]byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.mu.Lock()
		if b.pending > 0 && priority != foreground {
			idle := b.idle
			b.mu.Unlock()
			if priority == speculative {
				return nil, errBusy
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-idle:
				continue
			}
		}
		if j := b.jobs[key]; j != nil {
			b.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-j.done:
				// An abandoned request must not cancel another reader's image.
				if errors.Is(j.err, context.Canceled) || errors.Is(j.err, context.DeadlineExceeded) {
					continue
				}
				return j.data, j.err
			}
		}
		job := &renderJob{done: make(chan struct{})}
		if key != "" {
			b.jobs[key] = job
		}
		if b.pending == 0 {
			b.idle = make(chan struct{})
		}
		b.pending++
		b.mu.Unlock()
		defer func() {
			b.mu.Lock()
			delete(b.jobs, key)
			close(job.done)
			b.pending--
			if b.pending == 0 {
				close(b.idle)
			}
			b.mu.Unlock()
		}()
		select {
		case b.slots <- struct{}{}:
			defer func() { <-b.slots }()
			job.data, job.err = generate()
		case <-ctx.Done():
			job.err = ctx.Err()
		}
		return job.data, job.err
	}
}
