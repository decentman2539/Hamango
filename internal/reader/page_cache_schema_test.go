package reader

import (
	"context"
	"testing"
)

func TestIndexPreviewUpgradeRetiresFIFO(t *testing.T) {
	c := testCovers(t)
	// Simulate the capped index pool, with its existing source column,
	// data and eviction trigger. The first post-upgrade insert exceeds
	// both old limits; no pages may be evicted or counted twice.
	if _, err := c.cache.Exec(`
 INSERT INTO index_previews(version,book_id,thumbnail,source) VALUES('a','book',zeroblob(3),'stamp');
 UPDATE page_cache_stats SET max_entries=1,max_bytes=3 WHERE name='index_previews';
 DROP TRIGGER IF EXISTS index_preview_stored;
 DROP TRIGGER IF EXISTS index_preview_added;
 CREATE TRIGGER index_preview_added AFTER INSERT ON index_previews BEGIN
  UPDATE page_cache_stats SET entries=entries+1,bytes=bytes+NEW.size WHERE name='index_previews';
  DELETE FROM index_previews WHERE rowid<NEW.rowid;
 END;`); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c, err := NewCovers(c.db)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.cache.Exec(`
 INSERT INTO page_previews(version,book_id,thumbnail) VALUES('foreground','book',zeroblob(13));
 INSERT OR IGNORE INTO index_previews(version,book_id,thumbnail) VALUES
 ('a','book',zeroblob(1)),('b','book',zeroblob(2)),('c','book',zeroblob(2)),('d','book',zeroblob(3)),
 ('d','book',zeroblob(9))`); err != nil {
		t.Fatal(err)
	}
	check := func(want string, size int64) {
		t.Helper()
		var versions string
		if err := c.reads.QueryRow("SELECT group_concat(version,'') FROM (SELECT version FROM index_previews ORDER BY rowid)").Scan(&versions); err != nil || versions != want {
			t.Fatalf("remaining previews: %q, want %q, %v", versions, want, err)
		}
		if n, total, err := c.pageStats(context.Background(), "index_previews"); err != nil || n != int64(len(want)) || total != size {
			t.Fatalf("index preview totals: %d entries, %d bytes, %v", n, total, err)
		}
	}
	check("abcd", 10)
	var source string
	if err := c.reads.QueryRow("SELECT source FROM index_previews WHERE version='a'").Scan(&source); err != nil || source != "stamp" {
		t.Fatalf("upgraded source: %q, %v", source, err)
	}
	if _, err := c.cache.Exec("INSERT INTO index_previews(version,book_id,thumbnail) VALUES('e','book',zeroblob(7))"); err != nil {
		t.Fatal(err)
	}
	check("abcde", 17)
	if n, size, err := c.pageStats(context.Background(), "page_previews"); err != nil || n != 1 || size != 13 {
		t.Fatalf("index displaced foreground: %d entries, %d bytes, %v", n, size, err)
	}
}

func TestIndexPreviewCacheUpgradeAndRecovery(t *testing.T) {
	c := testCovers(t)
	reopen := func() {
		t.Helper()
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		next, err := NewCovers(c.db)
		if err != nil {
			t.Fatal(err)
		}
		c = next
		t.Cleanup(func() { next.Close() })
	}
	// Simulate an existing images.sqlite without the index pool.
	if _, err := c.cache.Exec(`
 INSERT INTO page_previews(version,book_id,thumbnail) VALUES('p','a',zeroblob(3));
 INSERT INTO reading_images(version,book_id,image) VALUES('r','a',zeroblob(7));
 DROP TABLE IF EXISTS index_previews;
 DELETE FROM page_cache_stats WHERE name='index_previews'`); err != nil {
		t.Fatal(err)
	}
	reopen()
	if _, err := c.cache.Exec(`
 INSERT INTO index_previews(version,book_id,thumbnail) VALUES('i','a',zeroblob(5));
 DELETE FROM page_cache_stats WHERE name='index_previews'`); err != nil {
		t.Fatal(err)
	}
	reopen()
	check := func(count, size int64) {
		t.Helper()
		stats, err := c.CacheStats(context.Background())
		if err != nil || stats.Previews.Count != count || stats.Previews.Bytes != size || stats.Reading.Count != 1 || stats.Reading.Bytes != 7 {
			t.Fatalf("restored cache: %+v, %v", stats, err)
		}
	}
	check(2, 8)
	if _, err := c.cache.Exec("DROP TABLE index_previews"); err != nil {
		t.Fatal(err)
	}
	reopen()
	check(1, 3)
}
