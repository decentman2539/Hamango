package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
)

func TestSeriesDownload(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	original, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{first, second} {
		dir := filepath.Join(root, "Moon")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"10.pdf", "2.pdf"} {
			if err := os.WriteFile(filepath.Join(dir, name), original, 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	dbPath := filepath.Join(t.TempDir(), "catalog.db")
	store, err := catalog.OpenTags(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db, err := catalog.OpenDatabase(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Load(first, db)
	if err != nil {
		t.Fatal(err)
	}
	firstKey := primaryLibrary(t, lib)
	other, err := lib.AddLibrary("Second", second, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, book := range lib.List() {
		if _, err := db.Exec("UPDATE shelf SET title=? WHERE id=?", strings.TrimSuffix(filepath.Base(book.Path), filepath.Ext(book.Path)), book.ID); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	registerShelf(mux, lib, store)
	request := func(query string, allowed bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/api/series/file?"+query, nil)
		r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, access.User{Permissions: map[string]bool{firstKey: true}, Download: allowed}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	w := request("library="+firstKey+"&series=Moon", true)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	archive, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 2 {
		t.Fatalf("volumes: %d", len(archive.File))
	}
	for i, want := range []string{"2.pdf", "10.pdf"} {
		file := archive.File[i]
		if file.Name != want {
			t.Fatalf("volume %d: %q", i, file.Name)
		}
		body, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(body)
		body.Close()
		if err != nil || !bytes.Equal(content, original) {
			t.Fatalf("volume %q: %v", want, err)
		}
	}
	for _, check := range []struct {
		query   string
		allowed bool
		code    int
	}{
		{"library=1&series=Moon", true, 400},
		{"library=" + other.ID + "&series=Moon", true, 404},
		{"library=" + firstKey + "&series=Moon", false, 403},
		{"library=" + firstKey + "&series=Missing", true, 404},
	} {
		if w := request(check.query, check.allowed); w.Code != check.code {
			t.Errorf("%s got %d want %d", check.query, w.Code, check.code)
		}
	}
}

func TestSeriesZIPPreservesDuplicateBasenames(t *testing.T) {
	var paths []string
	for _, content := range []string{"first", "second"} {
		path := filepath.Join(t.TempDir(), "same.cbz")
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	var output bytes.Buffer
	if err := writeSeriesZIP(&output, paths); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(output.Bytes()), int64(output.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) != 2 {
		t.Fatalf("volumes: %d", len(archive.File))
	}
	for i, name := range []string{"same.cbz", "2/same.cbz"} {
		if archive.File[i].Name != name {
			t.Errorf("entry %d: %q, want %q", i, archive.File[i].Name, name)
		}
	}
}
