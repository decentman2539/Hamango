package reader

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"mangagopher/internal/archive"
	obs "mangagopher/internal/observability"
)

// Entries are immutable. Keeping the payload length before the BLOB lets
// eviction read just the oldest sizes, without materializing image data.
// Each insert can exceed the count by one, but a single large image may
// displace several small ones. Delete that prefix in the same transaction.
const pageCacheSchema = `
CREATE TABLE IF NOT EXISTS page_cache_stats (
 name TEXT PRIMARY KEY, entries INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0,
 max_entries INTEGER NOT NULL, max_bytes INTEGER NOT NULL
) WITHOUT ROWID;
INSERT OR IGNORE INTO page_cache_stats(name,max_entries,max_bytes)
 VALUES ('page_previews',2048,96<<20),('reading_images',64,48<<20);
CREATE TABLE IF NOT EXISTS page_previews (
 version TEXT UNIQUE NOT NULL, book_id TEXT NOT NULL,
 size INTEGER AS (length(thumbnail)) STORED, thumbnail BLOB NOT NULL CHECK(size>0)
);
CREATE INDEX IF NOT EXISTS page_previews_book ON page_previews(book_id);
CREATE TABLE IF NOT EXISTS reading_images (
 version TEXT UNIQUE NOT NULL, book_id TEXT NOT NULL,
 size INTEGER AS (length(image)) STORED, image BLOB NOT NULL CHECK(size BETWEEN 1 AND 1048576)
);
CREATE INDEX IF NOT EXISTS reading_images_book ON reading_images(book_id);
-- If a payload or stats table had to be recreated, repair only the
-- affected counters. The normal startup check uses the compact indexes.
UPDATE page_cache_stats SET (entries,bytes)=(SELECT count(*),coalesce(sum(size),0) FROM page_previews)
 WHERE name='page_previews' AND entries<>(SELECT count(*) FROM page_previews);
UPDATE page_cache_stats SET (entries,bytes)=(SELECT count(*),coalesce(sum(size),0) FROM reading_images)
 WHERE name='reading_images' AND entries<>(SELECT count(*) FROM reading_images);
CREATE TRIGGER IF NOT EXISTS preview_added AFTER INSERT ON page_previews BEGIN
 UPDATE page_cache_stats SET entries=entries+1,bytes=bytes+NEW.size WHERE name='page_previews';
 DELETE FROM page_previews WHERE rowid<=(
  SELECT CASE WHEN entries>max_entries OR bytes>max_bytes THEN (
   SELECT id FROM (
    SELECT rowid AS id,sum(size) OVER (ORDER BY rowid ROWS UNBOUNDED PRECEDING) AS freed
    FROM page_previews ORDER BY rowid
   ) WHERE freed>=bytes-max_bytes LIMIT 1
  ) END FROM page_cache_stats WHERE name='page_previews'
 );
END;
CREATE TRIGGER IF NOT EXISTS preview_removed AFTER DELETE ON page_previews BEGIN
 UPDATE page_cache_stats SET entries=entries-1,bytes=bytes-OLD.size WHERE name='page_previews';
END;
CREATE TRIGGER IF NOT EXISTS reading_added AFTER INSERT ON reading_images BEGIN
 UPDATE page_cache_stats SET entries=entries+1,bytes=bytes+NEW.size WHERE name='reading_images';
 DELETE FROM reading_images WHERE rowid<=(
  SELECT CASE WHEN entries>max_entries OR bytes>max_bytes THEN (
   SELECT id FROM (
    SELECT rowid AS id,sum(size) OVER (ORDER BY rowid ROWS UNBOUNDED PRECEDING) AS freed
    FROM reading_images ORDER BY rowid
   ) WHERE freed>=bytes-max_bytes LIMIT 1
  ) END FROM page_cache_stats WHERE name='reading_images'
 );
END;
CREATE TRIGGER IF NOT EXISTS reading_removed AFTER DELETE ON reading_images BEGIN
 UPDATE page_cache_stats SET entries=entries-1,bytes=bytes-OLD.size WHERE name='reading_images';
END;`

