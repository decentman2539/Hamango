package reader

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"testing"

	"hamango/internal/archive"
)

func TestCrossFormatICC(t *testing.T) {
	ctx := context.Background()
	c := testCovers(t)
	rgb := make([]byte, 160)
	binary.BigEndian.PutUint32(rgb, 160)
	copy(rgb[16:], "RGB XYZ ")
	copy(rgb[36:], "acsp")
	marker := append([]byte("\xff\xe2\x00\xb0ICC_PROFILE\x00\x01\x01"), rgb...)
	src := image.NewRGBA(image.Rect(0, 0, 64, 64))
	draw.Draw(src, src.Bounds(), image.White, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	makePNG := func(profile []byte) []byte {
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		w.Write(profile)
		w.Close()
		return bytes.Join([][]byte{buf.Bytes()[:33], pngChunk("iCCP", append([]byte("Color\x00\x00"), z.Bytes()...)), buf.Bytes()[33:]}, nil)
	}
	for _, tc := range []struct {
		name    string
		profile []byte
		keep    bool
	}{
		{"RGB", rgb, true}, {"truncated", rgb[:123], false}, {"too large", make([]byte, 256<<10+1), false},
	} {
		data, err := c.UploadThumbnail(ctx, makePNG(tc.profile))
		if err != nil || bytes.Contains(data, marker) != tc.keep {
			t.Errorf("%s: expected profile=%v, %v", tc.name, tc.keep, err)
		}
	}
	// 1x1 opaque lossless WebP with an extended header and ICCP.
	still, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvAAAAAAcQ/Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	wp := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x20"), make([]byte, 9)...)
	wp = append(wp, "ICCP\xa0\x00\x00\x00"...)
	wp = append(wp, rgb...)
	wp = append(wp, still[12:]...)
	binary.LittleEndian.PutUint32(wp[4:], uint32(len(wp)-8))
	buf.Reset()
	if err := jpeg.Encode(&buf, src, nil); err != nil {
		t.Fatal(err)
	}
	jpg := bytes.Join([][]byte{buf.Bytes()[:2], marker, buf.Bytes()[2:]}, nil)
	// Large CMYK and RGB profiles often put the first scan beyond 64 KiB.
	pad := append([]byte{0xff, 0xe1, 0x80, 2}, make([]byte, 32768)...)
	long := bytes.Join([][]byte{jpg[:2], pad, pad, jpg[2:]}, nil)
	for kind, input := range map[string][]byte{"webp": wp, "jpeg": jpg, "long JPEG": long} {
		data, err := c.UploadThumbnail(ctx, input)
		if err != nil || !bytes.Contains(data, marker) {
			t.Errorf("%s thumbnail lost ICC: %v", kind, err)
		}
		out, err := convertPNG(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(input)), nil }, archive.DecodeOptions{Context: ctx, Size: uint64(len(input))})
		if err != nil || len(out) < 50 || string(out[37:41]) != "iCCP" {
			t.Errorf("%s to PNG lost ICC: %v", kind, err)
			continue
		}
		if _, err := png.Decode(bytes.NewReader(out)); err != nil {
			t.Fatal(err)
		}
		r, err := zlib.NewReader(bytes.NewReader(out[43+bytes.IndexByte(out[41:], 0):]))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(got, rgb) {
			t.Errorf("%s to PNG: wrong ICC payload: %v", kind, err)
		}
	}
}

func TestPNGLinearGamma(t *testing.T) {
	c := testCovers(t)
	for _, a := range []uint8{255, 128} {
		src := image.NewNRGBA(image.Rect(0, 0, 48, 48))
		draw.Draw(src, src.Bounds(), image.NewUniform(color.NRGBA{160, 80, 48, a}), image.Point{}, draw.Src)
		var buf bytes.Buffer
		if err := png.Encode(&buf, src); err != nil {
			t.Fatal(err)
		}
		gam := pngChunk("gAMA", binary.BigEndian.AppendUint32(nil, 100000))
		input := bytes.Join([][]byte{buf.Bytes()[:33], gam, buf.Bytes()[33:]}, nil)
		data, err := c.UploadThumbnail(context.Background(), input)
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		r, g, b, _ := img.At(16, 16).RGBA()
		for i, v := range []uint32{r, g, b} {
			want := []int{208, 152, 120}[i] * int(a) / 255
			if d := int(v>>8) - want; d < -3 || d > 3 {
				t.Errorf("alpha %d: got %d,%d,%d, channel %d want %d", a, r>>8, g>>8, b>>8, i, want)
				break
			}
		}
	}
}
