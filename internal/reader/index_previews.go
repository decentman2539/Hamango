package reader

import (
	"context"
	"os"

	"hamango/internal/archive"
)

type indexPreview struct {
	version string
	data    []byte
}

// Retention is opt-in for the shared body pass and explicit preview warming.
// Foreground page comparison reads the same cache without filling it.
type indexPreviewBatch struct {
	epoch   uint64
	pending []indexPreview
	bytes   int
	saved   int
	stored  int64
	stopped bool
	err     error
}

// RetainPreviews batches new images from sampling, indexing and explicit backfill.
func (w *IndexWindow) RetainPreviews() {
	if w.stamp == "" || w.id == "" {
		return
	}
	w.batch = &indexPreviewBatch{epoch: w.c.epoch.Load()}
}

func (b *indexPreviewBatch) add(version string, data []byte) {
	if b == nil || b.stopped || version == "" || len(data) == 0 {
		return
	}
	b.bytes += len(data)
	b.pending = append(b.pending, indexPreview{version, data})
}

func (b *indexPreviewBatch) ready() bool {
	return b != nil && (len(b.pending) >= 16 || b.bytes >= 512<<10)
}

// FlushPreviews reports committed images across all batches. A cache error
// stops retention for this window, never extraction of search features.
func (w *IndexWindow) FlushPreviews(ctx context.Context) (int, int64, error) {
	b := w.batch
	if b == nil {
		return 0, 0, nil
	}
	if len(b.pending) > 0 {
		b.err = w.writePreviews(ctx, b)
		if b.err != nil {
			b.stopped = true
		}
		clear(b.pending)
		b.pending = b.pending[:0]
		b.bytes = 0
	}
	return b.saved, b.stored, b.err
}

func (w *IndexWindow) writePreviews(ctx context.Context, b *indexPreviewBatch) error {
	c := w.c
	if ctx.Err() != nil || c.epoch.Load() != b.epoch {
		b.stopped = true
		return nil
	}
	if c.current != nil {
		path, version, _, _, _, stamp := c.current(w.id, 1, 0)
		if path != w.path || version != w.version || stamp != w.stamp {
			b.stopped = true
			return nil
		}
	}
	info, err := os.Stat(w.path)
	if err != nil || archive.FileVersion(info) != w.stamp || !c.cacheMu.TryRLock() {
		b.stopped = true
		return err
	}
	defer c.cacheMu.RUnlock()
	if c.epoch.Load() != b.epoch {
		b.stopped = true
		return nil
	}
	n, size, err := c.savePreviews(ctx, w.id, w.stamp, b.pending, b.bytes, b.saved == 0)
	b.saved += n
	b.stored += size
	return err
}