func (c *Covers) pageStats(ctx context.Context, table string) (count, bytes int64, err error) {
	err = c.reads.QueryRowContext(ctx, "SELECT entries,bytes FROM page_cache_stats WHERE name=?", table).Scan(&count, &bytes)
	return
}

type cacheBookKey struct{}

// WithCacheBook associates generated pages with their catalog owner for
// scoped cleanup. The version is still the key for reads and deduplication.
func WithCacheBook(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, cacheBookKey{}, id)
}

func cacheBook(ctx context.Context) string {
	id, _ := ctx.Value(cacheBookKey{}).(string)
	return id
}

const ThumbnailVariant = "-thumbnail-v1"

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
}

func (c *Covers) IndexPreviews(id, path, version, stamp string) *IndexWindow {
	return &IndexWindow{c: c, id: id, path: path, version: version, stamp: stamp}
}

func (w *IndexWindow) Close() {
	if w.volume != nil {
		w.volume.Close()
		w.volume = nil
	}
}

func (w *IndexWindow) Page(ctx context.Context, page int) ([]byte, error) {
	if page == 1 {
		if data, err := w.c.FirstPreview(ctx, w.id, w.path, w.version); err != nil || len(data) > 0 {
			return data, err
		}
	}
	return w.c.preview(ctx, w.path, page, PageValidator(w.id, w.path, page, w.stamp, ThumbnailVariant), backfill, w)
}

func (c *Covers) Preview(ctx context.Context, path string, page int, version string) ([]byte, error) {
	return c.preview(ctx, path, page, version, foreground, nil)
}

// WarmPreview never waits behind a foreground render or transfers the JPEG.
func (c *Covers) WarmPreview(ctx context.Context, path string, page int, version string) error {
	if version == "" {
		return nil
	}
	_, err := c.preview(ctx, path, page, version, speculative, nil)
	return err
}

func (c *Covers) preview(ctx context.Context, path string, page int, version string, priority renderPriority, window *IndexWindow) ([]byte, error) {
	epoch := c.epoch.Load()
	cached := func() ([]byte, error) {
		if version == "" {
			return nil, ctx.Err()
		}
		start := time.Now()
		var data []byte
		err := c.reads.QueryRowContext(ctx, "SELECT thumbnail FROM page_previews WHERE version=?", version).Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			obs.Event(ctx, "cache.preview_read", start, err)
		}
		return data, err
	}
	var readErr error
	if priority == speculative {
		// Adjacent windows overlap. An index lookup avoids loading cached JPEGs.
		var ready bool
		start := time.Now()
		err := c.reads.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM page_previews WHERE version=?)", version).Scan(&ready)
		if err != nil {
			obs.Event(ctx, "cache.preview_read", start, err)
		}
		if ready || err != nil {
			return nil, err
		}
	} else {
		var hit []byte
		hit, readErr = cached()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if version != "" {
			c.previewCounts.record(hit != nil)
		}
		noteCache(ctx, hit != nil)
		if hit != nil {
			return hit, nil
		}
	}
	return c.budget.run(ctx, version, priority, func() ([]byte, error) {
		if readErr == nil {
			// Another request may have finished while we waited for a CPU slot.
			hit, err := cached()
			if hit != nil || (err != nil && (priority == speculative || ctx.Err() != nil)) {
				return hit, err
			}
		}
		data, err := c.budget.thumbnail(ctx, path, page, priority, nil, window)
		if err != nil || version == "" || priority == backfill {
			return data, err
		}
		if !c.cacheMu.TryRLock() {
			return data, ctx.Err()
		}
		defer c.cacheMu.RUnlock()
		if c.epoch.Load() == epoch {
			start := time.Now()
			_, err = c.cache.ExecContext(ctx, `INSERT OR IGNORE INTO page_previews(version,book_id,thumbnail)
 VALUES(?,?,?)`, version, cacheBook(ctx), data)
			if err != nil {
				obs.Event(ctx, "cache.preview_write", start, err)
			}
		}
		return data, ctx.Err()
	})
}
