package reader

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCacheStatusWithoutImageQueries(t *testing.T) {
	c := testCovers(t)
	if err := c.reads.Close(); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(filepath.Dir(c.cachePath))
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, entry := range files {
		file, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += file.Size()
	}
	c.warm = WarmStats{Running: true, Total: 7, Checked: 5, Ready: 3, Failed: 1}
	status, err := c.CacheStatus()
	if err != nil || status.FileBytes != total || status.Warm != c.warm {
		t.Fatal(status, err)
	}
}

func TestIndexPreviewsShareCleanupAndStats(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	if _, err := c.db.Exec(`CREATE TABLE volume_identity(id TEXT,library_id TEXT);
 INSERT INTO volume_identity VALUES('a','one'),('b','two')`); err != nil {
		t.Fatal(err)
	}
	if _, err := c.cache.Exec(`
 INSERT INTO page_previews(version,book_id,thumbnail) VALUES('p1','a',zeroblob(2)),('p2','b',zeroblob(3));
 INSERT INTO index_previews(version,book_id,thumbnail) VALUES('i1','a',zeroblob(5)),('i2','b',zeroblob(7));
 INSERT INTO reading_images(version,book_id,image) VALUES('r1','a',zeroblob(11))`); err != nil {
		t.Fatal(err)
	}
	check := func(count, size, reading int64) {
		t.Helper()
		stats, err := c.CacheStats(ctx)
		if err != nil || stats.Previews.Count != count || stats.Previews.Bytes != size || stats.Reading.Bytes != reading {
			t.Fatalf("cache stats: %+v, %v; want %d previews (%d bytes), %d reading bytes", stats, err, count, size, reading)
		}
	}
	check(4, 17, 11)
	if err := c.ClearCache(ctx, "previews", "one"); err != nil {
		t.Fatal(err)
	}
	check(2, 10, 11)
	if err := c.ClearCache(ctx, "all", "two"); err != nil {
		t.Fatal(err)
	}
	check(0, 0, 11)
	if _, err := c.cache.Exec("INSERT INTO index_previews(version,book_id,thumbnail) VALUES('i3','a',x'01')"); err != nil {
		t.Fatal(err)
	}
	if err := c.ClearCache(ctx, "all", ""); err != nil {
		t.Fatal(err)
	}
	check(0, 0, 0)
}

func TestCacheClearAndRecovery(t *testing.T) {
	c := testCovers(t)
	const src = "testdata/jpeg-orientation.cbz"
	ctx := context.Background()
	if _, err := c.db.Exec("CREATE TABLE volume_identity(id TEXT,library_id TEXT); INSERT INTO volume_identity VALUES('a','one'),('b','two')"); err != nil {
		t.Fatal(err)
	}
	if err := c.Select("a", 2, 8); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if _, err := c.BookCard(ctx, id, src, "v", 8); err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.Preview(WithCacheBook(ctx, id), src, 3, "page-"+id); err != nil {
			t.Fatal(err)
		}
	}
	want, err := c.Image(ctx, "a", src, "v", 8)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Upload(ctx, "z", want); err != nil {
		t.Fatal(err)
	}
	if err := c.ClearCache(ctx, "all", "one"); err != nil {
		t.Fatal(err)
	}
	stats, err := c.CacheStats(ctx)
	if err != nil || stats.Covers.Count != 1 || stats.Previews.Count != 1 || stats.FileBytes <= 0 {
		t.Fatal(stats, err)
	}
	if _, err := c.BookCard(ctx, "b", "missing", "v", 8); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.cachePath, bytes.Repeat([]byte("invalid"), 512), 0600); err != nil {
		t.Fatal(err)
	}
	again, err := NewCovers(c.db)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if got, err := again.Image(ctx, "a", src, "v", 8); err != nil || !bytes.Equal(got, want) {
		t.Fatal("selection lost", err)
	}
	if got, err := again.Image(ctx, "z", "missing", "v", 8); err != nil || len(got) == 0 {
		t.Fatal("upload lost", err)
	}
	if files, _ := filepath.Glob(c.cachePath + ".corrupt-*"); len(files) != 1 {
		t.Fatal("missing isolated copy", files)
	}
}

