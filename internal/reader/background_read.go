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
	if err := b.acquireRead(ctx, backfill); err != nil {
		return nil, err
	}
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
// the scan finishes instead of competing for storage I/O.
func (c *Covers) BeginScan() func() {
	if c == nil || c.budget == nil {
		return func() {}
	}
	b := c.budget
	b.mu.Lock()
	if b.activeScans == 0 {
		b.scanWarmRemaining = 16
	}
	b.activeScans++
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		b.activeScans--
		b.notify()
		b.mu.Unlock()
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
	for {
		if err := ctx.Err(); err != nil {
			return false
		}
		b.mu.Lock()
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
			b.mu.Unlock()
			return true
		}
		if active > 0 {
			b.mu.Unlock()
			return false
		}
		if b.changed == nil {
			b.changed = make(chan struct{})
		}
		changed := b.changed
		b.mu.Unlock()
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return false
			case <-timer.C:
			case <-changed:
				timer.Stop()
			}
		} else {
			select {
			case <-ctx.Done():
				return false
			case <-changed:
			}
		}
	}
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
