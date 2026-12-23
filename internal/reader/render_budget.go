package reader

import (
	"container/list"
	"context"
	"errors"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	obs "hamango/internal/observability"
)

type renderPriority int

const (
	readingPage renderPriority = iota
	foreground
	backfill
	speculative
)

var errBusy = errors.New("thumbnail renderer busy")
var errDecodeGrowth = errors.New("image must restart with a larger reservation")

type renderJob struct {
	slots       int64
	provisional bool
	done        chan struct{}
	data        []byte
	err         error
}

type renderBudget struct {
	limits                       Limits
	thumbnailJobs, transcodeJobs int
	previewLoads                 renderQueue
	mu                           sync.Mutex
	cpu                          renderQueue
	memory                       renderQueue
	jobs                         map[string]*renderJob
	pending, background          int
	changed                      chan struct{}
}

// CPU slots and decode bytes use the same priority and cancellation rules.
// Each queue grants only its own resource, under renderBudget.mu.
type renderQueue struct {
	limit, used       int64
	previewReserve    int64
	readers, previews list.List
	readBurst         int
}

type renderWaiter struct {
	cost  int64
	ready chan struct{}
}

func renderCores() int {
	quota, err := os.ReadFile("/sys/fs/cgroup/cpu.max")
	if err != nil {
		limit, _ := os.ReadFile("/sys/fs/cgroup/cpu/cpu.cfs_quota_us")
		period, _ := os.ReadFile("/sys/fs/cgroup/cpu/cpu.cfs_period_us")
		quota = append(append(limit, ' '), period...)
	}
	// An explicit GOMAXPROCS can be higher than the process's CPU affinity.
	return availableCores(min(runtime.NumCPU(), runtime.GOMAXPROCS(0)), string(quota))
}

