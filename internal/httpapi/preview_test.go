package httpapi

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
	"mangagopher/internal/reader"
)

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
	app := Handler(lib, nil, accounts, nil, nil, nil, nil, covers)
	return db, app, "/api/books/" + lib.List()[0].ID, key.Secret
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
		if err := db.QueryRow("SELECT count(*) FROM page_previews").Scan(&got); err != nil || got != want {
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
