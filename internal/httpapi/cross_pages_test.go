package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
)

func TestCrossPagesAPIRequiresCurrentVersionAndRendersConfirmedPair(t *testing.T) {
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	for i, c := range []color.RGBA{{255, 0, 0, 255}, {0, 0, 255, 255}} {
		entry, err := z.Create(string(rune('1'+i)) + ".jpg")
		if err != nil {
			t.Fatal(err)
		}
		img := image.NewRGBA(image.Rect(0, 0, 80, 60))
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := 0; x < img.Bounds().Dx(); x++ {
				img.SetRGBA(x, y, c)
			}
		}
		if err := jpeg.Encode(entry, img, &jpeg.Options{Quality: 90}); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "book.cbz"), archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("admin@example.test", "admin-password", true); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "cross-page-test")
	if err != nil {
		t.Fatal(err)
	}
	app := Handler(lib, nil, accounts, nil, nil, nil, nil, nil)
	secret := key.Secret
	bookRecord := lib.List()[0]
	prefix := "/api/books/" + bookRecord.ID
	version := bookRecord.FileVersion()
	request := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		r.Header.Set("X-API-Key", secret)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	path := prefix + "/cross-pages/1/2?v=" + version
	if got := request(http.MethodGet, path, ""); got.Code != http.StatusNotFound {
		t.Fatalf("unconfirmed pair status = %d, want 404", got.Code)
	}
	body := `{"fileVersion":"stale","firstPage":1,"secondPage":2,"direction":"rtl","leftCrop":0,"rightCrop":0,"offsetY":0,"gap":4,"confidence":0.9}`
	if got := request(http.MethodPut, prefix+"/cross-pages", body); got.Code != http.StatusConflict {
		t.Fatalf("stale confirmation status = %d, want 409", got.Code)
	}
	if got := request(http.MethodGet, prefix+"/cross-pages/1/2?v=stale", ""); got.Code != http.StatusConflict {
		t.Fatalf("stale stitched status = %d, want 409", got.Code)
	}
	if got := request(http.MethodDelete, prefix+"/cross-pages/1/2?v=stale", ""); got.Code != http.StatusConflict {
		t.Fatalf("stale delete status = %d, want 409", got.Code)
	}
	body = `{"fileVersion":"` + version + `","firstPage":1,"secondPage":2,"direction":"rtl","leftCrop":0,"rightCrop":0,"offsetY":0,"gap":4,"confidence":0.9}`
	if got := request(http.MethodPut, prefix+"/cross-pages", body); got.Code != http.StatusNoContent {
		t.Fatalf("confirmation status = %d, want 204", got.Code)
	}
	list := request(http.MethodGet, prefix+"/cross-pages", "")
	var result struct {
		FileVersion string              `json:"fileVersion"`
		Items       []catalog.CrossPage `json:"items"`
	}
	if list.Code != http.StatusOK || json.Unmarshal(list.Body.Bytes(), &result) != nil || result.FileVersion != version || len(result.Items) != 1 || result.Items[0].Gap != 4 {
		t.Fatalf("cross-page list status=%d body=%s", list.Code, list.Body)
	}
	stitched := request(http.MethodGet, path, "")
	config, err := jpeg.DecodeConfig(bytes.NewReader(stitched.Body.Bytes()))
	if stitched.Code != http.StatusOK || stitched.Header().Get("Content-Type") != "image/jpeg" || err != nil || config.Width != 164 || config.Height != 60 {
		t.Fatalf("stitched status=%d type=%q size=%dx%d err=%v", stitched.Code, stitched.Header().Get("Content-Type"), config.Width, config.Height, err)
	}
	if cached := requestWithHeader(app, http.MethodGet, path, secret, "If-None-Match", stitched.Header().Get("ETag")); cached.Code != http.StatusNotModified {
		t.Fatalf("cached stitched status = %d, want 304", cached.Code)
	}
}

func requestWithHeader(app http.Handler, method, path, secret, key, value string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("X-API-Key", secret)
	r.Header.Set(key, value)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	return w
}
