package reader

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

// A 16x8 half-transparent blue VP8 frame at (4,2), followed by an opaque
// frame at the origin. Odd-length metadata exercises RIFF padding.
func animatedWebP(t *testing.T) []byte {
	t.Helper()
	chunk := func(tag string, data []byte) []byte {
		b := binary.LittleEndian.AppendUint32([]byte(tag), uint32(len(data)))
		b = append(b, data...)
		if len(data)%2 != 0 {
			b = append(b, 0)
		}
		return b
	}
	still, err := base64.StdEncoding.DecodeString("UklGRl4AAABXRUJQVlA4WAoAAAAQAAAADwAABwAAQUxQSAoAAAABB1DAiAhERP8DVlA4IC4AAACQAQCdASoQAAgAAUAmJaACdLoAA5gA/vrv7/+jjf/Rxv/o43/pcH8bss4bpAAA")
	if err != nil {
		t.Fatal(err)
	}
	frame := []byte{2, 0, 0, 1, 0, 0, 15, 0, 0, 7, 0, 0, 100, 0, 0, 2}
	body := append([]byte("WEBP"), chunk("VP8X", []byte{18, 0, 0, 0, 23, 0, 0, 15, 0, 0})...)
	body = append(body, chunk("ANIM", make([]byte, 6))...)
	body = append(body, chunk("meta", []byte{1})...)
	body = append(body, chunk("ANMF", append(frame, still[30:]...))...)
	frame[0], frame[3] = 0, 0
	body = append(body, chunk("ANMF", append(frame, still[48:]...))...)
	return chunk("RIFF", body)
}

