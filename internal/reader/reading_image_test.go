package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func readTestImage(c *Covers, ctx context.Context, path string, n int, version string) ([]byte, error) {
	page := ReadingPage{Path: path, Number: n}
	defer page.Close()
	return c.ReadingImage(ctx, &page, version)
}

func TestSmallReadingPageSkipsBusyRenderer(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if data, err := readTestImage(c, ctx, "testdata/jpeg-orientation.cbz", 1, "small"); err != nil || data != nil {
		t.Fatalf("expected immediate original fallback while renderer is full, got %d bytes and %v", len(data), err)
	}
}

func pngChunk(kind string, payload []byte) []byte {
	buf := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	buf = append(buf, kind...)
	buf = append(buf, payload...)
	return binary.BigEndian.AppendUint32(buf, crc32.ChecksumIEEE(buf[4:]))
}

func TestReadingPNGWithLongMetadata(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 1600, 2000))
	rand.New(rand.NewSource(77)).Read(img.Pix)
	var src bytes.Buffer
	if err := png.Encode(&src, img); err != nil {
		t.Fatal(err)
	}
	text := func(n int) []byte {
		return pngChunk("iTXt", append([]byte("Description\x00\x00\x00\x00\x00"), bytes.Repeat([]byte("a"), n)...))
	}
	path := filepath.Join(t.TempDir(), "scan.cbz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for i, extra := range [][]byte{nil, pngChunk("acTL", []byte{0, 0, 0, 2, 0, 0, 0, 0}), pngChunk("tRNS", []byte{0, 0}), text(65536)} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%d.png", i+1), Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bytes.Join([][]byte{src.Bytes()[:33], text(4600), extra, src.Bytes()[33:]}, nil)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	c := testCovers(t)
	for n := 1; n <= 4; n++ {
		data, err := readTestImage(c, context.Background(), path, n, "")
		if err != nil || n != 1 && data != nil {
			t.Fatalf("page %d: %d bytes, %v", n, len(data), err)
		}
		if n == 1 {
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil || cfg.Width != 1200 || cfg.Height != 1500 || len(data) >= src.Len()*4/5 {
				t.Fatalf("static PNG %d -> %d bytes: %+v, %v", src.Len(), len(data), cfg, err)
			}
			t.Logf("static PNG %d -> %d bytes", src.Len()+len(text(4600)), len(data))
		}
	}
}