func TestCoverWriteFailureStillServesCurrentRequest(t *testing.T) {
	c := testCovers(t)
	if _, err := c.cache.Exec("CREATE TRIGGER fail BEFORE INSERT ON cover_images BEGIN SELECT RAISE(ABORT,'full'); END"); err != nil {
		t.Fatal(err)
	}
	if data, err := c.BookCard(context.Background(), "a", "testdata/jpeg-orientation.cbz", "v", 8); err != nil || len(data) == 0 {
		t.Fatal(err)
	}
	if s, err := c.CacheStats(context.Background()); err != nil || s.Covers.Count != 0 {
		t.Fatal(s, err)
	}
}

func TestClearReturnsDiskSpace(t *testing.T) {
	c := testCovers(t)
	if _, err := c.cache.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<128)
 INSERT INTO cover_state(book_id,page,version,thumbnail) SELECT n,1,'v',131072 FROM seq;
 INSERT INTO cover_images SELECT book_id,0,zeroblob(thumbnail) FROM cover_state;`); err != nil {
		t.Fatal(err)
	}
	if err := c.ClearCache(context.Background(), "covers", ""); err != nil {
		t.Fatal(err)
	}
	s, err := c.CacheStats(context.Background())
	if err != nil || s.Covers.Count != 0 || s.FileBytes >= 2<<20 {
		t.Fatal(s, err)
	}
}

func TestWarmBatchSkipsHitsAndRejectsStaleWrites(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	const src = "testdata/jpeg-orientation.cbz"
	c.BindCoverSource(func(id string, page, limit int) (string, string, int, int, []int, string) {
		return src, "v2", 8, page, nil, ""
	})
	if err := c.Select("pick", 2, 8); err != nil {
		t.Fatal(err)
	}
	if _, err := c.BookCard(ctx, "pick", src, "v2", 8); err != nil {
		t.Fatal(err)
	}
	if _, err := c.BookCard(ctx, "pick", src, "v1", 8); err != nil {
		t.Fatal(err)
	}
	if _, err := c.BookCard(ctx, "pick", "missing.cbz", "v2", 8); err != nil {
		t.Fatal("replaced by obsolete book", err)
	}
	first := map[string]struct{}{"pick": {}, "new": {}}
	c.WarmBatch(ctx, first, nil)
	if s, err := c.CacheStats(ctx); err != nil || s.Warm.Ready != 1 || s.Warm.Failed != 0 || s.Covers.Count != 2 {
		t.Fatal(s, err)
	}
	old := coverKey{"new", coverVersion(src, "v2"), 1, c.epoch.Load()}
	if err := c.ClearCache(ctx, "covers", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.publish(ctx, old, backfill, coverFull, []byte{1}, nil); err != nil {
		t.Fatal(err)
	}
	if s, err := c.CacheStats(ctx); err != nil || s.Covers.Count != 0 {
		t.Fatal(s, err)
	}
}

func TestChangingSelectedCoverDuringRender(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	const src = "testdata/jpeg-orientation.cbz"
	old := coverKey{"book", coverVersion(src, "v"), 1, c.epoch.Load()}
	if err := c.Select("book", 2, 8); err != nil {
		t.Fatal(err)
	}
	want, err := c.Image(ctx, "book", src, "v", 8)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.publish(ctx, old, backfill, coverFull, []byte("stale"), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Image(ctx, "book", "missing.cbz", "v", 8); err != nil || !bytes.Equal(got, want) {
		t.Fatal("stale render evicted selected cover", err)
	}
}
func TestClearingDoesNotBlockForeground(t *testing.T) {
	c := testCovers(t)
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := c.BookCard(context.Background(), "a", "testdata/jpeg-orientation.cbz", "v", 8)
		if err == nil {
			_, _, err = c.Preview(context.Background(), "testdata/jpeg-orientation.cbz", 2, "p2")
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("reader waiting for cleanup")
	}
}
