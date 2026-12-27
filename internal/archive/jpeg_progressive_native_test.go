//go:build nativeimages

package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"testing"
	"testing/iotest"
)

func TestLargeProgressiveJPEG(t *testing.T) {
	// Constant gray, one zero-bit Huffman code per block in each scan.
	const side = 12032
	data := []byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}
	data = append(data, bytes.Repeat([]byte{1}, 64)...)
	data = append(data, 0xff, 0xc2, 0, 11, 8, side>>8, side&255, side>>8, side&255, 1, 1, 0x11, 0)
	for _, table := range []byte{0, 0x10} {
		data = append(data, 0xff, 0xc4, 0, 20, table, 1)
		data = append(data, make([]byte, 16)...)
	}
	for _, band := range [][2]byte{{0, 0}, {1, 63}} {
		data = append(data, 0xff, 0xda, 0, 8, 1, 1, 0, band[0], band[1], 0)
		data = append(data, make([]byte, side*side/64/8)...)
	}
	data = append(data, 0xff, 0xd9)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var peak int64
	denied := errors.New("excessive progressive workspace")
	opts := DecodeOptions{Size: uint64(len(data)), JPEGBox: true, Reserve: func(n int64) error {
		peak = max(peak, n)
		// Enough for the input and a 320x320 result, not the 1504x1504 IDCT frame.
		if n > 6<<20 {
			return denied
		}
		return nil
	}}
	img, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, 320, 320, opts)
	if err != nil || img.Bounds().Size() != image.Pt(320, 320) || img.At(1, 1) != (color.RGBA{128, 128, 128, 255}) {
		t.Fatalf("large progressive preview: %v", err)
	}
	if peak < int64(len(data)) {
		t.Fatal("missing row workspace reservation")
	}
	// Metadata can push the first SOS across a source refill. Above
	// the full-frame limit only a complete, replayable header is safe.
	first := bytes.Index(data, []byte{0xff, 0xda})
	for _, start := range []int{32767, 33600, 65536 - 10, 65536 - 9} {
		input := padJPEGHeader(data, start-first)
		long := opts
		long.Size = uint64(len(input))
		got, err := DecodeThumbnail(bytes.NewReader(input), "jpeg", cfg, 320, 320, long)
		if start+10 > 65536 {
			if got != nil || !errors.Is(err, ErrFullFrameLimit) {
				t.Fatalf("unbuffered header escaped frame limit: %v", err)
			}
			continue
		}
		if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, img.(*image.RGBA).Pix) {
			t.Fatalf("first SOS at %d: %v", start, err)
		}
		bad := io.MultiReader(bytes.NewReader(input), iotest.ErrReader(zip.ErrChecksum))
		if got, err := DecodeThumbnail(bad, "jpeg", cfg, 320, 320, long); got != nil || !errors.Is(err, zip.ErrChecksum) {
			t.Fatalf("lost checksum after SOS at %d: %v", start, err)
		}
	}
	opts.Size -= 2
	if _, err := DecodeThumbnail(bytes.NewReader(data[:opts.Size]), "jpeg", cfg, 320, 320, opts); !errors.Is(err, ErrFullFrameLimit) {
		t.Fatalf("incomplete scans above the full-frame limit: %v", err)
	}
	opts.Size = 0
	if _, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, 320, 320, opts); !errors.Is(err, ErrFullFrameLimit) {
		t.Fatalf("unknown input length must not fall back to a full coefficient frame: %v", err)
	}
	if _, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, side, side, opts); err == nil {
		t.Fatal("accepted full-size output")
	}

	// This frame is above the full-frame limit. Pad after EOI to vary the
	// ZIP member size independently of the pixel count and scan layout.
	padded := make([]byte, MaxEncodedImageBytes+1)
	copy(padded, data)
	opts.Size = MaxEncodedImageBytes
	src := bytes.NewReader(padded[:opts.Size])
	if _, err := DecodeThumbnail(src, "jpeg", cfg, 320, 320, opts); !errors.Is(err, denied) || peak < MaxEncodedImageBytes || src.Len() < len(padded)/2 {
		t.Fatalf("must reserve the compressed input before reading it: peak=%d left=%d err=%v", peak, src.Len(), err)
	}
	opts.Reserve = nil
	src.Reset(padded[:opts.Size])
	got, err := DecodeThumbnail(src, "jpeg", cfg, 320, 320, opts)
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, img.(*image.RGBA).Pix) {
		t.Fatalf("large compressed input: %v", err)
	}
	src.Reset(padded[:opts.Size])
	bad := io.MultiReader(src, iotest.ErrReader(zip.ErrChecksum))
	if got, err := DecodeThumbnail(bad, "jpeg", cfg, 320, 320, opts); !errors.Is(err, zip.ErrChecksum) || got != nil {
		t.Fatalf("lost ZIP checksum error: %v", err)
	}
	opts.Size++
	if _, err := DecodeThumbnail(bytes.NewReader(padded), "jpeg", cfg, 320, 320, opts); !errors.Is(err, ErrFullFrameLimit) {
		t.Fatalf("input above buffering limit should require a full frame: %v", err)
	}
}

