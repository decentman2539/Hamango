package httpapi

import (
	"archive/zip"
	"bytes"
	"database/sql"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestStripThumbnail(t *testing.T) {
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	img := image.NewRGBA(image.Rect(0, 0, 200, 2100))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	for i, y := range []int{30, 1000, 1880} {
		col := []color.RGBA{{220, 30, 30, 255}, {30, 220, 30, 255}, {30, 30, 220, 255}}[i]
		draw.Draw(img, image.Rect(0, y, 200, y+160), image.NewUniform(col), image.Point{}, draw.Src)
	}
	for name, page := range map[string]image.Image{"1.png": img, "2.png": image.NewGray(image.Rect(0, 0, 160, 240))} {
		f, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, page); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	_, app, prefix, secret := pageFixture(t, data.Bytes())
	get := func(path, tag, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", prefix+path, nil)
		r.Header.Set("X-API-Key", key)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	const strip = "/pages/1?thumbnail=strip"
	get("/cover", "", secret)
	full := get("/pages/1?thumbnail=1", "", secret)
	w := get(strip, full.Header().Get("ETag"), secret)
	preview, err := jpeg.Decode(w.Body)
	if w.Code != 200 || err != nil || preview.Bounds().Dx() < 160 || preview.Bounds().Dy() > 400 {
		t.Fatal("expected a compact strip JPEG", w.Code, err)
	}
	for i := range 3 {
		r, g, b, _ := preview.At(preview.Bounds().Dx()/2, preview.Bounds().Dy()*(2*i+1)/6).RGBA()
		values := []uint32{r, g, b}
		if values[i] < 45000 || values[(i+1)%3] > 15000 || values[(i+2)%3] > 15000 {
			t.Fatalf("lost or reordered content in band %d: %v", i, values)
		}
	}
	tag := w.Header().Get("ETag")
	if tag == "" || get(strip, tag, secret).Code != 304 || get(strip, tag, "").Code != 401 {
		t.Fatal("strip variant must validate after authorization")
	}
	if !bytes.Equal(full.Body.Bytes(), get("/pages/1?thumbnail=1", tag, secret).Body.Bytes()) {
		t.Fatal("strip overwrote complete thumbnail")
	}
	if !bytes.Equal(get("/pages/2?thumbnail=strip", "", secret).Body.Bytes(), get("/pages/2?thumbnail=1", "", secret).Body.Bytes()) {
		t.Fatal("cropped ordinary page")
	}
}

func TestCardCoverVariant(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	db, app, prefix, secret := pageFixture(t, data)
	get := func(query, tag, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, prefix+"/cover"+query, nil)
		r.Header.Set("X-API-Key", key)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	set := func(seed int64, width, height int) []byte {
		t.Helper()
		img := image.NewGray(image.Rect(0, 0, width, height))
		rand.New(rand.NewSource(seed)).Read(img.Pix)
		var src bytes.Buffer
		if err := jpeg.Encode(&src, img, nil); err != nil {
			t.Fatal(err)
		}
		id := strings.TrimPrefix(prefix, "/api/books/")
		if _, err := db.Exec("INSERT INTO cover_candidates(book_id,thumbnail) VALUES(?,?); INSERT OR REPLACE INTO cover_choices VALUES(?,1,last_insert_rowid())", id, src.Bytes(), id); err != nil {
			t.Fatal(err)
		}
		return src.Bytes()
	}
	full := set(1, 320, 480)
	const query = "?size=card"
	card := get(query, "", secret)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(card.Body.Bytes()))
	if card.Code != 200 || err != nil || cfg.Width != 224 || cfg.Height != 336 || card.Body.Len() >= len(full) {
		t.Fatal(card.Code, cfg, err, card.Body.Len(), len(full))
	}
	tag := card.Header().Get("ETag")
	if tag == "" || get(query, tag, secret).Code != 304 || get(query, tag, "").Code != 401 {
		t.Fatal("card validation must follow authentication")
	}
	if !bytes.Equal(get("", tag, secret).Body.Bytes(), full) {
		t.Fatal("detail cover was replaced")
	}
	set(2, 320, 480)
	if changed := get(query, tag, secret); changed.Code != 200 || changed.Header().Get("ETag") == tag {
		t.Fatal("stale card after cover replacement")
	}
	small := set(3, 150, 200)
	if !bytes.Equal(get(query, "", secret).Body.Bytes(), small) {
		t.Fatal("upscaled a small cover")
	}
}

func pageFixture(t *testing.T, data []byte) (*sql.DB, http.Handler, string, string) {
	return namedPageFixture(t, "book.cbz", data)
}

func namedPageFixture(t *testing.T, name string, data []byte) (*sql.DB, http.Handler, string, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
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
	if err := accounts.Create("reader@example.test", "reader-password", true); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "reader")
	if err != nil {
		t.Fatal(err)
	}
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { covers.Close() })
	app := Handler(lib, nil, accounts, nil, nil, nil, nil, covers)
	return db, app, "/api/books/" + lib.List()[0].ID, key.Secret
}

