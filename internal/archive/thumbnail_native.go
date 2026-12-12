//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -ljpeg -lpng
#include <stdint.h>
#include <jmorecfg.h>
int mgJPEG(uintptr_t input, uint8_t *pixels, int w, int h, int width, int height, int denom);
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

// The codecs borrow the handle and output pixels only for the synchronous call.
// Read from the archive in chunks without retaining a copy of the encoded page.
//
//export mgReadImage
func mgReadImage(input C.uintptr_t, buf *C.uint8_t, size C.size_t) C.size_t {
	r := cgo.Handle(input).Value().(io.Reader)
	n, _ := io.ReadFull(r, unsafe.Slice((*byte)(unsafe.Pointer(buf)), int(size)))
	return C.size_t(n)
}

// DecodeThumbnail reduces JPEG during IDCT and PNG as rows arrive. JPEG may
// return a slightly larger intermediate for a final box filter in the reader.
func DecodeThumbnail(r io.Reader, format string, cfg image.Config, width, height int) (image.Image, error) {
	w, h := cfg.Width, cfg.Height
	if width < 1 || height < 1 || w < width || h < height || w > 32000000/h {
		return nil, errors.New("invalid thumbnail dimensions")
	}
	denom := 1
	switch format {
	case "jpeg":
		if cfg.ColorModel == color.CMYKModel || w > C.JPEG_MAX_DIMENSION || h > C.JPEG_MAX_DIMENSION {
			return jpeg.Decode(r)
		}
		for denom < 8 && w/(2*denom) >= width && h/(2*denom) >= height {
			denom *= 2
		}
		width, height = (w+denom-1)/denom, (h+denom-1)/denom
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
	input := cgo.NewHandle(r)
	defer input.Delete()
	pixels := (*C.uint8_t)(&out.Pix[0])
	var ok C.int
	if format == "jpeg" {
		ok = C.mgJPEG(C.uintptr_t(input), pixels, C.int(w), C.int(h), C.int(width), C.int(height), C.int(denom))
	} else {
		ok = C.mgPNG(C.uintptr_t(input), pixels, C.int(w), C.int(h), C.int(width), C.int(height))
	}
	if ok == 0 {
		return nil, errors.New("cannot decode " + format + " thumbnail")
	}
	return out, nil
}
