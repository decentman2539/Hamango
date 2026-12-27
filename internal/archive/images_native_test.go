//go:build nativeimages

package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"os"
	"slices"
	"testing"
	"testing/iotest"
	"time"

	"github.com/disintegration/imaging"
)

func TestAVIFConfigOnlyUsesHeader(t *testing.T) {
	v, err := Open("../reader/testdata/colors-avif.cbz")
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	f, err := v.Pages[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	want, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// A large trailing free box is irrelevant to the primary image.
	extra := make([]byte, 1<<20)
	binary.BigEndian.PutUint32(extra, uint32(len(extra)))
	copy(extra[4:], "free")
	r := &measuredPage{Reader: bytes.NewReader(append(data, extra...))}
	got, _, err := image.DecodeConfig(r)
	if err != nil || got != want || r.bytes > 8192 {
		t.Fatalf("got %+v want %+v read %d: %v", got, want, r.bytes, err)
	}
	// Move the metadata past the initial probe and fix this fixture's
	// single 32-bit item offset. Reading it must still skip the large tail.
	pad := make([]byte, 8192)
	binary.BigEndian.PutUint32(pad, uint32(len(pad)))
	copy(pad[4:], "free")
	start := int(binary.BigEndian.Uint32(data))
	long := append(bytes.Clone(data[:start]), pad...)
	long = append(long, data[start:]...)
	offset := bytes.Index(long, []byte("iloc")) + 18
	binary.BigEndian.PutUint32(long[offset:], uint32(bytes.Index(long, []byte("mdat"))+4))
	r = &measuredPage{Reader: bytes.NewReader(append(long, extra...))}
	got, _, err = image.DecodeConfig(r)
	if err != nil || got != want || r.bytes > 64<<10 {
		t.Fatalf("long header: got %+v want %+v read %d: %v", got, want, r.bytes, err)
	}
	// The fixture has opaque 8-bit 4:2:0 planes. A damaged header must not
	// receive the same discount when estimating decoder memory.
	for _, sample := range []struct {
		data    []byte
		compact bool
	}{{data, true}, {data[:20], false}} {
		if got := CompactAVIF(bufio.NewReader(bytes.NewReader(sample.data))); got != sample.compact {
			t.Fatalf("compact AVIF = %v for %d bytes", got, len(sample.data))
		}
	}
}

func TestAVIFEmptyPixelInformation(t *testing.T) {
	v, err := Open("../reader/testdata/colors-avif.cbz")
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	f, err := v.Pages[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	want, err := (DecodeOptions{Size: uint64(len(data))}).DecodeAVIF(bytes.NewReader(data), 160, 100, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Remove the three depths from this nonessential property, preserving
	// the AV1 payload and fixing the enclosing lengths and item offset.
	for _, name := range []string{"meta", "iprp", "ipco", "pixi"} {
		size := data[bytes.Index(data, []byte(name))-4:]
		binary.BigEndian.PutUint32(size, binary.BigEndian.Uint32(size)-3)
	}
	i := bytes.Index(data, []byte("pixi")) + 8
	data[i] = 0
	data = append(data[:i+1], data[i+4:]...)
	offset := bytes.Index(data, []byte("iloc")) + 18
	binary.BigEndian.PutUint32(data[offset:], uint32(bytes.Index(data, []byte("mdat"))+4))
	before := bytes.Clone(data)
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 512 || cfg.Height != 320 {
		t.Fatalf("header %+v: %v", cfg, err)
	}
	got, err := (DecodeOptions{Size: uint64(len(data))}).DecodeAVIF(bytes.NewReader(data), 160, 100, 1)
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) || !bytes.Equal(before, data) {
		t.Fatalf("empty pixi changed image or input: %v", err)
	}
	if _, err := (DecodeOptions{Size: 0}).DecodeAVIF(bytes.NewReader(data[:len(data)-20]), 160, 100, 1); err == nil {
		t.Fatal("accepted truncated image")
	}
}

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

func TestThumbnailPreservesArchiveError(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 64, 64))
	for _, format := range []string{"jpeg", "png"} {
		var data bytes.Buffer
		if format == "jpeg" {
			if err := jpeg.Encode(&data, img, nil); err != nil {
				t.Fatal(err)
			}
		} else if err := png.Encode(&data, img); err != nil {
			t.Fatal(err)
		}
		cfg := image.Config{ColorModel: color.GrayModel, Width: 64, Height: 64}
		r := io.MultiReader(&data, iotest.ErrReader(zip.ErrChecksum))
		if _, err := DecodeThumbnail(r, format, cfg, 32, 32, DecodeOptions{Size: uint64(data.Len())}); !errors.Is(err, zip.ErrChecksum) {
			t.Errorf("%s lost checksum error: %v", format, err)
		}
	}
}

func padJPEGHeader(data []byte, n int) []byte {
	app := make([]byte, n)
	app[0], app[1] = 0xff, 0xe3
	binary.BigEndian.PutUint16(app[2:], uint16(n-2))
	return bytes.Join([][]byte{data[:2], app, data[2:]}, nil)
}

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

func TestPNGThumbnailCanceledAfterHeader(t *testing.T) {
	// The complete compressed stream fits in the header reader's buffer.
	// Cancellation must not rely on another read from the archive.
	src := image.NewGray(image.Rect(0, 0, 1024, 1024))
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	opts := DecodeOptions{Context: ctx, Reserve: func(int64) error {
		cancel()
		return nil
	}}
	got, err := DecodeThumbnail(&buf, "png", image.Config{Width: 1024, Height: 1024}, 160, 160, opts)
	if got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled PNG produced pixels: %t, err=%v", got != nil, err)
	}
}

