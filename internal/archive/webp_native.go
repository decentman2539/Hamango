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

static int scaledWebP(const uint8_t *data, size_t size, uint8_t *pixels, int width, int height, int parallel) {
    WebPDecoderConfig cfg;
    if (!WebPInitDecoderConfig(&cfg)) return 0;
    cfg.options.use_threads = parallel;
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

// At six bytes per source pixel this allows up to 384 MB of decoder
// workspace, in addition to the compressed input and archive window.
const maxLosslessWebPPixels = 64_000_000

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

func decodeWebPStill(r io.Reader, width, height int, opts DecodeOptions) (image.Image, error) {
	data, err := readEncodedImage(r, opts.Size)
	if err != nil {
		return nil, err
	}
	return decodeWebPFrame(data, width, height, opts)
}

func decodeWebPFrame(data []byte, width, height int, opts DecodeOptions) (image.Image, error) {
	src, size := (*C.uint8_t)(&data[0]), C.size_t(len(data))
	var info C.WebPBitstreamFeatures
	if C.WebPGetFeatures(src, size, &info) != C.VP8_STATUS_OK || info.has_animation != 0 || info.width < 1 || info.height < 1 {
		return nil, errors.New("invalid WebP frame")
	}
	// VP8X can contain either codec. Only opaque VP8 can shrink by rows.
	w, h := int(info.width), int(info.height)
	small := width <= 1800 && height <= 1800 && width <= w && height <= h
	rows := info.format == 1 && info.has_alpha == 0 && small
	if w > MaxScaledPagePixels/h {
		return nil, ErrFullFrameLimit
	}
	if !rows && w > MaxThumbnailPixels/h {
		// VP8L writes directly to the small output, but its internal history
		// can still scale with source area. Bound that workspace separately.
		if !small || info.format != 2 || w > maxLosslessWebPPixels/h || opts.LargeWebP == nil {
			return nil, ErrFullFrameLimit
		}
		if err := opts.LargeWebP(); err != nil {
			return nil, err
		}
	}
	var parallel C.int
	if rows && opts.RowThreads != nil && (width < w || height < h) {
		// libwebp only splits VP8 work at source widths of at least 512.
		if opts.RowThreads(w >= 512) > 1 {
			parallel = 1
		}
	}
	out := image.NewRGBA(image.Rect(0, 0, width, height))
	if C.scaledWebP(src, size, (*C.uint8_t)(&out.Pix[0]), C.int(width), C.int(height), parallel) == 0 {
		return nil, errors.New("cannot decode WebP frame")
	}
	return out, nil
}
