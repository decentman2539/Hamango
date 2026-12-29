package reader

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	obs "hamango/internal/observability"
)

// Keep the large indexed collection and its book index in place. Only the
// old bounded foreground pool (up to 2,048 entries) needs to be copied.
func initPageCache(db *sql.DB) (err error) {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS page_cache_stats (
 name TEXT PRIMARY KEY, entries INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0,
 max_entries INTEGER NOT NULL, max_bytes INTEGER NOT NULL
) WITHOUT ROWID`); err != nil {
		return err
	}
	var rolling, indexed bool
	if err := tx.QueryRow(`SELECT
 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='page_previews')
 AND NOT EXISTS(SELECT 1 FROM pragma_table_info('page_previews') WHERE name='source'),
 EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='index_previews')`).Scan(&rolling, &indexed); err != nil {
		return err
	}
	if rolling || indexed {
		start := time.Now()
		defer func() {
			obs.Event(context.Background(), "cache.migrate", start, err, slog.String("stage", "previews"))
		}()
	}
	if indexed {
		// The former promotion trigger references both tables. Remove it
		// before either rename so SQLite never sees a dangling reference.
		if _, err := tx.Exec(`DROP TRIGGER IF EXISTS index_preview_added;
 DROP TRIGGER IF EXISTS index_preview_stored;
 DROP TRIGGER IF EXISTS index_preview_removed;`); err != nil {
			return err
		}
	}
	if rolling {
		if _, err := tx.Exec(`DROP TRIGGER IF EXISTS preview_added;
 DROP TRIGGER IF EXISTS preview_removed;
 DROP INDEX IF EXISTS page_previews_book;
 ALTER TABLE page_previews RENAME TO rolling_previews;
 DELETE FROM page_cache_stats WHERE name='page_previews';`); err != nil {
			return err
		}
	}
	if indexed {
		if _, err := tx.Exec(`ALTER TABLE index_previews RENAME TO page_previews;
 UPDATE OR REPLACE page_cache_stats SET name='page_previews',max_entries=0,max_bytes=0
 WHERE name='index_previews';`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(pageCacheSchema); err != nil {
		return err
	}
	var hasIndex bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_index_list('page_previews')
 WHERE name IN ('index_previews_book','page_previews_book'))`).Scan(&hasIndex); err != nil {
		return err
	}
	if !hasIndex {
		if _, err := tx.Exec("CREATE INDEX page_previews_book ON page_previews(book_id)"); err != nil {
			return err
		}
	}
	if rolling {
		if err := mergeRollingPreviews(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func mergeRollingPreviews(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT version,book_id,thumbnail FROM rolling_previews")
	if err != nil {
		return err
	}
	defer rows.Close()
	insert, err := tx.Prepare(`INSERT INTO page_previews(version,book_id,thumbnail)
 VALUES(?,?,?) ON CONFLICT(version) DO NOTHING`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for rows.Next() {
		var key, book string
		var img []byte
		if err := rows.Scan(&key, &book, &img); err != nil {
			return err
		}
		if _, err := insert.Exec(displayKey(key, img), book, img); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = tx.Exec("DROP TABLE rolling_previews")
	return err
}

const pageCacheSchema = `
DELETE FROM page_cache_stats WHERE name='index_previews';
INSERT OR IGNORE INTO page_cache_stats(name,max_entries,max_bytes)
 VALUES ('page_previews',0,0),('reading_images',64,50331648);
CREATE TABLE IF NOT EXISTS page_previews (
 version TEXT UNIQUE NOT NULL, book_id TEXT NOT NULL, source TEXT NOT NULL DEFAULT '',
 size INTEGER AS (length(thumbnail)) STORED, thumbnail BLOB NOT NULL CHECK(size>0)
);
CREATE TABLE IF NOT EXISTS reading_images (
 version TEXT UNIQUE NOT NULL, book_id TEXT NOT NULL,
 size INTEGER AS (length(image)) STORED, image BLOB NOT NULL CHECK(size BETWEEN 1 AND 1048576)
);
CREATE INDEX IF NOT EXISTS reading_images_book ON reading_images(book_id);

-- A matching count needs only a compact index scan; recompute sizes
-- only if the table or its counters had to be recreated.
UPDATE page_cache_stats SET (entries,bytes)=(SELECT count(*),coalesce(sum(size),0) FROM page_previews)
 WHERE name='page_previews' AND entries<>(SELECT count(*) FROM page_previews);
UPDATE page_cache_stats SET (entries,bytes)=(SELECT count(*),coalesce(sum(size),0) FROM reading_images)
 WHERE name='reading_images' AND entries<>(SELECT count(*) FROM reading_images);

CREATE TRIGGER IF NOT EXISTS preview_added AFTER INSERT ON page_previews BEGIN
 UPDATE page_cache_stats SET entries=entries+1,bytes=bytes+NEW.size WHERE name='page_previews';
END;
CREATE TRIGGER IF NOT EXISTS preview_removed AFTER DELETE ON page_previews BEGIN
 UPDATE page_cache_stats SET entries=entries-1,bytes=bytes-OLD.size WHERE name='page_previews';
END;

-- Only reading images roll over. One insert can displace several smaller
-- images; remove the oldest prefix until both limits are satisfied.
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
