package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestImageIndexServesPageAndCoverPicker(t *testing.T) {
	volume := func(width int) []byte {
		t.Helper()
		var data bytes.Buffer
		z := zip.NewWriter(&data)
		for i, name := range []string{"1.jpg", "2.jpg", "3.jpg"} {
			f, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if err := jpeg.Encode(f, image.NewGray(image.Rect(0, 0, width+i*16, 240)), nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	db, app, prefix, admin := pageFixture(t, volume(144))
	var root string
	if err := db.QueryRow("SELECT path FROM library_roots WHERE is_primary").Scan(&root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "book.cbz")
	if pageStamp(path) == "" {
		t.Skip("file version unavailable")
	}
	lib, err := catalog.Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	// Use a separate writer so only persisted previews can satisfy HTTP reads.
	func() {
		c, err := reader.NewCovers(db)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.BindCoverSource(lib.CoverSource)
		// Keep both the header and end marker, but remove the JPEG scan.
		// Only feature extraction can discover this damaged cached page.
		var pathDB string
		if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&pathDB); err != nil {
			t.Fatal(err)
		}
		cache, err := sql.Open("sqlite3", filepath.Join(pathDB+".cache", "images.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		defer cache.Close()
		var sample bytes.Buffer
		if err := jpeg.Encode(&sample, image.NewGray(image.Rect(0, 0, 160, 240)), nil); err != nil {
			t.Fatal(err)
		}
		broken := append(sample.Bytes()[:sample.Len()-32], 0xff, 0xd9)
		book := lib.List()[0]
		stamp := pageStamp(path)
		key := reader.PageValidator(book.ID, path, 2, stamp, reader.ThumbnailVariant)
		if _, err := cache.Exec("INSERT INTO index_previews(version,book_id,thumbnail,source) VALUES(?,?,?,?)", key, book.ID, broken, stamp); err != nil {
			t.Fatal(err)
		}
		lib.ConfigureImageSearch(t.TempDir())
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		done := make(chan struct{})
		go func() {
			defer close(done)
			lib.RunImageSearch(ctx, func(b catalog.Book, stamp string) catalog.WorkPreviews {
				return c.IndexPreviews(b.ID, b.Path, b.CoverVersion(b.FileVersion()), stamp)
			}, nil)
		}()
		defer func() { cancel(); <-done }()
		enabled := true
		if _, err := lib.UpdateLibrary(primaryLibrary(t, lib), catalog.LibraryPatch{ImageSearch: &enabled}); err != nil {
			t.Fatal(err)
		}
		for {
			s := lib.ImageSearchStatus(func(string) bool { return true })
			if s.Indexed == 1 && s.Failed == 0 {
				return
			}
			if ctx.Err() != nil || s.Failed != 0 {
				t.Fatalf("index did not complete: %+v", s)
			}
			time.Sleep(time.Millisecond)
		}
	}()

	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	id, err := accounts.CreateWithID("ordinary@example.test", "test-password", false)
	if err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(id, "ordinary")
	if err != nil {
		t.Fatal(err)
	}
	get := func(url, secret, tag string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", url, nil)
		r.Header.Set("X-API-Key", secret)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s: status %d, want %d", url, w.Code, want)
		}
		return w
	}
	preview := func(url, secret, tag string, width int) string {
		t.Helper()
		w := get(url, secret, tag, 200)
		img, err := jpeg.Decode(w.Body)
		if err != nil || img.Bounds().Dx() != width {
			t.Fatalf("%s: expected valid JPEG of width %d: %v", url, width, err)
		}
		return w.Header().Get("ETag")
	}
	page, picker := prefix+"/pages/2?thumbnail=1", prefix+"/cover?page=3"
	get(picker, key.Secret, "", 403)
	tag := preview(page, key.Secret, "", 160)
	preview(picker, admin, "", 176)
	if tag == "" {
		t.Fatal("missing preview validator")
	}
	get(page, key.Secret, tag, 304)
	var stats reader.CacheStats
	if err := json.Unmarshal(get("/api/admin/image-cache", admin, "", 200).Body.Bytes(), &stats); err != nil {
		t.Fatal(err)
	}
	if stats.Previews.Hits != 2 || stats.Previews.Misses != 0 {
		t.Fatalf("both first requests should hit indexed previews: %+v", stats.Previews)
	}
	if err := accounts.SetLibraryPermissions(id, map[string]bool{primaryLibrary(t, lib): false}); err != nil {
		t.Fatal(err)
	}
	get(page, key.Secret, tag, 404)
	// Do not rescan: the live file stamp must invalidate both reads and 304s.
	if err := os.WriteFile(path, volume(176), 0600); err != nil {
		t.Fatal(err)
	}
	if next := preview(page, admin, tag, 192); next == "" || next == tag {
		t.Fatal("replacement did not change preview validator")
	}
	preview(picker, admin, "", 208)
}
