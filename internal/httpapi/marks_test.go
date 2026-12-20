package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
)

func TestMarkQueryDiagnostics(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	db, app, _, key := pageFixture(t, data)
	if _, err := reader.New(db); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	stop := obs.Start(&out, "debug")
	handler := obs.HTTP(app)
	for _, outcome := range []string{"ok", "canceled", "failed"} {
		req := httptest.NewRequest("GET", "/api/me/marks/favorite?q=private-title", nil)
		req.Header.Set("X-API-Key", key)
		if outcome == "canceled" {
			ctx, cancel := context.WithCancel(req.Context())
			cancel()
			req = req.WithContext(ctx)
		}
		if outcome == "failed" {
			if _, err := db.Exec("DROP TABLE book_marks"); err != nil {
				stop()
				t.Fatal(err)
			}
		}
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}
	stop()
	if strings.Contains(out.String(), "private-title") || strings.Contains(out.String(), key) {
		t.Fatal("private query or credentials leaked")
	}
	seen := map[any]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if event["msg"] != "http.request" {
			continue
		}
		if event["route"] != "GET /api/me/marks/{kind}" || event["mark_kind"] != "favorite" || event["item_type"] != "all" || event["items"] == nil || event["query_ms"] == nil || event["result"] == "failed" && event["stack"] == nil {
			t.Fatal(line)
		}
		seen[event["result"]] = true
	}
	if !seen["ok"] || !seen["failed"] || !seen["canceled"] {
		t.Fatal(out.String())
	}
}

