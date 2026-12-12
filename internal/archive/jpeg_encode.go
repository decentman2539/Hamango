package archive

import (
	"bytes"
	"image"
	"image/jpeg"
)

// EncodeJPEG encodes a resized preview or reading page. Fully opaque NRGBA
// from the box filter can share its pixels with the premultiplied RGBA path.
func EncodeJPEG(src image.Image, quality int) ([]byte, error) {
	switch img := src.(type) {
	case *image.RGBA:
		return encodeRGBA(img, quality)
	case *image.NRGBA:
		if img.Opaque() {
			return encodeRGBA(&image.RGBA{Pix: img.Pix, Stride: img.Stride, Rect: img.Rect}, quality)
		}
	}
	return encodeGoJPEG(src, quality)
}

func encodeGoJPEG(img image.Image, quality int) ([]byte, error) {
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	return buf.Bytes(), err
}
