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
	"testing"
	"testing/iotest"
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
