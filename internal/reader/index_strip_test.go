package reader

import (
	"bytes"
	"context"
	"image/jpeg"
	"os"
	"testing"
)

func TestCorruptStripSourceIsRetired(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	path := stripBook(t, 1250)
	stamp := coverTestStamp(t, path)
	src := longSource + PageValidator("book", path, 1, stamp, ThumbnailVariant)
	if _, err := c.cache.Exec("INSERT INTO page_previews(version,book_id,thumbnail,source) VALUES(?,?,?,?)", src, "book", []byte("bad"), stamp); err != nil {
		t.Fatal(err)
	}
	key := PageValidator("book", path, 1, stamp, StripVariant)
	data, _, err := c.StripPreview(ctx, path, 1, key, false)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Height != 231 {
		t.Fatal("did not regenerate the strip", cfg, err)
	}
	if n, _, err := c.pageStats(ctx, "page_previews"); err != nil || n != 1 {
		t.Fatal("bad source would block a later warm pass", n, err)
	}
}

func TestStripFromRetainedPage(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	path := stripBook(t, 1250, 160)
	stamp := coverTestStamp(t, path)
	key := func(page int, variant string) string { return PageValidator("book", path, page, stamp, variant) }
	// Existing small, complete thumbnails must not masquerade as the
	// larger source of a strip preview, even on the first page.
	if _, _, err := c.Preview(ctx, path, 1, key(1, ThumbnailVariant)); err != nil {
		t.Fatal(err)
	}
	w := c.IndexPreviews("book", path, "v", stamp)
	w.RetainPreviews()
	defer w.Close()
	for n := 1; n <= 2; n++ {
		if err := w.WarmPage(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	if saved, _, err := w.FlushPreviews(ctx); err != nil || saved != 2 {
		t.Fatal("incomplete retention", saved, err)
	}
	w.Close()
	var data []byte
	if err := c.reads.QueryRow("SELECT thumbnail FROM page_previews WHERE version LIKE 'long:%' ORDER BY rowid LIMIT 1").Scan(&data); err != nil {
		t.Fatal(err)
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != 100 || cfg.Height != 1250 {
		t.Fatal("cached page lost detail or was already cropped", cfg, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := c.cache.Exec("DELETE FROM page_previews WHERE version=?", reducedSource+key(1, ThumbnailVariant)); err != nil {
		t.Fatal(err)
	}
	// A read-only comparison should see the same pixels as the search
	// pass instead of a second resize through the foreground path.
	sample := c.IndexPreviews("book", path, "v", stamp)
	defer sample.Close()
	if got, err := sample.Page(ctx, 1); err != nil || !bytes.Equal(got, data) {
		t.Fatal("comparison used a different thumbnail", err)
	}
	for _, tc := range []struct {
		page, height int
		strip        bool
	}{
		{1, 231, true}, {1, 480, false}, {2, 160, true}, {2, 160, false},
	} {
		var p []byte
		var err error
		if tc.strip {
			p, _, err = c.StripPreview(ctx, path, tc.page, key(tc.page, StripVariant), false)
		} else {
			p, _, err = c.Preview(ctx, path, tc.page, key(tc.page, ThumbnailVariant))
		}
		if err != nil {
			t.Fatalf("preview reopened the original, %+v: %v", tc, err)
		}
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(p)); err != nil || cfg.Height != tc.height {
			t.Fatal(tc, cfg, err)
		}
	}
	if _, _, err := c.StripPreview(ctx, path, 1, PageValidator("book", path, 1, "replacement", StripVariant), false); err == nil {
		t.Fatal("strip derived from an obsolete version")
	}
	if n, _, err := c.pageStats(ctx, "page_previews"); err != nil || n != 4 {
		t.Fatal("only the derived strip and smaller whole page should be cached", n, err)
	}
}

func TestLegacyLongPageDoesNotBlockWarm(t *testing.T) {
	c := testCovers(t)
	path := stripBook(t, 1250)
	stamp := coverTestStamp(t, path)
	key := PageValidator("book", path, 1, stamp, ThumbnailVariant)
	ctx := WithCacheBook(context.Background(), "book")
	data, _, err := c.Preview(ctx, path, 1, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.cache.Exec(oldPreviewCache); err != nil {
		t.Fatal(err)
	}
	if _, err = c.cache.Exec("INSERT INTO page_previews(version,book_id,thumbnail) VALUES(?,?,?)", key, "book", data); err != nil {
		t.Fatal(err)
	}
	if err = initPageCache(c.cache); err != nil {
		t.Fatal(err)
	}
	if got, err := c.cachedPreview(ctx, key); err != nil || !bytes.Equal(got, data) {
		t.Fatal("lost legacy preview", err)
	}
	w := c.IndexPreviews("book", path, "v", stamp)
	defer w.Close()
	w.RetainPreviews()
	if err = w.WarmPage(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if saved, _, err := w.FlushPreviews(ctx); saved != 1 || err != nil {
		t.Fatal("legacy thumbnail blocked long preview", saved, err)
	}
}
