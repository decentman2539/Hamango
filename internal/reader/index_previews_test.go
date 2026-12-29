package reader

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"os"
	"testing"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

const indexTestBook = "testdata/jpeg-orientation.cbz"

func indexedWindow(t *testing.T, c *Covers) *IndexWindow {
	t.Helper()
	info, err := os.Stat(indexTestBook)
	if err != nil {
		t.Fatal(err)
	}
	stamp := archive.FileVersion(info)
	if stamp == "" {
		t.Skip("no reliable stamp on this platform")
	}
	w := c.IndexPreviews("book", indexTestBook, "version", stamp)
	w.RetainPreviews()
	t.Cleanup(w.Close)
	return w
}

func TestIndexPreviewCodecLocation(t *testing.T) {
	w := indexedWindow(t, testCovers(t))
	var out bytes.Buffer
	stop := obs.Start(&out, "debug")
	_, err := w.Page(context.Background(), 2)
	stop()
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range bytes.Split(out.Bytes(), []byte{'\n'}) {
		if bytes.Contains(line, []byte(`"msg":"image.codec"`)) &&
			bytes.Contains(line, []byte(`"book_id":"book"`)) && bytes.Contains(line, []byte(`"page":2`)) &&
			!bytes.Contains(line, []byte(indexTestBook)) {
			return
		}
	}
	t.Fatalf("missing index page location: %s", &out)
}

func TestRetainedIndexPreview(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	w := indexedWindow(t, c)
	want, err := w.Page(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	n, size, err := w.FlushPreviews(ctx)
	if err != nil || n != 1 || size != int64(len(want)) {
		t.Fatal("index did not save its generated page", n, size, err)
	}
	w.Close()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewCovers(c.db)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	key := PageValidator(w.id, w.path, 2, w.stamp, ThumbnailVariant)
	const missing = "not-available.cbz"
	if err := reopened.WarmPreview(ctx, missing, 2, key); err != nil {
		t.Fatal("warm requested another decode", err)
	}
	got, provisional, err := reopened.Preview(ctx, missing, 2, key)
	if err != nil || provisional || !bytes.Equal(got, want) {
		t.Fatal("foreground could not reuse exact JPEG", err)
	}
	for _, other := range []string{
		PageValidator(w.id, w.path, 3, w.stamp, ThumbnailVariant),
		PageValidator(w.id, w.path, 2, w.stamp+"-changed", ThumbnailVariant),
		PageValidator(w.id, w.path, 2, w.stamp, StripVariant),
	} {
		if _, _, err := reopened.Preview(ctx, missing, 2, other); err == nil {
			t.Fatal("wrong page, version or variant reused")
		}
	}
	w2 := indexedWindow(t, reopened)
	if data, err := w2.Page(ctx, 2); err != nil || !bytes.Equal(data, want) || w2.volume != nil {
		t.Fatal("reopened archive for indexed page", err)
	}
	if n, _, err := w2.FlushPreviews(ctx); err != nil || n != 0 {
		t.Fatal("wrote a cache hit again", n, err)
	}
	if count, _, err := reopened.pageStats(ctx, "page_previews"); err != nil || count != 1 {
		t.Fatal("unexpected count after reopening", count, err)
	}
}

func TestCorruptPreviewRecovery(t *testing.T) {
	for _, tc := range []struct {
		name        string
		index, long bool
	}{
		{"foreground", false, false},
		{"repair", true, false},
		{"long repair", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testCovers(t)
			ctx := WithCacheBook(context.Background(), "book")
			path := stripBook(t, 140, 1250)
			stamp := coverTestStamp(t, path)
			page, height := 1, 140
			if tc.long {
				page, height = 2, 1250
			}
			key := PageValidator("book", path, page, stamp, ThumbnailVariant)
			if tc.long {
				key = longSource + key
			}
			// A broken image can occupy the entire allowance. Once
			// discarded, its replacement should fit immediately.
			if _, err := c.cache.Exec("INSERT INTO page_previews(version,book_id,source,thumbnail) VALUES(?,?,?,zeroblob(1048576))", key, "book", stamp); err != nil {
				t.Fatal(err)
			}
			if err := c.SetPreviewLimit(ctx, 1); err != nil {
				t.Fatal(err)
			}
			var got []byte
			var err error
			if tc.index {
				w := c.IndexPreviews("book", path, "v", stamp)
				w.RetainPreviews()
				defer w.Close()
				got, err = w.Page(ctx, page)
				if n, _, flushErr := w.FlushPreviews(ctx); n != 1 || flushErr != nil {
					t.Fatal("not retained", n, flushErr)
				}
			} else {
				got, _, err = c.Preview(ctx, path, page, key)
			}
			if err != nil {
				t.Fatal(err)
			}
			if img, err := jpeg.Decode(bytes.NewReader(got)); err != nil || img.Bounds().Dy() != height {
				t.Fatal("did not regenerate damaged preview", err)
			}
			hit, err := c.cachedPreview(ctx, key)
			if err != nil || !bytes.Equal(got, hit) {
				t.Fatal("damaged cache entry not replaced", err)
			}
			count, size, err := c.pageStats(ctx, "page_previews")
			if err != nil {
				t.Fatal(err)
			}
			if count != 1 || size != int64(len(got)) {
				t.Fatal("incorrect counters after replacement", count, size)
			}
		})
	}
}

