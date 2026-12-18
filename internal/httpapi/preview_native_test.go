//go:build nativeimages

package httpapi

import (
	"archive/zip"
	"bytes"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestFirstScanPreviewCache(t *testing.T) {
	// 2560x2560 gray, one DC scan followed by a single full AC scan.
	good, err := os.ReadFile("../archive/testdata/preview-gray.jpg")
	if err != nil {
		t.Fatal(err)
	}
	bad := append(bytes.Clone(good[:len(good)-90]), 0xff, 0xd9)
	var book bytes.Buffer
	z := zip.NewWriter(&book)
	for i, data := range [][]byte{good, bad} {
		w, err := z.Create([]string{"1.jpg", "2.jpg"}[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	db, app, prefix, secret := pageFixture(t, book.Bytes())
	cache := testImageCache(t, db)
	get := func(page, tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", prefix+"/pages/"+page+"?thumbnail=1", nil)
		r.Header.Set("X-API-Key", secret)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	for _, page := range []string{"1", "2"} {
		first := get(page, "")
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(first.Body.Bytes()))
		if first.Code != 200 || first.Header().Get("Cache-Control") != "private, no-store" || first.Header().Get("ETag") != "" || err != nil || cfg.Width != 320 {
			t.Fatalf("page %s initial response: %d %v %v", page, first.Code, first.Header(), err)
		}
		deadline := time.Now().Add(3 * time.Second)
		for {
			next := get(page, "")
			tag := next.Header().Get("ETag")
			if page == "2" && next.Code == 500 {
				break
			}
			if page == "1" && tag != "" {
				if next.Code != 200 || !bytes.Equal(next.Body.Bytes(), first.Body.Bytes()) || get(page, tag).Code != 304 {
					t.Fatal("validated preview changed or lost its ETag")
				}
				break
			}
			if time.Now().After(deadline) || next.Code != 200 || tag != "" {
				t.Fatalf("page %s verification: %d %v", page, next.Code, next.Header())
			}
			time.Sleep(time.Millisecond)
		}
	}
	var n int
	if err := cache.QueryRow("SELECT count(*) FROM page_previews").Scan(&n); err != nil || n != 1 {
		t.Fatalf("cached %d previews: %v", n, err)
	}
}