func TestReadingCache(t *testing.T) {
	c := testCovers(t)
	var pngData bytes.Buffer
	img := image.NewGray(image.Rect(0, 0, 1800, 1200))
	rand.New(rand.NewSource(44)).Read(img.Pix)
	if err := png.Encode(&pngData, img); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test.cbz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"1.png", "2.gif", "3.jpg", "4.png", "5.png"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		data := pngData.Bytes()
		switch name {
		case "2.gif":
			data = bytes.Repeat([]byte("GIF89a"), 50000)
		case "3.jpg":
			data = bytes.Repeat([]byte("bad"), 100000)
		case "4.png":
			data = append(append(bytes.Clone(data[:33]), []byte("\x00\x00\x00\x08acTL0123456789ab")...), data[33:]...)
		case "5.png":
			data = append(append(bytes.Clone(data[:33]), []byte("\x00\x00\x00\x02tRNS012345")...), data[33:]...)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data, err := readTestImage(c, ctx, path, 1, "a")
	cfg, decodeErr := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || decodeErr != nil || cfg.Width != 1800 || cfg.Height != 1200 {
		t.Fatalf("%+v: %v, %v", cfg, err, decodeErr)
	}
	for page := 2; page <= 5; page++ {
		if data, _ := readTestImage(c, ctx, path, page, ""); data != nil {
			t.Fatalf("unexpected conversion of page %d", page)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	hit, err := readTestImage(c, ctx, path, 1, "a")
	if err != nil || !bytes.Equal(hit, data) {
		t.Fatalf("cache missed: %v", err)
	}
	if miss, _ := readTestImage(c, ctx, path, 1, "b"); miss != nil {
		t.Fatal("file version not checked")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := readTestImage(c, canceled, path, 1, "a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("unexpected error %v", err)
	}
}

func TestReadingCacheBounds(t *testing.T) {
	var cache readingCache
	cache.put("a", make([]byte, 3<<20))
	cache.put("b", make([]byte, 3<<20))
	if _, ok := cache.get("a"); !ok {
		t.Fatal("premature eviction")
	}
	cache.put("c", make([]byte, 3<<20))
	if _, ok := cache.get("b"); ok {
		t.Fatal("least recently used image retained")
	}
	if _, ok := cache.get("a"); !ok {
		t.Fatal("hot image evicted")
	}
	for i := range 4000 {
		cache.put(fmt.Sprint(i), nil)
	}
	if data, ok := cache.get("0"); !ok || data != nil {
		t.Fatal("lost original decision during a long volume")
	}
	if data, ok := cache.get("c"); !ok || len(data) == 0 {
		t.Fatal("original decisions displaced a converted page")
	}
	for i := 4000; i < 9000; i++ {
		cache.put(fmt.Sprint(i), nil)
	}
	if _, ok := cache.get("0"); ok {
		t.Fatal("unbounded original decisions")
	}
	if _, ok := cache.get("8999"); !ok {
		t.Fatal("lost latest original decision")
	}
}

func TestMemoryCacheAccountsForEvictionAndClear(t *testing.T) {
	c := &Covers{}
	c.cards.put("cover", make([]byte, 1, 1024))
	c.reading.put("first", make([]byte, 5<<20))
	c.reading.put("second", make([]byte, 4<<20))
	c.reading.put("second", make([]byte, 1024))
	c.reading.put("original", nil)
	if got := c.MemoryCache(); got.CardBytes != 1024 || got.PageBytes != 4<<20 {
		t.Fatalf("expected retained encoded buffers only, got %+v", got)
	}
	c.clearPageMemory()
	if got := c.MemoryCache(); got.CardBytes != 1024 || got.PageBytes != 0 {
		t.Fatalf("clearing pages should retain only the cover buffer, got %+v", got)
	}
}

func TestReadingCacheRestart(t *testing.T) {
	c := testCovers(t)
	path := filepath.Join(t.TempDir(), "large.cbz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	page, err := z.Create("1.png")
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewGray(image.Rect(0, 0, 1200, 1000))
	rand.New(rand.NewSource(42)).Read(img.Pix)
	if err := png.Encode(page, img); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(z.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	ctx := WithCacheBook(context.Background(), "reading-book")
	want, err := readTestImage(c, ctx, path, 1, "first")
	if err != nil || len(want) == 0 {
		t.Fatalf("initial conversion: %v", err)
	}
	var id string
	if err := c.reads.QueryRow("SELECT book_id FROM reading_images WHERE version='first'").Scan(&id); err != nil || id != "reading-book" {
		t.Fatalf("reading cache owner: %q, %v", id, err)
	}
	c.clearPageMemory()
	if _, ok := c.reading.get("first"); ok {
		t.Fatal("retained in-memory reading copy after clearing")
	}
	restarted, err := NewCovers(c.db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { restarted.Close() })
	restarted.budget = newRenderBudget(0)
	for _, version := range []string{"first", "replaced", ""} {
		short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		got, err := readTestImage(restarted, short, path, 1, version)
		cancel()
		if version == "first" {
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("cached page queued behind a decoder: %v", err)
			}
		} else if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stale hit for %q: %v", version, err)
		}
	}
	if _, err := c.cache.Exec("DROP TABLE reading_images"); err != nil {
		t.Fatal(err)
	}
	if got, err := readTestImage(c, ctx, path, 1, "new"); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("broken cache prevented delivery: %v", err)
	}
}
