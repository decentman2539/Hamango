//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -lavif
#include <avif/avif.h>

// Only expose bytes already buffered by Go. Metadata outside the prefix
// falls back to the full, size-limited decoder.
static avifResult prefixRead(avifIO *io, uint32_t flags, uint64_t offset, size_t n, avifROData *out) {
    const avifROData *prefix = io->data;
    if (offset > prefix->size || n > prefix->size - offset) return AVIF_RESULT_WAITING_ON_IO;
    out->data = prefix->data + offset;
    out->size = n;
    return AVIF_RESULT_OK;
}

static avifDecoder *newDecoder(uint32_t limit) {
    avifDecoder *d = avifDecoderCreate();
    if (d) {
        d->maxThreads = 1;
        d->imageSizeLimit = limit;
        d->ignoreExif = AVIF_TRUE;
        d->ignoreXMP = AVIF_TRUE;
        d->strictFlags = 0;
    }
    return d;
}

typedef struct {
    uint32_t width, height;
    int compact;
} avif_header;

static int prefixSize(const uint8_t *bytes, size_t len, size_t limit, uint32_t pixels, avif_header *header) {
    avifROData data = {bytes, len};
    avifIO io = {.read = prefixRead, .sizeHint = limit, .persistent = AVIF_TRUE, .data = &data};
    avifDecoder *d = newDecoder(pixels);
    if (!d) return 0;
    avifDecoderSetIO(d, &io);
    int ok = avifDecoderParse(d) == AVIF_RESULT_OK;
    if (ok) {
        header->width = d->image->width;
        header->height = d->image->height;
        header->compact = d->image->depth == 8 && !d->alphaPresent &&
                          d->image->yuvFormat == AVIF_PIXEL_FORMAT_YUV420;
    }
    avifDecoderDestroy(d);
    return ok;
}

// The destination is Go memory, valid only for this call.
static avifResult toRGBA(avifImage *img, uint8_t *pixels, uint32_t stride) {
    avifRGBImage rgb;
    avifRGBImageSetDefaults(&rgb, img);
    rgb.depth = 8;
    rgb.format = AVIF_RGB_FORMAT_RGBA;
    rgb.alphaPremultiplied = AVIF_TRUE;
    rgb.pixels = pixels;
    rgb.rowBytes = stride;
    return avifImageYUVToRGB(img, &rgb);
}
*/
import "C"

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"io"
	"runtime"
)

// YUV is decoded before scaling. Keep this below the limits for row codecs.
const MaxScaledAVIFPixels = 40_000_000

// Some encoders write an empty, optional PixelInformationProperty. libavif
// rejects zero planes even when av1C and the bitstream are valid. Treat only
// that exact property as unknown; keep box lengths and associations intact.
// Never search compressed data or change the caller's buffered input.
func avifProperties(data []byte, borrowed bool) []byte {
	boxes := data
	pos := 0
	for _, name := range []string{"meta", "iprp", "ipco", "pixi"} {
		for {
			if len(boxes) < 8 {
				return data
			}
			n := int(binary.BigEndian.Uint32(boxes))
			if n < 8 || n > len(boxes) {
				return data
			}
			if string(boxes[4:8]) == name {
				pos += 8
				boxes = boxes[8:n]
				break
			}
			pos += n
			boxes = boxes[n:]
		}
		if name == "meta" {
			if len(boxes) < 4 {
				return data
			}
			pos += 4
			boxes = boxes[4:]
		}
	}
	if len(boxes) == 5 && binary.BigEndian.Uint32(boxes) == 0 && boxes[4] == 0 {
		if borrowed {
			data = bytes.Clone(data)
		}
		copy(data[pos-4:pos], "free")
	}
	return data
}

func init() {
	decode := func(r io.Reader) (image.Image, error) { return DecodeAVIF(r, 0, 0, 0, 1) }
	config := func(r io.Reader) (image.Config, error) {
		// Some encoders put a free or profile box before the metadata.
		// Grow on demand before resorting to the entire encoded file.
		for size := 4096; size <= 1<<20; size *= 16 {
			buffer := bufio.NewReaderSize(r, size)
			if header, ok := avifHeader(buffer, size); ok {
				return image.Config{ColorModel: color.RGBAModel, Width: int(header.width), Height: int(header.height)}, nil
			}
			r = buffer
			if buffer.Buffered() < size {
				break
			}
		}
		_, cfg, err := readAVIF(r, true, 0, 0, 0, 1)
		return cfg, err
	}
	for _, magic := range []string{"????ftypavif", "????ftypavis"} {
		image.RegisterFormat("avif", magic, decode, config)
	}
}

