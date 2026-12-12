//go:build !nativeimages

package archive

import (
	"image"
	"io"

	"github.com/gen2brain/avif"
	"golang.org/x/image/webp"
)

// The portable decoder returns the full frame. The caller handles resizing.
func DecodeAVIF(r io.Reader, _, _ int) (image.Image, error) {
	return avif.Decode(r)
}

func DecodeWebP(r io.Reader, _, _ int) (image.Image, error) {
	return webp.Decode(r)
}
