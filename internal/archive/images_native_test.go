//go:build nativeimages

package archive

import (
	"bytes"
	"encoding/base64"
	"image"
	"testing"
)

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
