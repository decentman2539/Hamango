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

	"hamango/internal/archive"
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
	configured          Limits
	limits              Limits // effective admission limits
	automatic           bool
	pressure            ioPressure
	fgPressure          foregroundPressure
	transcodeJobs       int
	previewLoads        renderQueue
	backgroundReads     renderQueue
	foregroundReads     int
	foregroundActive    int
	activeScans         int
	scanWarmRemaining   int
	warmIdleUntil       time.Time
	warmCooldown        time.Duration
	mu                  sync.Mutex
	cpu                 renderQueue
	memory              renderQueue
	idleRAR             map[*archive.SolidReader]struct{}
	largeWebP           renderQueue
	jobs                map[string]*renderJob
	pending, background int
	changed             chan struct{}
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
	b := &renderBudget{jobs: make(map[string]*renderJob), warmCooldown: 1500 * time.Millisecond}
	b.cpu.limit = int64(cores)
	b.limits.Background = defaults(cores).Background
	b.configured = b.limits
	b.backgroundReads.limit = int64(b.limits.Background)
	b.memory.limit = decodeBudget()
	b.largeWebP.limit = 1 // fallback for large VP8L when no byte budget is configured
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
func (b *renderBudget) avifThreads(priority renderPriority, pixels int, workers func(bool) int) int {
	if priority == foreground && b.slots(priority) == 2 && pixels >= 1_500_000 {
		// A previous cover candidate may have already returned a slot.
		if workers != nil && workers(true) < 2 {
			return 1
		}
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
	b.reclaimRAR(bytes)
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
	b.reclaimRAR(next - current)
	others := b.memory.used - current
	if others != 0 && next > b.memory.limit-others {
		return false
	}
	b.memory.used = others + next
	return true
}

// Interactive previews may use a second decoder or JPEG verification
// worker. Backfill always runs the codec and verification inline.
func (b *renderBudget) slots(priority renderPriority) int64 {
	if b.cpu.limit >= 4 && priority != readingPage && priority != backfill {
		return 2
	}
	return 1
}

func (b *renderBudget) acquireSlot(ctx context.Context, priority renderPriority) error {
	return b.cpu.acquire(ctx, &b.mu, priority, b.slots(priority))
}

func (q *renderQueue) grant(cost int64, allowReserve bool) bool {
	free := q.limit - q.used
	if !allowReserve {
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
	// New backfills are admitted only when idle. They can borrow the
	// reserve on immediate grants, never while a reader is waiting.
	if q.previews.Len() == 0 && q.readers.Len() == 0 && q.grant(cost, priority == readingPage || priority == backfill) {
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

// A reader or preview, including one still waiting for a slot, prevents
// new background work. Lowering the cap never interrupts an active decode.
func (b *renderBudget) canStart(priority renderPriority) bool {
	switch priority {
	case backfill:
		return b.pending == b.background && b.background < max(1, b.limits.Background)
	case readingPage:
		return b.limits.Transcodes == 0 || b.transcodeJobs < b.limits.Transcodes
	default:
		return true
	}
}

func (b *renderBudget) run(ctx context.Context, key string, priority renderPriority, generate func() ([]byte, error)) ([]byte, error) {
	data, _, err := b.runImage(ctx, key, priority, func(previewHooks) ([]byte, bool, error) {
		data, err := generate()
		return data, false, err
	})
	return data, err
}

// The read worker may observe queue pressure while it owns the slot.
// Only rowThreads can release it, after the decoder has joined the worker.
func (b *renderBudget) previewHooks(priority renderPriority, job *renderJob) previewHooks {
	if priority != foreground || job.slots <= 1 {
		return previewHooks{}
	}
	return previewHooks{
		hasReadWorker: func() bool {
			b.mu.Lock()
			defer b.mu.Unlock()
			return job.slots > 1 && b.cpu.readers.Len() == 0 && b.cpu.previews.Len() == 0
		},
		rowThreads: func(parallel bool) int {
			b.mu.Lock()
			defer b.mu.Unlock()
			// Always yield to readers. Starting another preview cannot
			// help if one is already stuck on memory. A returned slot
			// stays returned across memory retries.
			waiting := b.cpu.readers.Len() > 0 || (b.cpu.previews.Len() > 0 && b.memory.previews.Len() == 0)
			if job.slots > 1 && (!parallel || waiting) {
				job.slots--
				b.cpu.release(1)
			}
			return int(job.slots)
		},
	}
}

// Requests sharing a render must also share its cacheability decision.
func (b *renderBudget) runImage(ctx context.Context, key string, priority renderPriority, generate func(previewHooks) ([]byte, bool, error)) ([]byte, bool, error) {
	started := time.Now()
	if priority == readingPage || priority == foreground {
		b.foregroundRead(1)
		defer b.foregroundRead(-1)
	}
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
		for b.jobs[key] == nil && !b.canStart(priority) {
			if b.changed == nil {
				b.changed = make(chan struct{})
			}
			changed := b.changed
			// A waiting reader must win the next job even if the index
			// asks for another page before the reader wakes up.
			if priority != backfill {
				b.pending++
			}
			b.mu.Unlock()
			select {
			case <-ctx.Done():
			case <-changed:
			}
			b.mu.Lock()
			if priority != backfill {
				b.pending--
			}
			if err := ctx.Err(); err != nil {
				if priority != backfill {
					b.notify()
				}
				b.mu.Unlock()
				return nil, false, err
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
				if errors.Is(j.err, context.Canceled) || errors.Is(j.err, context.DeadlineExceeded) || errors.Is(j.err, errBusy) {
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
		if priority == readingPage {
			b.transcodeJobs++
		}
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
			if priority == readingPage {
				b.transcodeJobs--
			}
			b.notify()
			b.mu.Unlock()
		}()
		obs.Note(ctx, obs.Elapsed("queue_ms", started))
		if acquired {
			job.data, job.provisional, job.err = generate(b.previewHooks(priority, job))
			if job.err != nil {
				// Publication may be canceled after encoding. Neither the
				// caller nor a waiter should receive a failed job's bytes.
				job.data, job.provisional = nil, false
			}
		}
		return job.data, job.provisional, job.err
	}
}
