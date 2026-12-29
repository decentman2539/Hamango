package reader

import (
	"context"
	"database/sql"
	"errors"
	"image"
	"strings"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

// A tall working JPEG cannot be served as a normal 320x480 thumbnail.
// Use a distinct key only when there are extra pixels to keep.
const longSource = "long:"

// An ordinary whole-page image can be too small to crop into strip
// segments. Keep it available for display but not as an indexing source.
const reducedSource = "small:"

func reducedStrip(cfg image.Config, pdf bool) bool {
	return cfg.Height <= 480 && cfg.Height+2 >= 3*cfg.Width && (cfg.Height >= 479 || pdf)
}

type previewFrame struct {
	data   []byte
	pixels image.Image // nil for cached or shared JPEGs
}

// Keep only the selected opening and, for strips, its replacement. A
// jacket's cover is cropped, but the search input must be the whole spread.
func (b *renderBudget) coverThumbnail(ctx context.Context, path string, page int, priority renderPriority, first *[]byte, w *IndexWindow, hooks previewHooks) ([]byte, error) {
	shared := w != nil && !archive.IsPDF(path)
	var frame previewFrame
	opts := thumbnailOptions{firstPreview: first, index: shared}
	if shared {
		opts.pixels = &frame.pixels
	}
	cover, err := b.thumbnail(ctx, path, page, priority, opts, w, hooks)
	if !shared || err != nil {
		return cover, err
	}
	full := cover
	if first != nil && len(*first) > 0 {
		full = *first
	}
	if w.opening == nil {
		w.opening = make(map[int]previewFrame, 2)
	}
	frame.data = full
	w.opening[page] = frame
	// Reduce the retained tall working image for the regular cover cache.
	// An ordinary page or already cropped cover passes through unchanged.
	return b.fromIndexPreview(ctx, cover, false, priority)
}

func (w *IndexWindow) Page(ctx context.Context, page int) ([]byte, error) {
	var data []byte
	err := w.DecodePage(ctx, page, func(b []byte, _ image.Image) error {
		data = b
		return nil
	})
	return data, err
}

// DecodePage supplies fresh pixels when available. For cached pages, the
// consumer's JPEG decoder checks the whole payload before reuse.
func (w *IndexWindow) DecodePage(ctx context.Context, page int, decode func([]byte, image.Image) error) error {
	key := PageValidator(w.id, w.path, page, w.stamp, ThumbnailVariant)
	if frame, ok := w.opening[page]; ok {
		delete(w.opening, page)
		return w.acceptPage(ctx, key, frame, decode)
	}
	c := w.c
	if key == "" {
		frame, err := w.renderIndexPage(ctx, page, "")
		if err != nil {
			return err
		}
		return decode(frame.data, frame.pixels)
	}
	start := time.Now()
	var data []byte
	err := c.reads.QueryRowContext(ctx, `SELECT thumbnail FROM page_previews WHERE version=?2
 UNION ALL SELECT thumbnail FROM page_previews WHERE version=?1 LIMIT 1`, key, longSource+key).Scan(&data)
	obs.AddElapsed(ctx, "preview_read_ms", start)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		obs.Event(ctx, "cache.preview_read", start, err)
	}
	if len(data) == 0 && page == 1 {
		data, err = c.FirstPreview(ctx, w.id, w.path, w.version)
		if err != nil {
			return err
		}
	}
	// Older ordinary previews of long pages were reduced to 480 pixels
	// (320 for PDFs). They cannot supply a legible crop.
	if len(data) != 0 {
		cfg, err := indexPreviewConfig(ctx, data)
		if err == nil && reducedStrip(cfg, archive.IsPDF(w.path)) {
			data = nil
		} else if err == nil {
			err = decode(data, nil)
			if err != nil {
				obs.Event(ctx, "cache.preview_read", start, err)
			}
		}
		if err != nil {
			c.discardPreview(ctx, key, data)
			data = nil
		} else if data != nil {
			return nil
		}
	}
	frame, err := w.renderIndexPage(ctx, page, longSource+key)
	if err != nil {
		return err
	}
	return w.acceptPage(ctx, key, frame, decode)
}

func (w *IndexWindow) acceptPage(ctx context.Context, key string, frame previewFrame, decode func([]byte, image.Image) error) error {
	data := frame.data
	cfg, err := indexPreviewConfig(ctx, data)
	if err != nil {
		return err
	}
	if err := decode(data, frame.pixels); err != nil {
		return err
	}
	if cfg.Height > 480 && key != "" {
		key = longSource + key
	}
	return w.retainPage(ctx, key, data)
}

func (w *IndexWindow) retainPage(ctx context.Context, key string, data []byte) error {
	w.batch.add(key, data)
	if w.batch.ready() {
		w.FlushPreviews(ctx)
	}
	return ctx.Err()
}

func (w *IndexWindow) renderIndexPage(ctx context.Context, page int, key string) (previewFrame, error) {
	if err := w.c.budget.waitForRead(ctx); err != nil {
		return previewFrame{}, err
	}
	var pixels image.Image
	data, _, err := w.c.budget.runImage(ctx, key, backfill, func(hooks previewHooks) ([]byte, bool, error) {
		data, err := w.c.budget.thumbnail(ctx, w.path, page, backfill, thumbnailOptions{index: true, pixels: &pixels}, w, hooks)
		return data, false, err
	})
	return previewFrame{data, pixels}, err
}

// WarmPage checks the unique key only: a repeated pass must not pull
// the entire collection of JPEGs through SQLite just to count hits.
func (w *IndexWindow) WarmPage(ctx context.Context, page int) error {
	if w.batch == nil {
		return archive.ErrIncompleteImage
	}
	if w.batch.err != nil {
		return w.batch.err
	}
	if w.c.storage.paused() {
		return ErrIndexPreviewLowSpace
	}
	if w.batch.stopped || w.batch.epoch != w.c.epoch.Load() {
		return context.Canceled
	}
	key := PageValidator(w.id, w.path, page, w.stamp, ThumbnailVariant)
	var hit bool
	err := w.c.reads.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM page_previews WHERE version IN (?,?))`, key, longSource+key).Scan(&hit)
	if hit || err != nil {
		return err
	}
	if _, err = w.Page(ctx, page); err != nil {
		return err
	}
	return w.batch.err
}

// The normal preview key also identifies short pages in strip mode.
// Prefer a taller, uncropped source if present. A cropped strip
// or reduced display thumbnail cannot serve as a source.
func (c *Covers) previewSource(ctx context.Context, version string, strip bool) ([]byte, string) {
	if version == "" {
		return nil, ""
	}
	query := `SELECT thumbnail FROM page_previews WHERE version=?1`
	args := []any{longSource + version}
	if strip {
		base, ok := strings.CutSuffix(version, StripVariant+`"`)
		if !ok {
			return nil, ""
		}
		version = base + ThumbnailVariant + `"`
		query += ` UNION ALL SELECT thumbnail FROM page_previews WHERE version=?2 LIMIT 1`
		args = []any{longSource + version, version}
	}
	start := time.Now()
	var data []byte
	err := c.reads.QueryRowContext(ctx, query, args...).Scan(&data)
	obs.AddElapsed(ctx, "preview_read_ms", start)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		obs.Event(ctx, "cache.preview_read", start, err)
	}
	return data, version
}
