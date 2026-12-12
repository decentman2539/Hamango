//go:build nativeimages

package archive

/*
#cgo LDFLAGS: -lavif
#include <avif/avif.h>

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
	"errors"
	"image"
	"image/color"
	"io"
	"runtime"
)

func init() {
	decode := func(r io.Reader) (image.Image, error) { return DecodeAVIF(r, 0, 0) }
	config := func(r io.Reader) (image.Config, error) {
		_, cfg, err := readAVIF(r, true, 0, 0)
		return cfg, err
	}
	for _, magic := range []string{"????ftypavif", "????ftypavis"} {
		image.RegisterFormat("avif", magic, decode, config)
	}
}

// DecodeAVIF scales the first frame in YUV before allocating RGB pixels.
func DecodeAVIF(r io.Reader, width, height int) (image.Image, error) {
	img, _, err := readAVIF(r, false, width, height)
	return img, err
}

func readEncodedImage(r io.Reader) ([]byte, error) {
	const limit = 32 << 20
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err == nil && (len(data) == 0 || len(data) > limit) {
		return nil, errors.New("invalid encoded image size")
	}
	return data, err
}

func readAVIF(r io.Reader, configOnly bool, width, height int) (image.Image, image.Config, error) {
	var cfg image.Config
	data, err := readEncodedImage(r)
	if err != nil {
		return nil, cfg, err
	}
	// avifDecoderSetIOMemory borrows data until the decoder is destroyed.
	var pinned runtime.Pinner
	pinned.Pin(&data[0])
	defer pinned.Unpin()
	d := C.avifDecoderCreate()
	if d == nil {
		return nil, cfg, errors.New("cannot allocate AVIF decoder")
	}
	defer C.avifDecoderDestroy(d)
	d.maxThreads = 1
	d.imageSizeLimit = 32000000
	d.ignoreExif = C.AVIF_TRUE
	d.ignoreXMP = C.AVIF_TRUE
	d.strictFlags = 0
	if C.avifDecoderSetIOMemory(d, (*C.uint8_t)(&data[0]), C.size_t(len(data))) != C.AVIF_RESULT_OK || C.avifDecoderParse(d) != C.AVIF_RESULT_OK {
		return nil, cfg, errors.New("invalid AVIF header")
	}
	cfg = image.Config{ColorModel: color.RGBAModel, Width: int(d.image.width), Height: int(d.image.height)}
	if configOnly {
		return nil, cfg, nil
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