func testImageCache(t *testing.T, db *sql.DB) *sql.DB {
	t.Helper()
	var path string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	cache, err := sql.Open("sqlite3", filepath.Join(path+".cache", "images.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cache.Close() })
	return cache
}

func TestArchivePageRevalidation(t *testing.T) {
	for _, name := range []string{"panels.epub", "colors.pdf", "colors.cbr"} {
		t.Run(name, func(t *testing.T) {
			if pageStamp("../archive/testdata/"+name) == "" {
				t.Skip("file version unavailable")
			}
			if name == "colors.pdf" {
				for _, tool := range []string{"pdfinfo", "pdftoppm"} {
					if _, err := exec.LookPath(tool); err != nil {
						t.Skip(tool + " unavailable")
					}
				}
			}
			data, err := os.ReadFile("../archive/testdata/" + name)
			if err != nil {
				t.Fatal(err)
			}
			_, app, prefix, secret := namedPageFixture(t, name, data)
			request := func(tag, key string) *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodGet, prefix+"/pages/1", nil)
				r.Header.Set("X-API-Key", key)
				r.Header.Set("If-None-Match", tag)
				w := httptest.NewRecorder()
				app.ServeHTTP(w, r)
				return w
			}
			w := request("", secret)
			tag := w.Header().Get("ETag")
			if name == "colors.cbr" {
				if w.Code != 200 || tag != "" || w.Body.Len() == 0 {
					t.Fatal("a single file version cannot validate a potentially multipart RAR")
				}
				return
			}
			if w.Code != 200 || tag == "" || w.Body.Len() == 0 {
				t.Fatalf("original status %d, tag %q", w.Code, tag)
			}
			if request(tag, "").Code != 401 || request(tag, secret).Code != 304 {
				t.Fatal("conditional response ignored auth or version")
			}
		})
	}
}

func TestWarmNearbyPreviews(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	db, app, prefix, secret := pageFixture(t, data)
	cache := testImageCache(t, db)
	get := func(path string, login bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, prefix+path, nil)
		if login {
			r.Header.Set("X-API-Key", secret)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	count := func(want int) {
		var got int
		if err := cache.QueryRow("SELECT count(*) FROM page_previews").Scan(&got); err != nil || got != want {
			t.Fatalf("got %d rows, want %d: %v", got, want, err)
		}
	}
	if get("/pages/1?warm=1", false).Code != 401 || get("/pages/9?warm=1", true).Code != 404 {
		t.Fatal("invalid warm request accepted")
	}
	count(0)
	w := get("/pages/2?warm=1", true)
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("warm status %d, body %d bytes", w.Code, w.Body.Len())
	}
	count(4)
	for _, path := range []string{"/pages/1?thumbnail=1", "/pages/2?thumbnail=1", "/pages/3?thumbnail=1", "/cover?page=4"} {
		if w := get(path, true); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	count(4)
	if w := get("/pages/8?warm=1", true); w.Code != 204 {
		t.Fatal(w.Code)
	}
	count(6)
}

func TestPageAndPickerReuseScannedFirstPreview(t *testing.T) {
	const path = "../reader/testdata/jpeg-orientation.cbz"
	if pageStamp(path) == "" {
		t.Skip("file version unavailable")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	db, app, prefix, secret := pageFixture(t, data)
	cache := testImageCache(t, db)
	get := func(suffix string) []byte {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, prefix+suffix, nil)
		r.Header.Set("X-API-Key", secret)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(suffix, w.Code)
		}
		return w.Body.Bytes()
	}
	cover := get("/cover")
	// The first page can come from the cover even if the preview cache is unavailable.
	if _, err := cache.Exec("DROP TABLE page_previews"); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"/pages/1?thumbnail=1", "/cover?page=1"} {
		if !bytes.Equal(get(suffix), cover) {
			t.Fatal("did not reuse first page", suffix)
		}
	}
}
