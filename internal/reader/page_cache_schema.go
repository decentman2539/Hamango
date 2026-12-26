package reader

import "fmt"

// Replace only the old eviction trigger on upgrade. Existing indexed pages,
// their source stamps and the delete counters stay in place.
var pageCacheSchema = `
BEGIN;
CREATE TABLE IF NOT EXISTS page_cache_stats (
 name TEXT PRIMARY KEY, entries INTEGER NOT NULL DEFAULT 0, bytes INTEGER NOT NULL DEFAULT 0,
 max_entries INTEGER NOT NULL, max_bytes INTEGER NOT NULL
) WITHOUT ROWID;
DROP TRIGGER IF EXISTS index_preview_added;
UPDATE page_cache_stats SET max_entries=0,max_bytes=0
 WHERE name='index_previews' AND (max_entries<>0 OR max_bytes<>0);` +
	pageCacheTable("page_previews", "preview", "thumbnail", "size>0", 2048, 96<<20) +
	pageCacheTable("index_previews", "index_preview", "thumbnail", "size>0", 0, 0) +
	pageCacheTable("reading_images", "reading", "image", "size BETWEEN 1 AND 1048576", 64, 48<<20) +
	"COMMIT;"

// Entries are immutable. Keeping the payload length before the BLOB lets
// eviction read just the oldest sizes, without materializing image data.
// Each insert can exceed the count by one, but a single large image may
// displace several small ones. Delete that prefix in the same transaction.
func pageCacheTable(table, trigger, payload, check string, entries, bytes int) string {
	var source, afterInsert string
	added := trigger + "_added"
	if table == "index_previews" {
		source = "source TEXT NOT NULL DEFAULT '',"
		added = "index_preview_stored"
		// The foreground cache can fill while a search batch is pending.
		afterInsert = "DELETE FROM page_previews WHERE version=NEW.version;"
	} else {
		afterInsert = fmt.Sprintf(`DELETE FROM %[1]s WHERE rowid<=(
  SELECT CASE WHEN entries>max_entries OR bytes>max_bytes THEN (
   SELECT id FROM (
    SELECT rowid AS id,sum(size) OVER (ORDER BY rowid ROWS UNBOUNDED PRECEDING) AS freed
    FROM %[1]s ORDER BY rowid
   ) WHERE freed>=bytes-max_bytes LIMIT 1
  ) END FROM page_cache_stats WHERE name='%[1]s'
 );`, table)
	}
	return fmt.Sprintf(`
INSERT OR IGNORE INTO page_cache_stats(name,max_entries,max_bytes)
 VALUES ('%[1]s',%[5]d,%[6]d);
CREATE TABLE IF NOT EXISTS %[1]s (
 version TEXT UNIQUE NOT NULL, book_id TEXT NOT NULL, %[7]s
 size INTEGER AS (length(%[3]s)) STORED, %[3]s BLOB NOT NULL CHECK(%[4]s)
);
CREATE INDEX IF NOT EXISTS %[1]s_book ON %[1]s(book_id);
-- If a payload or stats table had to be recreated, repair only the
-- affected counters. The normal startup check uses the compact indexes.
UPDATE page_cache_stats SET (entries,bytes)=(SELECT count(*),coalesce(sum(size),0) FROM %[1]s)
 WHERE name='%[1]s' AND entries<>(SELECT count(*) FROM %[1]s);
CREATE TRIGGER IF NOT EXISTS %[8]s AFTER INSERT ON %[1]s BEGIN
 UPDATE page_cache_stats SET entries=entries+1,bytes=bytes+NEW.size WHERE name='%[1]s';
 %[9]s
END;
CREATE TRIGGER IF NOT EXISTS %[2]s_removed AFTER DELETE ON %[1]s BEGIN
 UPDATE page_cache_stats SET entries=entries-1,bytes=bytes-OLD.size WHERE name='%[1]s';
END;`, table, trigger, payload, check, entries, bytes, source, added, afterInsert)
}
