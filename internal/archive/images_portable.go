//go:build !nativeimages

package archive

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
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
func (opts DecodeOptions) DecodeAVIF(r io.Reader, _, _, _ int) (image.Image, error) {
	if opts.Size > MaxEncodedImageBytes {
		return nil, errAVIFTooLarge
	}
	input := boundedAVIF(r)
	if opts.Profile == nil {
		return avif.Decode(input)
	}
	br := bufio.NewReader(input)
	for _, limit := range []int{4096, maxICCBytes + (64 << 10)} {
		br = bufio.NewReaderSize(br, limit)
		data, err := br.Peek(limit)
		if err != nil && err != io.EOF {
			return nil, err
		}
		if meta, _ := avifBox(data, "meta"); meta != nil {
			*opts.Profile = primaryAVIFColor(meta)
			break
		}
		if err == io.EOF {
			break
		}
	}
	return avif.Decode(br)
}

func decodeWebPStill(r io.Reader, _, _ int, _ DecodeOptions) (image.Image, error) {
	return webp.Decode(r)
}

func decodeWebPFrame(data []byte, _, _ int, _ func(bool) int) (image.Image, error) {
	return webp.Decode(bytes.NewReader(data))
}

// Portable builds do not link Little CMS. Embedded RGB profiles still
// pass through to JPEG and PNG, and PNG gamma uses the shared lookup.
func (ColorProfile) convertICC(*image.NRGBA) bool { return false }

// The portable codec returns only pixels. Accept the common short-ID
// associations and only properties explicitly linked to the primary item;
// thumbnails, gain maps and alpha planes can have their own colour boxes.
func primaryAVIFColor(meta []byte) ColorProfile {
	id, _ := avifBox(meta, "pitm")
	props, _ := avifBox(meta, "iprp")
	mapping, _ := avifBox(props, "ipma")
	if len(id) != 6 || id[0] != 0 || len(mapping) < 8 || binary.BigEndian.Uint32(mapping) != 0 {
		return ColorProfile{}
	}
	count := binary.BigEndian.Uint32(mapping[4:])
	mapping = mapping[8:]
	var associated [128]bool
	for ; count > 0; count-- {
		if len(mapping) < 3 || len(mapping) < 3+int(mapping[2]) {
			return ColorProfile{}
		}
		end := 3 + int(mapping[2])
		if bytes.Equal(id[4:], mapping[:2]) {
			for _, entry := range mapping[3:end] {
				associated[entry&127] = true
			}
			break
		}
		mapping = mapping[end:]
	}
	boxes, _ := avifBox(props, "ipco")
	var fallback ColorProfile
	for i := 1; i < len(associated) && len(boxes) >= 8; i++ {
		n := int(binary.BigEndian.Uint32(boxes))
		if n < 8 || n > len(boxes) {
			break
		}
		box := boxes[:n]
		boxes = boxes[n:]
		if !associated[i] || n < 12 || string(box[4:8]) != "colr" {
			continue
		}
		switch string(box[8:12]) {
		case "prof", "rICC":
			if p := iccProfile(box[12:]); p.space() == "RGB " {
				return ColorProfile{icc: bytes.Clone(p.icc)}
			}
		case "nclx":
			if n >= 19 {
				fallback, _ = cicpProfile(binary.BigEndian.Uint16(box[12:]), binary.BigEndian.Uint16(box[14:]))
			}
		}
	}
	return fallback
}
