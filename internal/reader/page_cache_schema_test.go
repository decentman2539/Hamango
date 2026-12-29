package reader

import (
	"context"
	"testing"
)

const oldPreviewCache = `
 DROP TABLE IF EXISTS page_previews;
 DROP TABLE IF EXISTS index_previews;
 DELETE FROM page_cache_stats WHERE name<>'reading_images';
 CREATE TABLE page_previews(
  version TEXT UNIQUE NOT NULL, book_id TEXT NOT NULL,
  size INTEGER AS (length(thumbnail)) STORED, thumbnail BLOB NOT NULL CHECK(size>0));
 CREATE INDEX page_previews_book ON page_previews(book_id);
 INSERT INTO page_previews(version,book_id,thumbnail) VALUES('old','b',zeroblob(13)),('same','b',zeroblob(4));
 INSERT INTO page_cache_stats VALUES('page_previews',2,17,2048,100663296);
 CREATE TRIGGER preview_added AFTER INSERT ON page_previews BEGIN
  DELETE FROM page_previews WHERE rowid<NEW.rowid;
 END;
 CREATE TRIGGER preview_removed AFTER DELETE ON page_previews BEGIN
  UPDATE page_cache_stats SET entries=entries-1,bytes=bytes-OLD.size WHERE name='page_previews';
 END;
 INSERT INTO reading_images(version,book_id,image) VALUES('r','a',zeroblob(11));`

const oldIndexCache = `
 CREATE TABLE index_previews(
  version TEXT UNIQUE NOT NULL, book_id TEXT NOT NULL, source TEXT NOT NULL DEFAULT '',
  size INTEGER AS (length(thumbnail)) STORED, thumbnail BLOB NOT NULL CHECK(size>0));
 CREATE INDEX index_previews_book ON index_previews(book_id);
 INSERT INTO index_previews(version,book_id,source,thumbnail) VALUES('same','b','stamp',zeroblob(7));
 INSERT INTO page_cache_stats VALUES('index_previews',1,7,1,7);
 CREATE TRIGGER index_preview_removed AFTER DELETE ON index_previews BEGIN
  UPDATE page_cache_stats SET entries=entries-1,bytes=bytes-OLD.size WHERE name='index_previews';
 END;`

func TestPreviewMigration(t *testing.T) {
	for _, tc := range []struct {
		name, extra, source string
		bytes               int64
	}{
		{"foreground only", "", "", 20},
		{"capped index", oldIndexCache + `
 CREATE TRIGGER index_preview_added AFTER INSERT ON index_previews BEGIN
  DELETE FROM index_previews WHERE rowid<NEW.rowid;
 END;`, "stamp", 23},
		{"retained index", oldIndexCache + `
 CREATE TRIGGER index_preview_stored AFTER INSERT ON index_previews BEGIN
  UPDATE page_cache_stats SET entries=entries+1,bytes=bytes+NEW.size WHERE name='index_previews';
  DELETE FROM page_previews WHERE version=NEW.version;
 END;`, "stamp", 23},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testCovers(t)
			if _, err := c.cache.Exec(oldPreviewCache + tc.extra); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
				next, err := NewCovers(c.db)
				if err != nil {
					t.Fatal(err)
				}
				c = next
				defer c.Close()
				if _, err := c.cache.Exec(`INSERT OR IGNORE INTO page_previews(version,book_id,thumbnail) VALUES('new','b',zeroblob(3))`); err != nil {
					t.Fatal(err)
				}
				st, err := c.CacheStats(context.Background())
				if err != nil || st.Previews.Count != 3 || st.Previews.Bytes != tc.bytes || st.Reading.Bytes != 11 {
					t.Fatal(st, err)
				}
				var source string
				if err := c.cache.QueryRow("SELECT source FROM page_previews WHERE version='same'").Scan(&source); err != nil || source != tc.source {
					t.Fatal(source, err)
				}
				if i == 0 {
					if _, err := c.cache.Exec("DELETE FROM page_cache_stats WHERE name='page_previews'"); err != nil {
						t.Fatal(err)
					}
				}
			}
			var leftovers, indexes int
			if err := c.cache.QueryRow(`SELECT
 (SELECT count(*) FROM sqlite_schema WHERE name IN ('index_previews','rolling_previews'))
 + (SELECT count(*) FROM page_cache_stats WHERE name='index_previews'),
 (SELECT count(*) FROM pragma_index_list('page_previews') WHERE origin='c')`).Scan(&leftovers, &indexes); err != nil || leftovers != 0 || indexes != 1 {
				t.Fatal("obsolete tables or duplicate indexes", leftovers, indexes, err)
			}
			if _, err := c.cache.Exec("DELETE FROM page_previews WHERE book_id='b'"); err != nil {
				t.Fatal(err)
			}
			if n, size, err := c.pageStats(context.Background(), "page_previews"); err != nil || n != 0 || size != 0 {
				t.Fatal("book cleanup", n, size, err)
			}
		})
	}
}

func TestPreviewMigrationRollback(t *testing.T) {
	c := testCovers(t)
	if _, err := c.cache.Exec(oldPreviewCache + oldIndexCache + `
 CREATE TRIGGER fail_copy BEFORE INSERT ON index_previews BEGIN SELECT raise(abort,'copy failed'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := initPageCache(c.cache); err == nil {
		t.Fatal("failed migration reported success")
	}
	var pages, indexed int
	if err := c.cache.QueryRow("SELECT (SELECT count(*) FROM page_previews),(SELECT count(*) FROM index_previews)").Scan(&pages, &indexed); err != nil || pages != 2 || indexed != 1 {
		t.Fatal("lost existing pages", pages, indexed, err)
	}
	if _, err := c.cache.Exec("DROP TRIGGER fail_copy"); err != nil {
		t.Fatal(err)
	}
	if err := initPageCache(c.cache); err != nil {
		t.Fatal(err)
	}
}
