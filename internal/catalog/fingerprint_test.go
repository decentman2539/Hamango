package catalog

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// work_prints and confirmed ad_samples store these bits verbatim. Preserve
// the original pixel-to-cell arithmetic as a reference for uneven grids.
func referenceFingerprint(img image.Image) pagePrint {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if min(w, h) < 16 {
		return pagePrint{}
	}
	var sums, counts [256]int
	for y := range h {
		for x := range w {
			i := y*16/h*16 + x*16/w
			u, v := x+b.Min.X, y+b.Min.Y
			switch im := img.(type) {
			case *image.Gray:
				sums[i] += int(im.GrayAt(u, v).Y)
			case *image.YCbCr:
				sums[i] += int(im.Y[im.YOffset(u, v)])
			default:
				sums[i] += int(color.GrayModel.Convert(img.At(u, v)).(color.Gray).Y)
			}
			counts[i]++
		}
	}
	var mean int
	for i := range sums {
		sums[i] /= counts[i]
		mean += sums[i]
	}
	mean /= 256
	var p pagePrint
	variance, light := 0, 0
	for i, v := range sums {
		variance += (v - mean) * (v - mean)
		if v > mean {
			p[i/8] |= 1 << (i % 8)
			light++
		}
	}
	if variance < 256*10*10 || min(light, 256-light) < 28 {
		return pagePrint{}
	}
	return p
}

func TestFingerprintImage(t *testing.T) {
	check := func(img image.Image, blank bool) {
		t.Helper()
		want := referenceFingerprint(img)
		if (want == pagePrint{}) != blank {
			t.Fatalf("unexpected reference for %T %v: %x", img, img.Bounds(), want)
		}
		if got := fingerprintImage(img); got != want {
			t.Fatalf("%T %v: got %x, want %x", img, img.Bounds(), got, want)
		}
	}
	check(image.NewGray(image.Rect(0, 0, 31, 29)), true)
	for _, size := range []image.Point{{15, 35}, {16, 16}, {17, 43}, {157, 99}, {319, 479}} {
		// Subimages exercise both a nonzero origin and padded row strides.
		r := image.Rectangle{Min: image.Pt(3, 5), Max: image.Pt(3, 5).Add(size)}
		gray := image.NewGray(r.Inset(-3)).SubImage(r).(*image.Gray)
		yuv := image.NewYCbCr(r.Inset(-3), image.YCbCrSubsampleRatio420).SubImage(r).(*image.YCbCr)
		cmyk := image.NewCMYK(r.Inset(-3)).SubImage(r).(*image.CMYK)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				v := byte(41*(x/7) + 59*(y/11) + x*y%47)
				gray.SetGray(x, y, color.Gray{Y: v})
				yuv.Y[yuv.YOffset(x, y)] = v
				cmyk.SetCMYK(x, y, color.CMYK{C: byte(x), M: v, Y: byte(3 * y), K: v / 3})
			}
		}
		for _, img := range []image.Image{gray, yuv, cmyk} {
			check(img, size.X < 16)
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, yuv, nil); err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(buf.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		got, err := fingerprint(buf.Bytes())
		if err != nil || got != referenceFingerprint(img) {
			t.Fatalf("JPEG %v: %x, %v", size, got, err)
		}
	}
}
