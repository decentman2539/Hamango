//go:build nativeimages

package reader

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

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