func TestPersonalMarks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := catalog.OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	root, extra := t.TempDir(), t.TempDir()
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, extra} {
		if err := os.Mkdir(filepath.Join(dir, "Studio"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "Studio", "book.cbz"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0]
	other, err := lib.AddLibrary("Hidden", extra, true)
	if err != nil {
		t.Fatal(err)
	}
	var hidden string
	for _, b := range lib.List() {
		if b.LibraryID == other.ID {
			hidden = b.ID
		}
	}
	if hidden == "" {
		t.Fatal("missing second volume")
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	key := func(id int64) string {
		t.Helper()
		if err := accounts.Create(fmt.Sprintf("reader%d@example.test", id), "test password", false); err != nil {
			t.Fatal(err)
		}
		token, err := accounts.CreateKey(id, "test")
		if err != nil {
			t.Fatal(err)
		}
		return token.Secret
	}
	first, second := key(1), key(2)
	collections, err := catalog.NewCollections(db)
	if err != nil {
		t.Fatal(err)
	}
	lists, err := catalog.NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.EnableShelfRevisions(); err != nil {
		t.Fatal(err)
	}
	app := Handler(lib, store, accounts, progress, lists, collections, nil, nil)
	request := func(token, method, url, body string, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("X-API-Key", token)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, url, w.Code, status, w.Body)
		}
		return w.Body.Bytes()
	}
	// Native API results must use the same scope as the web reader.
	spec := request("", "GET", "/api/openapi.json", "", 200)
	if !bytes.Equal(spec, request(first, "GET", "/api/openapi.json", "", 200)) ||
		bytes.Contains(spec, []byte(first)) || bytes.Contains(spec, []byte(book.ID)) || !bytes.Contains(spec, []byte(`"/api/books/{id}/pages"`)) {
		t.Fatal("missing public contract or leaked key")
	}
	for _, path := range []string{"/api/books", "/api/libraries", "/api/me/api-keys", "/api/docs/private", "/api/openapi.json/private"} {
		request("", "GET", path, "", 401)
	}
	request("", "POST", "/api/me/api-keys", "{}", 401)
	request(first, "GET", "/api/me/api-keys", "", 401)
	request(first, "GET", "/api/history", "", 404)
	request(first, "GET", "/api/shelf", "", 404)
	request(first, "GET", "/api/books?page=0", "", 400)
	request(first, "GET", "/api/books?expand=all", "", 400)
	for _, suffix := range []string{"/pages", "/editions"} {
		request(first, "GET", "/api/books/"+hidden+suffix, "", 404)
		request(first, "GET", "/api/books/"+book.ID+suffix+"?page=0", "", 400)
		body := request(first, "GET", "/api/books/"+book.ID+suffix, "", 200)
		if bytes.Contains(body, []byte(hidden)) || !bytes.Contains(body, []byte(book.ID)) {
			t.Fatalf("bad %s: %s", suffix, body)
		}
	}
	overview := func(token string, favorite, later bool) {
		t.Helper()
		body := request(token, "GET", "/api/books/"+book.ID+"?overview=1", "", 200)
		var state struct{ Favorite, Later *bool }
		if err := json.Unmarshal(body, &state); err != nil || state.Favorite == nil || *state.Favorite != favorite || state.Later == nil || *state.Later != later {
			t.Fatalf("want favorite=%v, later=%v: %s", favorite, later, body)
		}
	}
	list := func(token, kind string, total int) []catalog.ShelfItem {
		t.Helper()
		body := request(token, "GET", "/api/me/marks/"+kind, "", 200)
		var page catalog.ShelfPage
		if err := json.Unmarshal(body, &page); err != nil || page.Total != total || page.Items == nil || len(page.Items) != total {
			t.Fatalf("want %d items: %s", total, body)
		}
		return page.Items
	}
	const favorite = "/api/me/marks/favorite"
	const series = favorite + "?type=series"
	const item = "/api/me/series-favorites/item"
	ref := item + "?series=Studio&libraryId=" + book.LibraryID
	hiddenRef := item + "?series=Studio&libraryId=" + other.ID
	request("", "GET", series, "", 401)
	request(first, "PUT", hiddenRef, "", 404)
	request(first, "PUT", ref, "", 204)
	request(first, "HEAD", ref, "", 200)
	checkState := request(first, "GET", ref, "", 200)
	if !bytes.Contains(checkState, []byte(`"favorite":true`)) {
		t.Fatal("read reset the favorite")
	}
	request(first, "PUT", ref, "", 204)
	request(first, "PUT", ref+"&id=m1", "", 400)
	checkSeries := func(token, url string, count int) {
		t.Helper()
		body := request(token, "GET", url, "", 200)
		var page struct {
			Total int
			Items []struct{ Name string }
		}
		if err := json.Unmarshal(body, &page); err != nil || page.Total != count || len(page.Items) != count || count > 0 && page.Items[0].Name != "Studio" {
			t.Fatalf("unexpected favorites %s", body)
		}
	}
	checkSeries(second, series, 0)
	checkSeries(first, series+"&q=udi", 1)
	checkSeries(first, series+"&tag=missing", 0)
	if err := accounts.SetLibraryPermissions(1, map[string]bool{other.ID: true}); err != nil {
		t.Fatal(err)
	}
	request(first, "PUT", hiddenRef, "", 204)
	checkSeries(first, series, 2)
	if err := accounts.SetLibraryPermissions(1, map[string]bool{other.ID: false}); err != nil {
		t.Fatal(err)
	}
	checkSeries(first, series, 1)
	request(first, "DELETE", ref, "", 204)
	checkSeries(first, series, 0)
	request(first, "GET", favorite+"?type=unknown", "", 400)
	const later = "/api/me/marks/later"
	request("", "GET", favorite, "", 401)
	request("", "PUT", favorite+"/"+book.ID, "", 401)
	request(first, "PUT", "/api/books/"+book.ID+"/metadata", "{}", 403)
	request(first, "GET", "/api/me/marks/unknown", "", 404)
	request(first, "GET", later+"?page=0", "", 400)
	for _, path := range []string{later, favorite, "/api/books", "/api/series", "/api/me/history"} {
		request(first, "GET", path+"?pageSize=513", "", 400)
		request(first, "GET", path+"?pageSize=512", "", 200)
	}
	request(first, "PUT", later, `{"books":[]}`, 400)
	request(first, "PUT", later, `{"books":["missing"]}`, 404)
	request(first, "PUT", later+"/"+hidden, "", 404)
	mixed := fmt.Sprintf(`{"books":[%q,%q,%q]}`, book.ID, hidden, book.ID)
	request(first, "PUT", favorite, mixed, 404)
	list(first, "favorite", 0)
	overview(first, false, false)
	request(first, "PUT", later+"/"+book.ID, "", 204)
	overview(first, false, true)
	if err := accounts.SetLibraryPermissions(1, map[string]bool{other.ID: true}); err != nil {
		t.Fatal(err)
	}
	request(first, "PUT", favorite, mixed, 204)
	request(first, "PUT", favorite, mixed, 204)
	list(first, "favorite?type=book", 2)
	checkSeries(first, series, 1)
	request(first, "DELETE", hiddenRef, "", 204)
	overview(first, true, true)
	overview(second, false, false)
	list(second, "favorite", 0)
	request(second, "DELETE", later+"/"+book.ID, "", 204)
	request(first, "PUT", "/api/books/"+book.ID+"/progress", fmt.Sprint(book.Pages), 204)
	history := request(first, "GET", "/api/me/history", "", 200)
	if !bytes.Contains(history, []byte(`"hasNext":false`)) || !bytes.Contains(history, []byte(book.ID)) {
		t.Fatalf("history: %s", history)
	}
	if card := list(first, "later", 1)[0]; card.ID != book.ID || !card.Completed {
		t.Fatal(card)
	}
	if err := accounts.SetLibraryPermissions(1, map[string]bool{other.ID: false}); err != nil {
		t.Fatal(err)
	}
	if card := list(first, "favorite", 1)[0]; card.ID != book.ID {
		t.Fatal(card)
	}
	request(first, "DELETE", favorite+"/"+hidden, "", 404)
	request(first, "GET", "/api/books/"+hidden+"?overview=1", "", 404)
	request(first, "DELETE", favorite+"/"+book.ID, "", 204)
	request(first, "DELETE", favorite+"/"+book.ID, "", 204)
	overview(first, false, true)
	if err := accounts.SetLibraryPermissions(1, map[string]bool{other.ID: true}); err != nil {
		t.Fatal(err)
	}
	if card := list(first, "favorite", 1)[0]; card.ID != hidden {
		t.Fatal(card)
	}

	// A retry must not move the first book ahead of the newer batch.
	var batch []string
	for i := 0; i < 24; i++ {
		name := fmt.Sprintf("Moon %02d.cbz", i)
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := lib.ScanLibrary(book.LibraryID, false); err != nil {
		t.Fatal(err)
	}
	for _, b := range lib.List() {
		if strings.HasPrefix(b.Source, "Moon ") {
			batch = append(batch, b.ID)
		}
	}
	payload, err := json.Marshal(map[string][]string{"books": batch})
	if err != nil {
		t.Fatal(err)
	}
	request(first, "PUT", ref, "", 204)
	request(first, "PUT", favorite, string(payload), 204)
	if err := store.Replace(batch[0], []string{"planet", "blue"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Replace(batch[1], []string{"planet"}); err != nil {
		t.Fatal(err)
	}
	var expanded struct {
		Items []catalog.Book
		Total int
	}
	bodyPage := request(first, "GET", "/api/books?q=Moon&tag=planet&excludeTag=blue&expand=metadata", "", 200)
	if err := json.Unmarshal(bodyPage, &expanded); err != nil || expanded.Total != 1 || len(expanded.Items) != 1 || expanded.Items[0].ID != batch[1] || len(expanded.Items[0].Tags) != 1 {
		t.Fatalf("expanded: %s", bodyPage)
	}
	bodyPage = request(first, "GET", "/api/books?page=2", "", 200)
	if err := json.Unmarshal(bodyPage, &expanded); err != nil || expanded.Total != 26 || len(expanded.Items) != 2 {
		t.Fatalf("pagination: %s", bodyPage)
	}
	if card := list(first, "favorite?q=Moon&tag=planet&excludeTag=blue", 1)[0]; card.ID != batch[1] {
		t.Fatal(card)
	}
	list(first, "favorite?type=book&q=Moon", 24)
	list(first, "favorite?tag=missing", 0)
	body := request(first, "GET", favorite+"?page=2", "", 200)
	var tail struct {
		Total int
		Items []struct{ Name, ID string }
	}
	if err := json.Unmarshal(body, &tail); err != nil || tail.Total != 26 || len(tail.Items) != 2 || tail.Items[0].Name != "Studio" || tail.Items[1].ID != hidden {
		t.Fatalf("mixed page 2: %s", body)
	}
	request(first, "PUT", later, string(payload), 204)
	request(first, "PUT", later+"/"+book.ID, "", 204)
	for _, tc := range []struct {
		query         string
		total, length int
	}{
		{"?page=1", 25, 24},
		{"?page=2", 25, 1},
		{"?page=3", 25, 0},
		{"?q=mOOn+0", 10, 10},
		{"?q=%25", 0, 0},
	} {
		body := request(first, "GET", later+tc.query, "", 200)
		var page catalog.ShelfPage
		if err := json.Unmarshal(body, &page); err != nil || page.Total != tc.total || page.Items == nil || len(page.Items) != tc.length || tc.query == "?page=2" && page.Items[0].ID != book.ID {
			t.Fatalf("%s: %s", tc.query, body)
		}
	}
}
