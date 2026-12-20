package reader

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"github.com/disintegration/imaging"
)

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
