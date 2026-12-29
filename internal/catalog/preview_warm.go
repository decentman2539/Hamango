package catalog

import (
	"context"
	"errors"
	"log/slog"
	"syscall"
	"time"

	obs "hamango/internal/observability"
)

var ErrPreviewWarmUnavailable = errors.New("preview warm unavailable")

type PreviewWarmStatus struct {
	Enabled  bool `json:"enabled"`
	Running  bool `json:"running"`
	Total    int  `json:"total"`
	Checked  int  `json:"checked"`
	Failed   int  `json:"failed"`
	LowSpace bool `json:"lowSpace"`
}

func (lib *Library) PreviewWarmStatus() PreviewWarmStatus {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	s := lib.imageSearch.warming
	s.Enabled = len(lib.imageSearch.libraries) > 0
	return s
}

// Backfilling an existing library can require substantial disk space.
// Only an explicit request enqueues a pass, never a restart or cache clear.
func (lib *Library) QueuePreviewWarm(library string) error {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	if err := lib.checkWarmScope(library); err != nil {
		return err
	}
	lib.mu.Lock()
	defer lib.mu.Unlock()
	idx := &lib.imageSearch
	if len(idx.libraries) == 0 || library != "" && idx.libraries[library] == nil || idx.warm == nil || idx.warming.Running {
		return ErrPreviewWarmUnavailable
	}
	var ids []string
	for i := range lib.books {
		b := &lib.books[i]
		if (library == "" || b.LibraryID == library) && idx.libraries[b.LibraryID] != nil && searchableImageBook(b) {
			ids = append(ids, b.ID)
		}
	}
	idx.warming = PreviewWarmStatus{Running: true, Total: len(ids)}
	idx.warm <- ids
	return nil
}

func (lib *Library) warmPreviews(ctx context.Context, ids []string, preview workPreview) {
	start := time.Now()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	next := 0
	var firstErr error
	var saved, bytes int64
	var firstID string
	idx := &lib.imageSearch
	for ctx.Err() == nil && next < len(ids) {
		// New search entries take priority. Drain in-flight books before
		// handing the single writer back to the normal indexer.
		select {
		case <-idx.wake:
			lib.buildImageIndex(ctx, preview)
			continue
		default:
		}
		stop := func() bool { return ctx.Err() != nil || len(idx.wake) != 0 }
		offset := next
		next += imageWorkers(len(ids)-offset, lib.BackgroundLimit, stop, func(i int) {
			i += offset
			b, bookCtx, release := lib.beginImageBook(ctx, ids[i])
			var n int
			var size int64
			var err error
			if bookCtx != nil {
				defer release()
				if bookCtx.Err() == nil {
					n, size, err = warmPreviewBook(bookCtx, b, preview)
				}
			}
			lib.mu.Lock()
			saved += int64(n)
			bytes += size
			if bookCtx == nil || bookCtx.Err() != nil && ctx.Err() == nil {
				idx.warming.Total--
			} else if ctx.Err() == nil {
				idx.warming.Checked++
				if err != nil {
					idx.warming.Failed++
					if firstErr == nil {
						firstErr, firstID = err, ids[i]
					}
					if errors.Is(err, syscall.ENOSPC) {
						idx.warming.LowSpace = true
						cancel(err)
					}
				}
			}
			lib.mu.Unlock()
		})
	}
	lib.mu.Lock()
	idx.warming.Running = false
	status := idx.warming
	lib.mu.Unlock()
	obs.Event(ctx, "cache.preview_warm", start, errors.Join(firstErr, context.Cause(ctx)),
		slog.Int("total", status.Total), slog.Int("checked", status.Checked), slog.Int("failed", status.Failed),
		slog.Bool("low_space", status.LowSpace),
		slog.String("first_failed_book", firstID), slog.Int64("previews_saved", saved), slog.Int64("preview_bytes", bytes))
}

func warmPreviewBook(ctx context.Context, b Book, preview workPreview) (int, int64, error) {
	stamp, err := b.CheckedStamp()
	if err != nil {
		return 0, 0, err
	}
	window := preview(b, stamp)
	defer window.Close()
	cache, ok := window.(interface {
		indexPreviewWriter
		PreviewPaused() bool
		WarmPage(context.Context, int) error
	})
	if !ok {
		return 0, 0, ErrPreviewWarmUnavailable
	}
	cache.RetainPreviews()
	// A solid RAR needs an open archive to establish its source order.
	if cache.PreviewPaused() {
		return 0, 0, syscall.ENOSPC
	}
	pages, _ := b.BodyPages(0, b.Pages)
	order := sourceOrder(ctx, window, pages)
	var firstErr error
	for i, n := range pages {
		if order != nil {
			n = pages[order[i]]
		}
		if ctx.Err() != nil {
			break
		}
		err := cache.WarmPage(ctx, n)
		if errors.Is(err, syscall.ENOSPC) {
			firstErr = err
			break
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	n, size, err := cache.FlushPreviews(ctx)
	return n, size, errors.Join(firstErr, err, ctx.Err())
}