func TestProgressivePreview(t *testing.T) {
	// Each pair shares the same quantized coefficients. The progressive
	// encoding has ten scans, with AC refinement in the last scan.
	for _, sampling := range []string{"444", "420"} {
		t.Run(sampling, func(t *testing.T) {
			read := func(suffix string) []byte {
				data, err := os.ReadFile("testdata/blocks-" + sampling + suffix + ".jpg")
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			data, reference := read(""), read("-sequential")
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			for _, scale := range []int{8, 4, 2, 1} {
				w, h := cfg.Width/scale, cfg.Height/scale
				want, err := DecodeThumbnail(bytes.NewReader(reference), "jpeg", cfg, w, h, DecodeOptions{})
				if err != nil {
					t.Fatal(err)
				}
				var cost int64
				got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{Reserve: func(n int64) error {
					cost = n
					return nil
				}})
				if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
					t.Fatalf("1/%d pixel mismatch: %v", scale, err)
				}
				if cost <= 0 || (sampling == "420" && cost != int64(cfg.Width*cfg.Height*6)) ||
					(sampling == "444" && scale == 8 && cost != int64(cfg.Width*cfg.Height)) {
					t.Fatalf("unexpected 1/%d decode estimate %d", scale, cost)
				}
			}
			cut := bytes.LastIndex(data, []byte{0xff, 0xda})
			partial := append(bytes.Clone(data[:cut+40]), 0xff, 0xd9)
			for _, scale := range []int{8, 2} {
				if _, err := DecodeThumbnail(bytes.NewReader(partial), "jpeg", cfg, cfg.Width/scale, cfg.Height/scale, DecodeOptions{}); err == nil {
					t.Fatalf("accepted damage in the final refinement scan at 1/%d", scale)
				}
			}
			busy := errors.New("canceled while waiting for memory")
			if _, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, 7, 6, DecodeOptions{Reserve: func(int64) error { return busy }}); !errors.Is(err, busy) {
				t.Fatalf("lost admission error: %v", err)
			}
		})
	}
}

func TestProgressiveGrowth(t *testing.T) {
	data, err := os.ReadFile("testdata/dense-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	busy := errors.New("no space to grow")
	_, err = DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, 16, 16, DecodeOptions{Reserve: func(n int64) error {
		// The output frame and sparse coefficients both fit, but a
		// dense coefficient store requires more than four bytes/pixel.
		if n <= int64(cfg.Width*cfg.Height)*4 {
			return nil
		}
		return busy
	}})
	if !errors.Is(err, busy) {
		t.Fatalf("dense coefficients exceeded the initial grant without asking: %v", err)
	}
}

