package reader

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image/jpeg"
	"log/slog"
	"strings"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

func (c *Covers) pageStats(ctx context.Context, table string) (count, bytes int64, err error) {
	err = c.reads.QueryRowContext(ctx, "SELECT entries,bytes FROM page_cache_stats WHERE name=?", table).Scan(&count, &bytes)
	return
}

type cacheBookKey struct{}
type previewStampKey struct{}

// WithPreviewBook carries the same file stamp as the HTTP validator
// through delayed JPEG verification.
func WithPreviewBook(ctx context.Context, id, stamp string) context.Context {
	return context.WithValue(WithCacheBook(ctx, id), previewStampKey{}, stamp)
}

// WithCacheBook associates generated pages with their catalog owner for
// scoped cleanup. The version is still the key for reads and deduplication.
func WithCacheBook(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, cacheBookKey{}, id)
}

func cacheBook(ctx context.Context) string {
	id, _ := ctx.Value(cacheBookKey{}).(string)
	return id
}

const ThumbnailVariant = "-thumbnail-v3"
const StripVariant = "-strip-v3"

// PageValidator is both the HTTP ETag and the cache key for a page variant.
func PageValidator(id, path string, n int, stamp, suffix string) string {
	if stamp == "" {
		return ""
	}
	return fmt.Sprintf(`W/"%s-%d-%d-%s%s"`, id, archive.AnalysisVersion(path), n, stamp, suffix)
}

// IndexWindow borrows one archive for a sequential run of page samples.
// Open lazily on a cache miss, and release the render budget after every page.
type IndexWindow struct {
	c                        *Covers
	id, path, version, stamp string
	volume                   *archive.Volume
	solid                    *archive.SolidReader
	batch                    *indexPreviewBatch
	opening                  map[int]previewFrame // Full pages produced while warming the cover.
}

func (c *Covers) IndexPreviews(id, path, version, stamp string) *IndexWindow {
	return &IndexWindow{c: c, id: id, path: path, version: version, stamp: stamp}
}

func (w *IndexWindow) Close() {
	w.opening = nil
	if w.solid != nil {
		if w.c.budget.takeRAR(w.solid) {
			w.solid.Close()
			w.c.budget.releaseDecode(archive.RARDictionary)
		}
		w.solid = nil
	}
	if w.volume != nil {
		w.volume.Close()
		w.volume = nil
	}
}

// Preview returns a provisional flag for images that must not be cached by clients.
func (c *Covers) Preview(ctx context.Context, path string, page int, version string) ([]byte, bool, error) {
	return c.preview(ctx, path, page, version, foreground, false)
}

func (c *Covers) StripPreview(ctx context.Context, path string, page int, version string, warm bool) ([]byte, bool, error) {
	priority := foreground
	if warm {
		priority = speculative
	}
	return c.preview(ctx, path, page, version, priority, true)
}

// WarmPreview never waits behind a foreground render or transfers the JPEG.
func (c *Covers) WarmPreview(ctx context.Context, path string, page int, version string) error {
	if version == "" {
		return nil
	}
	_, _, err := c.preview(ctx, path, page, version, speculative, false)
	return err
}

func (c *Covers) cachedPreview(ctx context.Context, version string) ([]byte, error) {
	if version == "" {
		return nil, ctx.Err()
	}
	start := time.Now()
	var data []byte
	err := c.reads.QueryRowContext(ctx, `SELECT thumbnail FROM page_previews WHERE version=?1
 UNION ALL SELECT thumbnail FROM page_previews WHERE version=?2 LIMIT 1`, version, reducedSource+version).Scan(&data)
	obs.AddElapsed(ctx, "preview_read_ms", start)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		obs.Event(ctx, "cache.preview_read", start, err)
	} else if _, invalid := indexPreviewConfig(ctx, data); invalid != nil {
		c.discardPreview(ctx, version, data)
		return nil, ctx.Err()
	}
	return data, err
}

// A bad row would win every subsequent INSERT OR IGNORE. Match its
// payload too: another reader might already have replaced it. Deleting
// through the normal triggers keeps the counters accurate.
func (c *Covers) discardPreview(ctx context.Context, key string, data []byte) {
	if ctx.Err() != nil || !c.cacheMu.TryRLock() {
		return
	}
	defer c.cacheMu.RUnlock()
	start := time.Now()
	_, err := c.cache.ExecContext(ctx, `DELETE FROM page_previews WHERE version IN (?,?,?) AND thumbnail=?`, key, longSource+key, reducedSource+key, data)
	if err == nil {
		err = c.refreshPreviewUsage(context.WithoutCancel(ctx))
	}
	if err != nil {
		obs.Event(ctx, "cache.preview_write", start, err)
	}
}

