//go:build !nativeimages

package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"image"
	"io"

	"github.com/gen2brain/avif"
	"golang.org/x/image/webp"
)

func configureReading(*zip.Reader) {}

const MaxScaledPagePixels = MaxThumbnailPixels
const MaxScaledAVIFPixels = MaxThumbnailPixels
const MaxScanlinePixels = MaxThumbnailPixels

const CanEncodeWebP = false

func EncodeWebP(*image.NRGBA) ([]byte, error) { return nil, nil }

func encodeRGBA(img *image.RGBA, quality int) ([]byte, error) { return encodeGoJPEG(img, quality) }

func CompactAVIF(*bufio.Reader) bool { return false }

func jpegDimensions(io.Reader) (image.Config, bool) { return image.Config{}, false }

func TranscodeJPEG(io.Reader, image.Config, int, int, int, DecodeOptions) ([]byte, error) {
	return nil, nil
}

func DecodeThumbnail(r io.Reader, format string, cfg image.Config, _, _ int, opts DecodeOptions) (image.Image, error) {
	if opts.Reserve != nil {
		cost := int64(cfg.Width) * int64(cfg.Height) * 6
		if format == "png" {
			cost = int64(cfg.Width) * int64(cfg.Height) * 8
		}
		if err := opts.Reserve(cost); err != nil {
			return nil, err
		}
	}
	img, _, err := image.Decode(r)
	return img, err
}

// The portable decoder returns the full frame. The caller handles resizing.
func DecodeAVIF(r io.Reader, _, _ int, size uint64, _ int) (image.Image, error) {
	if size > MaxEncodedImageBytes {
		return nil, errAVIFTooLarge
	}
	return avif.Decode(boundedAVIF(r))
}

func decodeWebPStill(r io.Reader, _, _ int, _ DecodeOptions) (image.Image, error) {
	return webp.Decode(r)
}

func decodeWebPFrame(data []byte, _, _ int, _ func(bool) int) (image.Image, error) {
	return webp.Decode(bytes.NewReader(data))
}