func avifHeader(r *bufio.Reader, size int) (C.avif_header, bool) {
	var header C.avif_header
	data, err := r.Peek(size)
	if len(data) == 0 || (err != nil && err != io.EOF) {
		return header, false
	}
	data = avifProperties(data, true)
	ok := C.prefixSize((*C.uint8_t)(&data[0]), C.size_t(len(data)), MaxEncodedImageBytes, MaxScaledAVIFPixels, &header)
	return header, ok != 0
}

// CompactAVIF identifies opaque 8-bit 4:2:0 images without consuming the page.
func CompactAVIF(r *bufio.Reader) bool {
	header, ok := avifHeader(r, 4096)
	return ok && header.compact != 0
}

// DecodeAVIF scales the first frame in YUV before allocating RGB pixels.
func DecodeAVIF(r io.Reader, width, height int, size uint64, threads int) (image.Image, error) {
	img, _, err := readAVIF(r, false, width, height, size, threads)
	return img, err
}

func readEncodedImage(r io.Reader, size uint64) ([]byte, error) {
	if size > MaxEncodedImageBytes {
		return nil, errors.New("encoded image too large")
	}
	if size > 0 {
		// Leave room for the final read. ZIP verifies the CRC at EOF, even
		// when the preceding read has already returned the declared length.
		var buf bytes.Buffer
		buf.Grow(int(size) + bytes.MinRead)
		n, err := buf.ReadFrom(io.LimitReader(r, int64(size)+1))
		if err != nil {
			return nil, err
		}
		if uint64(n) != size {
			return nil, errors.New("encoded image size mismatch")
		}
		return buf.Bytes(), nil
	}
	data, err := io.ReadAll(io.LimitReader(r, MaxEncodedImageBytes+1))
	if err == nil && (len(data) == 0 || len(data) > MaxEncodedImageBytes) {
		return nil, errors.New("invalid encoded image size")
	}
	return data, err
}

func readAVIF(r io.Reader, configOnly bool, width, height int, size uint64, threads int) (image.Image, image.Config, error) {
	var cfg image.Config
	data, err := readEncodedImage(r, size)
	if err != nil {
		return nil, cfg, err
	}
	data = avifProperties(data, false)
	// avifDecoderSetIOMemory borrows data until the decoder is destroyed.
	var pinned runtime.Pinner
	pinned.Pin(&data[0])
	defer pinned.Unpin()
	d := C.newDecoder(MaxScaledAVIFPixels)
	if d == nil {
		return nil, cfg, errors.New("cannot allocate AVIF decoder")
	}
	defer C.avifDecoderDestroy(d)
	d.maxThreads = C.int(threads)
	if C.avifDecoderSetIOMemory(d, (*C.uint8_t)(&data[0]), C.size_t(len(data))) != C.AVIF_RESULT_OK || C.avifDecoderParse(d) != C.AVIF_RESULT_OK {
		return nil, cfg, errors.New("invalid AVIF header")
	}
	cfg = image.Config{ColorModel: color.RGBAModel, Width: int(d.image.width), Height: int(d.image.height)}
	if configOnly {
		return nil, cfg, nil
	}
	if cfg.Height < 1 || (cfg.Width > MaxThumbnailPixels/cfg.Height &&
		(width < 1 || height < 1 || width > 1800 || height > 1800 || width > cfg.Width || height > cfg.Height)) {
		return nil, cfg, errors.New("image too large for full-frame decoding")
	}
	if C.avifDecoderNextImage(d) != C.AVIF_RESULT_OK {
		return nil, cfg, errors.New("cannot decode AVIF frame")
	}
	img := d.image
	if width > 0 && height > 0 && (width < int(img.width) || height < int(img.height)) {
		if width > int(img.width) || height > int(img.height) || C.avifImageScale(img, C.uint32_t(width), C.uint32_t(height), &d.diag) != C.AVIF_RESULT_OK {
			return nil, cfg, errors.New("cannot resize AVIF frame")
		}
	}
	out := image.NewRGBA(image.Rect(0, 0, int(img.width), int(img.height)))
	if C.toRGBA(img, (*C.uint8_t)(&out.Pix[0]), C.uint32_t(out.Stride)) != C.AVIF_RESULT_OK {
		return nil, cfg, errors.New("cannot convert AVIF frame")
	}
	return out, cfg, nil
}