func (c *Covers) preview(ctx context.Context, path string, page int, version string, priority renderPriority, strip bool) ([]byte, bool, error) {
	epoch := c.epoch.Load()
	var readErr error
	if priority == speculative {
		if c.storage.paused() {
			return nil, false, ctx.Err()
		}
		// Adjacent windows overlap. An index lookup avoids loading cached JPEGs.
		var ready bool
		start := time.Now()
		err := c.reads.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM page_previews WHERE version IN (?,?))`, version, reducedSource+version).Scan(&ready)
		obs.AddElapsed(ctx, "preview_read_ms", start)
		if err != nil {
			obs.Event(ctx, "cache.preview_read", start, err)
		}
		if ready || err != nil {
			return nil, false, err
		}
	} else {
		var hit []byte
		hit, readErr = c.cachedPreview(ctx, version)
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		if version != "" {
			c.previewCounts.record(hit != nil)
		}
		noteCache(ctx, hit != nil)
		if hit != nil {
			return hit, false, nil
		}
	}
	return c.budget.runImage(ctx, version, priority, func(hooks previewHooks) ([]byte, bool, error) {
		if readErr == nil {
			// Another request may have finished while we waited for a CPU slot.
			hit, err := c.cachedPreview(ctx, version)
			if hit != nil || (err != nil && (priority == speculative || ctx.Err() != nil)) {
				return hit, false, err
			}
		}
		if src, key := c.previewSource(ctx, version, strip); len(src) != 0 {
			if hooks.rowThreads != nil {
				hooks.rowThreads(false)
			}
			data, err := c.budget.fromIndexPreview(ctx, src, strip, priority)
			if err == nil {
				obs.Note(ctx, slog.String("preview_source", "index"))
				if len(data) > 0 && &data[0] != &src[0] {
					c.storePreview(ctx, version, epoch, data, false)
				}
				return data, false, ctx.Err()
			}
			if ctx.Err() != nil || errors.Is(err, errBusy) {
				return nil, false, err
			}
			c.discardPreview(ctx, key, src)
		}
		var provisional bool
		if priority == foreground && version != "" {
			if data, err := c.checks.lookup(version, epoch); data != nil || err != nil {
				return data, data != nil, err
			}
			key := previewKey{version, epoch}
			hooks.verify = func(data []byte, check *archive.JPEGCheck) error {
				provisional = c.verifyLater(ctx, key, page, data, check)
				if provisional {
					return nil
				}
				return c.checks.verify(ctx, key, page, check, false)
			}
		}
		data, err := c.budget.thumbnail(ctx, path, page, priority, thumbnailOptions{strip: strip}, nil, hooks)
		if !provisional && err == nil && version != "" {
			c.storePreview(ctx, version, epoch, data, false)
			err = ctx.Err()
		}
		return data, provisional, err
	})
}

func (c *Covers) storePreview(ctx context.Context, version string, epoch uint64, data []byte, background bool) {
	if !c.cacheMu.TryRLock() {
		return
	}
	defer c.cacheMu.RUnlock()
	if c.epoch.Load() != epoch {
		return
	}
	start := time.Now()
	stamp, _ := ctx.Value(previewStampKey{}).(string)
	version = displayKey(version, data)
	_, _, err := c.savePreviews(ctx, cacheBook(ctx), stamp, []indexPreview{{version, data}}, len(data), false)
	// Deferred verification retains the request ID but must not mutate its trace.
	if !background {
		obs.AddElapsed(ctx, "preview_write_ms", start)
	}
	// Pressure is reported once per transition, not once per page.
	if err != nil && !errors.Is(err, ErrIndexPreviewLowSpace) {
		obs.Event(ctx, "cache.preview_write", start, err)
	}
}

// Keep the working-image lookup index-only, even after upgrading an
// existing cache. Reading the JPEG header does not decode its pixels.
func displayKey(key string, data []byte) string {
	if strings.HasSuffix(key, ThumbnailVariant+`"`) {
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil && reducedStrip(cfg, false) {
			return reducedSource + key
		}
	}
	return key
}
