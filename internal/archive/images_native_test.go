//go:build nativeimages

package archive

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"testing"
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
	got, err := DecodeThumbnail(&file, "png", cfg, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := got.At(1, 1).RGBA()
	if r != 0 || g>>8 != 128 || b != 0 {
		t.Fatalf("palette transparency and averaging: %v, %v, %v", r, g, b)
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
				return DecodeThumbnail(bytes.NewReader(data), format, cfg, 320, 213)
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

func TestWebPScaledDecode(t *testing.T) {
	// A solid blue lossless 640x320 frame.
	data, err := base64.StdEncoding.DecodeString("UklGRioAAABXRUJQVlA4TB4AAAAvf8JPAAcQ0f/+BwQkSf/3B0b0P+M///nPf/7zfwI=")
	if err != nil {
		t.Fatal(err)
	}
	img, err := DecodeWebP(bytes.NewReader(data), 320, 160)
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
	if _, err := DecodeWebP(bytes.NewReader(data[:20]), 320, 160); err == nil {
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
	got, err := DecodeAVIF(stream, 320, 200)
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
	if _, err := DecodeAVIF(bytes.NewReader([]byte("0000ftypavif")), 320, 200); err == nil {
		t.Fatal("accepted truncated AVIF")
	}
}