func TestAnimatedWebPVariants(t *testing.T) {
	data := animatedWebP(t)
	ctx := context.Background()
	c := testCovers(t)
	path := webpBook(t, data)
	for _, op := range []string{"cover", "preview", "upload", "png"} {
		t.Run(op, func(t *testing.T) {
			var got []byte
			var err error
			switch op {
			case "cover":
				got, err = c.Image(ctx, "sample", path, "v1", 1)
			case "preview":
				got, _, err = c.Preview(ctx, path, 1, "p1")
			case "upload":
				got, err = c.UploadThumbnail(ctx, data)
			case "png":
				var r io.ReadCloser
				r, err = c.PNGPage(ctx, path, 1, "png")
				if err == nil {
					got, err = io.ReadAll(r)
					r.Close()
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			var img image.Image
			if op == "png" {
				img, err = png.Decode(bytes.NewReader(got))
			} else {
				img, err = jpeg.Decode(bytes.NewReader(got))
			}
			if err != nil {
				t.Fatal(err)
			}
			want := image.Pt(24, 16)
			if op == "cover" {
				// The automatic cover is the left panel of the spread.
				want.X = 12
				full, err := c.FirstPreview(ctx, "sample", path, "v1")
				if err != nil {
					t.Fatal(err)
				}
				cfg, err := jpeg.DecodeConfig(bytes.NewReader(full))
				if err != nil || cfg.Width != 24 || cfg.Height != 16 {
					t.Fatalf("first preview %dx%d: %v", cfg.Width, cfg.Height, err)
				}
			}
			if img.Bounds().Size() != want {
				t.Fatalf("canvas %v, want %v", img.Bounds(), want)
			}
			_, _, edge, a0 := img.At(0, 0).RGBA()
			_, _, blue, a := img.At(10, 6).RGBA()
			if blue < 26000 || edge > 6000 || op == "png" && (a0 != 0 || a < 31500 || a > 34000) {
				t.Fatalf("edge=%d/%d center=%d/%d", edge, a0, blue, a)
			}
		})
	}
	if got, err := readTestImage(c, ctx, path, 1, "read"); err != nil || got != nil {
		t.Fatalf("animated original replaced: %v", err)
	}
	r, kind, err := archive.OpenPage(ctx, path, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	if err != nil || kind != "image/webp" || !bytes.Equal(got, data) {
		t.Fatalf("original page %q changed: %v", kind, err)
	}
}

func TestAnimatedWebPLossless(t *testing.T) {
	// Replace the first frame with a solid 16x8 VP8L covering its canvas.
	lossless, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvD8ABAAfQwX41q/+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	data := animatedWebP(t)
	first := bytes.Index(data, []byte("ANMF"))
	second := first + 8 + int(binary.LittleEndian.Uint32(data[first+4:]))
	data[24], data[27], data[first+8], data[first+11] = 15, 7, 0, 0
	data = append(append(data[:first+24], lossless[12:]...), data[second:]...)
	binary.LittleEndian.PutUint32(data[first+4:], uint32(16+len(lossless)-12))
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	img, err := archive.DecodeWebP(bytes.NewReader(data), 16, 8, archive.DecodeOptions{Size: uint64(len(data))})
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Size() != image.Pt(16, 8) {
		t.Fatal(img.Bounds())
	}
}

func TestAnimatedWebPBackfillFailure(t *testing.T) {
	data := animatedWebP(t)
	data[bytes.Index(data, []byte("ANMF"))+8] = 255
	c := testCovers(t)
	path := webpBook(t, data)
	var out bytes.Buffer
	stop := obs.Start(&out, "info")
	_, err := c.WarmCover(context.Background(), "test-id", path, "v1", 1)
	stop()
	if err == nil || !bytes.Contains(out.Bytes(), []byte(`"book_id":"test-id"`)) || !bytes.Contains(out.Bytes(), []byte(`"page":1`)) ||
		!bytes.Contains(out.Bytes(), []byte(`"error":"invalid WebP animation"`)) || bytes.Contains(out.Bytes(), []byte(path)) {
		t.Fatalf("backfill error %v: %s", err, out.String())
	}
}

func webpBook(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sample.cbz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	entry, err := z.Create("1.webp")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLargeWebPPreview(t *testing.T) {
	// cwebp -s 6400 5010 on a solid YUV420 plane, compressed to keep the fixture small.
	compressed, err := base64.StdEncoding.DecodeString("eNrtyTErhHEAwOE/ExbFdK5057qUT8BAcrncQNcNblYWuu7qTQyysvJaGZQPoBsu03U2Bh8Aw6UsBmFxg7pj8B1u8PymXz2lQj4ft0MoLy8V14uzqcPf/9ieOB+YCYl4fOFk5WI1e5mZSg2Fq7Hhrerz3kZyceT+8TOKJr83X+a/7m73306PO0/T6ffGWq5dOTtqPsyNHtQxxhhjjDHGGGOMMcYYY4wxxhhjjDHGGGOMMcYYY4wxxhhjjDHGGGOMMcYYY4wxxhhjjDHGGGOMMcYYY4wxxhhjjDHGGGOMMcYYY4wxxhhjjDHGGGOMMcYYY4wxxhhjjDHGGGOMMcYYY4wxxhhjjDHGGGOMMcYYY4wxxhhjjDHGGGOMcb+4FkK3l7vpxq9RslfYue60wl+Du0GSJEnSv+wHBWxQXw==")
	if err != nil {
		t.Fatal(err)
	}
	r, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c := testCovers(t)
	path := webpBook(t, data)
	if _, err := c.UploadThumbnail(ctx, data); !errors.Is(err, ErrInvalidCover) {
		t.Fatal("oversized upload accepted", err)
	}
	if _, err := c.PNGPage(ctx, path, 1, "png"); !errors.Is(err, ErrPageConversion) {
		t.Fatal("oversized PNG conversion accepted", err)
	}
	got, _, err := c.Preview(ctx, path, 1, "preview")
	if archive.MaxScaledPagePixels == archive.MaxThumbnailPixels {
		if err == nil {
			t.Fatal("portable decoder attempted full-size image")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(got))
	if err != nil || cfg.Width != 320 || cfg.Height != 250 {
		t.Fatalf("preview %dx%d: %v", cfg.Width, cfg.Height, err)
	}
}

func TestLargeLosslessWebPPreview(t *testing.T) {
	// cwebp -lossless -m 0 on a solid 4500x7200 YUV420 plane.
	data, err := base64.StdEncoding.DecodeString("UklGRh4AAABXRUJQVlA4TBEAAAAvk9EHBwfQjvbWoP+BiOh/AAA=")
	if err != nil {
		t.Fatal(err)
	}
	path := webpBook(t, data)
	c := testCovers(t)
	ctx := context.Background()
	if _, err := c.UploadThumbnail(ctx, data); !errors.Is(err, ErrInvalidCover) {
		t.Fatal("accepted oversized upload", err)
	}
	if _, err := c.PNGPage(ctx, path, 1, "png"); !errors.Is(err, ErrPageConversion) {
		t.Fatal("accepted full-size conversion", err)
	}
	// A render can usually run alone over budget, but a large lossless
	// frame must fit even when it has the entire budget to itself.
	c.budget.memory.limit = 128 << 20
	if _, _, err := c.Preview(ctx, path, 1, "p"); !errors.Is(err, archive.ErrFullFrameLimit) || c.budget.memory.used != 0 {
		t.Fatal("expected bounded rejection", err, c.budget.memory.used)
	}
	c.budget.memory.limit = 256 << 20
	window := c.IndexPreviews("id", path, "v", "stamp")
	defer window.Close()
	index, err := window.Page(ctx, 1)
	if archive.MaxScaledPagePixels == archive.MaxThumbnailPixels {
		if !errors.Is(err, archive.ErrFullFrameLimit) {
			t.Fatal("portable decoder attempted large lossless frame", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	// These bounds apply even with an idle renderer and a large budget.
	reject := archive.DecodeOptions{LargeWebP: func() error {
		t.Fatal("admitted an oversized frame")
		return nil
	}}
	if _, err := archive.DecodeWebP(bytes.NewReader(data), 1801, 1200, reject); !errors.Is(err, archive.ErrFullFrameLimit) {
		t.Fatal("accepted a large output", err)
	}
	big := bytes.Clone(data)
	binary.LittleEndian.PutUint32(big[21:], (8192-1)|((8192-1)<<14))
	if _, err := archive.DecodeWebP(bytes.NewReader(big), 320, 320, reject); !errors.Is(err, archive.ErrFullFrameLimit) {
		t.Fatal("accepted an oversized lossless source", err)
	}
	img, err := jpeg.Decode(bytes.NewReader(index))
	if err != nil || img.Bounds().Size() != image.Pt(300, 480) {
		t.Fatal("expected a reduced index preview", err)
	}
	r, g, b, _ := img.At(150, 240).RGBA()
	if r < 35000 || g > 16000 || b > 16000 {
		t.Fatal("unexpected scaled color", r, g, b)
	}
	c.budget.memory.limit = 0
	// An abandoned request must leave the next preview able to proceed.
	c.budget.largeWebP.used = 1
	waiting, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, _, err := c.Preview(waiting, path, 1, "p"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("preview did not wait for the lossless decoder", err)
	}
	c.budget.largeWebP.release(1)
	page, _, err := c.Preview(ctx, path, 1, "p")
	if err != nil || !bytes.Equal(index, page) || c.budget.largeWebP.used != 0 {
		t.Fatal("foreground and background differ", err)
	}
	if _, err := c.Image(ctx, "id", path, "v", 1); err != nil {
		t.Fatal(err)
	}
	first, err := c.FirstPreview(ctx, "id", path, "v")
	if err != nil || !bytes.Equal(first, page) {
		t.Fatal("cover did not preserve the reduced page", err)
	}
}

func TestAnimatedWebPValidation(t *testing.T) {
	data := animatedWebP(t)
	first := bytes.Index(data, []byte("ANMF"))
	for _, at := range []int{first + 8, first + 14, first + 7, bytes.Index(data, []byte("ALPH")) + 7, bytes.Index(data, []byte("ANIM"))} {
		bad := bytes.Clone(data)
		bad[at] = 255
		if _, err := archive.DecodeWebP(bytes.NewReader(bad), 12, 8, archive.DecodeOptions{}); err == nil {
			t.Fatalf("accepted malformed frame at %d", at)
		}
	}
	bad := bytes.Clone(data)
	bad[first+14]-- // still inside the canvas, but different from the actual VP8 width
	if _, err := archive.DecodeWebP(bytes.NewReader(bad), 12, 8, archive.DecodeOptions{}); err == nil {
		t.Fatal("accepted inconsistent bitstream width")
	}
	img, err := archive.DecodeWebP(bytes.NewReader(data), 12, 8, archive.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, edge := img.At(1, 1).RGBA()
	_, _, _, center := img.At(2, 1).RGBA()
	if img.Bounds().Size() != image.Pt(12, 8) || edge != 0 || center < 31500 || center > 34000 {
		t.Fatalf("scaled frame: %v, alpha %d/%d", img.Bounds(), edge, center)
	}
	if _, err := archive.DecodeWebP(bytes.NewReader(data[:len(data)-1]), 12, 8, archive.DecodeOptions{}); err == nil {
		t.Fatal("accepted truncated animation")
	}
	badCRC := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(zip.ErrChecksum))
	if _, err := archive.DecodeWebP(badCRC, 12, 8, archive.DecodeOptions{Size: uint64(len(data))}); !errors.Is(err, zip.ErrChecksum) {
		t.Fatalf("lost archive error: %v", err)
	}
}