func TestOpaquePNGBoxAverages(t *testing.T) {
	const w, h, tw, th = 113, 79, 9, 7
	rect := image.Rect(0, 0, w, h)
	gray, rgb := image.NewGray(rect), image.NewRGBA(rect)
	random := rand.New(rand.NewSource(42))
	random.Read(gray.Pix)
	random.Read(rgb.Pix)
	for i := 3; i < len(rgb.Pix); i += 4 {
		rgb.Pix[i] = 255
	}
	for _, src := range []image.Image{gray, rgb} {
		var buf bytes.Buffer
		if err := png.Encode(&buf, src); err != nil {
			t.Fatal(err)
		}
		got, err := DecodeThumbnail(&buf, "png", image.Config{Width: w, Height: h}, tw, th, DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		for y := range th {
			for x := range tw {
				var r, g, b, n uint32
				for sy := (y*h + th/2) / th; sy < ((y+1)*h+th/2)/th; sy++ {
					for sx := (x*w + tw/2) / tw; sx < ((x+1)*w+tw/2)/tw; sx++ {
						red, green, blue, _ := src.At(sx, sy).RGBA()
						r += red >> 8
						g += green >> 8
						b += blue >> 8
						n++
					}
				}
				avg := func(v uint32) uint8 { return uint8((v + n/2) / n) }
				want := color.RGBA{avg(r), avg(g), avg(b), 255}
				if pixel := got.At(x, y); pixel != want {
					t.Fatalf("%T (%d,%d): got %v, want %v", src, x, y, pixel, want)
				}
			}
		}
	}
}

func TestPNGThumbnailWithTransparencyAndMetadata(t *testing.T) {
	// A palette with tRNS and a text chunk that does not affect the pixels.
	src := image.NewPaletted(image.Rect(0, 0, 8, 8), color.Palette{
		color.NRGBA{R: 255, A: 0}, color.NRGBA{G: 255, A: 255},
	})
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			src.SetColorIndex(x, y, uint8(x%2))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	chunk := []byte("tEXtComment\x00not image data")
	var file bytes.Buffer
	file.Write(data[:33]) // signature and IHDR
	binary.Write(&file, binary.BigEndian, uint32(len(chunk)-4))
	file.Write(chunk)
	binary.Write(&file, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	file.Write(data[33:])
	cfg, err := png.DecodeConfig(bytes.NewReader(file.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeThumbnail(&file, "png", cfg, 2, 2, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := got.At(1, 1).RGBA()
	if r != 0 || g>>8 != 128 || b != 0 {
		t.Fatalf("palette transparency and averaging: %v, %v, %v", r, g, b)
	}
}

func writePNGChunk(dst *bytes.Buffer, name string, data []byte) {
	binary.Write(dst, binary.BigEndian, uint32(len(data)))
	block := append([]byte(name), data...)
	dst.Write(block)
	binary.Write(dst, binary.BigEndian, crc32.ChecksumIEEE(block))
}

func TestGrayPNGRows(t *testing.T) {
	// Supply filtered bytes directly so each filter runs, even on short
	// Adam7 rows. Use the Go decoder as the reference for the original pixels.
	const w, h = 43, 37
	for _, interlace := range []byte{0, 1} {
		passes := [][4]int{{0, 0, 1, 1}}
		if interlace != 0 {
			passes = adam7Passes
		}
		var compressed bytes.Buffer
		z := zlib.NewWriter(&compressed)
		rng := rand.New(rand.NewSource(42))
		for _, pass := range passes {
			n := (w - pass[0] + pass[2] - 1) / pass[2]
			row := make([]byte, n+1)
			for y := pass[1]; y < h; y += pass[3] {
				row[0] = byte((4 + (y-pass[1])/pass[3]) % 5)
				rng.Read(row[1:])
				z.Write(row)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		file := func(stream []byte) []byte {
			var buf bytes.Buffer
			buf.WriteString("\x89PNG\r\n\x1a\n")
			writePNGChunk(&buf, "IHDR", []byte{0, 0, 0, w, 0, 0, 0, h, 8, 0, 0, 0, interlace})
			// Split both the zlib header and the trailing Adler-32.
			writePNGChunk(&buf, "IDAT", stream[:1])
			writePNGChunk(&buf, "IDAT", stream[1:len(stream)-2])
			writePNGChunk(&buf, "IDAT", stream[len(stream)-2:])
			writePNGChunk(&buf, "IEND", nil)
			return buf.Bytes()
		}
		data := file(compressed.Bytes())
		ref, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		decode := func(data []byte) (image.Image, error) {
			return DecodeThumbnail(bytes.NewReader(data), "png", image.Config{Width: w, Height: h}, 1, h, DecodeOptions{})
		}
		got, err := decode(data)
		if err != nil {
			t.Fatal(err)
		}
		gray := ref.(*image.Gray)
		for y := range h {
			sum := 0
			for x := range w {
				sum += int(gray.GrayAt(x, y).Y)
			}
			v := uint8((sum + w/2) / w)
			if got.At(0, y) != (color.RGBA{v, v, v, 255}) {
				t.Fatalf("interlace %d row %d: got %v, want gray %d", interlace, y, got.At(0, y), v)
			}
		}
		bad := bytes.Clone(compressed.Bytes())
		bad[len(bad)-1] ^= 1    // Recompute the chunk CRC, leaving only Adler-32 wrong.
		data[len(data)-13] ^= 1 // Last IDAT CRC.
		for reason, damaged := range map[string][]byte{"CRC": data, "Adler-32": file(bad), "truncated": file(bad[:len(bad)/2])} {
			if img, err := decode(damaged); err == nil || img != nil {
				t.Errorf("interlace %d accepted damaged PNG (%s): %v", interlace, reason, err)
			}
		}
	}
}

var adam7Passes = [][4]int{{0, 0, 8, 8}, {4, 0, 8, 8}, {0, 4, 4, 8}, {2, 0, 4, 4}, {0, 2, 2, 4}, {1, 0, 2, 2}, {0, 1, 1, 2}}

func rejectRowWorkers(t *testing.T) func(bool) int {
	return func(bool) int {
		t.Error("full-frame decode requested row workers")
		return 1
	}
}

func TestAdam7Thumbnail(t *testing.T) {
	// Encode unfiltered Adam7 rows, including dimensions with empty passes.
	for _, tc := range []struct{ w, h, channels int }{
		{37, 29, 4}, {1, 37, 4}, {37, 1, 4}, {37, 29, 3}, {1, 37, 3}, {37, 1, 3},
	} {
		w, h := tc.w, tc.h
		src := image.NewNRGBA(image.Rect(0, 0, w, h))
		rand.New(rand.NewSource(123)).Read(src.Pix)
		if tc.channels == 3 {
			for i := 3; i < len(src.Pix); i += 4 {
				src.Pix[i] = 255
			}
		}
		var plain, interlaced, compressed bytes.Buffer
		if err := png.Encode(&plain, src); err != nil {
			t.Fatal(err)
		}
		z := zlib.NewWriter(&compressed)
		for _, pass := range adam7Passes {
			for y := pass[1]; y < h && pass[0] < w; y += pass[3] {
				z.Write([]byte{0})
				for x := pass[0]; x < w; x += pass[2] {
					i := src.PixOffset(x, y)
					z.Write(src.Pix[i : i+tc.channels])
				}
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		interlaced.Write(plain.Bytes()[:8])
		header := bytes.Clone(plain.Bytes()[16:29])
		header[12] = 1
		writePNGChunk(&interlaced, "IHDR", header)
		writePNGChunk(&interlaced, "IDAT", compressed.Bytes())
		writePNGChunk(&interlaced, "IEND", nil)
		if _, err := png.Decode(bytes.NewReader(interlaced.Bytes())); err != nil {
			t.Fatal(err)
		}
		cfg := image.Config{Width: w, Height: h}
		full := DecodeOptions{RowThreads: rejectRowWorkers(t)}
		if _, err := DecodeThumbnail(bytes.NewReader(interlaced.Bytes()), "png", cfg, w, h, full); err != nil {
			t.Fatal(tc, err)
		}
		decode := func(input *bytes.Buffer) []byte {
			img, err := DecodeThumbnail(input, "png", cfg, max(1, w/6), max(1, h/6), DecodeOptions{})
			if err != nil {
				t.Fatal(tc, err)
			}
			return img.(*image.RGBA).Pix
		}
		if !bytes.Equal(decode(&plain), decode(&interlaced)) {
			t.Fatalf("%v: different RGBA values", tc)
		}
	}
}

func TestPNGPreviewReservesRowsBeforeDecode(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1920, 1280))); err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	denied := errors.New("insufficient memory")
	var cost int64
	_, err = DecodeThumbnail(&buf, "png", cfg, 320, 213, DecodeOptions{Reserve: func(n int64) error {
		cost = n
		return denied
	}})
	if !errors.Is(err, denied) || cost < 320*213*4 || cost >= 1920*1280 {
		t.Fatalf("expected scaled output and row workspace, got %d bytes, %v", cost, err)
	}
}

func TestScaledComicImages(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1921, 1281))
	for y := 0; y < 1281; y++ {
		for x := 0; x < 1921; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 220, B: 30, A: 255})
		}
	}
	for _, format := range []string{"jpeg", "png"} {
		t.Run(format, func(t *testing.T) {
			var buf bytes.Buffer
			if format == "jpeg" {
				if err := jpeg.Encode(&buf, src, nil); err != nil {
					t.Fatal(err)
				}
			} else if err := png.Encode(&buf, src); err != nil {
				t.Fatal(err)
			}
			cfg, _, err := image.DecodeConfig(bytes.NewReader(buf.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			decode := func(data []byte) (image.Image, error) {
				return DecodeThumbnail(bytes.NewReader(data), format, cfg, 320, 213, DecodeOptions{})
			}
			got, err := decode(buf.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			size := got.Bounds().Size()
			if size.X < 320 || size.Y < 213 || size.X > 640 || size.Y > 426 {
				t.Fatalf("unexpected intermediate size %v", size)
			}
			r, _, b, _ := got.At(size.X-1, size.Y-1).RGBA()
			if r>>8 < 215 || b>>8 > 35 {
				t.Fatalf("wrong edge color %d %d", r>>8, b>>8)
			}
			if _, err := decode(buf.Bytes()[:buf.Len()/2]); err == nil {
				t.Fatal("accepted incomplete image")
			}
			if format == "jpeg" {
				partial := bytes.Clone(buf.Bytes()[:buf.Len()/2])
				if _, err := decode(append(partial, 0xff, 0xd9)); err == nil {
					t.Fatal("accepted incomplete JPEG scan with end marker")
				}
			}
			cfg.Width++
			if _, err := decode(buf.Bytes()); err == nil {
				t.Fatal("accepted a changed source header")
			}
		})
	}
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

func TestProgressiveBandLength(t *testing.T) {
	// The first luminance AC band omits dummy blocks. The interleaved
	// DC refinement includes them, even at a partially filled edge.
	ac := []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1}
	dc := []byte{0xff, 0xda, 0, 12, 3, 1, 0, 2, 0, 3, 0, 0, 0, 0x10}
	for _, tc := range []struct {
		name, sampling string
		sos            []byte
	}{
		{"AC420", "420", ac}, {"AC422", "422", ac},
		{"DC420", "420", dc}, {"DC444", "444", dc},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := os.ReadFile("testdata/rows-" + tc.sampling + ".jpg")
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			start := bytes.Index(data, tc.sos)
			if start < 0 {
				t.Fatal("missing scan")
			}
			end := start + bytes.Index(data[start:], []byte{0xff, 0xc4})
			if end < start+len(tc.sos)+2 {
				t.Fatal("short scan")
			}
			// Remove a whole entropy byte (FF 00 in the DC420 case)
			// or insert one, retaining all subsequent scans and EOI.
			last := end - 1
			if data[last-1] == 0xff {
				last--
			}
			for _, bad := range [][]byte{
				slices.Delete(bytes.Clone(data), last, end),
				slices.Insert(bytes.Clone(data), end, 0),
			} {
				opts := DecodeOptions{Size: uint64(len(bad))}
				got, err := DecodeThumbnail(bytes.NewReader(bad), "jpeg", cfg, cfg.Width/8, cfg.Height/8, opts)
				if err == nil || got != nil {
					t.Errorf("accepted scan size change of %+d byte(s)", len(bad)-len(data))
				}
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

func TestProgressiveBandDamage(t *testing.T) {
	data, err := os.ReadFile("testdata/bands-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	check := func(input []byte, damage string) {
		t.Helper()
		for _, scale := range []int{8, 4} {
			opts := DecodeOptions{Size: uint64(len(input))}
			out, err := TranscodeJPEG(bytes.NewReader(input), cfg, cfg.Width/scale, cfg.Height/scale, 85, opts)
			if damage == "" {
				if err != nil || len(out) == 0 {
					t.Fatalf("rejected exact EOB runs at 1/%d: %v", scale, err)
				}
			} else if out != nil || err == nil {
				t.Errorf("accepted %s at 1/%d", damage, scale)
			}
		}
	}
	// Cut each AC scan independently, retaining all subsequent markers.
	scans := bytes.Split(data, []byte{0xff, 0xc4})
	for i := len(scans) - 6; i < len(scans); i++ {
		s := scans[i]
		scans[i] = append(bytes.Clone(s[:len(s)/2]), s[len(s)-2:]...)
		check(bytes.Join(scans, []byte{0xff, 0xc4}), "truncated AC scan")
		scans[i] = s
	}
	// Replace the final AC table and scan with two EOB runs. Codes 0
	// and 10 cover 32767 + 3413 = 201 * 180 blocks, with four pad bits.
	last := bytes.LastIndex(data, []byte{0xff, 0xc4})
	header := append(bytes.Clone(data[:last]), 0xff, 0xc4, 0, 21, 0x10, 1, 1)
	header = append(header, make([]byte, 14)...)
	header = append(header, 0xe0, 0xb0, 0xff, 0xda, 0, 8, 1, 1, 0, 6, 63, 0)
	valid := append(bytes.Clone(header), 0x7f, 0xff, 0, 0x55, 0x5f, 0xff, 0xd9)
	check(valid, "")
	for _, damage := range []string{"excess run", "trailing byte", "invalid code", "oversubscribed table", "invalid magnitude", "excess zeros"} {
		bad := bytes.Clone(valid)
		switch damage {
		case "excess run":
			bad[len(header)+4] += 0x10
		case "trailing byte":
			bad = append(bad[:len(bad)-2], 0, 0xff, 0xd9)
		case "invalid code":
			bad[len(header)] = 0xc0
		case "oversubscribed table":
			bad[last+5], bad[last+6] = 2, 0
		case "invalid magnitude":
			bad[last+21] = 0x0b
		case "excess zeros":
			bad[last+21], bad[len(header)] = 0xf0, 0 // four ZRLs exceed 58 positions
		}
		check(bad, damage)
	}
	// First and last runs cover three blocks (01). The intervening
	// two-block runs (00) straddle even-sized validation windows.
	header[last+21] = 0x10
	runs := append(bytes.Clone(header), make([]byte, 4522)...)
	runs[len(header)] = 0x40
	runs = append(runs, 0x7f, 0xff, 0xd9) // 3 + 18087*2 + 3 blocks
	check(runs, "")
	runs[len(runs)-4] = 0x01
	check(runs, "one excess block in the last short run")

	// Huffman 0 + sign fills a slot; 1000 ends a block. Repeating
	// 58 coefficients and an EOB fills one block and leaves one empty.
	// A lookup starting near slot 63 can see both blocks at once.
	header[last+6], header[last+8] = 0, 1
	header[last+21], header[last+22] = 1, 0
	pair := append(bytes.Repeat([]byte{0x55}, 14), 0x58)
	dense := append(bytes.Clone(header), bytes.Repeat(pair, 36180/2)...)
	dense = append(dense, 0xff, 0xd9)
	check(dense, "")
	dense[len(dense)-3] = 0x55
	check(dense, "unterminated second block")

	// Four 12-bit codes with 10 amplitude bits each. Code 1 advances
	// 16 positions, code 0 advances 10. Only three code prefixes fit
	// in a single lookahead: the fourth must come from a fresh word.
	clear(header[last+5 : last+21])
	header[last+16] = 2
	header[last+21], header[last+22] = 0x9a, 0xfa
	block := []byte{0, 0x18, 0, 0, 0x60, 0, 1, 0x80, 0, 2, 0}
	long := append(bytes.Clone(header), bytes.Repeat(block, 36180)...)
	long = append(long, 0xff, 0xd9)
	check(long, "")
	long[len(long)-4] |= 4 // code 1 would consume 64 slots in a 58-slot band
	check(long, "fourth prefix outside the lookahead")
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

type jpegScanTail struct {
	ready <-chan struct{}
	err   error
}

func (tail jpegScanTail) Read(p []byte) (int, error) {
	select {
	case <-tail.ready:
	case <-time.After(3 * time.Second):
		return 0, errors.New("JPEG worker never saw the first scan chunk")
	}
	if tail.err == context.Canceled {
		return 0, tail.err
	}
	clear(p)
	return len(p), tail.err // ZIP may return a checksum error with the last bytes.
}

func TestJPEGReadPipeline(t *testing.T) {
	// The tail waits for the worker. The worker stays busy until stop,
	// so further notifications must not hold up the ZIP reader.
	const part = 512 << 10
	first := bytes.Repeat([]byte{0xa5}, part)
	for _, fail := range []error{nil, zip.ErrChecksum, context.Canceled} {
		ready, stop, joined := make(chan struct{}), make(chan struct{}), make(chan struct{})
		dst := make([]byte, 3*part+17)
		if fail == zip.ErrChecksum {
			dst = dst[:2*part]
		}
		in := &thumbnailInput{
			Reader: io.MultiReader(bytes.NewReader(first), io.LimitReader(jpegScanTail{ready, fail}, int64(len(dst)-part))),
			wide:   true,
			opts:   DecodeOptions{Size: uint64(len(dst))},
		}
		n := in.readPipeline(dst, func(end int) bool {
			if end != part || !bytes.Equal(dst[:end], first) {
				t.Errorf("published incomplete JPEG input at %d", end)
			}
			close(ready)
			<-stop
			close(joined)
			return false
		}, func() { close(stop) })
		select {
		case <-joined:
		default:
			t.Fatal("released JPEG scan buffer before joining its worker")
		}
		want := len(dst)
		if fail == context.Canceled {
			want = part
		}
		if err := in.result(n == len(dst)); n != want || !errors.Is(err, fail) {
			t.Fatalf("read %d, %v; want %d, %v", n, err, want, fail)
		}
	}
}

func TestJPEGReadPipelineReclaimsWorker(t *testing.T) {
	// Simulate a reader arriving after the first notification. The
	// verifier is still using the published prefix when the reader queues.
	const part = 512 << 10
	ready, stop, joined := make(chan struct{}), make(chan struct{}), make(chan struct{})
	dst := make([]byte, 5<<20)
	in := &thumbnailInput{Reader: io.MultiReader(bytes.NewReader(dst[:part]), jpegScanTail{ready, nil})}
	in.opts.HasReadWorker = func() bool { return in.readBytes <= part }
	n := in.readPipeline(dst, func(int) bool {
		close(ready)
		<-stop
		close(joined)
		return false
	}, func() { close(stop) })
	if n <= part || n > 2<<20 || in.readBytes != uint64(n) {
		t.Fatalf("read %d bytes before yielding a busy JPEG worker", n)
	}
	select {
	case <-joined:
	default:
		t.Fatal("reclaimed a slot still checking JPEG scans")
	}
}

func TestProgressiveCoverYieldsDuringRead(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-420.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Padding after EOI is part of the ZIP entry. A complete image at
	// the start must not hide a short read or checksum error in the tail.
	data = append(data, make([]byte, 5<<20)...)
	for _, fail := range []error{nil, zip.ErrChecksum, context.Canceled} {
		src := bytes.NewReader(data)
		var input io.Reader = src
		if fail != nil {
			input = io.MultiReader(io.LimitReader(src, 3<<20), iotest.ErrReader(fail))
		}
		yielded := false
		opts := DecodeOptions{Size: uint64(len(data)), RowThreads: func(parallel bool) int {
			if yielded {
				t.Error("requested a worker after yielding it")
			}
			if parallel && src.Len() > 0 && src.Len() < len(data) {
				yielded = true
			}
			return 1
		}}
		opts.HasReadWorker = func() bool { return src.Len() > len(data)-(1<<20) }
		got, err := DecodeThumbnail(input, "jpeg", cfg, w, h, opts)
		if !yielded {
			t.Fatal("a waiting reader could not take the idle worker during a large ZIP read")
		}
		if fail != nil {
			if got != nil || !errors.Is(err, fail) {
				t.Fatalf("expected %v without pixels, got %v", fail, err)
			}
		} else if err != nil || src.Len() != 0 || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("cover after yielding: %d unread bytes, %v", src.Len(), err)
		}
	}
	// Wider reductions used to need the second slot for the caller's
	// resize. Let the smaller cover yield first, but still renegotiate
	// before starting luma when the wide box is now handled in rows.
	src := bytes.NewReader(data)
	checked := false
	opts := DecodeOptions{Size: uint64(len(data)), JPEGBox: true, RowThreads: func(parallel bool) int {
		if src.Len() != 0 {
			t.Error("renegotiated a slot before reading the whole wide cover")
		}
		if parallel {
			checked = true
		}
		return 1
	}}
	opts.HasReadWorker = func() bool { return false }
	got, err := DecodeThumbnail(src, "jpeg", cfg, 67, 59, opts)
	if err != nil || !checked || got.Bounds().Size() != image.Pt(67, 59) {
		t.Fatalf("wide cover did not check for a waiting reader before luma: %v", err)
	}
	// A slot available during input can still be reclaimed before luma.
	opts.HasReadWorker = func() bool { return true }
	for _, fail := range []error{nil, zip.ErrChecksum, context.Canceled} {
		src.Reset(data)
		checked = false
		var input io.Reader = src
		if fail == context.Canceled {
			input = io.LimitReader(src, 3<<20)
		}
		if fail != nil {
			input = io.MultiReader(input, iotest.ErrReader(fail))
		}
		img, err := DecodeThumbnail(input, "jpeg", cfg, 67, 59, opts)
		if fail != nil {
			if img != nil || !errors.Is(err, fail) {
				t.Fatalf("wide cover lost %v: %v", fail, err)
			}
		} else if err != nil || !checked || !bytes.Equal(img.(*image.RGBA).Pix, got.(*image.RGBA).Pix) {
			t.Fatalf("wide cover changed after sharing the read: %v", err)
		}
	}
}

func TestSubsampledProgressiveWorkers(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-420.jpg")
	if err != nil {
		t.Fatal(err)
	}
	// Preserve the scan headers and EOI. Either thread can be the one
	// decoding an initial luma band when it encounters a short input.
	var damaged [][]byte
	for _, band := range [][2]byte{{1, 5}, {6, 63}} {
		start := bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, 1, 0, band[0], band[1], 2})
		if start < 0 {
			t.Fatal("missing initial luma band")
		}
		n := bytes.Index(data[start:], []byte{0xff, 0xc4})
		if n < 32 {
			t.Fatal("short initial luma band")
		}
		damaged = append(damaged, slices.Delete(bytes.Clone(data), start+n-16, start+n))
	}
	checkProgressiveWorkers(t, data, true, damaged...)

	// Exercise the range table for 1x1 luma and the intermediate
	// rounding and saturation of the two chroma 2x2 transforms.
	for _, id := range []byte{0, 1} {
		start := bytes.Index(data, []byte{0xff, 0xdb, 0, 67, id})
		if start < 0 || start+69 > len(data) {
			t.Fatal("missing quantization table")
		}
		for i := start + 5; i < start+69; i++ {
			data[i] = 255
		}
		checkProgressiveWorkers(t, data, true)
	}
}

func TestSubsampledProgressiveBands(t *testing.T) {
	// A full DC scan, then two disjoint bands per component. Both image
	// edges fall halfway through the last reduced MCU.
	const w, h = 1655, 1527
	const mcus = ((w + 15) / 16) * ((h + 15) / 16)
	data := []byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}
	data = append(data, bytes.Repeat([]byte{32}, 64)...)
	data = append(data, 0xff, 0xc2, 0, 17, 8, h>>8, h&255, w>>8, w&255, 3, 1, 0x22, 0, 2, 0x11, 0, 3, 0x11, 0)
	data = append(data, 0xff, 0xc4, 0, 20, 0, 1)
	data = append(data, make([]byte, 15)...)
	data = append(data, 1, 0xff, 0xda, 0, 12, 3, 1, 0, 2, 0, 3, 0, 0, 0, 0)
	// A one-bit DC amplitude: +1 in each block of the first MCU,
	// -1 in each block of the second. Predictors return to zero.
	data = append(data, bytes.Repeat([]byte{0x55, 0x50, 0}, mcus/2)...)
	data = append(data, 0xff, 0xc4, 0, 21, 0x10, 1, 1)
	data = append(data, make([]byte, 14)...)
	data = append(data, 1, 0)
	var ends []int
	for _, component := range []byte{2, 3, 1} {
		blocks := mcus
		if component == 1 {
			// Non-interleaved AC scans omit the padded Y blocks.
			blocks = ((w + 7) / 8) * ((h + 7) / 8)
		}
		// Transmit the high band first. 0010 = -1, EOB; 0110 = +1, EOB.
		for _, band := range [][3]byte{{6, 63, 0x22}, {1, 5, 0x66}} {
			data = append(data, 0xff, 0xda, 0, 8, 1, component, 0, band[0], band[1], 0)
			data = append(data, bytes.Repeat([]byte{band[2]}, blocks/2)...)
			if blocks%2 != 0 {
				data = append(data, band[2]|0x0f)
			}
			if component == 2 {
				ends = append(ends, len(data))
			}
		}
	}
	data = append(data, 0xff, 0xd9)
	var damaged [][]byte
	for _, end := range ends {
		damaged = append(damaged, slices.Delete(bytes.Clone(data), end-8, end))
	}
	checkProgressiveWorkers(t, data, true, damaged...)
}

func TestProgressiveChromaPair(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-420.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w, h := cfg.Width/8, cfg.Height/8
	want, err := TranscodeJPEG(bytes.NewReader(data), cfg, w, h, 85, DecodeOptions{})
	if err != nil || len(want) == 0 {
		t.Fatalf("full-frame reference: %v", err)
	}
	transcode := func(src []byte) ([]byte, error) {
		return TranscodeJPEG(bytes.NewReader(src), cfg, w, h, 85, DecodeOptions{Size: uint64(len(src))})
	}
	if got, err := transcode(data); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("changed subsampled chroma: %v", err)
	}
	var flat []byte
	var tails []int
	offset := 0
	// The initial and final AC scans are separated by other components
	// and a DC refinement. Preserve all markers and damage only one scan.
	for _, component := range []byte{2, 3} {
		for _, bits := range []byte{1, 0x10} {
			start := bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, component, 1, 1, 63, bits})
			if start < 0 {
				t.Fatal("missing chroma scan")
			}
			length := bytes.Index(data[start:], []byte{0xff, 0xc4})
			if length < 20 {
				t.Fatal("missing next table")
			}
			end := start + length
			if component == 3 {
				// Replace both Cr scans with one EOB run per scan.
				// Code 0, 13 extra bits: 8192 + 999 = 101 * 91 blocks.
				table := bytes.LastIndex(data[:start], []byte{0xff, 0xc4})
				if table < offset {
					t.Fatal("missing Cr table")
				}
				flat = append(flat, data[offset:table]...)
				flat = append(flat, 0xff, 0xc4, 0, 20, 0x11, 1)
				flat = append(flat, make([]byte, 15)...)
				flat = append(flat, 0xd0)
				flat = append(flat, data[start:start+10]...)
				flat = append(flat, 0x0f, 0x9f)
				tails = append(tails, len(flat)-1)
				offset = end
			}
			for _, bad := range [][]byte{
				slices.Delete(bytes.Clone(data), end-8, end),
				slices.Insert(bytes.Clone(data), end, 0),
				slices.Insert(bytes.Clone(data), end, 0xff, 0),
			} {
				if got, err := transcode(bad); got != nil || err == nil {
					t.Errorf("accepted chroma %d Ah/Al %02x with %+d bytes", component, bits, len(bad)-len(data))
				}
			}
		}
	}
	flat = append(flat, data[offset:]...)
	want, err = TranscodeJPEG(bytes.NewReader(flat), cfg, w, h, 85, DecodeOptions{})
	if err != nil || len(want) == 0 {
		t.Fatalf("long EOB reference: %v", err)
	}
	if got, err := transcode(flat); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("changed long EOB output: %v", err)
	}
	for _, tail := range tails {
		for _, last := range []byte{0x9b, 0xa3} { // one block short or long
			bad := bytes.Clone(flat)
			bad[tail] = last
			if got, err := transcode(bad); got != nil || err == nil {
				t.Errorf("accepted incorrect EOB length at byte %d: %02x", tail, last)
			}
		}
	}
}

