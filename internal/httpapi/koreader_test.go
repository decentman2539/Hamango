package httpapi

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mangagopher/internal/access"
	"mangagopher/internal/archive"
	"mangagopher/internal/catalog"
	"mangagopher/internal/reader"
)

func TestKOReaderSyncWithCopiesAcrossLibraries(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, second := t.TempDir(), t.TempDir()
	content, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(root, "sample.pdf"), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := catalog.Load(first, db)
	if err != nil {
		t.Fatal(err)
	}
	other, err := lib.AddLibrary("Second", second)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "device")
	if err != nil {
		t.Fatal(err)
	}
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	hash, err := archive.KOReaderDocumentID(filepath.Join(first, "sample.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerKOReader(mux, accounts, lib, progress)
	sync := func(page int, want int) {
		t.Helper()
		req := httptest.NewRequest("PUT", "/koreader/syncs/progress", strings.NewReader(fmt.Sprintf(`{"document":%q,"progress":"%d"}`, hash, page)))
		req.Header.Set("X-Auth-User", key.Secret)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("sync page %d: status %d, body %s", page, w.Code, w.Body.String())
		}
	}
	sync(1, 200)
	if err := accounts.SetPermission(1, other.ID, true); err != nil {
		t.Fatal(err)
	}
	sync(2, 409)
	for _, book := range lib.List() {
		page, err := progress.RecordedPage(1, book.ID)
		want := 0
		if book.LibraryID == 1 {
			want = 1
		}
		if err != nil || page != want {
			t.Fatalf("library %d: got page %d, want %d: %v", book.LibraryID, page, want, err)
		}
	}
	if err := accounts.SetPermission(1, 1, false); err != nil {
		t.Fatal(err)
	}
	sync(2, 200)
	if err := accounts.SetPermission(1, other.ID, false); err != nil {
		t.Fatal(err)
	}
	sync(1, 404)
}

func TestKOReaderShortenedEPUB(t *testing.T) {
	root := t.TempDir()
	filename := filepath.Join(root, "story.epub")
	content, err := os.ReadFile("../archive/testdata/chapters.epub")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, content, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "tablet")
	if err != nil {
		t.Fatal(err)
	}
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	hash, err := archive.KOReaderDocumentID(filename)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	registerKOReader(mux, accounts, lib, progress)
	want, _, err := archive.EncodeEPUBPosition(filename, book.Pages, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		page   int
		device reader.Device
	}{
		{99, reader.Device{}},
		{99, reader.Device{Position: "/body/DocFragment[99].0", Percentage: 1}},
		{book.Pages, reader.Device{}},
	} {
		if err := progress.SaveDeviceLocation(1, book.ID, reader.Location{Page: tc.page, Block: 99}, tc.device); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/koreader/syncs/progress/"+hash, nil)
		req.Header.Set("X-Auth-User", key.Secret)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		var doc syncDocument
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil || doc.Position != want {
			t.Errorf("expected final chapter start %s, got %d %s", want, w.Code, w.Body.String())
		}
	}
}
