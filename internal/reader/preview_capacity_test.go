package reader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"syscall"
	"testing"

	"github.com/mattn/go-sqlite3"
)

func TestPreviewLimitSharedAndPersistent(t *testing.T) {
	ctx := WithCacheBook(context.Background(), "book")
	c := testCovers(t)
	if err := c.SetPreviewLimit(ctx, 1); err != nil {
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
	w := indexedWindow(t, c)
	c.storePreview(ctx, "one", 0, make([]byte, 900<<10), false)
	w.batch.add("two", make([]byte, 100<<10))
	w.batch.add("three", make([]byte, 50<<10))
	if n, b, err := w.FlushPreviews(ctx); !errors.Is(err, syscall.ENOSPC) || n != 1 || b != 100<<10 {
		t.Fatal(n, b, err)
	}
	check := func(state string, used int64) {
		t.Helper()
		s, err := c.CacheStats(ctx)
		if err != nil || s.PreviewStorage.State != state || s.Previews.Bytes != used {
			t.Fatal(s, err)
		}
	}
	check("limit", 1000<<10)
	if err = c.SetPreviewLimit(ctx, 0); err != nil {
		t.Fatal(err)
	}
	c.storePreview(ctx, "three", 0, make([]byte, 50<<10), false)
	check("ready", 1050<<10)
	if err = c.SetPreviewLimit(ctx, 1); err != nil {
		t.Fatal(err)
	}
	check("limit", 1050<<10)
	if err = c.ClearCache(ctx, "previews", ""); err != nil {
		t.Fatal(err)
	}
	check("ready", 0)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.storePreview(ctx, fmt.Sprint(i), c.epoch.Load(), make([]byte, 256<<10), false)
		}()
	}
	wg.Wait()
	check("limit", 1<<20)
}

