package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
	"hamango/internal/scan"
)

func TestLibraryPaths(t *testing.T) {
	var logs bytes.Buffer
	stop := obs.Start(&logs, "debug")
	defer func() {
		stop()
		if t.Failed() {
			return
		}
		for _, field := range []string{`"source_count":4`, `"directory_batch":true`, `"explicit_directory":true`, `"state":"done"`, `"state":"failed"`} {
			if !strings.Contains(logs.String(), field) {
				t.Errorf("missing log field %s", field)
			}
		}
		var walkFailed bool
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, `"msg":"scan.walk"`) && strings.Contains(line, `"result":"failed"`) {
				walkFailed = true
			}
		}
		if !walkFailed || strings.Contains(logs.String(), `"msg":"scan.reconcile"`) {
			t.Error("missing failed walk or unexpected full scan")
		}
		if strings.Contains(logs.String(), "private-sample") || strings.Contains(logs.String(), "absent-dir") {
			t.Error("request paths leaked into logs")
		}
	}()
	root := t.TempDir()
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	add := func(dir, source string) {
		t.Helper()
		name := filepath.Join(dir, source)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const name = "private-sample +[123456] & 50%.zip"
	const a, b = "作者 A/" + name, "B/" + name
	for _, path := range []string{a, b, name} {
		add(root, path)
	}
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tags, err := catalog.OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tags.Close()
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	library := primaryLibrary(t, lib)
	extra := t.TempDir()
	add(extra, a)
	other, err := lib.AddLibrary("other", extra, true)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{""}
	for i, email := range []string{"admin@example.test", "reader@example.test"} {
		if err := accounts.Create(email, "test password", i == 0); err != nil {
			t.Fatal(err)
		}
		key, err := accounts.CreateKey(int64(i+1), "test")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key.Secret)
	}
	if err := accounts.SetLibraryPermissions(2, map[string]bool{library: true}); err != nil {
		t.Fatal(err)
	}
	lists, err := catalog.NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	collections, err := catalog.NewCollections(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := tags.EnableShelfRevisions(); err != nil {
		t.Fatal(err)
	}
	jobs, err := scan.NewJobs(db, db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Wait()
	app := obs.HTTP(Handler(lib, tags, accounts, progress, lists, collections, jobs, nil))
	call := func(t *testing.T, user int, method, route, body string, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		r.Header.Set("X-API-Key", keys[user])
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s got %d, want %d: %.100s", method, route, w.Code, status, w.Body.String())
		}
		return w.Body.Bytes()
	}
	query := "/api/books?library=" + library
	scanURL := "/api/library/scan?library=" + library
	source := "&source=" + url.QueryEscape(a)
	directory := "&directory=" + url.QueryEscape("作者 A")
	books := func(t *testing.T, route string, total, count int) []catalog.Book {
		t.Helper()
		var page struct {
			Items []catalog.Book
			Total int
		}
		body := call(t, 2, "GET", route, "", 200)
		if err := json.Unmarshal(body, &page); err != nil || page.Total != total || page.Items == nil || len(page.Items) != count {
			t.Fatalf("query %q got %d/%d, want %d/%d: %v", route, len(page.Items), page.Total, count, total, err)
		}
		return page.Items
	}
	t.Run("management", func(t *testing.T) {
		call(t, 0, "POST", "/api/users", "{}", 401)
		call(t, 2, "POST", "/api/users", "{}", 403)
		var created struct{ ID int64 }
		resp := call(t, 1, "POST", "/api/users", `{"email":"added@example.test","password":"test-password"}`, 201)
		if err := json.Unmarshal(resp, &created); err != nil || created.ID < 3 {
			t.Fatalf("created: %s %v", resp, err)
		}
		userURL := "/api/readers/" + strconv.FormatInt(created.ID, 10)
		call(t, 2, "GET", userURL, "", 403)
		call(t, 1, "GET", "/api/readers/1", "", 404)
		call(t, 1, "PUT", userURL+"/disabled", "true", 204)
		var user access.User
		if err := json.Unmarshal(call(t, 1, "GET", userURL, "", 200), &user); err != nil || !user.Disabled || user.Email != "added@example.test" || !user.CanRead(library) {
			t.Fatal("reader detail", user, err)
		}
		call(t, 1, "DELETE", userURL, "", 204)
		call(t, 1, "GET", userURL, "", 404)
		libraryURL := "/api/libraries/" + other.ID
		call(t, 2, "GET", libraryURL, "", 404)
		call(t, 1, "GET", libraryURL, "", 200)
		var id string
		for _, b := range lib.List() {
			if b.LibraryID == other.ID {
				id = b.ID
			}
		}
		bookURL := "/api/books/" + id
		call(t, 2, "DELETE", bookURL, "", 403)
		call(t, 1, "PUT", bookURL+"/progress", "4", 204)
		call(t, 1, "DELETE", bookURL, "", 204)
		call(t, 1, "GET", bookURL, "", 404)
		call(t, 2, "GET", libraryURL+"/removed", "", 403)
		if !bytes.Contains(call(t, 1, "GET", libraryURL+"/removed", "", 200), []byte(id)) {
			t.Fatal("missing removed book")
		}
		call(t, 2, "POST", bookURL+"/restore", "", 403)
		call(t, 1, "POST", bookURL+"/restore", "", 200)
		if got := strings.TrimSpace(string(call(t, 1, "GET", bookURL+"/progress", "", 200))); got != "4" {
			t.Fatal("lost progress", got)
		}
		call(t, 1, "POST", bookURL+"/restore", "", 404)
	})
	t.Run("batch removal", func(t *testing.T) {
		const preview, remove = "/api/books/removal-preview", "/api/books/remove"
		item := books(t, query+source, 1, 1)[0]
		selection := map[string]any{
			"books":  []string{item.ID, item.ID},
			"series": []catalog.SeriesRef{{LibraryID: library, Series: "作者 A"}, {LibraryID: library, Series: "B"}},
		}
		body, _ := json.Marshal(selection)
		for _, route := range []string{preview, remove} {
			call(t, 0, "POST", route, string(body), 401)
			call(t, 2, "POST", route, string(body), 403)
			call(t, 1, "POST", route, "{}", 400)
		}
		call(t, 1, "POST", preview, `{"books":["missing"]}`, 404)
		call(t, 1, "POST", remove, string(body), 400)
		var result struct {
			Count    int
			Revision string
		}
		if err := json.Unmarshal(call(t, 1, "POST", preview, string(body), 200), &result); err != nil || result.Count != 2 || result.Revision == "" {
			t.Fatal("preview", result, err)
		}
		selection["revision"] = result.Revision
		body, _ = json.Marshal(selection)
		changed, _ := json.Marshal(map[string]any{"books": []string{item.ID}, "revision": result.Revision})
		call(t, 1, "POST", remove, string(changed), 409)
		books(t, query, 3, 3)
		call(t, 1, "POST", remove, string(body), 204)
		books(t, query, 1, 1)
		books(t, query+source, 0, 0)
		if len(lib.List()) != 2 {
			t.Fatal("unrelated library affected")
		}
		var removed []catalog.RemovedBook
		if err := json.Unmarshal(call(t, 1, "GET", "/api/libraries/"+library+"/removed", "", 200), &removed); err != nil || len(removed) != 2 {
			t.Fatal("removed", removed, err)
		}
		for _, book := range removed {
			call(t, 1, "POST", "/api/books/"+book.ID+"/restore", "", 200)
		}
		books(t, query, 3, 3)
	})
	t.Run("exact", func(t *testing.T) {
		var id string
		for _, book := range lib.List() {
			if book.LibraryID == library && book.Source == a {
				id = book.ID
			}
		}
		call(t, 1, "PATCH", "/api/books/"+id+"/metadata", `{"title":"新标题","releaseDate":"2024-02-29"}`, 200)
		call(t, 1, "PATCH", "/api/books/"+id+"/tags", `{"add":["手动"]}`, 204)
		item := books(t, query+source+"&expand=metadata", 1, 1)[0]
		if item.ID != id || item.LibraryID != library || item.Source != a || item.Title != "新标题" || item.ReleaseDate != "2024-02-29" || item.Pages != 8 || len(item.Tags) != 1 || item.Tags[0] != "手动" {
			t.Fatalf("unexpected volume: %+v", item)
		}
		books(t, query+source+"&page=2", 1, 0)
		books(t, query+source+"&q=123456", 0, 0)
		books(t, query+source+"&tag=手动", 1, 1)
		books(t, query+source+"&excludeTag=手动", 0, 0)
		books(t, query+source+"&source="+url.QueryEscape(b)+"&excludeTag=手动&sort=read-desc&state=unread", 1, 1)
		books(t, query+source+source+"&source="+url.QueryEscape(b)+"&source=missing.zip", 2, 2)
		books(t, query+"&source="+url.QueryEscape(name), 1, 1)
		books(t, query+"&source="+url.QueryEscape(strings.ToUpper(a)), 0, 0)
		books(t, "/api/books?library="+other.ID+source, 0, 0)
	})
	t.Run("changed during lookup", func(t *testing.T) {
		paths := []string{a, b}
		page, err := tags.Shelf(context.Background(), catalog.ShelfFilter{Libraries: []string{library}, Sources: paths, Limit: 24})
		if err != nil || len(page.Items) != 2 {
			t.Fatalf("source snapshot: %+v %v", page, err)
		}
		if page.Items[0].Source == "" || page.Items[1].Source == "" {
			t.Fatal("query did not capture the paths")
		}
		// Simulate a scan swapping the two files between the SQL and memory reads.
		page.Items[0].Source, page.Items[1].Source = page.Items[1].Source, page.Items[0].Source
		r := httptest.NewRequest("GET", query, nil)
		if _, err := shelfBooks(r, lib, tags, page, true); err != errSourceChanged {
			t.Fatalf("expected path conflict, got %v", err)
		}
	})
	t.Run("scope", func(t *testing.T) {
		call(t, 2, "POST", scanURL+directory, "", 403)
		call(t, 1, "GET", "/api/books?source=test.zip", "", 400)
		call(t, 1, "GET", query+source+"&library="+other.ID, "", 400)
		call(t, 1, "GET", query+strings.Repeat(source, 25), "", 400)
		call(t, 1, "POST", "/api/library/scan?directory=A", "", 400)
		call(t, 1, "POST", scanURL+directory+directory, "", 400)
		call(t, 1, "POST", scanURL+directory+"&kind=deep", "", 400)
		for _, bad := range []string{"", ".", "../A", "a/../b", "/A", "A/", "A//B", "A%5CB", "C:/A", "bad%00name", "%ZZ"} {
			call(t, 1, "GET", query+"&source="+bad, "", 400)
			call(t, 1, "POST", scanURL+"&directory="+bad, "", 400)
		}
	})
	t.Run("directory", func(t *testing.T) {
		start := func(params, dir, state string) {
			t.Helper()
			var task struct{ ID int64 }
			if err := json.Unmarshal(call(t, 1, "POST", scanURL+params, "", 202), &task); err != nil {
				t.Fatal(err)
			}
			jobs.Wait()
			var recent []struct {
				ID                          int64
				State, Directory, LibraryID string
			}
			if err := json.Unmarshal(call(t, 1, "GET", "/api/tasks", "", 200), &recent); err != nil || len(recent) == 0 || recent[0].ID != task.ID || recent[0].Directory != dir || recent[0].State != state || recent[0].LibraryID != library {
				t.Fatalf("unexpected task: %+v %v", recent, err)
			}
		}
		add(root, "B/later.zip")
		add(root, "作者 A/sub/new.zip")
		if err := os.Remove(filepath.Join(root, a)); err != nil {
			t.Fatal(err)
		}
		start(directory, "作者 A", "done")
		books(t, query+source, 0, 0)
		books(t, query+"&source="+url.QueryEscape("作者 A/sub/new.zip"), 1, 1)
		books(t, query+"&source=B/later.zip", 0, 0)
		start("&directory=absent-dir", "absent-dir", "failed")
		if err := os.Symlink(filepath.Join(root, "B"), filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
		start("&directory=link", "link", "failed")
		books(t, query+"&source=B/later.zip", 0, 0)
		start("&directory=B&retryFailed=true", "B", "done")
		books(t, query+"&source=B/later.zip", 1, 1)
	})
}
