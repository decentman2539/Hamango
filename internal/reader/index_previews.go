package reader

import (
	"context"
	"fmt"
	"os"
	"syscall"

	"hamango/internal/archive"
)

// ErrIndexPreviewLowSpace protects space for reading, SQLite and other writers.
var ErrIndexPreviewLowSpace = fmt.Errorf("index preview disk reserve: %w", syscall.ENOSPC)

type indexPreview struct {
	version string
	data    []byte
}

// Retention is opt-in for the shared body pass and explicit preview warming.
// Foreground page comparison reads the same cache without filling it.
type indexPreviewBatch struct {
	epoch     uint64
	freeBytes func(string) (uint64, error)
	pending   []indexPreview
	bytes     int
	saved     int
	stored    int64
	stopped   bool
	err       error
}

// RetainPreviews keeps every verified body page produced by the search pass.
func (w *IndexWindow) RetainPreviews() {
	if w.stamp == "" || w.id == "" {
		return
	}
	w.batch = &indexPreviewBatch{epoch: w.c.epoch.Load(), freeBytes: indexPreviewFreeBytes}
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
	if c.cachePath != "" {
		free, err := b.freeBytes(c.cachePath)
		if err != nil {
			return err
		}
		if free < 1<<30+uint64(b.bytes) {
			return ErrIndexPreviewLowSpace
		}
	}
	tx, err := c.cache.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if b.saved == 0 {
		if _, err := tx.ExecContext(ctx, "DELETE FROM index_previews WHERE book_id=? AND source<>?", w.id, w.stamp); err != nil {
			return err
		}
	}
	// The insert trigger releases any foreground copy in this same transaction.
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO index_previews(version,book_id,thumbnail,source)
 VALUES(?,?,?,?) ON CONFLICT(version) DO NOTHING`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	var count int
	var size int64
	for _, p := range b.pending {
		result, err := stmt.ExecContext(ctx, p.version, w.id, p.data, w.stamp)
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n > 0 {
			count++
			size += int64(len(p.data))
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	b.saved += count
	b.stored += size
	return nil
}
