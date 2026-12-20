//go:build nativeimages

package reader

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"strconv"
	"testing"
	"time"

	"hamango/internal/archive"
)

func TestPNGPreviewSlots(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 512, 512))); err != nil {
		t.Fatal(err)
	}
	// Misleading suffix: charge by decoded header, not archive entry name.
	path := webpBook(t, buf.Bytes())
	c := testCovers(t)
	b := newRenderBudget(8)
	c.budget = b
	// Hold each preview at the first decode reservation, after header sniffing.
	b.memory.limit, b.memory.used = 1<<24, 1<<24
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	const count = 6
	done := make(chan error, count)
	for i := range count {
		go func() {
			var err error
			if i%2 == 0 {
				_, err = c.Image(ctx, strconv.Itoa(i), path, "version", 1)
			} else {
				_, _, err = c.Preview(ctx, path, 1, strconv.Itoa(i))
			}
			done <- err
		}()
	}
	for {
		b.mu.Lock()
		decoding, queued, slots := b.memory.previews.Len(), b.cpu.previews.Len(), b.cpu.used
		b.mu.Unlock()
		if decoding+queued == count || ctx.Err() != nil {
			if decoding != count || slots != count {
				t.Errorf("got %d decoding, %d queued, %d slots; want six single-thread previews", decoding, queued, slots)
			}
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := b.run(ctx, "reading", readingPage, func() ([]byte, error) { return nil, nil }); err != nil {
		t.Errorf("reading page blocked: %v", err)
	}
	cancel()
	for range count {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("canceled preview: %v", err)
		}
	}
	if b.cpu.used != 0 || b.pending != 0 {
		t.Fatalf("leaked slots: %d, pending: %d", b.cpu.used, b.pending)
	}
}

func TestLargePNGUsesBoundedRows(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 4724, 7087))); err != nil {
		t.Fatal(err)
	}
	src := buf.Bytes()
	open := func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(src)), nil }
	b := newRenderBudget(4)
	b.memory.limit = 16 << 20
	for _, priority := range []renderPriority{foreground, readingPage} {
		out, err := b.renderImage(context.Background(), open, archive.MaxScaledPagePixels, priority, uint64(len(src)), 0)
		if err != nil {
			t.Errorf("priority %d: %v", priority, err)
			continue
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
		w, h, _ := (thumbnailOptions{}).size(4724, 7087, 0)
		if priority == readingPage {
			w, h = readingSize(4724, 7087)
		}
		if err != nil || cfg.Width != w || cfg.Height != h || b.memory.used != 0 {
			t.Errorf("got %dx%d, want %dx%d: %v, held %d", cfg.Width, cfg.Height, w, h, err, b.memory.used)
		}
	}
	if _, err := b.renderImage(context.Background(), open, archive.MaxThumbnailPixels, foreground, uint64(len(src)), 0); err == nil {
		t.Fatal("large upload accepted")
	}
	cfg := image.Config{Width: 4724, Height: 7087}
	var reserved int64
	opts := archive.DecodeOptions{Reserve: func(n int64) error { reserved = n; return nil }}
	if _, err := archive.DecodeThumbnail(bytes.NewReader(src), "png", cfg, 320, 480, opts); err != nil || reserved <= 0 || reserved > 3<<20 {
		t.Fatalf("row decode reserved %d: %v", reserved, err)
	}
	// Adam7 needs all output bins, but must honor cancellation before
	// allocating them or trying to read the first compressed row.
	header := bytes.Clone(src[:33])
	header[28] = 1
	_, err := archive.DecodeThumbnail(bytes.NewReader(header), "png", cfg, 320, 480, archive.DecodeOptions{
		Reserve: func(n int64) error { reserved = n; return context.Canceled },
	})
	if !errors.Is(err, context.Canceled) || reserved < 320*480*36 || reserved > 9<<20 {
		t.Fatalf("Adam7 reserved %d: %v", reserved, err)
	}
	// A scanline-sized budget also admits very large non-interlaced pages.
	_, err = archive.DecodeThumbnail(bytes.NewReader(src), "png", image.Config{Width: 13244, Height: 10000}, 320, 242, archive.DecodeOptions{
		Reserve: func(n int64) error { reserved = n; return context.Canceled },
	})
	if !errors.Is(err, context.Canceled) || reserved > 3<<20 {
		t.Fatalf("large PNG scanline budget %d: %v", reserved, err)
	}
	for _, tc := range []struct {
		w, h      int
		interlace byte
	}{
		{4724, 7087, 2}, {4724, 7087, 0}, {16000, 16000, 0},
	} {
		header := bytes.Clone(src[:33])
		header[28] = tc.interlace
		reserved = 0
		w, h := 320, 480
		if tc.interlace == 0 && tc.w == 4724 {
			w, h = tc.w, tc.h
		}
		_, err := archive.DecodeThumbnail(bytes.NewReader(header), "png", image.Config{Width: tc.w, Height: tc.h}, w, h, opts)
		if err == nil || reserved != 0 {
			t.Errorf("unsafe decode %+v reserved %d: %v", tc, reserved, err)
		}
	}
}
