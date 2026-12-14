//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -ljpeg -lpng
#include <stdint.h>
#include <stdlib.h>
#include <jmorecfg.h>
unsigned long mgEncodeJPEG(uint8_t *pixels, int w, int h, int stride, int quality, uint8_t **output);
unsigned long mgJPEG(uintptr_t input, uint64_t size, uint8_t *pixels, int w, int h, int width, int height, int denom, int singleScan, int quality, uint8_t **output, uint64_t limit);
int mgPNG(uintptr_t input, uint8_t *pixels, int w, int h, int width, int height);
*/
import "C"

import (
	"bufio"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"runtime/cgo"
	"unsafe"
)

type thumbnailInput struct {
	io.Reader
	opts DecodeOptions
	err  error
}

// Only libjpeg knows the scan type and sampling factors of this stream.
// Reserve memory after header validation but before allocating coefficients.
//
//export mgReserveJPEG
func mgReserveJPEG(input C.uintptr_t, bytes C.int64_t) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if in.opts.Reserve != nil {
		in.err = in.opts.Reserve(int64(bytes))
		if in.err != nil {
			return 0
		}
	}
	return 1
}

// Buffered progressive scans no longer call Read while decoding each row.
//
//export mgJPEGActive
func mgJPEGActive(input C.uintptr_t) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if in.opts.Context != nil {
		in.err = in.opts.Context.Err()
		if in.err != nil {
			return 0
		}
	}
	return 1
}

// The codecs borrow the handle and output pixels only for the synchronous call.
// Read from the archive in chunks without retaining a copy of the encoded page.
//
//export mgReadImage
func mgReadImage(input C.uintptr_t, buf *C.uint8_t, size C.size_t) C.size_t {
	r := cgo.Handle(input).Value().(io.Reader)
	n, _ := io.ReadFull(r, unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(size)))
	return C.size_t(n)
}

// MaxScaledPagePixels is for reduced single-scan JPEG, row-scaled PNG and opaque lossy WebP.
const MaxScaledPagePixels = 128_000_000

// Both native encoders borrow a four-byte pixel buffer. A subimage can
// retain its parent's stride without padding after the last visible row.
func validEncodeBuffer(w, h, stride, length int) bool {
	return w > 0 && h > 0 && w <= 1800 && h <= 1800 && stride >= 4*w && stride <= 1<<30 &&
		int64(length) >= int64(stride)*int64(h-1)+int64(4*w)
}

func encodeRGBA(img *image.RGBA, quality int) ([]byte, error) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if !validEncodeBuffer(w, h, img.Stride, len(img.Pix)) {
		return nil, errors.New("invalid JPEG input")
	}
	var output *C.uint8_t
	n := C.mgEncodeJPEG((*C.uint8_t)(&img.Pix[0]), C.int(w), C.int(h), C.int(img.Stride), C.int(quality), &output)
	defer C.free(unsafe.Pointer(output))
	if n == 0 || n > 1<<31-1 {
		return nil, errors.New("cannot encode JPEG")
	}
	return C.GoBytes(unsafe.Pointer(output), C.int(n)), nil
}

func jpegScale(w, h, width, height int) (denom, sw, sh int) {
	denom = 1
	for denom < 8 && w/(2*denom) >= width && h/(2*denom) >= height {
		denom *= 2
	}
	return denom, (w + denom - 1) / denom, (h + denom - 1) / denom
}

func fullFrameJPEG(cfg image.Config) bool {
	return cfg.ColorModel == color.CMYKModel || cfg.Width > C.JPEG_MAX_DIMENSION || cfg.Height > C.JPEG_MAX_DIMENSION
}

