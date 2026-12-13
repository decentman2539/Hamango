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
	"testing"
	"time"

	"mangagopher/internal/archive"
)

func TestDenseJPEGReleasesBeforeRetry(t *testing.T) {
	data, err := os.ReadFile("../archive/testdata/dense-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	b := newRenderBudget(2)
	b.decodeBytes = 8 << 10
	const other = 4 << 10
	if err := b.acquireDecode(ctx, other); err != nil {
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
			waiting := b.decodeReady != nil && b.decodeUsed == other
			b.mu.Unlock()
			if waiting || ctx.Err() != nil {
				b.releaseDecode(other)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	got, err := b.renderImage(ctx, open, archive.MaxPageJPEGPixels, foreground, uint64(len(data)))
	if err != nil || opens != 2 || b.decodeUsed != 0 {
		t.Fatalf("dense retry failed: %v after %d opens, %d bytes held", err, opens, b.decodeUsed)
	}
	want, err := b.renderImage(ctx, open, archive.MaxPageJPEGPixels, foreground, uint64(len(data)))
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
	want, err := b.renderImage(context.Background(), open, archive.MaxPageJPEGPixels, readingPage, 0)
	if err != nil || len(want) == 0 {
		t.Fatal("reference transcode", err)
	}
	// A concurrent reader has left 27 MiB: 24 MiB for the reading
	// workspace and 3 MiB for compressed input and coefficient rows.
	b.decodeBytes = 32 << 20
	b.decodeUsed = 5 << 20
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got, err := b.renderImage(ctx, open, archive.MaxPageJPEGPixels, readingPage, uint64(len(data)))
	if err != nil || !bytes.Equal(got, want) || b.decodeUsed != 5<<20 {
		t.Fatalf("cannot share decoder budget: %v, held %d", err, b.decodeUsed)
	}
}

func TestLargeSingleScanJPEGPreview(t *testing.T) {
	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 6000, 5600)), nil); err != nil {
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
	if err != nil || cfg.Width != 320 || cfg.Height != 298 {
		t.Fatalf("wrong preview %dx%d: %v", cfg.Width, cfg.Height, err)
	}
}
