//go:build nativeimages

package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math/rand"
	"os"
	"slices"
	"testing"
	"testing/iotest"

	"github.com/disintegration/imaging"
)

func TestUnusualJPEGComponents(t *testing.T) {
	// Constant 8x8 image. One MCU with zero-valued DC and EOB symbols.
	for _, components := range [][]byte{
		{1, 0x22, 0, 2, 0x11, 0, 3, 0x22, 0},
		{'C', 0x11, 0, 'M', 0x11, 0, 'Y', 0x11, 0, 'K', 0x11, 0},
	} {
		n := byte(len(components) / 3)
		data := []byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}
		data = append(data, bytes.Repeat([]byte{1}, 64)...)
		data = append(data, 0xff, 0xc0, 0, 8+3*n, 8, 0, 8, 0, 8, n)
		data = append(data, components...)
		for _, table := range []byte{0, 0x10} {
			data = append(data, 0xff, 0xc4, 0, 20, table, 1)
			data = append(data, make([]byte, 16)...)
		}
		data = append(data, 0xff, 0xda, 0, 6+2*n, n)
		for i := 0; i < len(components); i += 3 {
			data = append(data, components[i], 0)
		}
		data = append(data, 0, 63, 0, 0)
		want := uint8(64)
		if n == 3 {
			data = append(data, 0, 0x3f)
			want = 128
		}
		data = append(data, 0xff, 0xd9)
		cfg, format, _, _, err := ImageHeader(bufio.NewReader(bytes.NewReader(data)))
		if err != nil {
			t.Errorf("%d components: %v", n, err)
			continue
		}
		img, err := DecodeThumbnail(bytes.NewReader(data), format, cfg, 8, 8, DecodeOptions{})
		if err != nil || img.At(0, 0) != (color.RGBA{want, want, want, 255}) {
			t.Errorf("%d components: %v", n, err)
		}
	}
}

func padJPEGHeader(data []byte, n int) []byte {
	app := make([]byte, n)
	app[0], app[1] = 0xff, 0xe3
	binary.BigEndian.PutUint16(app[2:], uint16(n-2))
	return bytes.Join([][]byte{data[:2], app, data[2:]}, nil)
}

func TestJPEGFinalResize(t *testing.T) {
	data, err := os.ReadFile("testdata/blocks-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Compare the streamed resize with the previous two-pass box filter.
	// Include shared boundary pixels, one-axis resizing and odd dimensions.
	full, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, cfg.Width, cfg.Height, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []image.Point{{38, 33}, {57, 30}, {29, 49}, {49, 48}} {
		want := imaging.Resize(full, size.X, size.Y, imaging.Box)
		got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, size.X, size.Y, DecodeOptions{})
		if err != nil || got.Bounds().Size() != size || !bytes.Equal(got.(*image.RGBA).Pix, want.Pix) {
			t.Fatalf("wrong streamed pixels at %v: %v", size, err)
		}
	}
}

func TestJPEGWideBox(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-420.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// At 1/8 the odd source dimensions give 201x181. Include shared
	// boundaries (201/67), mixed widths and both ends of the ring.
	for _, size := range []image.Point{{67, 59}, {34, 31}, {71, 180}, {200, 37}, {98, 89}} {
		opts := DecodeOptions{Size: uint64(len(data))}
		ref, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, size.X, size.Y, opts)
		if err != nil || ref.Bounds().Size() != image.Pt(201, 181) {
			t.Fatalf("expected original IDCT frame for %v: %v", size, err)
		}
		want := imaging.Resize(ref, size.X, size.Y, imaging.Box)
		opts.JPEGBox = true
		var frame int64
		opts.Reserve = func(n int64) error {
			if frame == 0 {
				frame = n
			}
			return nil
		}
		got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, size.X, size.Y, opts)
		if err != nil || frame != int64(size.X*size.Y*4) || got.Bounds().Size() != size ||
			!bytes.Equal(got.(*image.RGBA).Pix, want.Pix) {
			t.Fatalf("wrong box reduction at %v, reserved %d: %v", size, frame, err)
		}
	}
	// A wider box may have inexact weights; let the caller finish both axes.
	got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, 33, 31, DecodeOptions{JPEGBox: true})
	if err != nil || got.Bounds().Size() != image.Pt(201, 181) {
		t.Fatalf("expected caller resize above 6:1: %v", err)
	}
}

