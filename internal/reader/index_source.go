package reader

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

// A tall working JPEG cannot be served as a normal 320x480 thumbnail.
// Use a distinct key only when there are extra pixels to keep.
const longSource = "long:"

func (w *IndexWindow) Page(ctx context.Context, page int) ([]byte, error) {
	var data []byte
	err := w.DecodePage(ctx, page, func(b []byte) error {
		data = b
		return nil
	})
	return data, err
}

// DecodePage lets a consumer's existing JPEG decode check the full payload
// before promotion. A corrupt scan can have a valid header and end marker.
func (w *IndexWindow) DecodePage(ctx context.Context, page int, decode func([]byte) error) error {
	key := PageValidator(w.id, w.path, page, w.stamp, ThumbnailVariant)
	c := w.c
	if key == "" {
		data, err := w.renderIndexPage(ctx, page, "")
		if err != nil {
			return err
		}
		return decode(data)
	}
	start := time.Now()
	var data []byte
	var stored bool
	err := c.reads.QueryRowContext(ctx, `SELECT thumbnail,1 FROM index_previews WHERE version=?2
 UNION ALL SELECT thumbnail,1 FROM index_previews WHERE version=?1
 UNION ALL SELECT thumbnail,0 FROM page_previews WHERE version=?1 LIMIT 1`, key, longSource+key).Scan(&data, &stored)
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
		if err == nil && cfg.Height <= 480 && cfg.Height+2 >= 3*cfg.Width && (cfg.Height >= 479 || archive.IsPDF(w.path)) {
			data = nil
		} else if err == nil {
			err = decode(data)
			if err != nil {
				obs.Event(ctx, "cache.preview_read", start, err)
			}
		}
		if err != nil {
			c.discardPreview(ctx, key, data)
			data = nil
		} else if stored && data != nil {
			return nil
		}
	}
	if len(data) == 0 {
		data, err = w.renderIndexPage(ctx, page, longSource+key)
		if err != nil {
			return err
		}
		cfg, err := indexPreviewConfig(ctx, data)
		if err != nil {
			return err
		}
		if err := decode(data); err != nil {
			return err
		}
		if cfg.Height > 480 {
			key = longSource + key
		}
	}
	w.batch.add(key, data)
	if w.batch.ready() {
		w.FlushPreviews(ctx)
	}
	return ctx.Err()
}

func (w *IndexWindow) renderIndexPage(ctx context.Context, page int, key string) ([]byte, error) {
	data, _, err := w.c.budget.runImage(ctx, key, backfill, func(hooks previewHooks) ([]byte, bool, error) {
		data, err := w.c.budget.thumbnail(ctx, w.path, page, backfill, thumbnailOptions{index: true}, w, hooks)
		return data, false, err
	})
	return data, err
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
	if w.batch.stopped || w.batch.epoch != w.c.epoch.Load() {
		return context.Canceled
	}
	key := PageValidator(w.id, w.path, page, w.stamp, ThumbnailVariant)
	var hit bool
	err := w.c.reads.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM index_previews WHERE version IN (?,?))`, key, longSource+key).Scan(&hit)
	if hit || err != nil {
		return err
	}
	if _, err = w.Page(ctx, page); err != nil {
		return err
	}
	return w.batch.err
}

// The normal preview key also identifies short pages in strip mode.
// Prefer a taller, uncropped source if present; neither query reads
// an arbitrary cropped preview from the foreground pool.
func (c *Covers) previewSource(ctx context.Context, version string, strip bool) ([]byte, string) {
	if version == "" {
		return nil, ""
	}
	query := `SELECT thumbnail FROM index_previews WHERE version=?1`
	args := []any{longSource + version}
	if strip {
		base, ok := strings.CutSuffix(version, StripVariant+`"`)
		if !ok {
			return nil, ""
		}
		version = base + ThumbnailVariant + `"`
		query += ` UNION ALL SELECT thumbnail FROM index_previews WHERE version=?2 LIMIT 1`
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