// TranscodeJPEG returns nil without consuming the input if row-wise
// conversion is unavailable. Large single-scan pages keep the same limits
// and header checks as DecodeThumbnail.
func TranscodeJPEG(r io.Reader, cfg image.Config, width, height, quality int, opts DecodeOptions) ([]byte, error) {
	w, h := cfg.Width, cfg.Height
	if width < 1 || height < 1 || width > 1800 || height > 1800 || w < width || h < height || w > MaxScaledPagePixels/h || fullFrameJPEG(cfg) {
		return nil, nil
	}
	denom, sw, sh := jpegScale(w, h, width, height)
	if sw > 2*width || sh > 2*height {
		return nil, nil
	}
	var singleScan C.int
	if w > MaxThumbnailPixels/h {
		if denom < 4 {
			return nil, nil
		}
		singleScan = 1
	}
	in := &thumbnailInput{Reader: r, opts: opts}
	input := cgo.NewHandle(in)
	defer input.Delete()
	var output *C.uint8_t
	n := C.mgJPEG(C.uintptr_t(input), C.uint64_t(opts.Size), nil, C.int(w), C.int(h), C.int(width), C.int(height), C.int(denom), singleScan, C.int(quality), &output, C.uint64_t(opts.MaxJPEGBytes))
	defer C.free(unsafe.Pointer(output))
	if in.err != nil {
		return nil, in.err
	}
	if opts.MaxJPEGBytes != 0 && uint64(n) > opts.MaxJPEGBytes {
		return nil, ErrJPEGOutputLimit
	}
	if n == 0 || n > 1<<31-1 {
		return nil, errors.New("cannot transcode JPEG")
	}
	return C.GoBytes(unsafe.Pointer(output), C.int(n)), nil
}

// DecodeThumbnail reduces JPEG during IDCT and finishes modest reductions
// as rows arrive. The reader handles larger residual reductions.
func DecodeThumbnail(r io.Reader, format string, cfg image.Config, width, height int, opts DecodeOptions) (image.Image, error) {
	w, h := cfg.Width, cfg.Height
	if width < 1 || height < 1 || w < width || h < height || w > MaxScaledPagePixels/h {
		return nil, errors.New("invalid thumbnail dimensions")
	}
	var singleScan C.int
	fullJPEG := fullFrameJPEG(cfg)
	if w > MaxThumbnailPixels/h && format != "png" {
		// Large pages must never fall back to a full frame or require a
		// full coefficient buffer. Verify the scan count in libjpeg.
		if format != "jpeg" || w/4 < width || h/4 < height || fullJPEG {
			return nil, errors.New("image too large for full-frame decoding")
		}
		singleScan = 1
	}
	denom := 1
	switch format {
	case "jpeg":
		if fullJPEG {
			if opts.Reserve != nil {
				if err := opts.Reserve(int64(w) * int64(h) * 6); err != nil {
					return nil, err
				}
			}
			return jpeg.Decode(r)
		}
		var sw, sh int
		denom, sw, sh = jpegScale(w, h, width, height)
		if sw > 2*width || sh > 2*height {
			width, height = sw, sh
		}
		// Reserve the actual RGBA frame before allocating it. libjpeg
		// refines this estimate once it knows the scan layout.
		if opts.Reserve != nil {
			if err := opts.Reserve(int64(width) * int64(height) * 4); err != nil {
				return nil, err
			}
		}
	case "png":
		buffer := bufio.NewReader(r)
		header, err := buffer.Peek(29)
		if err != nil {
			return nil, err
		}
		// Adam7 revisits each row across passes. The Go fallback can hold
		// a full 16-bit RGBA frame. libpng needs the scaled output, input
		// rows and one row of box accumulators.
		fullPNG := header[28] != 0 || w > 1000000 || h > 1000000
		if w > MaxThumbnailPixels/h && (fullPNG || width > 1800 || height > 1800) {
			return nil, errors.New("large PNG requires row scaling")
		}
		if opts.Reserve != nil {
			cost := int64(width)*int64(height)*4 + int64(w)*16 + int64(width)*40 + (1 << 20)
			if fullPNG {
				cost = int64(w) * int64(h) * 8
			}
			if err := opts.Reserve(cost); err != nil {
				return nil, err
			}
		}
		if fullPNG {
			return png.Decode(buffer)
		}
		r = buffer
	default:
		return nil, errors.New("unsupported thumbnail format")
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	in := &thumbnailInput{Reader: r, opts: opts}
	input := cgo.NewHandle(in)
	defer input.Delete()
	pixels := (*C.uint8_t)(&out.Pix[0])
	var ok C.int
	if format == "jpeg" {
		ok = C.int(C.mgJPEG(C.uintptr_t(input), C.uint64_t(opts.Size), pixels, C.int(w), C.int(h), C.int(width), C.int(height), C.int(denom), singleScan, 0, nil, 0))
		if in.err != nil {
			return nil, in.err
		}
	} else {
		ok = C.mgPNG(C.uintptr_t(input), pixels, C.int(w), C.int(h), C.int(width), C.int(height))
	}
	if ok == 0 {
		return nil, errors.New("cannot decode " + format + " thumbnail")
	}
	return out, nil
}
