package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hamango/internal/archive"
)

func TestPageCacheIndependentOfCatalog(t *testing.T) {
	c := testCovers(t)
	var tables int
	if err := c.db.QueryRow(`SELECT count(*) FROM sqlite_master
 WHERE type='table' AND name IN ('page_previews','reading_images')`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Errorf("found %d image tables in the catalog", tables)
	}
	if err := c.db.Close(); err != nil {
		t.Fatal(err)
	}
	const path = "testdata/jpeg-orientation.cbz"
	if got, _, err := c.Preview(context.Background(), path, 1, "test"); err != nil || len(got) == 0 {
		t.Fatalf("catalog unavailable blocked preview: %d bytes, %v", len(got), err)
	}
}

func TestPageCacheEvictionAndBookCleanup(t *testing.T) {
	c := testCovers(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := c.cache.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantCount, wantBytes int64, oldest string) {
		t.Helper()
		count, size, err := c.pageStats(context.Background(), "reading_images")
		if err != nil || count != wantCount || size != wantBytes {
			t.Fatalf("reported %d entries, %d bytes, %v; want %d, %d", count, size, err, wantCount, wantBytes)
		}
		var actualCount, actualBytes int64
		var first string
		query := `SELECT count(*),coalesce(sum(length(image)),0),
 coalesce((SELECT version FROM reading_images ORDER BY rowid LIMIT 1),'') FROM reading_images`
		if err := c.reads.QueryRow(query).Scan(&actualCount, &actualBytes, &first); err != nil || actualCount != count || actualBytes != size || first != oldest {
			t.Fatalf("stored %d entries, %d bytes, oldest %q, %v", actualCount, actualBytes, first, err)
		}
	}
	const insert = "INSERT OR IGNORE INTO reading_images(version,book_id,image) "
	exec(insert+`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<?)
 SELECT n,'old',zeroblob(1) FROM seq`, 66)
	check(64, 64, "3")
	exec("DELETE FROM reading_images")
	check(0, 0, "")
	// Exercise the byte limit with a few bytes instead of allocating the full cache.
	exec("UPDATE page_cache_stats SET max_bytes=10 WHERE name='reading_images'")
	exec(insert + `VALUES ('a','first',zeroblob(2)),('b','second',zeroblob(2)),
 ('c','second',zeroblob(5)),('d','first',zeroblob(5)),('d','first',zeroblob(3))`)
	check(2, 10, "c")
	exec("DELETE FROM reading_images WHERE book_id=?", "second")
	check(1, 5, "d")
	tx, err := c.cache.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(insert + "VALUES ('e','third',zeroblob(9))"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	check(1, 5, "d")
}

func TestPageCachePreviewFallback(t *testing.T) {
	c := testCovers(t)
	ctx := WithCacheBook(context.Background(), "book")
	const path = "testdata/jpeg-orientation.cbz"
	if err := c.WarmPreview(ctx, path, 2, "preview"); err != nil {
		t.Fatal(err)
	}
	var book string
	if err := c.reads.QueryRow("SELECT book_id FROM page_previews WHERE version='preview'").Scan(&book); err != nil || book != "book" {
		t.Fatalf("wrong book association: %q, %v", book, err)
	}
	if _, err := c.cache.Exec("DROP TABLE page_previews"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.cache.Exec("INSERT INTO reading_images(version,book_id,image) VALUES ('page','book',x'01')"); err != nil {
		t.Fatalf("preview failure disabled the reading cache: %v", err)
	}
	if data, _, err := c.Preview(ctx, path, 2, "preview"); err != nil || len(data) == 0 {
		t.Fatalf("failed to serve preview after cache failure: %d bytes, %v", len(data), err)
	}
	if err := c.WarmPreview(ctx, path, 2, "preview"); err == nil {
		t.Fatal("preload falsely reported success while disk cache unavailable")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := c.Preview(canceled, path, 2, "preview"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request returned %v", err)
	}
	if _, err := c.cache.Exec("DELETE FROM page_cache_stats WHERE name='reading_images'"); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewCovers(c.db)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if count, size, err := reopened.pageStats(ctx, "page_previews"); err != nil || count != 0 || size != 0 {
		t.Fatalf("lost table left phantom usage: %d entries, %d bytes, %v", count, size, err)
	}
	if count, size, err := reopened.pageStats(ctx, "reading_images"); err != nil || count != 1 || size != 1 {
		t.Fatalf("missing statistics not restored: %d entries, %d bytes, %v", count, size, err)
	}
}

func TestPageCacheClearDuringRender(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(1)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// Hold the only slot until the old request has observed a cache miss.
	b := c.budget
	b.mu.Lock()
	err := b.acquireSlot(ctx, foreground)
	b.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		data, _, err := c.Preview(ctx, "testdata/jpeg-orientation.cbz", 1, "queued")
		if err == nil && len(data) == 0 {
			err = errors.New("clearing the cache prevented foreground delivery")
		}
		done <- err
	}()
	for {
		b.mu.Lock()
		queued := b.cpu.previews.Len() > 0
		b.mu.Unlock()
		if queued {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("preview finished before clear: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if err := c.ClearCache(ctx, "previews", ""); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.cpu.release(1)
	b.mu.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if count, _, err := c.pageStats(ctx, "page_previews"); err != nil || count != 0 {
		t.Fatalf("work queued before clear repopulated %d entries, %v", count, err)
	}
}

func TestIndexPreviewSharesOpenWindow(t *testing.T) {
	c := testCovers(t)
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sample.cbz")
	data, err := os.ReadFile("testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	window := c.IndexPreviews("book", path, "version", "stamp")
	defer window.Close()
	if _, err = window.Page(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, path+".moved"); err != nil {
		t.Fatal(err)
	}
	if page, err := window.Page(ctx, 3); err != nil || len(page) == 0 {
		t.Fatalf("reopened same archive: %v", err)
	}
	if count, _, err := c.pageStats(ctx, "page_previews"); err != nil || count != 0 {
		t.Fatalf("polluted preview cache: %d %v", count, err)
	}
}

func TestIndexPreviewEarlyDecodeFailure(t *testing.T) {
	c := testCovers(t)
	var raw bytes.Buffer
	z := zip.NewWriter(&raw)
	for _, name := range []string{"1.jpg", "2.jpg"} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bytes.Repeat([]byte("invalid image"), 8192)); err != nil {
			t.Fatal(err)
		}
	}
	// The central directory promises more bytes than the member delivers.
	w, err := z.CreateRaw(&zip.FileHeader{Name: "3.jpg", Method: zip.Store, CompressedSize64: 8192, UncompressedSize64: 16384})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, 8192)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	// Both headers are unreadable, but only the first member has a bad CRC.
	raw.Bytes()[bytes.Index(raw.Bytes(), []byte("invalid image"))+65536] ^= 1
	path := filepath.Join(t.TempDir(), "sample.cbz")
	if err := os.WriteFile(path, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	window := c.IndexPreviews("book", path, "version", "stamp")
	defer window.Close()
	for page := 1; page <= 2; page++ {
		_, err := window.Page(context.Background(), page)
		if err == nil || errors.Is(err, zip.ErrChecksum) != (page == 1) || errors.Is(err, zip.ErrFormat) {
			t.Fatalf("page %d: %v", page, err)
		}
	}
	if _, err := window.Page(context.Background(), 3); !errors.Is(err, zip.ErrFormat) {
		t.Fatalf("truncated ZIP member: %v", err)
	}
}

func TestIndexPreviewTruncatedImage(t *testing.T) {
	var imageData, raw bytes.Buffer
	if err := jpeg.Encode(&imageData, image.NewGray(image.Rect(0, 0, 256, 256)), nil); err != nil {
		t.Fatal(err)
	}
	// A complete preview in APP1 can survive a truncated primary scan.
	jpg := imageData.Bytes()
	segment := len(jpg) + 2
	withPreview := append([]byte{0xff, 0xd8, 0xff, 0xe1, byte(segment >> 8), byte(segment)}, jpg...)
	withPreview = append(withPreview, jpg[2:len(jpg)-32]...)
	z := zip.NewWriter(&raw)
	for i, data := range [][]byte{nil, jpg[:len(jpg)-32], withPreview, jpg} {
		w, err := z.Create(fmt.Sprintf("%d.jpg", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "incomplete.cbz")
	if err := os.WriteFile(path, raw.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	window := testCovers(t).IndexPreviews("book", path, "version", "stamp")
	defer window.Close()
	for page := 1; page <= 3; page++ {
		if _, err := window.Page(context.Background(), page); !errors.Is(err, archive.ErrIncompleteImage) {
			t.Errorf("page %d: %v", page, err)
		}
	}
	if data, err := window.Page(context.Background(), 4); err != nil || len(data) == 0 {
		t.Fatal("valid neighbor", err)
	}
}

func TestJPEGEndAcrossReads(t *testing.T) {
	var end jpegEndMarker
	end.Write([]byte{0xff, 0xd8, 0xff})
	end.Write(nil)
	end.Write([]byte{0xd9, 0x00, 0x00})
	if !end.found {
		t.Fatal("missed split JPEG end before padding")
	}
}

func TestPreviewNoRollingEviction(t *testing.T) {
	c := testCovers(t)
	if _, err := c.cache.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<2050)
       INSERT INTO page_previews(version,book_id,thumbnail) SELECT n,'book',zeroblob(7) FROM seq`); err != nil {
		t.Fatal(err)
	}
	if n, b, err := c.pageStats(context.Background(), "page_previews"); err != nil || n != 2050 || b != 14350 {
		t.Fatal("rolling eviction of persisted pages", n, b, err)
	}
}
