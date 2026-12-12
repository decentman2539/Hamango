//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -lwebp
#include <webp/decode.h>
#include <webp/encode.h>

static int scaledWebP(const uint8_t *data, size_t size, uint8_t *pixels, int width, int height) {
    WebPDecoderConfig cfg;
    if (!WebPInitDecoderConfig(&cfg) ||
        WebPGetFeatures(data, size, &cfg.input) != VP8_STATUS_OK ||
        cfg.input.width * cfg.input.height > 32000000) return 0;
    cfg.options.use_scaling = 1;
    cfg.options.scaled_width = width;
    cfg.options.scaled_height = height;
    cfg.output.colorspace = MODE_rgbA;
    cfg.output.is_external_memory = 1;
    cfg.output.u.RGBA.rgba = pixels;
    cfg.output.u.RGBA.stride = 4 * width;
    cfg.output.u.RGBA.size = 4 * width * height;
    VP8StatusCode result = WebPDecode(data, size, &cfg);
    WebPFreeDecBuffer(&cfg.output);
    return result == VP8_STATUS_OK;
}
*/
import "C"

import (
	"errors"
	"image"
	"io"
	"unsafe"
)

const CanEncodeWebP = true

// EncodeWebP preserves the alpha channel of a downscaled static page.
func EncodeWebP(img *image.NRGBA) ([]byte, error) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if w < 1 || h < 1 || w > 1800 || h > 1800 || img.Stride < 4*w || img.Stride > 1<<30 ||
		int64(len(img.Pix)) < int64(img.Stride)*int64(h-1)+int64(4*w) {
		return nil, errors.New("invalid WebP input")
	}
	var encoded *C.uint8_t
	n := C.WebPEncodeRGBA((*C.uint8_t)(&img.Pix[0]), C.int(w), C.int(h), C.int(img.Stride), 80, &encoded)
	if n == 0 {
		return nil, errors.New("cannot encode WebP page")
	}
	defer C.WebPFree(unsafe.Pointer(encoded))
	return C.GoBytes(unsafe.Pointer(encoded), C.int(n)), nil
}

// DecodeWebP writes directly into the thumbnail buffer during decode.
func DecodeWebP(r io.Reader, width, height int) (image.Image, error) {
	data, err := readEncodedImage(r)
	if err != nil {
		return nil, err
	}
	if width < 1 || height < 1 || width > 32000000/height {
		return nil, errors.New("invalid WebP size")
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	if C.scaledWebP((*C.uint8_t)(&data[0]), C.size_t(len(data)), (*C.uint8_t)(&out.Pix[0]), C.int(width), C.int(height)) == 0 {
		return nil, errors.New("cannot decode WebP frame")
	}
	return out, nil
}
