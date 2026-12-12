package httpapi

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mangagopher/internal/archive"
)

func TestReadingVariants(t *testing.T) {
	var data, large, small bytes.Buffer
	img := image.NewGray(image.Rect(0, 0, 1600, 2400))
	rand.New(rand.NewSource(42)).Read(img.Pix)
	if err := jpeg.Encode(&large, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&small, image.NewGray(image.Rect(0, 0, 200, 300)), nil); err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(&data)
	for i := 1; i <= 100; i++ {
		f, err := z.Create(fmt.Sprintf("%d.jpg", i))
		if err != nil {
			t.Fatal(err)
		}
		src := small.Bytes()
		if i == 1 {
			src = large.Bytes()
		}
		if _, err = f.Write(src); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	_, app, prefix, secret := pageFixture(t, data.Bytes())
	get := func(path, etag, key, encoding string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, prefix+path, nil)
		r.Header.Set("X-API-Key", key)
		r.Header.Set("If-None-Match", etag)
		r.Header.Set("Accept-Encoding", encoding)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	const save = "/pages/1?quality=save"
	original := get("/pages/1", "", secret, "gzip")
	if !bytes.Equal(original.Body.Bytes(), large.Bytes()) || original.Header().Get("Content-Encoding") != "" {
		t.Fatal("original changed")
	}
	t.Run("quality", func(t *testing.T) {
		w := get(save, original.Header().Get("ETag"), secret, "gzip")
		cfg, err := jpeg.DecodeConfig(w.Body)
		if w.Code != 200 || err != nil || cfg.Width != 1200 || cfg.Height != 1800 || w.Body.Len() >= large.Len()*4/5 {
			t.Fatalf("save returned %d %dx%d, %v", w.Code, cfg.Width, cfg.Height, err)
		}
		tag := w.Header().Get("ETag")
		if tag != "" {
			if get(save, tag, "", "").Code != 401 {
				t.Fatal("conditional request bypassed login")
			}
			cached := get(save, tag, secret, "")
			if cached.Code != 304 || cached.Body.Len() != 0 || cached.Header().Get("Cache-Control") != "private, no-cache" {
				t.Fatal("bad revalidation")
			}
			if get("/pages/1", tag, secret, "").Code != 200 {
				t.Fatal("variant matched original")
			}
		}
		if w := get("/pages/2?quality=save", "", secret, ""); !bytes.Equal(small.Bytes(), w.Body.Bytes()) {
			t.Fatal("small page changed")
		}
		thumb := get(save+"&thumbnail=1", tag, secret, "")
		if c, err := jpeg.DecodeConfig(thumb.Body); err != nil || c.Width > 320 {
			t.Fatal("thumbnail variant lost")
		}
	})
	t.Run("dimensions", func(t *testing.T) {
		plain := get("/page-sizes", "", secret, "gzip;q=0")
		compressed := get("/page-sizes", "", secret, "gzip")
		if compressed.Header().Get("Content-Encoding") != "gzip" || plain.Header().Get("Content-Encoding") != "" || compressed.Body.Len() >= plain.Body.Len() {
			t.Fatal("size response not negotiated")
		}
		gz, err := gzip.NewReader(compressed.Body)
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		if raw, err := io.ReadAll(gz); err != nil || !bytes.Equal(raw, plain.Body.Bytes()) {
			t.Fatal("sizes changed")
		}
	})
}

func TestStaticEncodings(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "assets"), 0700); err != nil {
		t.Fatal(err)
	}
	const name = "/assets/index-ABC_1234.js"
	for _, ext := range []string{"", ".br", ".gz"} {
		if err := os.WriteFile(filepath.Join(dir, name+ext), []byte("asset"+ext), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := staticFiles(http.Dir(dir))
	for _, tc := range []struct{ accept, encoding, ext string }{
		{"", "", ""}, {"br, gzip", "br", ".br"}, {"gzip;q=0, br;q=0", "", ""}, {"br;q=0.2, gzip", "gzip", ".gz"}, {"gzip;q=0, *;q=1", "br", ".br"},
		{"identity, br;q=0.5", "", ""}, {"*;q=0, identity", "", ""},
	} {
		r := httptest.NewRequest("GET", name, nil)
		r.Header.Set("Accept-Encoding", tc.accept)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != 200 || w.Body.String() != "asset"+tc.ext || w.Header().Get("Content-Encoding") != tc.encoding || !strings.Contains(w.Header().Get("Content-Type"), "javascript") || w.Header().Get("Vary") != "Accept-Encoding" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("%q: %d %v", tc.accept, w.Code, w.Header())
		}
	}
	if err := os.Remove(filepath.Join(dir, name+".br")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		accept   string
		status   int
		encoding string
	}{
		{"br", 200, ""}, {"br, gzip", 200, "gzip"}, {"br, identity;q=0", 406, ""}, {"*;q=0", 406, ""},
	} {
		r := httptest.NewRequest("GET", name, nil)
		r.Header.Set("Accept-Encoding", tc.accept)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Content-Encoding") != tc.encoding {
			t.Errorf("missing br, %q: %d %v", tc.accept, w.Code, w.Header())
		}
	}
}

func TestPageSizesEncodingPreference(t *testing.T) {
	for _, tc := range []struct {
		accept        string
		pages, status int
		encoding      string
	}{
		{"gzip", 1, 200, ""}, {"identity;q=0, gzip", 1, 200, "gzip"},
		{"identity, gzip;q=0.1", 100, 200, ""}, {"br, *;q=0", 100, 406, ""},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Encoding", tc.accept)
		w := httptest.NewRecorder()
		writePageSizes(w, r, make([]archive.PageSize, tc.pages))
		if w.Code != tc.status || w.Header().Get("Content-Encoding") != tc.encoding {
			t.Errorf("%q: %d %v", tc.accept, w.Code, w.Header())
		}
	}
}