func TestProgressiveCoverWorkers444(t *testing.T) {
	checkProgressiveWorkers(t, progressiveBands(2816, 5), false)
}

func TestProgressiveGrayCoverWorkers(t *testing.T) {
	// Keep each entry between 1 and 2 MiB so the sole negotiation
	// comes from the scan group rather than a partial ZIP read.
	t.Run("full", func(t *testing.T) { checkProgressiveWorkers(t, progressiveBands(2240, 3), false) })
	t.Run("refined", func(t *testing.T) { checkProgressiveWorkers(t, progressiveBands(1920, 6), false) })
}

// Use sides divisible by 64 so the scans end on whole bytes.
// Gray has three or six scans, 4:4:4 has five, seven or ten.
// Six and ten add one DC and two Y refinements.
func progressiveBands(side, scans int) []byte {
	gray := scans == 3 || scans == 6
	var dcLow, yLow byte
	if scans == 6 || scans == 10 {
		dcLow, yLow = 1, 2
	}
	blocks := side * side / 64
	data := []byte{0xff, 0xd8, 0xff, 0xdb, 0, 67, 0}
	data = append(data, bytes.Repeat([]byte{1}, 64)...)
	data[7] = 16 // Make a single DC refinement bit visible after rounding.
	hi, lo := byte(side>>8), byte(side)
	frame := []byte{1, 17, 0, 2, 17, 0, 3, 17, 0}
	dc := []byte{1, 0, 2, 0, 3, 0}
	ac := []byte{2, 3, 1}
	lowBits := []byte{0x54, 0x69, 0x9a}
	if gray {
		frame, dc, ac, lowBits = frame[:3], dc[:2], ac[2:], lowBits[:1]
	}
	n := byte(len(ac))
	data = append(data, 0xff, 0xc2, 0, 8+3*n, 8, hi, lo, hi, lo, n)
	data = append(data, frame...)
	data = append(data, 0xff, 0xc4, 0, 20, 0, 1)
	data = append(data, make([]byte, 16)...)
	appendDC := func(bits byte) {
		data = append(data, 0xff, 0xda, 0, 6+2*n, n)
		data = append(data, dc...)
		data = append(data, 0, 0, bits)
	}
	appendDC(dcLow)
	data = append(data, make([]byte, int(n)*blocks/8)...)
	// AC: 0 followed by 1 encodes +1, 10 is EOB.
	data = append(data, 0xff, 0xc4, 0, 21, 0x10, 1, 1)
	data = append(data, make([]byte, 14)...)
	data = append(data, 1, 0)
	splitChroma := scans != 5
	for _, comp := range ac {
		end := byte(63)
		if comp == 1 || splitChroma {
			end = 5
		}
		var low byte
		if comp == 1 {
			low = yLow
		}
		data = append(data, 0xff, 0xda, 0, 8, 1, comp, 0, 1, end, low)
		data = append(data, bytes.Repeat([]byte{0xaa}, blocks/4)...)
		if comp != 1 && splitChroma {
			data = append(data, 0xff, 0xda, 0, 8, 1, comp, 0, 6, 63, 0)
			data = append(data, bytes.Repeat([]byte{0xaa}, blocks/4)...)
		}
	}
	data = append(data, 0xff, 0xda, 0, 8, 1, 1, 0, 6, 63, yLow)
	data = append(data, bytes.Repeat([]byte{0x55}, blocks*58/4)...)
	if dcLow != 0 {
		appendDC(0x10)
		data = append(data, bytes.Repeat(lowBits, blocks/8)...)
		// EOB (10) plus 58 correction bits per block: two blocks in 15 bytes.
		pair := [15]byte{0: 0x80, 7: 0x08}
		for _, bits := range []byte{0x21, 0x10} {
			data = append(data, 0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, bits)
			data = append(data, bytes.Repeat(pair[:], blocks/2)...)
		}
	}
	return append(data, 0xff, 0xd9)
}