func TestIndexPreviewInvalidation(t *testing.T) {
	for _, how := range []string{"clear", "canceled", "file changed", "no stamp", "write failed"} {
		t.Run(how, func(t *testing.T) {
			c := testCovers(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := indexedWindow(t, c)
			if how == "no stamp" {
				w.stamp = ""
			}
			if _, err := w.Page(ctx, 2); err != nil {
				t.Fatal(err)
			}
			switch how {
			case "clear":
				if err := c.ClearCache(ctx, "previews", ""); err != nil {
					t.Fatal(err)
				}
			case "canceled":
				cancel()
			case "file changed":
				w.stamp += "-changed"
			case "write failed":
				if _, err := c.cache.Exec("CREATE TRIGGER deny BEFORE INSERT ON page_previews BEGIN SELECT RAISE(ABORT,'full'); END"); err != nil {
					t.Fatal(err)
				}
			}
			n, _, err := w.FlushPreviews(ctx)
			if n != 0 || (err != nil) != (how == "write failed") {
				t.Fatal("invalid preview publication", n, err)
			}
			if count, _, err := c.pageStats(context.Background(), "page_previews"); err != nil || count != 0 {
				t.Fatal("stale entries", count, err)
			}
		})
	}
}

func TestIndexPreviewResumeKeepsAllPages(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	// A restarted pass or a partial repair may begin at a different page.
	index := func(page int) *IndexWindow {
		w := indexedWindow(t, c)
		if _, err := w.Page(ctx, page); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.FlushPreviews(ctx); err != nil {
			t.Fatal(err)
		}
		w.Close()
		return w
	}
	w := index(2)
	index(3)
	key := PageValidator(w.id, w.path, 2, w.stamp, ThumbnailVariant)
	got, err := c.cachedPreview(ctx, key)
	if err != nil || len(got) == 0 {
		t.Fatal("repair displaced opening page", err)
	}
	if count, _, err := c.pageStats(ctx, "page_previews"); err != nil || count != 2 {
		t.Fatal("repair failed to retain both pages", count, err)
	}
	// A replacement must retire previous pages for this book only.
	if _, err := c.cache.Exec("UPDATE page_previews SET source='previous-file',version='old-'||version"); err != nil {
		t.Fatal(err)
	}
	index(3)
	if old, err := c.cachedPreview(ctx, "old-"+key); err != nil || old != nil {
		t.Fatal("old file still occupies storage", err)
	}
	if count, _, err := c.pageStats(ctx, "page_previews"); err != nil || count != 1 {
		t.Fatal("replacement failed", count, err)
	}
}

func TestIndexPreviewSkipsConcurrentForegroundPage(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	w := indexedWindow(t, c)
	key := PageValidator(w.id, w.path, 2, w.stamp, ThumbnailVariant)
	data, err := w.Page(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	// A reader saved the page while the index batch was still pending.
	c.storePreview(ctx, key, c.epoch.Load(), data, false)
	if n, size, err := w.FlushPreviews(ctx); err != nil || n != 0 || size != 0 {
		t.Fatal("foreground preview rewritten", n, size, err)
	}
	if n, size, err := c.pageStats(ctx, "page_previews"); err != nil || n != 1 || size != int64(len(data)) {
		t.Fatal("foreground duplicate", n, size, err)
	}
	if got, err := c.cachedPreview(ctx, key); err != nil || !bytes.Equal(got, data) {
		t.Fatal("lost preview during deduplication", err)
	}
}

func TestIndexPreviewForegroundHitSurvivesRollback(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	w := indexedWindow(t, c)
	key := PageValidator(w.id, w.path, 2, w.stamp, ThumbnailVariant)
	want, _, err := c.Preview(ctx, w.path, 2, key)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := w.Page(ctx, 2); err != nil || w.volume != nil || !bytes.Equal(got, want) {
		t.Fatal("failed to reuse foreground preview", err)
	}
	if _, err := w.Page(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if _, err := c.cache.Exec(`CREATE TRIGGER deny_second BEFORE INSERT ON page_previews
 WHEN EXISTS(SELECT 1 FROM page_previews) BEGIN SELECT RAISE(ABORT,'full'); END`); err != nil {
		t.Fatal(err)
	}
	if n, size, err := w.FlushPreviews(ctx); err == nil || n != 0 || size != 0 {
		t.Fatal("expected failed second insert", n, size, err)
	}
	if n, size, err := c.pageStats(ctx, "page_previews"); err != nil || n != 1 || size != int64(len(want)) {
		t.Fatal("foreground cache changed on rollback", n, size, err)
	}
}

func TestPreviewPressureLoggedOnce(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	c.storage.freeBytes = func(string) (uint64, error) { return 0, nil }
	var logs bytes.Buffer
	stop := obs.Start(&logs, "debug")
	for _, key := range []string{"a", "b", "c"} {
		c.storePreview(ctx, key, 0, []byte("preview"), false)
	}
	stop()
	if bytes.Count(logs.Bytes(), []byte(`"msg":"cache.preview_storage"`)) != 1 ||
		!bytes.Contains(logs.Bytes(), []byte(`"state":"lowSpace"`)) ||
		bytes.Contains(logs.Bytes(), []byte(`"msg":"cache.preview_write"`)) {
		t.Fatal("expected only the pause transition", logs.String())
	}
}

func TestIndexPreviewLowSpacePausesWrites(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	w := indexedWindow(t, c)
	if _, err := w.Page(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if n, _, err := w.FlushPreviews(ctx); err != nil || n != 1 {
		t.Fatal("first batch", n, err)
	}
	c.storage.freeBytes = func(path string) (uint64, error) {
		if path != c.cachePath {
			t.Fatalf("checking %q, want image DB %q", path, c.cachePath)
		}
		return 1 << 30, nil
	}
	if _, err := w.Page(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if n, _, err := w.FlushPreviews(ctx); n != 1 || !errors.Is(err, ErrIndexPreviewLowSpace) {
		t.Fatal("low space did not stop the second batch", n, err)
	}
	if data, err := w.Page(ctx, 3); err != nil || len(data) == 0 {
		t.Fatal("low space stopped feature extraction", err)
	}
	if n, _, err := c.pageStats(ctx, "page_previews"); err != nil || n != 1 {
		t.Fatal("lost committed pages or kept writing", n, err)
	}
	if n, _, err := w.FlushPreviews(ctx); n != 1 || !errors.Is(err, ErrIndexPreviewLowSpace) {
		t.Fatal("lost flush error", n, err)
	}
}

func TestLatePreviewWriteDoesNotDuplicateIndexedPage(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	w := indexedWindow(t, c)
	key := PageValidator(w.id, w.path, 2, w.stamp, ThumbnailVariant)
	data, err := w.Page(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	// Model a foreground request that missed the pending batch but
	// finished its deferred JPEG verification after the batch committed.
	if n, _, err := w.FlushPreviews(ctx); err != nil || n != 1 {
		t.Fatal("missing index preview", n, err)
	}
	c.storePreview(ctx, key, c.epoch.Load(), data, true)
	if count, _, err := c.pageStats(ctx, "page_previews"); err != nil || count != 1 {
		t.Fatal("late write also consumed foreground space", count, err)
	}
}
