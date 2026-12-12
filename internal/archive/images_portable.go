//go:build !nativeimages

package archive

import (
	"archive/zip"
	"bufio"
	"image"
	"io"

	"github.com/gen2brain/avif"
	"golang.org/x/image/webp"
)

func configureReading(*zip.Reader) {}

const MaxPageJPEGPixels = MaxThumbnailPixels

const CanEncodeWebP = false

func EncodeWebP(*image.NRGBA) ([]byte, error) { return nil, nil }

func encodeRGBA(img *image.RGBA, quality int) ([]byte, error) { return encodeGoJPEG(img, quality) }

func CompactAVIF(*bufio.Reader) bool { return false }

func DecodeThumbnail(r io.Reader, _ string, _ image.Config, _, _ int) (image.Image, error) {
	img, _, err := image.Decode(r)
	return img, err
}

// The portable decoder returns the full frame. The caller handles resizing.
func DecodeAVIF(r io.Reader, _, _ int, _ uint64) (image.Image, error) {
	return avif.Decode(r)
}

func DecodeWebP(r io.Reader, _, _ int, _ uint64) (image.Image, error) {
	return webp.Decode(r)
}