func newRenderBudget(cores int) *renderBudget {
	b := &renderBudget{jobs: make(map[string]*renderJob)}
	b.cpu.limit = int64(cores)
	b.memory.limit = decodeBudget()
	// Leave room for an arriving page when we can still run two previews.
	if b.cpu.limit > 2*b.slots(foreground) {
		b.cpu.previewReserve = 1
	}
	return b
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

// A typical 1024x1536 AVIF already benefits from the second worker.
func (b *renderBudget) avifThreads(priority renderPriority, pixels int) int {
	if priority == foreground && b.slots(priority) == 2 && pixels >= 1_500_000 {
		return 2
	}
	return 1
}

// Reserve a quarter of a finite container limit for other work.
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

func (b *renderBudget) acquireDecode(ctx context.Context, priority renderPriority, bytes int64) error {
	if b.memory.limit == 0 {
		return ctx.Err()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.memory.acquire(ctx, &b.mu, priority, bytes)
}

func (b *renderBudget) releaseDecode(bytes int64) {
	if b.memory.limit == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.memory.release(bytes)
}

// Two decoders holding partial grants must never wait on each other.
// A lone decoder can always grow, just as in acquireDecode.
func (b *renderBudget) growDecode(current, next int64) bool {
	if b.memory.limit == 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	others := b.memory.used - current
	if others != 0 && next > b.memory.limit-others {
		return false
	}
	b.memory.used = others + next
	return true
}

// Preview slots cover a possible second decoder or JPEG verification worker.
func (b *renderBudget) slots(priority renderPriority) int64 {
	if b.cpu.limit >= 4 && priority != readingPage {
		return 2
	}
	return 1
}

func (b *renderBudget) acquireSlot(ctx context.Context, priority renderPriority) error {
	return b.cpu.acquire(ctx, &b.mu, priority, b.slots(priority))
}

func (q *renderQueue) grant(cost int64, reading bool) bool {
	free := q.limit - q.used
	if !reading {
		free -= q.previewReserve
	}
	// An image larger than the decode budget may proceed alone.
	if cost > free && (q.used != 0 || q.limit == 0) {
		return false
	}
	q.used += cost
	return true
}

func (q *renderQueue) release(cost int64) {
	q.used -= cost
	q.dispatch()
}

// Let space accumulate for the head request. After three reading pages,
// give the oldest preview a turn even if readers keep arriving.
func (q *renderQueue) dispatch() {
	for q.used < q.limit {
		queue := &q.readers
		if q.previews.Len() > 0 && (q.readers.Len() == 0 || q.readBurst >= 3) {
			queue = &q.previews
		}
		entry := queue.Front()
		if entry == nil {
			return
		}
		waiter := entry.Value.(renderWaiter)
		if !q.grant(waiter.cost, queue == &q.readers) {
			return
		}
		if queue == &q.readers && q.previews.Len() > 0 {
			q.readBurst++
		} else {
			q.readBurst = 0
		}
		queue.Remove(entry)
		close(waiter.ready)
	}
}

// Enter and return with mu locked. A cancellation racing with handoff
// must return an already granted reservation to the next waiter.
func (q *renderQueue) acquire(ctx context.Context, mu *sync.Mutex, priority renderPriority, cost int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if q.previews.Len() == 0 && q.readers.Len() == 0 && q.grant(cost, priority == readingPage) {
		return nil
	}
	queue := &q.previews
	if priority == readingPage {
		queue = &q.readers
	}
	ready := make(chan struct{})
	entry := queue.PushBack(renderWaiter{cost, ready})
	q.dispatch()
	mu.Unlock()
	select {
	case <-ready:
	case <-ctx.Done():
	}
	mu.Lock()
	if err := ctx.Err(); err != nil {
		select {
		case <-ready:
			q.used -= cost
		default:
			queue.Remove(entry)
		}
		q.dispatch()
		return err
	}
	return nil
}

// Background renders share at most half the CPU slots (at least one job).
// Stop admitting them as soon as any interactive work arrives.
func (b *renderBudget) run(ctx context.Context, key string, priority renderPriority, generate func() ([]byte, error)) ([]byte, error) {
	data, _, err := b.runImage(ctx, key, priority, func(previewHooks) ([]byte, bool, error) {
		data, err := generate()
		return data, false, err
	})
	return data, err
}

// Requests sharing a render must also share its cacheability decision.
func (b *renderBudget) runImage(ctx context.Context, key string, priority renderPriority, generate func(previewHooks) ([]byte, bool, error)) ([]byte, bool, error) {
	started := time.Now()
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		b.mu.Lock()
		if b.pending > 0 && priority == speculative {
			b.mu.Unlock()
			return nil, false, errBusy
		}
		// Cap jobs before they take CPU or memory. A shared key still joins
		// its existing job even when there is no room for a new one.
		active, limit := &b.thumbnailJobs, b.limits.Thumbnails
		if priority == readingPage {
			active, limit = &b.transcodeJobs, b.limits.Transcodes
		}
		full := limit > 0 && *active >= limit && b.jobs[key] == nil
		if full || priority == backfill && (b.pending > b.background || b.background >= max(1, int(b.cpu.limit/(2*b.slots(backfill))))) {
			if b.changed == nil {
				b.changed = make(chan struct{})
			}
			changed := b.changed
			b.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, false, ctx.Err()
			case <-changed:
				continue
			}
		}
		if j := b.jobs[key]; j != nil {
			b.mu.Unlock()
			select {
			case <-ctx.Done():
				obs.Note(ctx, obs.Elapsed("queue_ms", started))
				return nil, false, ctx.Err()
			case <-j.done:
				// An abandoned request must not cancel another reader's image.
				if errors.Is(j.err, context.Canceled) || errors.Is(j.err, context.DeadlineExceeded) {
					continue
				}
				obs.Note(ctx, obs.Elapsed("queue_ms", started), slog.String("cache", "shared"))
				return j.data, j.provisional, j.err
			}
		}
		job := &renderJob{done: make(chan struct{}), slots: b.slots(priority)}
		if key != "" {
			b.jobs[key] = job
		}
		if priority == backfill {
			b.background++
		}
		*active++
		b.pending++
		job.err = b.acquireSlot(ctx, priority)
		acquired := job.err == nil
		b.mu.Unlock()
		defer func() {
			b.mu.Lock()
			if acquired {
				b.cpu.release(job.slots)
			}
			delete(b.jobs, key)
			close(job.done)
			b.pending--
			if priority == backfill {
				b.background--
			}
			*active--
			b.notify()
			b.mu.Unlock()
		}()
		obs.Note(ctx, obs.Elapsed("queue_ms", started))
		if acquired {
			var hooks previewHooks
			if priority == foreground && job.slots > 1 {
				// Prefer another waiting page over a second worker. Once
				// returned, a slot stays returned across memory retries.
				hooks.rowThreads = func(parallel bool) int {
					b.mu.Lock()
					defer b.mu.Unlock()
					// Starting another preview cannot help if one is
					// already stuck on memory. Always yield to readers.
					waiting := b.cpu.readers.Len() > 0 || (b.cpu.previews.Len() > 0 && b.memory.previews.Len() == 0)
					if job.slots > 1 && (!parallel || waiting) {
						job.slots--
						b.cpu.release(1)
					}
					return int(job.slots)
				}
			}
			job.data, job.provisional, job.err = generate(hooks)
		}
		return job.data, job.provisional, job.err
	}
}
