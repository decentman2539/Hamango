package reader

import (
	"container/list"
	"context"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

type renderPriority int

const (
	readingPage renderPriority = iota
	foreground
	backfill
	speculative
)

var errBusy = errors.New("thumbnail renderer busy")
var errDecodeGrowth = errors.New("dense JPEG must restart with a larger reservation")

type renderJob struct {
	done chan struct{}
	data []byte
	err  error
}

type renderBudget struct {
	cores       int
	available   int
	readers     list.List
	previews    list.List
	readBurst   int
	mu          sync.Mutex
	jobs        map[string]*renderJob
	pending     int
	idle        chan struct{}
	decodeBytes int64
	decodeUsed  int64
	decodeReady chan struct{}
}

func renderCores() int {
	quota, err := os.ReadFile("/sys/fs/cgroup/cpu.max")
	if err != nil {
		limit, _ := os.ReadFile("/sys/fs/cgroup/cpu/cpu.cfs_quota_us")
		period, _ := os.ReadFile("/sys/fs/cgroup/cpu/cpu.cfs_period_us")
		quota = append(append(limit, ' '), period...)
	}
	return availableCores(runtime.GOMAXPROCS(0), string(quota))
}

func newRenderBudget(cores int) *renderBudget {
	slots := min(cores, 2)
	if cores >= 4 {
		slots = 4
	}
	return &renderBudget{cores: cores, available: slots, jobs: make(map[string]*renderJob), decodeBytes: decodeBudget()}
}

func availableCores(procs int, quota string) int {
	fields := strings.Fields(quota)
	if len(fields) == 2 {
		limit, _ := strconv.Atoi(fields[0])
		period, _ := strconv.Atoi(fields[1])
		if limit > 0 && period > 0 {
			return min(procs, max(1, limit/period))
		}
	}
	return procs
}

// Leave room for both renderer slots. Small pages and idle warmup don't
// warrant the extra decoder worker.
func (b *renderBudget) avifThreads(priority renderPriority, pixels int) int {
	if priority == foreground && b.cores >= 4 && pixels >= 4_000_000 {
		return 2
	}
	return 1
}

// Reserve a quarter of the container for other work. Without a container
// limit, the normal renderer slots suffice.
func decodeBudget() int64 {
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

func (b *renderBudget) acquireDecode(ctx context.Context, bytes int64) error {
	if b.decodeBytes == 0 {
		return ctx.Err()
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		b.mu.Lock()
		// Always allow a single page to make progress.
		if b.decodeUsed == 0 || b.decodeUsed+bytes <= b.decodeBytes {
			b.decodeUsed += bytes
			b.mu.Unlock()
			return nil
		}
		if b.decodeReady == nil {
			b.decodeReady = make(chan struct{})
		}
		ready := b.decodeReady
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ready:
		}
	}
}

func (b *renderBudget) releaseDecode(bytes int64) {
	if b.decodeBytes == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.decodeUsed -= bytes
	if b.decodeReady != nil {
		close(b.decodeReady)
		b.decodeReady = nil
	}
}

// Two decoders holding partial grants must never wait on each other.
// A lone decoder can always grow, just as in acquireDecode.
func (b *renderBudget) growDecode(current, next int64) bool {
	if b.decodeBytes == 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	others := b.decodeUsed - current
	if others != 0 && others+next > b.decodeBytes {
		return false
	}
	b.decodeUsed = others + next
	return true
}

// With four CPU slots a preview reserves two, including the extra AVIF
// worker. A reading page needs one. Decoded memory is admitted separately.
func (b *renderBudget) slots(priority renderPriority) int {
	if b.cores >= 4 && priority != readingPage {
		return 2
	}
	return 1
}

// After three reading pages, let the oldest preview collect both slots
// even if readers keep arriving. The queues and slot count share b.mu.
func (b *renderBudget) dispatch() {
	for b.available > 0 {
		queue, cost := &b.readers, b.slots(readingPage)
		if b.previews.Len() > 0 && (b.readers.Len() == 0 || b.readBurst >= 3) {
			queue, cost = &b.previews, b.slots(foreground)
		}
		if queue.Len() == 0 || b.available < cost {
			return
		}
		if queue == &b.readers && b.previews.Len() > 0 {
			b.readBurst++
		} else {
			b.readBurst = 0
		}
		b.available -= cost
		close(queue.Remove(queue.Front()).(chan struct{}))
	}
}

// Enter and return with mu locked. A cancellation racing with handoff
// returns the slots and lets other waiters use the released capacity.
func (b *renderBudget) acquireSlot(ctx context.Context, priority renderPriority) error {
	cost := b.slots(priority)
	if b.available >= cost && b.previews.Len() == 0 && b.readers.Len() == 0 {
		b.available -= cost
		return nil
	}
	queue := &b.previews
	if priority == readingPage {
		queue = &b.readers
	}
	ready := make(chan struct{})
	entry := queue.PushBack(ready)
	b.dispatch()
	b.mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
	}
	b.mu.Lock()
	if err := ctx.Err(); err != nil {
		select {
		case <-ready:
			b.available += cost
		default:
			queue.Remove(entry)
		}
		b.dispatch()
		return err
	}
	return nil
}

// Only online work queues for slots. Background work starts when idle,
// one image at a time. Empty keys are unversioned and cannot share results.
func (b *renderBudget) run(ctx context.Context, key string, priority renderPriority, generate func() ([]byte, error)) ([]byte, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.mu.Lock()
		if b.pending > 0 && (priority == backfill || priority == speculative) {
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
		job.err = b.acquireSlot(ctx, priority)
		acquired := job.err == nil
		b.mu.Unlock()
		defer func() {
			b.mu.Lock()
			if acquired {
				b.available += b.slots(priority)
				b.dispatch()
			}
			delete(b.jobs, key)
			close(job.done)
			b.pending--
			if b.pending == 0 {
				close(b.idle)
			}
			b.mu.Unlock()
		}()
		if acquired {
			job.data, job.err = generate()
		}
		return job.data, job.err
	}
}
