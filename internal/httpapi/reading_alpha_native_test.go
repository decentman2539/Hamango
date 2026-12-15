//go:build nativeimages

package httpapi

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"net/http/httptest"
	"testing"

	"golang.org/x/image/webp"
)

func TestTransparentReadingPage(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1800, 2400))
	rand.New(rand.NewSource(7)).Read(img.Pix)
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i+3] = 255
	}
	for y := 0; y < 300; y++ {
		for x := 0; x < 300; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 220, G: 60, B: 30, A: 128})
		}
	}
	var book bytes.Buffer
	z := zip.NewWriter(&book)
	page, err := z.CreateHeader(&zip.FileHeader{Name: "1.png", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(page, img); err != nil {
		t.Fatal(err)
	}
	// The same page without alpha should also use the compact representation
	// when the input exceeds the large-page threshold.
	for i := 3; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
	}
	page, err = z.CreateHeader(&zip.FileHeader{Name: "2.png", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if err := encoder.Encode(page, img); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	_, app, prefix, secret := pageFixture(t, book.Bytes())
	r := httptest.NewRequest("GET", prefix+"/pages/1?quality=save", nil)
	r.Header.Set("X-API-Key", secret)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Header().Get("Content-Type") != "image/webp" || w.Body.Len() >= book.Len()*4/5 {
		t.Fatalf("got %s, %d bytes", w.Header().Get("Content-Type"), w.Body.Len())
	}
	got, err := webp.Decode(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	p := color.NRGBAModel.Convert(got.At(50, 50)).(color.NRGBA)
	if got.Bounds().Dx() != 1200 || p.A != 128 || p.R < 205 || p.G > 75 {
		t.Fatalf("unexpected transparent region %v at %v", p, got.Bounds())
	}
	r = httptest.NewRequest("GET", prefix+"/pages/2?quality=large", nil)
	r.Header.Set("X-API-Key", secret)
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/webp" {
		t.Fatalf("large opaque PNG returned %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	if cfg, err := webp.DecodeConfig(w.Body); err != nil || cfg.Width != 1200 || cfg.Height != 1600 {
		t.Fatalf("large opaque PNG: %v %v", cfg, err)
	}
	r = httptest.NewRequest("GET", prefix+"/pages/2?quality=save", nil)
	r.Header.Set("X-API-Key", secret)
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w = httptest.NewRecorder()
	app.ServeHTTP(w, r)
	if w.Code != 304 {
		t.Fatalf("large and save did not share a validator: %d", w.Code)
	}
}