// jpegtran -restart 1, so the two inputs have identical coefficients.
func TestRestartRowPreview(t *testing.T) {
	read := func(name string) []byte {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	data := read("restart-444.jpg")
	plain := read("blocks-444-sequential.jpg")
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	decode := func(data []byte, w, h int) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{Size: uint64(len(data))})
	}
	for _, size := range []image.Point{{7, 6}, {4, 4}, {14, 12}} {
		want, err := decode(plain, size.X, size.Y)
		if err != nil {
			t.Fatal(err)
		}
		got, err := decode(data, size.X, size.Y)
		if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("%v restart changed pixels: %v", size, err)
		}
	}
	i := bytes.Index(data, []byte{0xff, 0xd0})
	if i < 16 {
		t.Fatal("missing restart marker")
	}
	// Insert an APP segment so FF and the restart number land in
	// different source fills, and a comment between the last row and EOI.
	padded := padJPEGHeader(data, 32767-i)
	padded = slices.Insert(padded, len(padded)-2, 0xff, 0xfe, 0, 3, 'x')
	want, err := decode(plain, 7, 6)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode(padded, 7, 6)
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("split restart changed pixels: %v", err)
	}
	for name, bad := range map[string][]byte{
		"extra row data":   slices.Insert(bytes.Clone(data), i, 0),
		"extra final data": slices.Insert(bytes.Clone(data), len(data)-2, 0),
		"short row":        slices.Delete(bytes.Clone(data), i-12, i),
		"out of sequence":  slices.Replace(bytes.Clone(data), i+1, i+2, 0xd1),
		"missing EOI":      data[:len(data)-2],
	} {
		if got, err := decode(bad, 7, 6); err == nil || got != nil {
			t.Errorf("accepted %s", name)
		}
	}
	r := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(zip.ErrChecksum))
	if got, err := DecodeThumbnail(r, "jpeg", cfg, 7, 6, DecodeOptions{Size: uint64(len(data))}); !errors.Is(err, zip.ErrChecksum) || got != nil {
		t.Fatalf("lost checksum error: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := DecodeOptions{Size: uint64(len(data)), Context: ctx, RowThreads: func(bool) int { cancel(); return 1 }}
	if got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, 7, 6, opts); got != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("lost cancellation after header: %v", err)
	}
}

func TestSequentialPreviewStream(t *testing.T) {
	gray := image.NewGray(image.Rect(0, 0, 2003, 999))
	rand.New(rand.NewSource(108)).Read(gray.Pix)
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, gray, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	// jpegtran -restart 5B inserts a restart every five MCUs, so the
	// intervals cross the eight-MCU rows and the RST sequence wraps.
	// chroma-444 has gray edges and four identical orange blocks in
	// the middle. Zero chroma differences do not imply gray pixels.
	for _, name := range []string{"blocks-444-sequential.jpg", "restart-444.jpg", "interval-444.jpg", "chroma-444.jpg", "gray"} {
		t.Run(name, func(t *testing.T) {
			data := encoded.Bytes()
			if name != "gray" {
				var err error
				data, err = os.ReadFile("testdata/" + name)
				if err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			w, h := cfg.Width/8, cfg.Height/8
			// TranscodeJPEG uses libjpeg scanlines even at 1/8 scale.
			want, err := TranscodeJPEG(bytes.NewReader(data), cfg, w, h, 85, DecodeOptions{})
			if err != nil || len(want) == 0 {
				t.Fatalf("reference: %v", err)
			}
			opts := DecodeOptions{Size: uint64(len(data))}
			img, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
			if err != nil {
				t.Fatal(err)
			}
			got, err := EncodeJPEG(img, 85)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("changed pixels after scaling: %v", err)
			}
			for _, bad := range [][]byte{
				slices.Insert(bytes.Clone(data), len(data)-2, 0),
				slices.Delete(bytes.Clone(data), len(data)-32, len(data)-2),
			} {
				if img, err := DecodeThumbnail(bytes.NewReader(bad), "jpeg", cfg, w, h, DecodeOptions{Size: uint64(len(bad))}); err == nil || img != nil {
					t.Error("accepted invalid entropy length")
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			opts.Context = ctx
			opts.RowThreads = func(bool) int { cancel(); return 1 }
			if img, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts); !errors.Is(err, context.Canceled) || img != nil {
				t.Errorf("lost cancellation: %v", err)
			}
		})
	}
}

func TestRestartRowZeroRuns(t *testing.T) {
	// One 4:4:4 MCU. DC category 0 = 0; AC ZRL = 0 and EOB = 10.
	// Three ZRLs fit a block. Eight must not wrap around to an EOB.
	head := []byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}
	head = append(head, bytes.Repeat([]byte{1}, 64)...)
	head = append(head, 0xff, 0xc0, 0, 17, 8, 0, 8, 0, 8, 3, 1, 17, 0, 2, 17, 0, 3, 17, 0)
	head = append(head, 0xff, 0xdd, 0, 4, 0, 1, 0xff, 0xc4, 0, 39, 0, 1)
	head = append(head, make([]byte, 15)...)
	head = append(head, 0, 0x10, 1, 1)
	head = append(head, make([]byte, 14)...)
	head = append(head, 0xf0, 0, 0xff, 0xda, 0, 12, 3, 1, 0, 2, 0, 3, 0, 0, 63, 0)
	decode := func(bits ...byte) error {
		data := append(append(head, bits...), 0xff, 0xd9)
		_, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", image.Config{Width: 8, Height: 8}, 1, 1, DecodeOptions{Size: uint64(len(data))})
		return err
	}
	if err := decode(0x09, 0x2f); err != nil { // 0 000 10 | 0 10 | 0 10 | 1111
		t.Fatal(err)
	}
	if err := decode(0x00, 0x49, 0x7f); err == nil { // 0 00000000 10 | 0 10 | 0 10 | 1111111
		t.Fatal("accepted 128 zero coefficients in one block")
	}
}