func TestPreviewWritePressure(t *testing.T) {
	ctx := WithCacheBook(context.Background(), "book")
	c := testCovers(t)
	src := indexedWindow(t, c)
	cached, err := src.Page(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = src.FlushPreviews(ctx); err != nil {
		t.Fatal(err)
	}
	key := PageValidator(src.id, src.path, 2, src.stamp, ThumbnailVariant)
	for _, tc := range []struct {
		failure error
		state   string
	}{
		{syscall.EDQUOT, "writeFull"}, {syscall.ENOSPC, "writeFull"}, {sqlite3.Error{Code: sqlite3.ErrFull}, "writeFull"},
	} {
		c.storage.writeError(tc.failure)
		if st, err := c.CacheStatus(); err != nil || st.PreviewStorage.State != tc.state {
			t.Fatal(st, err)
		}
		if hit, _, err := c.Preview(ctx, "missing", 2, key); err != nil || !bytes.Equal(cached, hit) {
			t.Fatal("cached page lost", err)
		}
		if img, _, err := c.Preview(ctx, indexTestBook, 3, "new"); err != nil || len(img) == 0 {
			t.Fatal(err)
		}
		if n, _, err := c.pageStats(ctx, "page_previews"); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		c.storage.retry()
	}
	c.storage.freeBytes = func(string) (uint64, error) { return 0, syscall.EIO }
	c.storePreview(ctx, "new", 0, cached, false)
	if st, err := c.CacheStatus(); err != nil || st.PreviewStorage.State != "unavailable" || st.PreviewStorage.AvailableBytes != nil {
		t.Fatal(st, err)
	}
	c.storage.freeBytes = func(string) (uint64, error) { return 1 << 30, nil }
	c.storage.retry()
	if st, _ := c.CacheStatus(); st.PreviewStorage.State != "lowSpace" {
		t.Fatal(st)
	}
	c.storage.freeBytes = func(string) (uint64, error) { return 2 << 30, nil }
	c.storage.retry()
	c.storePreview(ctx, "new", 0, cached, false)
	if s, err := c.CacheStats(ctx); err != nil || s.PreviewStorage.State != "ready" || s.Previews.Count != 2 {
		t.Fatal(s, err)
	}
}

func TestPreviewSQLiteFullAndResume(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	var pages int
	if err := c.cache.QueryRow("PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	if _, err := c.cache.Exec(fmt.Sprintf("PRAGMA max_page_count=%d", pages)); err != nil {
		t.Fatal(err)
	}
	c.storePreview(ctx, "full", 0, make([]byte, 1<<20), false)
	if st, err := c.CacheStats(ctx); err != nil || st.PreviewStorage.State != "writeFull" || st.Previews.Count != 0 {
		t.Fatal(st, err)
	}
	w := indexedWindow(t, c)
	if err := w.WarmPage(ctx, 3); !errors.Is(err, syscall.ENOSPC) || w.volume != nil {
		t.Fatal("paused warm reopened the archive", err)
	}
	if err := c.WarmPreview(ctx, "unavailable.cbz", 3, "missing"); err != nil {
		t.Fatal("paused prefetch did unnecessary work", err)
	}
	if _, err := c.cache.Exec("PRAGMA max_page_count=4096"); err != nil {
		t.Fatal(err)
	}
	c.storage.retry()
	c.storePreview(ctx, "recovered", 0, make([]byte, 1<<20), false)
	if st, err := c.CacheStats(ctx); err != nil || st.PreviewStorage.State != "ready" || st.Previews.Count != 1 {
		t.Fatal(st, err)
	}
}

func TestPreviewLimitFailedStatsPreservesSetting(t *testing.T) {
	c := testCovers(t)
	if _, err := c.cache.Exec("DELETE FROM page_cache_stats WHERE name='page_previews'"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetPreviewLimit(context.Background(), 3); err == nil {
		t.Fatal("accepted unmeasurable limit")
	}
	var n int
	if err := c.db.QueryRow("SELECT count(*) FROM preview_capacity").Scan(&n); err != nil || n != 0 {
		t.Fatal("rejected change persisted", n, err)
	}
}

func TestDuplicateNearLimitDoesNotPause(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	if err := c.SetPreviewLimit(ctx, 1); err != nil {
		t.Fatal(err)
	}
	img := make([]byte, 900<<10)
	c.storePreview(ctx, "a", 0, img, false)
	c.storePreview(ctx, "a", 0, img, true)
	c.storePreview(ctx, "b", 0, make([]byte, 100<<10), false)
	s, err := c.CacheStats(ctx)
	if err != nil || s.PreviewStorage.State != "ready" || s.Previews.Bytes != 1000<<10 {
		t.Fatal(s, err)
	}
}

func TestReplacementReleasesPreviewCapacityWithoutIndexing(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	if err := c.SetPreviewLimit(ctx, 1); err != nil {
		t.Fatal(err)
	}
	c.storePreview(WithPreviewBook(ctx, "other", "old"), "unrelated", 0, make([]byte, 256<<10), false)
	c.storePreview(WithPreviewBook(ctx, "book", "old"), "stale", 0, make([]byte, 512<<10), false)
	c.storePreview(WithPreviewBook(ctx, "book", "new"), "current", 0, make([]byte, 256<<10), false)
	if !c.storage.paused() {
		t.Fatal("limit not reached")
	}
	c.BindCoverSource(func(string, int, int) (string, string, int, int, []int, string) {
		return indexTestBook, "new-version", 3, 1, nil, "new"
	})
	k := coverKey{"book", coverVersion(indexTestBook, "new-version"), 1, c.epoch.Load()}
	if err := c.publish(ctx, k, backfill, coverFull, []byte("cover"), nil); err != nil {
		t.Fatal(err)
	}
	s, err := c.CacheStats(ctx)
	if err != nil || s.PreviewStorage.State != "ready" || s.Previews.Bytes != 512<<10 || s.Previews.Count != 2 {
		t.Fatal(s, err)
	}
}