func TestProgressiveCoverRead444(t *testing.T) {
	// Exercise the input pipeline before checking the remaining entropy.
	t.Run("full", func(t *testing.T) { checkCoverRead444(t, 4352, 7) })
	t.Run("refined", func(t *testing.T) { checkCoverRead444(t, 3072, 10) })
}

func checkCoverRead444(t *testing.T, side, scans int) {
	data := progressiveBands(side, scans)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	decode := func(b []byte, opts DecodeOptions) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(b), "jpeg", cfg, side/8, side/8, opts)
	}
	want, err := decode(data, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ends := []int{len(data) - 2}
	if scans == 10 {
		for _, bits := range []byte{0x21, 0x10} {
			ends = append(ends, bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, bits}))
		}
	}
	dcEnd := bytes.LastIndex(data, []byte{0xff, 0xc4})
	shortDC := slices.Delete(bytes.Clone(data), dcEnd-1, dcEnd)
	extraDC := slices.Insert(bytes.Clone(data), dcEnd, 0)
	for _, slots := range []int{1, 2} {
		shared := false
		opts := DecodeOptions{
			Size: uint64(len(data)),
			HasReadWorker: func() bool {
				shared = true
				return true
			},
			RowThreads: func(bool) int { return slots },
		}
		got, err := decode(data, opts)
		if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("%d worker(s) after input: inconsistent cover, error %v", slots, err)
		}
		for _, end := range ends {
			bad := slices.Delete(bytes.Clone(data), end-1, end)
			opts.Size = uint64(len(bad))
			if img, err := decode(bad, opts); err == nil || img != nil {
				t.Fatalf("%d worker(s): accepted short scan at byte %d", slots, end)
			}
		}
		// Builds with the input pipeline decode the interleaved DC
		// directly. libjpeg alone can discard whole bytes before a DHT.
		if shared {
			for _, b := range [][]byte{shortDC, extraDC} {
				opts.Size = uint64(len(b))
				if img, err := decode(b, opts); err == nil || img != nil {
					t.Errorf("%d worker(s): accepted DC scan length change %+d", slots, len(b)-len(data))
				}
			}
		}
	}
}

