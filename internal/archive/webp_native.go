//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -lwebp
#include <webp/decode.h>
#include <webp/encode.h>

// The default method (4) spends more time optimizing the bitstream than
// it saves on the wire for an interactive, screen-sized page.
static int encodePage(const uint8_t *pixels, int width, int height, int stride, WebPMemoryWriter *writer) {
    WebPConfig cfg;
    WebPPicture pic;
    if (!WebPConfigInit(&cfg) || !WebPPictureInit(&pic)) return 0;
    cfg.quality = 75;
    cfg.method = 1;
    pic.width = width;
    pic.height = height;
    pic.writer = WebPMemoryWrite;
    pic.custom_ptr = writer;
    int ok = WebPPictureImportRGBA(&pic, pixels, stride) && WebPEncode(&cfg, &pic);
    WebPPictureFree(&pic);
    return ok;
}

static int scaledWebP(const uint8_t *data, size_t size, uint8_t *pixels, int width, int height, int full_limit, int scaled_limit) {
    WebPDecoderConfig cfg;
    if (!WebPInitDecoderConfig(&cfg) ||
        WebPGetFeatures(data, size, &cfg.input) != VP8_STATUS_OK ||
        cfg.input.has_animation || cfg.input.height < 1) return 0;
    if (cfg.input.width > scaled_limit / cfg.input.height) return -1;
    // Only opaque lossy VP8 scales by rows. VP8L and separate alpha
    // planes can require a full source allocation.
    if (cfg.input.width > full_limit / cfg.input.height &&
        (cfg.input.format != 1 || cfg.input.has_alpha || width > 1800 || height > 1800 ||
         width > cfg.input.width || height > cfg.input.height)) return -1;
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
	if !validEncodeBuffer(w, h, img.Stride, len(img.Pix)) {
		return nil, errors.New("invalid WebP input")
	}
	var writer C.WebPMemoryWriter
	C.WebPMemoryWriterInit(&writer)
	defer C.WebPMemoryWriterClear(&writer)
	if C.encodePage((*C.uint8_t)(&img.Pix[0]), C.int(w), C.int(h), C.int(img.Stride), &writer) == 0 {
		return nil, errors.New("cannot encode WebP page")
	}
	return C.GoBytes(unsafe.Pointer(writer.mem), C.int(writer.size)), nil
}

func decodeWebPStill(r io.Reader, width, height int, size uint64) (image.Image, error) {
	data, err := readEncodedImage(r, size)
	if err != nil {
		return nil, err
	}
	return decodeWebPFrame(data, width, height)
}

func decodeWebPFrame(data []byte, width, height int) (image.Image, error) {
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	switch C.scaledWebP((*C.uint8_t)(&data[0]), C.size_t(len(data)), (*C.uint8_t)(&out.Pix[0]), C.int(width), C.int(height), MaxThumbnailPixels, MaxScaledPagePixels) {
	case -1:
		return nil, ErrFullFrameLimit
	case 0:
		return nil, errors.New("cannot decode WebP frame")
	}
	return out, nil
}
