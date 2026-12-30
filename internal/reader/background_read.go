package reader

import (
	"context"
	"io"
	"time"

	"hamango/internal/archive"
)

// AcquireBackgroundRead shares one FIFO across catalog scans, digests and
// image inputs. Release before waiting for a decoder or another reader.
func (c *Covers) AcquireBackgroundRead(ctx context.Context) (func(), error) {
	b := c.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	// Wait outside the FIFO: page streams can still fill and release
	// their decoder. Recheck the same deadline after a settings change.
	for waited := false; b.pacer.active && ctx.Err() == nil; waited = true {
		now := time.Now()
		delay := b.pacer.delay(now, b.foregroundReads > 0 || b.foregroundActive > 0)
		if delay == 0 {
			break
		}
		if !waited {
			b.scanPauses++
		}
		b.waitChange(ctx, delay)
		b.scanWait += time.Since(now)
	}
	if err := b.backgroundReads.acquire(ctx, &b.mu, backfill, 1); err != nil {
		return nil, err
	}
	b.pacer.rest = 0
	return b.releaseRead, nil
}

// BeginForegroundRead marks an interactive archive read outside the renderer.
// Readers never wait for the background queue. Call the result on completion.
func (c *Covers) BeginForegroundRead() func() {
	b := c.budget
	b.foregroundRead(1)
	return func() { b.foregroundRead(-1) }
}

// BeginForeground tracks interactive browse, search, detail, cover and page
// requests so background scans and cover warmup immediately yield, and slow
// foreground responses trigger adaptive concurrency backoff.
func (c *Covers) BeginForeground(slowThreshold time.Duration) func() {
	if c == nil || c.budget == nil {
		return func() {}
	}
	b := c.budget
	started := time.Now()
	b.mu.Lock()
	b.foregroundActive++
	b.updateReadLimit()
	b.mu.Unlock()
	return func() {
		now := time.Now()
		elapsed := now.Sub(started)
		b.mu.Lock()
		b.foregroundActive--
		if b.warmCooldown > 0 {
			if until := now.Add(b.warmCooldown); until.After(b.warmIdleUntil) {
				b.warmIdleUntil = until
			}
		}
		b.updateReadLimit()
		b.notify()
		bgBusy := b.activeScans > 0 || b.background > 0 || b.backgroundReads.used > 0
		b.mu.Unlock()
		if slowThreshold > 0 && elapsed >= slowThreshold && bgBusy {
			b.recordForegroundSlow(now, elapsed, slowThreshold)
		}
	}
}

// BeginScan marks an active catalog scan so bulk cover warmup defers until
// the scan finishes instead of competing for storage I/O. End returns
// the number and total duration of pauses for the scan summary.
func (c *Covers) BeginScan() func() (int, time.Duration) {
	if c == nil || c.budget == nil {
		return func() (int, time.Duration) { return 0, 0 }
	}
	b := c.budget
	b.mu.Lock()
	if b.activeScans == 0 {
		b.scanWarmRemaining = 16
	}
	b.activeScans++
	b.mu.Unlock()
	return func() (pauses int, wait time.Duration) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.activeScans--
		if b.activeScans == 0 {
			pauses, wait = b.scanPauses, b.scanWait
			b.scanPauses, b.scanWait = 0, 0
			b.pacer = scanPacer{}
		}
		b.notify()
		return pauses, wait
	}
}

func (b *renderBudget) foregroundRead(delta int) {
	b.mu.Lock()
	b.foregroundReads += delta
	if delta < 0 && b.warmCooldown > 0 {
		if until := time.Now().Add(b.warmCooldown); until.After(b.warmIdleUntil) {
			b.warmIdleUntil = until
		}
	}
	b.updateReadLimit()
	if delta < 0 {
		b.notify()
	}
	b.mu.Unlock()
}

// Keep one lane moving under sustained reader traffic. In-flight decoders
// also need their next stream fill to finish and return CPU and memory.
func (b *renderBudget) updateReadLimit() {
	limit := int64(max(1, b.limits.Background))
	if b.foregroundReads > 0 || b.foregroundActive > 0 {
		limit = 1
	}
	b.backgroundReads.limit = limit
	b.backgroundReads.dispatch()
}

