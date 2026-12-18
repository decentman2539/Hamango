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

	"hamango/internal/access"
	"hamango/internal/archive"
	"hamango/internal/catalog"
	"hamango/internal/reader"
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
	primary := primaryLibrary(t, lib)
	other, err := lib.AddLibrary("Second", second, true)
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
	if err := accounts.SetLibraryPermissions(1, map[string]bool{other.ID: true}); err != nil {
		t.Fatal(err)
	}
	sync(2, 409)
	for _, book := range lib.List() {
		page, err := progress.RecordedPage(1, book.ID)
		want := 0
		if book.LibraryID == primary {
			want = 1
		}
		if err != nil || page != want {
			t.Fatalf("library %s: got page %d, want %d: %v", book.LibraryID, page, want, err)
		}
	}
	if err := accounts.SetLibraryPermissions(1, map[string]bool{primary: false}); err != nil {
		t.Fatal(err)
	}
	sync(2, 200)
	if err := accounts.SetLibraryPermissions(1, map[string]bool{other.ID: false}); err != nil {
		t.Fatal(err)
	}
	sync(1, 404)
}

func TestKOReaderEPUBProgress(t *testing.T) {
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
	mux := withAccounts(http.NotFoundHandler(), accounts, progress, lib, nil, nil)
	want, _, err := archive.EncodeEPUBPosition(filename, book.Pages, 0)
	if err != nil {
		t.Fatal(err)
	}
	const exact = "/body/DocFragment[2]/body/p[2]/text().3"
	t.Run("web resumes at the same paragraph", func(t *testing.T) {
		session, err := accounts.Login("reader@example.test", "test password")
		if err != nil {
			t.Fatal(err)
		}
		request := func(method, path, body string, device bool, status int) *httptest.ResponseRecorder {
			t.Helper()
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			if device {
				req.Header.Set("X-Auth-User", key.Secret)
			} else {
				req.AddCookie(&http.Cookie{Name: "hamango_session", Value: session})
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != status {
				t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
			}
			return w
		}
		const syncPath = "/koreader/syncs/progress"
		webPath := "/api/books/" + book.ID + "/progress?location=true"
		// A browser must be able to see a device update after reading the prior position.
		before := request("GET", webPath, "", false, 200)
		if got := before.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Fatalf("progress Cache-Control = %q", got)
		}
		var initial reader.Location
		if err := json.Unmarshal(before.Body.Bytes(), &initial); err != nil || initial != (reader.Location{Page: 1}) {
			t.Fatalf("initial web location %s", before.Body.String())
		}
		request("PUT", syncPath, fmt.Sprintf(`{"document":%q,"progress":%q,"percentage":0.91,"device":"Tablet","device_id":"tablet-1"}`, hash, exact), true, 200)
		location := request("GET", webPath, "", false, 200)
		var pos reader.Location
		if err := json.Unmarshal(location.Body.Bytes(), &pos); err != nil || pos != (reader.Location{Page: 2, Block: 3}) {
			t.Fatalf("web location %s", location.Body.String())
		}
		request("PUT", webPath, location.Body.String(), false, 204)
		result := request("GET", syncPath+"/"+hash, "", true, 200)
		var doc syncDocument
		if err := json.Unmarshal(result.Body.Bytes(), &doc); err != nil || doc.Position != exact || doc.Percentage != .91 || doc.Device != "Tablet" || doc.DeviceID != "tablet-1" {
			t.Fatalf("device read back %s", result.Body.String())
		}
	})
	for _, tc := range []struct {
		page, block int
		device      reader.Device
		position    string
		fraction    float64
	}{
		{99, 99, reader.Device{}, want, .5},
		{99, 99, reader.Device{Position: "/body/DocFragment[99].0", Percentage: 1}, want, .5},
		{book.Pages, 99, reader.Device{}, want, .5},
		{book.Pages, 99, reader.Device{Position: "/body/DocFragment[2]/body/p[99]/text().3", Percentage: 1, FileVersion: "old"}, want, .5},
		{2, 3, reader.Device{Position: exact, Percentage: .91, FileVersion: "old"}, exact, .91},
	} {
		if err := progress.SaveDeviceLocation(1, book.ID, reader.Location{Page: tc.page, Block: tc.block}, tc.device); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/koreader/syncs/progress/"+hash, nil)
		req.Header.Set("X-Auth-User", key.Secret)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		var doc syncDocument
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &doc) != nil || doc.Position != tc.position || doc.Percentage != tc.fraction {
			t.Errorf("expected %s at %g, got %d %s", tc.position, tc.fraction, w.Code, w.Body.String())
		}
	}
}