func checkProgressiveWorkers(t *testing.T, data []byte, preview bool, damaged ...[]byte) {
	t.Helper()
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// Leave the directory and EOI intact. Damage a scan on each side
	// of the join: the last luminance band and the first DC scan.
	first := bytes.Index(data, []byte{0xff, 0xda})
	if first < 0 {
		t.Fatal("missing first scan")
	}
	end := bytes.Index(data[first:], []byte{0xff, 0xc4})
	if end < 16 {
		t.Fatal("short DC scan")
	}
	shortDC := slices.Delete(bytes.Clone(data), first+end-16, first+end)
	shortAC := append(bytes.Clone(data[:len(data)-10]), 0xff, 0xd9)
	damaged = append(damaged, shortAC, shortDC)
	for _, slots := range []int{1, 2} {
		calls := 0
		var pending *JPEGCheck
		opts := DecodeOptions{Size: uint64(len(data)), RowThreads: func(parallel bool) int {
			if parallel {
				calls++
				return slots
			}
			return 1
		}}
		if preview {
			opts.Deferred = &pending
		}
		got, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
		if err != nil || calls != 1 || pending != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
			t.Fatalf("%d worker(s): negotiation %d, pending %v, error %v", slots, calls, pending != nil, err)
		}
		for _, bad := range damaged {
			calls = 0
			opts.Size = uint64(len(bad))
			if img, err := DecodeThumbnail(bytes.NewReader(bad), "jpeg", cfg, w, h, opts); calls != 1 || err == nil || img != nil || pending != nil {
				t.Fatalf("%d worker(s): damaged scan (%d bytes), negotiation %d, error %v", slots, len(bad), calls, err)
			}
		}
		opts.Size = uint64(len(data))
		src := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(zip.ErrChecksum))
		if img, err := DecodeThumbnail(src, "jpeg", cfg, w, h, opts); !errors.Is(err, zip.ErrChecksum) || img != nil || pending != nil {
			t.Fatalf("%d worker(s): lost trailing checksum error: %v", slots, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		opts.Context = ctx
		opts.RowThreads = func(bool) int { cancel(); return slots }
		img, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, opts)
		cancel()
		if !errors.Is(err, context.Canceled) || img != nil || pending != nil {
			t.Fatalf("%d worker(s): lost cancellation: %v", slots, err)
		}
	}
}