// Reserve one dispatch across all batches in this scan. If blocked while
// workers are active, collect a result before waiting on the next budget change.
func (b *renderBudget) admitWarm(ctx context.Context, active int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return false
		}
		limit := max(1, b.limits.Background)
		if b.activeScans > 0 {
			limit = min(1, b.scanWarmRemaining)
		}
		blocked := b.foregroundReads > 0 || b.foregroundActive > 0 || active >= limit
		var delay time.Duration
		if !blocked && !b.warmIdleUntil.IsZero() {
			delay = time.Until(b.warmIdleUntil)
			if delay <= 0 {
				b.warmIdleUntil = time.Time{}
				delay = 0
			}
		}
		if !blocked && delay == 0 {
			if b.activeScans > 0 {
				b.scanWarmRemaining--
			}
			return true
		}
		if active > 0 {
			return false
		}
		b.waitChange(ctx, delay)
	}
}

// Called with mu held. Drop it while waiting for cancellation, a budget
// change or an optional deadline, then recheck eligibility under the lock.
func (b *renderBudget) waitChange(ctx context.Context, delay time.Duration) {
	if b.changed == nil {
		b.changed = make(chan struct{})
	}
	changed := b.changed
	b.mu.Unlock()
	var timeout <-chan time.Time
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		timeout = timer.C
	}
	select {
	case <-ctx.Done():
	case <-changed:
	case <-timeout:
	}
	b.mu.Lock()
}

func (b *renderBudget) acquireRead(ctx context.Context, priority renderPriority) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if priority == speculative && b.backgroundReads.used >= b.backgroundReads.limit {
		return errBusy
	}
	return b.backgroundReads.acquire(ctx, &b.mu, priority, 1)
}

func (b *renderBudget) releaseRead() {
	b.mu.Lock()
	b.backgroundReads.release(1)
	b.mu.Unlock()
}

// Yield before claiming the shared image key or a decoder if all readers
// are busy (e.g. a long digest on a single-core server). Never carry the
// grant into CPU or cache waits. Actual stream fills acquire independently.
func (b *renderBudget) waitForRead(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	q := &b.backgroundReads
	if q.used < q.limit {
		return ctx.Err()
	}
	if err := q.acquire(ctx, &b.mu, backfill, 1); err != nil {
		return err
	}
	q.release(1)
	return nil
}

func (b *renderBudget) openVolume(ctx context.Context, path string, priority renderPriority) (*archive.Volume, error) {
	if priority != backfill && priority != speculative {
		return archive.OpenForReading(ctx, path)
	}
	if err := b.acquireRead(ctx, priority); err != nil {
		return nil, err
	}
	defer b.releaseRead()
	if priority == speculative {
		return archive.OpenForReading(ctx, path)
	}
	// One-off scans should not evict the reader's active books.
	return archive.IOObserver(b.observeIO).OpenVolume(path)
}

func (b *renderBudget) renderPDF(ctx context.Context, path string, page, size int, priority renderPriority) ([]byte, error) {
	if priority == backfill || priority == speculative {
		if err := b.acquireRead(ctx, priority); err != nil {
			return nil, err
		}
		defer b.releaseRead()
	}
	return archive.RenderPDF(ctx, path, page, size)
}

// Opening a member can seek or replay a solid archive. Subsequent fills
// release their slot before the codec can wait for memory or resize pixels.
func (b *renderBudget) openPageStream(ctx context.Context, open func() (io.ReadCloser, error), priority renderPriority) (io.ReadCloser, error) {
	if priority != backfill && priority != speculative {
		return open()
	}
	if err := b.acquireRead(ctx, priority); err != nil {
		return nil, err
	}
	defer b.releaseRead()
	src, err := open()
	if err != nil {
		return nil, err
	}
	return &backgroundStream{src, b, ctx, priority}, nil
}

type backgroundStream struct {
	io.ReadCloser
	budget   *renderBudget
	ctx      context.Context
	priority renderPriority
}

func (s *backgroundStream) Read(p []byte) (int, error) {
	if err := s.budget.acquireRead(s.ctx, s.priority); err != nil {
		return 0, err
	}
	defer s.budget.releaseRead()
	return s.ReadCloser.Read(p)
}
