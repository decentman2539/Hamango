//go:build nativeimages

package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"mangagopher/internal/archive"
)

func TestRotatedJPEGWaitsBeforeAllocatingFrame(t *testing.T) {
	var img bytes.Buffer
	if err := jpeg.Encode(&img, image.NewGray(image.Rect(0, 0, 1200, 1800)), nil); err != nil {
		t.Fatal(err)
	}
	// EXIF orientation 6 forces the RGBA rotation path.
	header := []byte{0xff, 0xd8, 0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0,
		'I', 'I', 42, 0, 8, 0, 0, 0, 1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0}
	data := append(header, img.Bytes()[2:]...)
	if archive.JPEGOrientation(bytes.NewReader(data)) != 6 {
		t.Fatal("invalid orientation fixture")
	}
	open := func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
	b := newRenderBudget(32)
	b.memory.limit = 144 << 20
	b.memory.used = b.memory.limit
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := b.renderImage(ctx, open, archive.MaxScaledPagePixels, readingPage, uint64(len(data)), 0)
	runtime.ReadMemStats(&after)
	if allocated := after.TotalAlloc - before.TotalAlloc; !errors.Is(err, context.DeadlineExceeded) || allocated >= 4<<20 {
		t.Fatalf("waiting for rotation allocated %d bytes: %v", allocated, err)
	}
	b.releaseDecode(b.memory.limit)
	got, err := b.renderImage(context.Background(), open, archive.MaxScaledPagePixels, readingPage, uint64(len(data)), 0)
	cfg, decodeErr := jpeg.DecodeConfig(bytes.NewReader(got))
	if err != nil || decodeErr != nil || cfg.Width != 1800 || cfg.Height != 1200 || b.memory.used != 0 {
		t.Fatalf("rotated page %dx%d: %v, %v", cfg.Width, cfg.Height, err, decodeErr)
	}
}

func TestUnknownWebPIncludesInput(t *testing.T) {
	data, err := archive.EncodeWebP(image.NewNRGBA(image.Rect(0, 0, 320, 240)))
	if err != nil {
		t.Fatal(err)
	}
	open := func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
	b := newRenderBudget(32)
	b.memory.limit, b.memory.used = 32<<20, 16<<20
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := b.renderImage(ctx, open, archive.MaxThumbnailPixels, foreground, 0, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unknown WebP skipped input budget: %v", err)
	}
	if _, err := b.renderImage(context.Background(), open, archive.MaxThumbnailPixels, foreground, uint64(len(data)), 0); err != nil {
		t.Fatal(err)
	}
}

func TestDenseJPEGReleasesBeforeRetry(t *testing.T) {
	data, err := os.ReadFile("../archive/testdata/dense-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	b := newRenderBudget(2)
	b.memory.limit = 8 << 10
	const other = 4 << 10
	if err := b.acquireDecode(ctx, foreground, other); err != nil {
		t.Fatal(err)
	}
	// The sparse grant fits alongside the other decoder. The dense
	// reservation cannot fit until both partial grants are released.
	opens := 0
	open := func() (io.ReadCloser, error) {
		opens++
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	go func() {
		for {
			b.mu.Lock()
			waiting := b.memory.previews.Len() > 0 && b.memory.used == other
			b.mu.Unlock()
			if waiting || ctx.Err() != nil {
				b.releaseDecode(other)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	got, err := b.renderImage(ctx, open, archive.MaxScaledPagePixels, foreground, uint64(len(data)), 0)
	if err != nil || opens != 2 || b.memory.used != 0 {
		t.Fatalf("dense retry failed: %v after %d opens, %d bytes held", err, opens, b.memory.used)
	}
	want, err := b.renderImage(ctx, open, archive.MaxScaledPagePixels, foreground, uint64(len(data)), 0)
	if err != nil || !bytes.Equal(got, want) || opens != 3 {
		t.Fatalf("exclusive decode differs: %v, %d opens", err, opens)
	}
}

func TestProgressiveRowsShareBudget(t *testing.T) {
	data, err := os.ReadFile("../archive/testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	open := func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
	b := newRenderBudget(2)
	want, err := b.renderImage(context.Background(), open, archive.MaxScaledPagePixels, readingPage, 0, 0)
	if err != nil || len(want) == 0 {
		t.Fatal("reference transcode", err)
	}
	// A concurrent reader has left 27 MiB: 24 MiB for the reading
	// workspace and 3 MiB for compressed input and coefficient rows.
	b.memory.limit = 32 << 20
	b.memory.used = 5 << 20
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := b.renderImage(ctx, open, archive.MaxScaledPagePixels, readingPage, uint64(len(data)), 0)
	if err != nil || !bytes.Equal(got, want) || b.memory.used != 5<<20 {
		t.Fatalf("cannot share decoder budget: %v, held %d", err, b.memory.used)
	}
}

func TestLargeSingleScanJPEGPreview(t *testing.T) {
	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 8520, 12118)), nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "large.cbz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z := zip.NewWriter(f)
	w, err := z.Create("page.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := testCovers(t)
	if _, err := c.UploadThumbnail(ctx, data.Bytes()); !errors.Is(err, ErrInvalidCover) {
		t.Fatalf("oversized upload accepted: %v", err)
	}
	thumb, err := c.Preview(ctx, path, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(thumb))
	if err != nil || cfg.Width != 320 || cfg.Height != 455 {
		t.Fatalf("wrong preview %dx%d: %v", cfg.Width, cfg.Height, err)
	}
}