func TestJPEGPreviewWorkers(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		knownSize, syncOnly, deferred bool
		early                         bool
		releases                      int
	}{
		{name: "blocks-420-sequential.jpg", knownSize: true, releases: 1},
		{name: "refine-444.jpg", knownSize: true, early: true, releases: 1},
		{name: "refine-444.jpg"}, // full-frame fallback
		{name: "bands-444.jpg", knownSize: true, deferred: true},
		{name: "bands-444.jpg", knownSize: true, syncOnly: true, early: true, releases: 1},
	} {
		data, err := os.ReadFile("testdata/" + tc.name)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		releases := 0
		input := bytes.NewReader(data)
		var check *JPEGCheck
		opts := DecodeOptions{RowThreads: func(parallel bool) int {
			if parallel {
				t.Error("JPEG asked for an extra worker")
			}
			if tc.early && input.Len() == 0 {
				t.Errorf("%s: held the second worker while reading the entire synchronous preview", tc.name)
			}
			releases++
			return 1
		}}
		if !tc.syncOnly {
			opts.Deferred = &check
		}
		if tc.knownSize {
			opts.Size = uint64(len(data))
		}
		_, err = DecodeThumbnail(input, "jpeg", cfg, cfg.Width/8, cfg.Height/8, opts)
		if check != nil {
			check.Close()
		}
		if err != nil || (check != nil) != tc.deferred || releases != tc.releases {
			t.Errorf("%+v: released %d, pending %t: %v", tc, releases, check != nil, err)
		}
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

func TestProgressiveNarrowBandBoundary(t *testing.T) {
	// Five 0+100 coefficients fill the first block. The next 1000 ends
	// the empty second block, even when a prefix starts partway through.
	checkProgressiveBandPair(t, 1, 5, 3, []byte{0x44, 0x44, 0x48}, 5)
}

func TestProgressiveWideBandBoundary(t *testing.T) {
	// 01 sets one coefficient; 1000 ends a block. The first six
	// coefficients fit a 12-bit prefix. The next prefix sets two more
	// before EOB. The second EOB must stay with the empty second block.
	t.Run("end in second prefix", func(t *testing.T) {
		checkProgressiveBandPair(t, 6, 63, 1, []byte{0x55, 0x55, 0x88}, 8)
	})
	t.Run("full block", func(t *testing.T) {
		// All 58 positions are set. The only EOB belongs to block two.
		pair := append(bytes.Repeat([]byte{0x55}, 14), 0x58)
		checkProgressiveBandPair(t, 6, 63, 1, pair, 58)
	})
}

func checkProgressiveBandPair(t *testing.T, first, last, size byte, pair []byte, occupied int) {
	t.Helper()
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	blocks := ((cfg.Width + 7) / 8) * ((cfg.Height + 7) / 8)
	replaceScan := func(start, end, precision byte, table, entropy []byte) {
		t.Helper()
		sos := []byte{0xff, 0xda, 0, 8, 1, 1, 0, start, end, precision}
		at := bytes.Index(data, sos)
		if at < 23 || !bytes.Equal(data[at-23:at-19], []byte{0xff, 0xc4, 0, 21}) {
			t.Fatal("unexpected scan layout")
		}
		scan := append(table, sos...)
		scan = append(scan, entropy...)
		data = slices.Replace(data, at-23, at+len(sos)+5, scan...)
	}
	initial := []byte{0xff, 0xc4, 0, 21, 0x10, 1, 0, 0, 1}
	initial = append(initial, make([]byte, 12)...)
	replaceScan(first, last, 2, append(initial, size, 0), bytes.Repeat(pair, blocks/2))
	// An all-zero code and one zero bit end two blocks. Pick the code
	// length so the correction bits for the pair end on a byte boundary.
	codeBits := 8 - (occupied+1)%8
	pairBytes := (codeBits + 1 + occupied) / 8
	for _, precision := range []byte{0x21, 0x10} {
		table := append([]byte{0xff, 0xc4, 0, 20, 0x10}, make([]byte, 16)...)
		table[4+codeBits] = 1
		replaceScan(1, 63, precision, append(table, 0x10), make([]byte, pairBytes*(blocks/2)))
	}
	decode := func(size int) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, cfg.Width/8, cfg.Height/8, DecodeOptions{Size: uint64(size)})
	}
	want, err := decode(0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode(len(data))
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("changed band boundary: %v", err)
	}
	data = slices.Delete(data, len(data)-4, len(data)-3)
	if got, err := decode(len(data)); err == nil || got != nil {
		t.Fatal("accepted missing correction bits")
	}
}