func TestProgressiveRows(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []image.Point{{1200, 900}, {801, 601}, {470, 350}, {250, 187}} {
		want, err := TranscodeJPEG(bytes.NewReader(data), cfg, size.X, size.Y, 80, DecodeOptions{})
		if err != nil || len(want) == 0 {
			t.Fatalf("reference %v: %v", size, err)
		}
		opts := DecodeOptions{Size: uint64(len(data)), Reserve: func(cost int64) error {
			if cost > 2<<20 {
				t.Fatalf("excessive reservation at %v: %d", size, cost)
			}
			return nil
		}}
		got, err := TranscodeJPEG(bytes.NewReader(data), cfg, size.X, size.Y, 80, opts)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("row transcode changed output at %v: %v", size, err)
		}
	}
	last := bytes.LastIndex(data, []byte{0xff, 0xda})
	partial := append(bytes.Clone(data[:last+11]), 0xff, 0xd9)
	broken := DecodeOptions{Size: uint64(len(partial))}
	if got, err := TranscodeJPEG(bytes.NewReader(partial), cfg, 801, 601, 80, broken); err == nil || got != nil {
		t.Fatal("partial final scan produced a JPEG")
	}
	// A scan ending without a marker cannot be repaired by replaying
	// the same bytes with a full-frame coefficient buffer.
	for _, tail := range [][]byte{nil, {0xff}, {0xff, 0}} {
		truncated := append(bytes.Clone(data[:len(data)-2]), tail...)
		var peak int64
		opts := DecodeOptions{Size: uint64(len(truncated)), Reserve: func(n int64) error {
			peak = max(peak, n)
			return nil
		}}
		if got, err := TranscodeJPEG(bytes.NewReader(truncated), cfg, 801, 601, 80, opts); err == nil || got != nil {
			t.Fatal("transcoded an unterminated scan")
		}
		if got, err := DecodeThumbnail(bytes.NewReader(truncated), "jpeg", cfg, 250, 187, opts); err == nil || got != nil {
			t.Fatal("rendered an unterminated scan")
		}
		if peak > 2<<20 {
			t.Fatalf("unterminated scan reserved a full frame: %d bytes", peak)
		}
		bad := io.MultiReader(bytes.NewReader(truncated), iotest.ErrReader(zip.ErrChecksum))
		if got, err := DecodeThumbnail(bad, "jpeg", cfg, 250, 187, opts); !errors.Is(err, zip.ErrChecksum) || got != nil {
			t.Fatalf("unterminated scan hid a final ZIP error: %v", err)
		}
	}
	// A comment between scans must fall back without losing buffered bytes.
	comment := append(bytes.Clone(data[:last]), 0xff, 0xfe, 0, 3, 'x')
	comment = append(comment, data[last:]...)
	// A header beyond the replay window must still work when the
	// full-frame decoder is allowed. The next fill reuses the first chunk.
	long := padJPEGHeader(data, 65536)
	want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, 250, 187, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range [][]byte{data, comment, long} {
		got, err := DecodeThumbnail(bytes.NewReader(input), "jpeg", cfg, 250, 187, DecodeOptions{Size: uint64(len(input))})
		if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("wrong preview with %d input bytes: %v", len(input), err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := DecodeOptions{Size: uint64(len(data)), Context: ctx, Reserve: func(int64) error { cancel(); return nil }}
	if got, err := TranscodeJPEG(bytes.NewReader(data), cfg, 801, 601, 80, opts); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled after admission: %v", err)
	}
}

func TestProgressiveLayouts(t *testing.T) {
	for _, sampling := range []string{"422", "420", "gray"} {
		t.Run(sampling, func(t *testing.T) {
			data, err := os.ReadFile("testdata/rows-" + sampling + ".jpg")
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			// With unknown size libjpeg reads the complete frame. The row
			// decoder must match it even at a partial final MCU and at 1/8,
			// where chroma may use a different IDCT size from luminance.
			for _, scale := range []int{1, 2, 4, 8} {
				w, h := cfg.Width/scale, cfg.Height/scale
				want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{})
				if err != nil {
					t.Fatal(err)
				}
				opts := DecodeOptions{Size: uint64(len(data))}
				got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
				if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
					t.Fatalf("changed pixels at 1/%d: %v", scale, err)
				}
			}
			var peak int64
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stop := DecodeOptions{Size: uint64(len(data)), Context: ctx, Reserve: func(int64) error {
				cancel()
				return nil
			}}
			if got, err := TranscodeJPEG(bytes.NewReader(data), cfg, 800, 600, 80, stop); got != nil || !errors.Is(err, context.Canceled) {
				t.Errorf("cancellation during buffered decode: %v", err)
			}
			opts := DecodeOptions{Size: uint64(len(data)), Reserve: func(n int64) error {
				peak = max(peak, n)
				return nil
			}}
			want, err := TranscodeJPEG(bytes.NewReader(data), cfg, 800, 600, 80, DecodeOptions{})
			if err != nil || len(want) == 0 {
				t.Fatalf("missing reference: %v", err)
			}
			got, err := TranscodeJPEG(bytes.NewReader(data), cfg, 800, 600, 80, opts)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("changed transcode: %v", err)
			}
			if peak <= 0 || peak > 2<<20 {
				t.Errorf("expected row decoding within 2 MiB, reserved %d bytes", peak)
			}
			last := bytes.LastIndex(data, []byte{0xff, 0xda})
			broken := append(bytes.Clone(data[:last+11]), 0xff, 0xd9)
			opts.Size = uint64(len(broken))
			if got, err := TranscodeJPEG(bytes.NewReader(broken), cfg, 800, 600, 80, opts); got != nil || err == nil {
				t.Fatal("accepted truncated final scan")
			}
		})
	}
}

func TestProgressiveBands(t *testing.T) {
	// jpegtran of refine-444.jpg with one DC scan, then 1..5 and 6..63
	// for Cb, Cr and Y in that order, all at full precision.
	data, err := os.ReadFile("testdata/bands-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	opts := DecodeOptions{Size: uint64(len(data))}
	for _, scale := range []int{8, 4, 2, 1} {
		w, h := cfg.Width/scale, cfg.Height/scale
		want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
		if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("pixel mismatch at 1/%d: %v", scale, err)
		}
		encoded, err := EncodeJPEG(want, 85)
		if err != nil {
			t.Fatal(err)
		}
		out, err := TranscodeJPEG(bytes.NewReader(data), cfg, w, h, 85, opts)
		if err != nil || !bytes.Equal(out, encoded) {
			t.Fatalf("encoding mismatch at 1/%d: %v", scale, err)
		}
	}
	w, h := cfg.Width/8, cfg.Height/8
	r := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(zip.ErrChecksum))
	if got, err := DecodeThumbnail(r, "jpeg", cfg, w, h, opts); got != nil || !errors.Is(err, zip.ErrChecksum) {
		t.Fatalf("lost trailing checksum error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts.Context = ctx
	opts.Reserve = func(int64) error { cancel(); return nil }
	if got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation after admission: %v", err)
	}
}

