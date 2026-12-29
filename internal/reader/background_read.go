package reader

import (
	"context"
	"io"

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

func (b *renderBudget) foregroundRead(delta int) {
	b.mu.Lock()
	b.foregroundReads += delta
	b.updateReadLimit()
	b.mu.Unlock()
}

// Keep one lane moving under sustained reader traffic. In-flight decoders
// also need their next stream fill to finish and return CPU and memory.
func (b *renderBudget) updateReadLimit() {
	limit := int64(max(1, b.limits.Background))
	if b.foregroundReads > 0 {
		limit = 1
	}
	b.backgroundReads.limit = limit
	b.backgroundReads.dispatch()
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