func TestProgressiveRefinementBlockBoundary(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// All earlier AC scans transmit zeros. Replace the final refinement:
	// 0 = new coefficient, 10 = EOB, 11000000 = ZRL. Every first block
	// fills exactly 63 slots (16 zeros, then 47 positive coefficients).
	// The EOB in the last byte belongs to the next, empty block.
	last := bytes.LastIndex(data, []byte{0xff, 0xc4})
	if last < 0 {
		t.Fatal("missing refinement table")
	}
	header := []byte{0xff, 0xc4, 0, 22, 0x10, 1, 1, 0, 0, 0, 0, 0, 1}
	header = append(header, make([]byte, 8)...)
	header = append(header, 1, 0, 0xf0, 0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0x10)
	pair := append([]byte{0xc0}, bytes.Repeat([]byte{0x55}, 11)...)
	pair = append(pair, 0x56)
	blocks := ((cfg.Width + 7) / 8) * ((cfg.Height + 7) / 8)
	data = append(data[:last], header...)
	data = append(data, bytes.Repeat(pair, blocks/2)...)
	data = append(data, 0xff, 0xd9)
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(data), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decode := func(src []byte) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(src), "jpeg", cfg, w, h, DecodeOptions{Size: uint64(len(src))})
	}
	got, err := decode(data)
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("changed block boundary: %v", err)
	}
	data[len(data)-3] = 0x55 // replace the final EOB with one more coefficient
	if img, err := decode(data); err == nil || img != nil {
		t.Fatal("accepted unterminated final block")
	}
}

func TestProgressiveRefinementRunCorrections(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// The first refinement creates eight coefficients per block:
	// 0 + sign, repeated eight times, then 10000000 for EOB.
	blocks := ((cfg.Width + 7) / 8) * ((cfg.Height + 7) / 8)
	first := bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0x21})
	if first < 23 || blocks != 32767+14421 {
		t.Fatal("unexpected refinement layout")
	}
	header := bytes.Clone(data[:first+10])
	table := header[first-23 : first]
	table[6], table[12], table[21], table[22] = 0, 1, 1, 0
	input := append(header, bytes.Repeat([]byte{0x55, 0x55, 0x80}, blocks)...)
	// Preserve the DC and chroma scans. The last refinement's EOB
	// runs can only consume a correction byte once the preceding
	// refinement has completed the corresponding block.
	input = append(input, data[first+15:len(data)-4]...)
	input = append(input, make([]byte, 32767)...)
	input = append(input, 0x61, 0x54)
	input = append(input, make([]byte, 14421)...)
	input[len(input)-1] = 3 // two padding bits
	input = append(input, 0xff, 0xd9)
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(input), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decode := func(p []byte) (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(p), "jpeg", cfg, w, h, DecodeOptions{Size: uint64(len(p))})
	}
	got, err := decode(input)
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("rejected valid correction bytes: %v", err)
	}
	bad := slices.Delete(input, len(input)-4, len(input)-3)
	if got, err := decode(bad); got != nil || err == nil {
		t.Fatal("accepted a missing correction byte")
	}
}