func TestProgressivePreviewDefersOnlyIndependentBands(t *testing.T) {
	data, err := os.ReadFile("testdata/bands-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var check *JPEGCheck
	decode := func(r io.Reader, size, scale int) (image.Image, error) {
		return DecodeThumbnail(r, "jpeg", cfg, cfg.Width/scale, cfg.Height/scale,
			DecodeOptions{Size: uint64(size), Deferred: &check})
	}
	want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, cfg.Width/8, cfg.Height/8, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode(bytes.NewReader(data), len(data), 8)
	if err != nil || check == nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("first scan did not give the reference pixels and a pending check: %v", err)
	}
	if err := check.Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
	check.Close()
	check = nil
	for _, scale := range []int{4, 2, 1} {
		if _, err := decode(bytes.NewReader(data), len(data), scale); err != nil || check != nil {
			t.Fatalf("unexpected deferred work at 1/%d: %v", scale, err)
		}
	}
	r := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(zip.ErrChecksum))
	if got, err := decode(r, len(data), 8); !errors.Is(err, zip.ErrChecksum) || got != nil || check != nil {
		t.Fatalf("returned a preview before CRC: %v", err)
	}
	scans := bytes.Split(data, []byte{0xff, 0xc4})
	for i := len(scans) - 6; i < len(scans); i++ {
		s := scans[i]
		scans[i] = append(bytes.Clone(s[:len(s)/2]), s[len(s)-2:]...)
		bad := bytes.Join(scans, []byte{0xff, 0xc4})
		scans[i] = s
		got, err = decode(bytes.NewReader(bad), len(bad), 8)
		if err != nil || check == nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("band %d affected DC preview: %v", i, err)
		}
		clear(bad)
		if err := check.Verify(context.Background()); err == nil {
			t.Fatalf("missed truncated band %d", i)
		}
		check.Close()
		check = nil
	}
	_, err = decode(bytes.NewReader(data), len(data), 8)
	if err != nil || check == nil {
		t.Fatal(err)
	}
	defer check.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := check.Verify(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestProgressiveRefinement(t *testing.T) {
	data, err := os.ReadFile("testdata/refine-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for _, scale := range []int{2, 4, 8} {
		w, h := cfg.Width/scale, cfg.Height/scale
		var reserved int64
		opts := DecodeOptions{Reserve: func(n int64) error {
			reserved = n
			return nil
		}}
		want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
		if err != nil {
			t.Fatal(err)
		}
		reference := reserved
		opts.Size = uint64(len(data))
		got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
		if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("refinement mismatch at 1/%d: %v", scale, err)
		}
		if reserved == 0 || reserved >= reference {
			t.Fatalf("expected row decode at 1/%d, grants %d vs %d", scale, reserved, reference)
		}
		encoded, err := EncodeJPEG(want, 85)
		if err != nil {
			t.Fatal(err)
		}
		out, err := TranscodeJPEG(bytes.NewReader(data), cfg, w, h, 85, opts)
		if err != nil || !bytes.Equal(out, encoded) {
			t.Fatalf("refinement changed JPEG at 1/%d: %v", scale, err)
		}
	}
	// Unlike rows-444, this texture has nonzero coefficients and correction
	// bits. Shorten the last refinement without dropping the EOI marker.
	w, h := cfg.Width/8, cfg.Height/8
	bad := append(bytes.Clone(data[:len(data)-10]), 0xff, 0xd9)
	opts := DecodeOptions{Size: uint64(len(bad))}
	if got, err := DecodeThumbnail(bytes.NewReader(bad), "jpeg", cfg, w, h, opts); got != nil || err == nil {
		t.Fatal("accepted a short final refinement")
	}
	opts.Size = uint64(len(data))
	r := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(zip.ErrChecksum))
	if got, err := DecodeThumbnail(r, "jpeg", cfg, w, h, opts); got != nil || !errors.Is(err, zip.ErrChecksum) {
		t.Fatalf("lost checksum error after refinement: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts.Context = ctx
	opts.RowThreads = func(bool) int { cancel(); return 1 }
	if got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation after buffering scans: %v", err)
	}
}
