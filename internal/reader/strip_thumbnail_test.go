package reader

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/disintegration/imaging"
)

func TestFromIndexPreview(t *testing.T) {
	ctx := context.Background()
	b := newRenderBudget(1)
	src := image.NewRGBA(image.Rect(0, 0, 168, 1008))
	draw.Draw(src, image.Rect(0, 0, 168, 504), image.NewUniform(color.RGBA{R: 255, A: 255}), image.Point{}, draw.Src)
	draw.Draw(src, image.Rect(0, 504, 168, 1008), image.NewUniform(color.RGBA{B: 255, A: 255}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, nil); err != nil {
		t.Fatal(err)
	}
	profile := make([]byte, 160)
	binary.BigEndian.PutUint32(profile, 160)
	copy(profile[16:], "RGB XYZ ")
	copy(profile[36:], "acsp")
	icc := append([]byte("\xff\xe2\x00\xb0ICC_PROFILE\x00\x01\x01"), profile...)
	raw := bytes.Join([][]byte{buf.Bytes()[:2], icc, buf.Bytes()[2:]}, nil)
	for _, tc := range []struct {
		strip bool
		w, h  int
	}{{true, 168, 381}, {false, 80, 480}} {
		out, err := b.fromIndexPreview(ctx, raw, tc.strip, foreground)
		if err != nil || !bytes.Contains(out, icc) {
			t.Fatal("lost profile", err)
		}
		img, err := jpeg.Decode(bytes.NewReader(out))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds() != image.Rect(0, 0, tc.w, tc.h) {
			t.Fatalf("wrong preview for strip=%t: %v", tc.strip, img.Bounds())
		}
		r, _, blue, _ := img.At(20, 20).RGBA()
		r2, _, blue2, _ := img.At(20, tc.h-20).RGBA()
		if r <= blue || r2 >= blue2 {
			t.Fatal("beginning or ending missing")
		}
	}
}

func TestFromIndexPreviewLimits(t *testing.T) {
	b := newRenderBudget(2)
	ctx := context.Background()
	encode := func(w, h int) []byte {
		t.Helper()
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h)), nil); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	normal := encode(320, 480)
	long := encode(168, 1800)
	// A floating-point scale followed by truncation would yield 479.
	resized, err := b.fromIndexPreview(ctx, encode(168, 537), false, foreground)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(resized)); err != nil || cfg.Height != 480 {
		t.Fatal("shortened preview", cfg.Height, err)
	}
	for _, data := range [][]byte{normal[:len(normal)-12], encode(321, 480), encode(169, 600), encode(168, 1801)} {
		if _, err := b.fromIndexPreview(ctx, data, true, foreground); err == nil {
			t.Fatal("accepted an invalid cached image")
		}
	}
	b.memory.limit = 1 << 20
	if err := b.acquireDecode(ctx, readingPage, b.memory.limit); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	if got, err := b.fromIndexPreview(short, normal, true, foreground); err != nil || !bytes.Equal(got, normal) {
		t.Fatal("ordinary preview re-encoded", err)
	}
	if _, err := b.fromIndexPreview(short, long, true, foreground); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("long preview bypassed the decode budget", err)
	}
	b.releaseDecode(b.memory.limit)
	if _, err := b.fromIndexPreview(short, normal, false, foreground); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("served an abandoned preview", err)
	}
}

func TestIndexPreviewWorkingSize(t *testing.T) {
	b := newRenderBudget(1)
	// Exact 3:1 pages must still qualify for strip selection after resizing.
	opts := thumbnailOptions{index: true}
	if w, h, _ := opts.size(184, 552, 1); w != 168 || h != 504 {
		t.Errorf("lost strip aspect ratio: %dx%d", w, h)
	}
	path, _ := coverBook(t, image.NewGray(image.Rect(0, 0, 336, 2016)))
	for _, tc := range []struct {
		opts thumbnailOptions
		w, h int
	}{
		{thumbnailOptions{}, 80, 480},
		{thumbnailOptions{strip: true}, 168, 381},
		{thumbnailOptions{index: true}, 168, 1008},
	} {
		data, err := b.thumbnail(context.Background(), path, 1, backfill, tc.opts, nil, previewHooks{})
		if err != nil {
			t.Fatal(err)
		}
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width != tc.w || cfg.Height != tc.h {
			t.Fatalf("got %dx%d, want %dx%d: %v", cfg.Width, cfg.Height, tc.w, tc.h, err)
		}
	}
}

func TestIndexPreviewPDF(t *testing.T) {
	if _, err := exec.LookPath("pdftoppm"); err != nil {
		t.Skip("pdftoppm unavailable")
	}
	src, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	// Keep the xref offsets intact, narrowing just the first page.
	src = bytes.Replace(src, []byte("90.0 120.0 ]"), []byte("10.0 120.0 ]"), 1)
	path := filepath.Join(t.TempDir(), "strip.pdf")
	if err := os.WriteFile(path, src, 0600); err != nil {
		t.Fatal(err)
	}
	b := newRenderBudget(1)
	render := func(page int, index bool) []byte {
		t.Helper()
		data, err := b.thumbnail(context.Background(), path, page, backfill, thumbnailOptions{index: index}, nil, previewHooks{})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if !bytes.Equal(render(2, false), render(2, true)) {
		t.Fatal("ordinary PDF preview changed")
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(render(1, true))); err != nil || cfg.Width != 150 || cfg.Height != 1800 {
		t.Fatal("long PDF page lost detail", cfg, err)
	}
}

func TestStripThumbnailSubimages(t *testing.T) {
	// A subimage starts away from (0,0), and rows include unrelated pixels.
	// Compare each path to a standalone copy of the same displayed pixels.
	for _, ratio := range []int{3, 9, 16} {
		rect := image.Rect(7, 11, 39, 11+32*ratio)
		for _, alpha := range []uint8{255, 128} {
			rgba := image.NewRGBA(rect.Inset(-7))
			straight := image.NewNRGBA(rgba.Rect)
			for y := rect.Min.Y; y < rect.Max.Y; y++ {
				for x := rect.Min.X; x < rect.Max.X; x++ {
					c := color.NRGBA{uint8(x * 7), uint8(y), uint8(y / 3), alpha}
					rgba.Set(x, y, c)
					straight.SetNRGBA(x, y, c)
				}
			}
			for _, src := range []image.Image{rgba.SubImage(rect), straight.SubImage(rect)} {
				before := imaging.Clone(src)
				want := stripThumbnail(imaging.Clone(src)).(*image.NRGBA)
				got := stripThumbnail(src).(*image.NRGBA)
				if got.Rect != want.Rect || !bytes.Equal(got.Pix, want.Pix) || !bytes.Equal(before.Pix, imaging.Clone(src).Pix) {
					t.Fatalf("crop or source changed: %T ratio=%d alpha=%d", src, ratio, alpha)
				}
			}
		}
	}
}
