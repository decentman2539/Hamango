package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSmallReadingPageSkipsBusyRenderer(t *testing.T) {
	c := testCovers(t)
	c.budget = newRenderBudget(1)
	c.budget.slots <- struct{}{}
	defer func() { <-c.budget.slots }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if data, err := c.ReadingImage(ctx, "testdata/jpeg-orientation.cbz", 1, "small"); err != nil || data != nil {
		t.Fatalf("expected immediate original fallback while renderer is full, got %d bytes and %v", len(data), err)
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
	data, err := c.ReadingImage(ctx, path, 1, "a")
	cfg, decodeErr := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || decodeErr != nil || cfg.Width != 1800 || cfg.Height != 1200 {
		t.Fatalf("%+v: %v, %v", cfg, err, decodeErr)
	}
	for page := 2; page <= 5; page++ {
		if data, _ := c.ReadingImage(ctx, path, page, ""); data != nil {
			t.Fatalf("unexpected conversion of page %d", page)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	hit, err := c.ReadingImage(ctx, path, 1, "a")
	if err != nil || !bytes.Equal(hit, data) {
		t.Fatalf("cache missed: %v", err)
	}
	if miss, _ := c.ReadingImage(ctx, path, 1, "b"); miss != nil {
		t.Fatal("file version not checked")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.ReadingImage(canceled, path, 1, "a"); !errors.Is(err, context.Canceled) {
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
	for i := 0; i < 64; i++ {
		cache.put(string(rune(i)), nil)
	}
	if _, ok := cache.get("c"); ok {
		t.Fatal("negative entries not bounded")
	}
}