func TestJPEGRowTranscode(t *testing.T) {
	for _, name := range []string{"blocks-444.jpg", "blocks-420.jpg", "blocks-420-sequential.jpg", "dense-444.jpg"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []image.Point{{cfg.Width, cfg.Height}, {31, 28}, {13, 11}} {
			img, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, size.X, size.Y, DecodeOptions{})
			if err != nil {
				t.Fatal(err)
			}
			want, err := EncodeJPEG(img, 80)
			if err != nil {
				t.Fatal(err)
			}
			got, err := TranscodeJPEG(bytes.NewReader(data), cfg, size.X, size.Y, 80, DecodeOptions{})
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("%s %v: changed JPEG output: %v", name, size, err)
			}
		}
		if got, err := TranscodeJPEG(bytes.NewReader(data[:len(data)-10]), cfg, 31, 28, 80, DecodeOptions{}); err == nil || got != nil {
			t.Fatal("returned partial JPEG", name)
		}
		r := bytes.NewReader(data)
		if got, err := TranscodeJPEG(r, cfg, 1, 1, 80, DecodeOptions{}); got != nil || err != nil || r.Len() != len(data) {
			t.Fatal("unsupported scale consumed input", name)
		}
	}
}

func TestJPEGOutputLimit(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 1024, 1200))
	rand.New(rand.NewSource(42)).Read(img.Pix)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []image.Point{{1024, 1200}, {900, 1100}} {
		convert := func(limit uint64) ([]byte, int, error) {
			r := bytes.NewReader(buf.Bytes())
			result, err := TranscodeJPEG(r, cfg, target.X, target.Y, 80, DecodeOptions{MaxJPEGBytes: limit})
			return result, r.Len(), err
		}
		want, _, err := convert(0)
		if err != nil || len(want) < 100000 {
			t.Fatalf("reference: %d bytes, %v", len(want), err)
		}
		if got, _, err := convert(uint64(len(want))); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("changed result at exact limit: %v", err)
		}
		for _, limit := range []uint64{1, 40000, uint64(len(want) - 1)} {
			got, left, err := convert(limit)
			if got != nil || !errors.Is(err, ErrJPEGOutputLimit) || (limit <= 40000 && left < buf.Len()/2) {
				t.Fatalf("limit %d: %d output bytes, %d unread, %v", limit, len(got), left, err)
			}
		}
	}
}

func TestEncodeJPEGSubimage(t *testing.T) {
	// Exercise a padded stride and enough high-frequency data to grow the destination.
	src := image.NewRGBA(image.Rect(0, 0, 370, 491))
	img := src.SubImage(image.Rect(7, 8, 326, 487)).(*image.RGBA)
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		for x := img.Rect.Min.X; x < img.Rect.Max.X; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 225, G: byte(x * y), B: 12, A: 255})
		}
	}
	data, err := EncodeJPEG(img, 85)
	if err != nil {
		t.Fatal(err)
	}
	out, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil || out.Bounds().Size() != img.Bounds().Size() {
		t.Fatalf("bad JPEG output: %v", err)
	}
	r, _, b, _ := out.At(318, 478).RGBA()
	if r < 150<<8 || b > 90<<8 {
		t.Fatalf("wrong last pixel %d, %d", r>>8, b>>8)
	}
	invalid := *img
	invalid.Pix = img.Pix[:img.Stride*478+4*319-1]
	if _, err := EncodeJPEG(&invalid, 85); err == nil {
		t.Fatal("truncated final row accepted")
	}
	invalid = *img
	invalid.Stride = 1
	if _, err := EncodeJPEG(&invalid, 85); err == nil {
		t.Fatal("overlapping rows accepted")
	}
}
