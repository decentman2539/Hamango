//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -ljpeg -lpng
#include <stdint.h>
#include <stdlib.h>
#include <jmorecfg.h>
unsigned long mgEncodeJPEG(uint8_t *pixels, int w, int h, int stride, int quality, uint8_t **output);
int mgJPEG(uintptr_t input, uint8_t *pixels, int w, int h, int width, int height, int denom, int singleScan);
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
	reserveJPEG func(int64) error
	err         error
}

// Only libjpeg knows the scan type and sampling factors of this stream.
// Reserve memory after header validation but before allocating coefficients.
//
//export mgReserveJPEG
func mgReserveJPEG(input C.uintptr_t, bytes C.int64_t) C.int {
	in := cgo.Handle(input).Value().(*thumbnailInput)
	if in.reserveJPEG != nil {
		in.err = in.reserveJPEG(int64(bytes))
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

// MaxPageJPEGPixels only applies to single-scan pages decoded at reduced scale.
const MaxPageJPEGPixels = 64_000_000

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

// DecodeThumbnail reduces JPEG during IDCT and finishes modest reductions
// as rows arrive. The reader handles larger residual reductions.
func DecodeThumbnail(r io.Reader, format string, cfg image.Config, width, height int, reserveJPEG func(int64) error) (image.Image, error) {
	w, h := cfg.Width, cfg.Height
	if width < 1 || height < 1 || w < width || h < height || w > MaxPageJPEGPixels/h {
		return nil, errors.New("invalid thumbnail dimensions")
	}
	var singleScan C.int
	fullJPEG := cfg.ColorModel == color.CMYKModel || w > C.JPEG_MAX_DIMENSION || h > C.JPEG_MAX_DIMENSION
	if w > MaxThumbnailPixels/h {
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
			if reserveJPEG != nil {
				if err := reserveJPEG(int64(w) * int64(h) * 6); err != nil {
					return nil, err
				}
			}
			return jpeg.Decode(r)
		}
		for denom < 8 && w/(2*denom) >= width && h/(2*denom) >= height {
			denom *= 2
		}
		sw, sh := (w+denom-1)/denom, (h+denom-1)/denom
		if sw > 2*width || sh > 2*height {
			width, height = sw, sh
		}
	case "png":
		buffer := bufio.NewReader(r)
		header, err := buffer.Peek(29)
		if err != nil {
			return nil, err
		}
		// Adam7 revisits each row across passes. Use Go for those files.
		if header[28] != 0 || w > 1000000 || h > 1000000 {
			return png.Decode(buffer)
		}
		r = buffer
	default:
		return nil, errors.New("unsupported thumbnail format")
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	in := &thumbnailInput{Reader: r, reserveJPEG: reserveJPEG}
	input := cgo.NewHandle(in)
	defer input.Delete()
	pixels := (*C.uint8_t)(&out.Pix[0])
	var ok C.int
	if format == "jpeg" {
		ok = C.mgJPEG(C.uintptr_t(input), pixels, C.int(w), C.int(h), C.int(width), C.int(height), C.int(denom), singleScan)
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
