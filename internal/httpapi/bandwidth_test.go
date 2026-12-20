package httpapi

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/archive"
)

func checkJSONTransfer(t *testing.T, app http.Handler, path, session string) {
	t.Helper()
	get := func(enc string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Accept-Encoding", enc)
		if session != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		return w
	}
	plain, zipped := get("gzip;q=0"), get("gzip")
	if plain.Code != 200 || zipped.Code != 200 || plain.Header().Get("Content-Encoding") != "" ||
		zipped.Header().Get("Content-Encoding") != "gzip" || zipped.Header().Get("Vary") != "Accept-Encoding" ||
		plain.Header().Get("X-Total-Count") != zipped.Header().Get("X-Total-Count") ||
		get("identity;q=0,gzip;q=0").Code != http.StatusNotAcceptable {
		t.Fatal("unexpected JSON encoding negotiation", path)
	}
	z, err := gzip.NewReader(bytes.NewReader(zipped.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	data, err := io.ReadAll(z)
	if err != nil || !bytes.Equal(data, plain.Body.Bytes()) || zipped.Body.Len() >= plain.Body.Len() {
		t.Fatal("invalid gzip response", path, err)
	}
	t.Logf("%s identity=%d gzip=%d", path, plain.Body.Len(), zipped.Body.Len())
}

func TestOpenAPITransfer(t *testing.T) {
	checkJSONTransfer(t, http.HandlerFunc(serveOpenAPI), "/api/openapi.json", "")
}

func BenchmarkOpenAPITransfer(b *testing.B) {
	r := httptest.NewRequest("GET", "/api/openapi.json", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	for i := 0; i < b.N; i++ {
		w := httptest.NewRecorder()
		serveOpenAPI(w, r)
		if w.Code != 200 {
			b.Fatal(w.Code)
		}
	}
}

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
		if i == 4 {
			f, err := z.Create("4.png")
			if err != nil {
				t.Fatal(err)
			}
			// A mostly white page can have a small transfer and a huge decode.
			img := image.NewGray(image.Rect(0, 0, 3600, 4800))
			rand.New(rand.NewSource(50)).Read(img.Pix[:350000])
			if err := png.Encode(f, img); err != nil {
				t.Fatal(err)
			}
			continue
		}
		f, err := z.Create(fmt.Sprintf("%d.jpg", i))
		if err != nil {
			t.Fatal(err)
		}
		src := small.Bytes()
		if i == 1 {
			src = large.Bytes()
		} else if i == 3 {
			src = append(bytes.Clone(large.Bytes()), make([]byte, 4<<20)...)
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
	t.Run("large-only", func(t *testing.T) {
		// An ordinary page stays original even when a smaller version is cached.
		if w := get("/pages/1?quality=large", "", secret, ""); !bytes.Equal(w.Body.Bytes(), large.Bytes()) {
			t.Fatal("ordinary image was reduced")
		}
		w := get("/pages/3?quality=large", "", secret, "")
		cfg, err := jpeg.DecodeConfig(w.Body)
		if err != nil || cfg.Width != 1200 || w.Body.Len() >= large.Len() {
			t.Fatalf("large-only width=%d: %v", cfg.Width, err)
		}
		if tag := w.Header().Get("ETag"); tag != "" && get("/pages/3", tag, secret, "").Code != 200 {
			t.Fatal("large-only validator reused for original")
		}
	})
	t.Run("high-resolution-png", func(t *testing.T) {
		raw := get("/pages/4", "", secret, "")
		if raw.Body.Len() >= 1<<20 || raw.Body.Len() < 256<<10 {
			t.Fatalf("fixture size %d", raw.Body.Len())
		}
		w := get("/pages/4?quality=large", raw.Header().Get("ETag"), secret, "")
		cfg, _, err := image.DecodeConfig(w.Body)
		if err != nil || cfg.Width != 1200 || cfg.Height != 1600 {
			t.Fatalf("high resolution page: %d %dx%d %v", w.Code, cfg.Width, cfg.Height, err)
		}
	})
	t.Run("dimensions", func(t *testing.T) {
		read := func(suffix string) []archive.PageSize {
			t.Helper()
			w := get("/page-sizes"+suffix, "", secret, "identity")
			var sizes []archive.PageSize
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sizes) != nil {
				t.Fatalf("dimension request %q failed: %d", suffix, w.Code)
			}
			return sizes
		}
		if got := read("?pages=1,4,100"); len(got) != 3 || got[0].Width != 1600 || got[1].Width != 3600 || got[2].Width != 200 {
			t.Fatalf("wrong selected dimensions: %d entries", len(got))
		}
		var batch []string
		for i := 1; i <= 64; i++ {
			batch = append(batch, fmt.Sprint(i))
		}
		atLimit := strings.Join(batch, ",")
		if len(read("?pages="+atLimit)) != 64 {
			t.Fatal("missing dimensions at batch limit")
		}
		for _, bad := range []string{"", "0", "101", "1,,3", "2,2", "4,1", "2&pages=4", atLimit + ",65", "1%xx"} {
			if w := get("/page-sizes?pages="+bad, "", secret, "identity"); w.Code != 400 {
				t.Errorf("invalid pages %q: %d", bad, w.Code)
			}
		}
		if w := get("/page-sizes?pages=1", "", "", "identity"); w.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated dimensions: %d", w.Code)
		}
		if got := read(""); len(got) != 100 || got[1].Width != 200 {
			t.Fatal("sample polluted full dimensions")
		}
		if got := read("?pages=4,99"); len(got) != 2 || got[0].Height != 4800 || got[1].Height != 300 {
			t.Fatal("wrong window from cached full dimensions")
		}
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