func TestProgressiveRefinementDistantSlots(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	first := bytes.Index(data, []byte{0xff, 0xda, 0, 8, 1, 1, 0, 1, 63, 0x21})
	last := bytes.LastIndex(data, []byte{0xff, 0xc4})
	if first < 23 || last < first+15 || last+33 > len(data) {
		t.Fatal("unexpected refinement layout")
	}
	blocks := ((cfg.Width + 7) / 8) * ((cfg.Height + 7) / 8)
	// 0 = next vacancy, 10 = seventh vacancy, 1100 = ZRL, 1101 = EOB.
	// Four pairs of 01 101 set slots 1, 8, 9, 16, 17, 24, 25 and 32.
	// The ZRL skips slots 33..48 without creating a ninth coefficient
	// to correct in the next scan. Two 28-bit blocks fit in seven bytes.
	header := []byte{0xff, 0xc4, 0, 23, 0x10, 1, 1, 0, 2}
	header = append(header, make([]byte, 12)...)
	header = append(header, 1, 0x61, 0xf0, 0)
	input := append(bytes.Clone(data[:first-23]), header...)
	input = append(input, data[first:first+10]...)
	input = append(input, bytes.Repeat([]byte{0x6b, 0x5a, 0xdc, 0xd6, 0xb5, 0xad, 0xcd}, blocks/2)...)
	input = append(input, data[first+15:last]...)
	// Each ZRL (0) skips 16 vacancies, consuming 5, 3 and 0
	// correction bits respectively. 1000 + sign fills slot 63.
	table := bytes.Clone(data[last : last+23])
	table[6], table[8], table[21], table[22] = 0, 1, 0xf0, 0x61
	finalSymbol := len(input) + 22
	input = append(input, table...)
	input = append(input, data[last+23:last+33]...)
	input = append(input, bytes.Repeat([]byte{0x7d, 0xd1}, blocks)...)
	input = append(input, 0xff, 0xd9)
	w, h := cfg.Width/8, cfg.Height/8
	want, err := DecodeThumbnail(bytes.NewReader(input), "jpeg", cfg, w, h, DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	decode := func() (image.Image, error) {
		return DecodeThumbnail(bytes.NewReader(input), "jpeg", cfg, w, h, DecodeOptions{Size: uint64(len(input))})
	}
	got, err := decode()
	if err != nil || !bytes.Equal(got.(*image.RGBA).Pix, want.(*image.RGBA).Pix) {
		t.Fatalf("rejected valid slot sequence: %v", err)
	}
	input[finalSymbol] = 0x71 // eighth vacancy would be slot 64
	if got, err := decode(); got != nil || err == nil {
		t.Fatal("accepted insertion past the last slot")
	}
}

func TestProgressiveRefinementDamage(t *testing.T) {
	data, err := os.ReadFile("testdata/rows-444.jpg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// Initial AC scans and their refinements all contain the same two
	// EOB runs. Preserve later scans, including the DC refinement.
	for _, scan := range [][]byte{
		{1, 0, 1, 5, 2}, {3, 1, 1, 63, 1}, {2, 1, 1, 63, 1}, {1, 0, 6, 63, 2},
		{1, 0, 1, 63, 0x21}, {3, 1, 1, 63, 0x10}, {2, 1, 1, 63, 0x10}, {1, 0, 1, 63, 0x10},
	} {
		start := bytes.Index(data, append([]byte{0xff, 0xda, 0, 8, 1}, scan...))
		if start < 0 || data[start+13] != 0x61 {
			t.Fatal("missing fixture scan")
		}
		for _, damage := range []string{"excess run", "missing bits", "invalid code", "extra byte"} {
			bad := bytes.Clone(data)
			switch damage {
			case "excess run":
				bad[start+13]++
			case "missing bits":
				bad = append(bad[:start+14], bad[start+15:]...)
			case "invalid code":
				bad[start+10] = 0xc0 // 11 has no corresponding symbol.
			case "extra byte":
				bad = slices.Insert(bad, start+15, 0)
			}
			opts := DecodeOptions{Size: uint64(len(bad))}
			for _, scale := range []int{8, 2} {
				if scale != 8 && scan[4] < 16 {
					continue // Larger IDCTs use libjpeg for the initial AC scans.
				}
				if got, err := TranscodeJPEG(bytes.NewReader(bad), cfg, cfg.Width/scale, cfg.Height/scale, 80, opts); got != nil || err == nil {
					t.Errorf("accepted %s in scan %x at 1/%d", damage, scan, scale)
				}
			}
		}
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

func TestSizedEncodedImage(t *testing.T) {
	src := bytes.Repeat([]byte{0x6f}, 66000)
	size := uint64(len(src))
	for _, n := range []uint64{0, size} {
		got, err := readEncodedImage(bytes.NewReader(src), n)
		if err != nil || !bytes.Equal(got, src) {
			t.Fatalf("size %d: got %d bytes, %v", n, len(got), err)
		}
	}
	for _, n := range []uint64{size - 1, size + 1, MaxEncodedImageBytes + 1, ^uint64(0)} {
		if _, err := readEncodedImage(bytes.NewReader(src), n); err == nil {
			t.Fatalf("accepted size %d", n)
		}
	}
	badCRC := errors.New("bad checksum at EOF")
	r := io.MultiReader(bytes.NewReader(src), iotest.ErrReader(badCRC))
	if _, err := readEncodedImage(r, size); !errors.Is(err, badCRC) {
		t.Fatalf("lost final read error: %v", err)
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

func TestWebPRowWorkers(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1280, 1600))
	for i := 0; i < len(src.Pix); i += 4 {
		src.Pix[i], src.Pix[i+1], src.Pix[i+3] = byte(i/4), byte(i/src.Stride), 255
	}
	data, err := EncodeWebP(src)
	if err != nil {
		t.Fatal(err)
	}
	var reference []byte
	for _, workers := range []int{1, 2} {
		calls := 0
		opts := DecodeOptions{Size: uint64(len(data)), RowThreads: func(parallel bool) int {
			if !parallel {
				t.Error("opaque VP8 cannot use second worker")
			}
			calls++
			return workers
		}}
		img, err := DecodeWebP(bytes.NewReader(data), 320, 400, opts)
		if err != nil || calls != 1 {
			t.Fatalf("%d workers: %v, %d requests", workers, err, calls)
		}
		pixels := img.(*image.RGBA).Pix
		if reference != nil && !bytes.Equal(reference, pixels) {
			t.Fatal("parallel VP8 changed thumbnail pixels")
		}
		reference = pixels
	}
	src.Pix[3] = 0
	alpha, err := EncodeWebP(src)
	if err != nil {
		t.Fatal(err)
	}
	opts := DecodeOptions{RowThreads: rejectRowWorkers(t)}
	if _, err := DecodeWebP(bytes.NewReader(alpha), 320, 400, opts); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeWebP(bytes.NewReader(data), 1280, 1600, opts); err != nil {
		t.Fatal(err)
	}
}

func TestWebPScaledDecode(t *testing.T) {
	// A solid blue lossless 640x320 frame.
	data, err := base64.StdEncoding.DecodeString("UklGRioAAABXRUJQVlA4TB4AAAAvf8JPAAcQ0f/+BwQkSf/3B0b0P+M///nPf/7zfwI=")
	if err != nil {
		t.Fatal(err)
	}
	opts := DecodeOptions{Size: uint64(len(data)), RowThreads: rejectRowWorkers(t)}
	img, err := DecodeWebP(bytes.NewReader(data), 320, 160, opts)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Size() != image.Pt(320, 160) {
		t.Fatal(img.Bounds())
	}
	r, _, b, _ := img.At(40, 50).RGBA()
	if b <= r {
		t.Fatal("expected blue")
	}
	if _, err := DecodeWebP(bytes.NewReader(data[:20]), 320, 160, DecodeOptions{}); err == nil {
		t.Fatal("accepted truncated WebP")
	}
}

func TestAVIFScaledDecode(t *testing.T) {
	vol, err := Open("../reader/testdata/colors-avif.cbz")
	if err != nil {
		t.Fatal(err)
	}
	defer vol.Close()
	stream, err := vol.Pages[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	got, err := (DecodeOptions{Size: vol.Pages[0].ImageBytes()}).DecodeAVIF(stream, 320, 200, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds().Size() != image.Pt(320, 200) {
		t.Fatal(got.Bounds())
	}
	r, _, b, _ := got.At(21, 21).RGBA()
	if r <= b {
		t.Fatal("expected red thumbnail")
	}
	if _, err := (DecodeOptions{Size: 0}).DecodeAVIF(bytes.NewReader([]byte("0000ftypavif")), 320, 200, 1); err == nil {
		t.Fatal("accepted truncated AVIF")
	}
}

// A full-size compatibility PNG can be much taller than the JPEG/WebP
// encoder limit. Interpret P3 before compositing, retaining the alpha.
func TestDisplayP3FullPage(t *testing.T) {
	p, ok := cicpProfile(12, 13)
	if !ok {
		t.Fatal("missing P3 profile")
	}
	img := image.NewNRGBA(image.Rect(0, 0, 1, 2400))
	img.SetNRGBA(0, 2399, color.NRGBA{160, 80, 48, 128})
	p.Convert(img)
	got := img.NRGBAAt(0, 2399)
	if got.R < 171 || got.R > 173 || got.G < 73 || got.G > 75 || got.B < 37 || got.B > 40 || got.A != 128 || p.NeedsConversion(img, false) {
		t.Fatalf("P3 to sRGB: got %+v", got)
	}
}
