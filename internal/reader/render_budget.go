package reader

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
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
	slots     chan struct{}
	mu        sync.Mutex
	jobs      map[string]*renderJob
	pending   int
	idle      chan struct{}
	jpegBytes int64
	jpegUsed  int64
	jpegReady chan struct{}
}

func newRenderBudget(n int) *renderBudget {
	return &renderBudget{slots: make(chan struct{}, n), jobs: make(map[string]*renderJob), jpegBytes: jpegBudget()}
}

// Native progressive JPEG may keep three planes of 16-bit DCT coefficients
// even when decoding at 1/8 scale. Leave a quarter of the container for the
// application. With no container limit, the normal renderer slots suffice.
func jpegBudget() int64 {
	for _, path := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		data, err := os.ReadFile(path)
		if err == nil {
			if n, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil && n > 0 {
				return n - n/4
			}
		}
	}
	return 0
}

func (b *renderBudget) acquireJPEG(ctx context.Context, pixels int) error {
	if b.jpegBytes == 0 {
		return ctx.Err()
	}
	for {
		b.mu.Lock()
		// Always allow a single page to make progress.
		if b.jpegUsed == 0 || b.jpegUsed+int64(pixels)*6 <= b.jpegBytes {
			b.jpegUsed += int64(pixels) * 6
			b.mu.Unlock()
			return nil
		}
		if b.jpegReady == nil {
			b.jpegReady = make(chan struct{})
		}
		ready := b.jpegReady
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ready:
		}
	}
}

func (b *renderBudget) releaseJPEG(pixels int) {
	if b.jpegBytes == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.jpegUsed -= int64(pixels) * 6
	if b.jpegReady != nil {
		close(b.jpegReady)
		b.jpegReady = nil
	}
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
