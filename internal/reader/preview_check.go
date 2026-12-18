package reader

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

type previewKey struct {
	version string
	epoch   uint64
}

type previewChecks struct {
	mu      sync.Mutex
	wg      sync.WaitGroup
	closed  bool
	slots   chan struct{}
	bytes   int64
	pending map[previewKey][]byte
	failed  map[previewKey]struct{}
}

func (q *previewChecks) lookup(version string, epoch uint64) ([]byte, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	key := previewKey{version, epoch}
	if _, bad := q.failed[key]; bad {
		return nil, archive.ErrJPEGBand
	}
	return q.pending[key], nil
}

func (q *previewChecks) stop() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.wg.Wait()
}

// JPEG uses one of the two CPU slots charged to large-machine previews.
// Bound both active checks and retained native inputs. When saturated the
// foreground decoder completes the same check before releasing its result.
func (c *Covers) verifyLater(ctx context.Context, key previewKey, page int, data []byte, check *archive.JPEGCheck) bool {
	q, b := &c.checks, c.budget
	cost := check.Bytes + int64(cap(data))
	q.mu.Lock()
	defer q.mu.Unlock()
	limit := int64(32 << 20)
	if b.memory.limit > 0 {
		limit = min(limit, b.memory.limit/8)
	}
	if q.closed || q.bytes+cost > limit || len(q.pending) >= 32 {
		return false
	}
	// On small machines previews only hold one CPU slot. Don't add a
	// competing worker while a page is being read or more renders wait.
	b.mu.Lock()
	busy := b.slots(foreground) == 1 && (b.pending > 1 || len(q.pending) > 0)
	ok := !busy && (b.memory.limit == 0 || (b.memory.readers.Len() == 0 && b.memory.grant(cost, false)))
	b.mu.Unlock()
	if !ok {
		return false
	}
	if q.slots == nil {
		q.slots = make(chan struct{}, max(1, b.cpu.limit/2))
		q.pending = make(map[previewKey][]byte)
	}
	q.pending[key] = data
	q.bytes += cost
	q.wg.Add(1)
	ctx = context.WithoutCancel(ctx)
	go func() {
		defer q.wg.Done()
		err := q.verify(ctx, key, page, check, true)
		b.releaseDecode(cost)
		if err == nil {
			c.storePreview(ctx, key.version, key.epoch, data, true)
		}
		q.mu.Lock()
		defer q.mu.Unlock()
		q.bytes -= cost
		delete(q.pending, key)
	}()
	return true
}

func (q *previewChecks) verify(ctx context.Context, key previewKey, page int, check *archive.JPEGCheck, background bool) error {
	queued := time.Now()
	if background {
		q.slots <- struct{}{}
	}
	start := time.Now()
	err := check.Verify(ctx)
	check.Close()
	if background {
		<-q.slots
	}
	if errors.Is(err, archive.ErrJPEGBand) {
		q.mu.Lock()
		if q.failed == nil || len(q.failed) >= 1024 {
			q.failed = make(map[previewKey]struct{})
		}
		q.failed[key] = struct{}{}
		q.mu.Unlock()
	}
	obs.Measure(ctx, "image.verify", start, err, slog.String("format", "jpeg"), slog.String("book_id", cacheBook(ctx)),
		slog.Int("page", page), slog.Bool("background", background), slog.Int64("queue_us", start.Sub(queued).Microseconds()))
	return err
}
