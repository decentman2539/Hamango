package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestPersonalReadLists(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	tags, err := catalog.OpenTags(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tags.Close()
	db, err := catalog.OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	data, err := os.ReadFile("../archive/testdata/colors.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "test.pdf"), data, 0600); err != nil {
		t.Fatal(err)
	}
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	book := lib.List()[0].ID
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for i := 0; i < 3; i++ {
		if err := accounts.Create(fmt.Sprintf("user%d@example.test", i), "reader-password", i == 0); err != nil {
			t.Fatal(err)
		}
		key, err := accounts.CreateKey(int64(i+1), "test")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key.Secret)
	}
	if _, err = db.Exec(`CREATE TABLE readlists(id INTEGER PRIMARY KEY,revision INTEGER NOT NULL,name TEXT NOT NULL,books TEXT NOT NULL); INSERT INTO readlists VALUES(42,3,'Old','[]')`); err != nil {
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
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	if err := tags.EnableShelfRevisions(); err != nil {
		t.Fatal(err)
	}
	handler := Handler(lib, tags, accounts, progress, lists, collections, nil, covers)
	call := func(user int, method, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-API-Key", keys[user])
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("user %d %s %s: want %d, got %d: %s", user, method, path, status, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	const base = "/api/readlists"
	result := call(1, "POST", base, fmt.Sprintf(`{"name":"PrivateList","books":[%q],"owner":1}`, book), 200)
	var created struct {
		ID            int64
		Public, Owned bool
	}
	if err = json.Unmarshal([]byte(result), &created); err != nil || created.ID != 43 || created.Public || !created.Owned {
		t.Fatal(result, err)
	}
	old := call(0, "GET", base+"/summaries?id=42", "", 200)
	for _, field := range []string{`"owned":true`, `"public":true`, `"revision":3`} {
		if !strings.Contains(old, field) {
			t.Fatal(old)
		}
	}
	const item = base + "/43"
	for _, who := range []int{0, 2} {
		for _, path := range []string{base, base + "/summaries", "/api/search/readlists?q=PrivateList&page=1", "/opds/v2/libraries/readlists", "/opds/v1.2/libraries/readlists", "/opds/v2/search?query=Private", "/api/v1/readlists", "/api/books?readList=43", item + "/members?page=1"} {
			if body := call(who, "GET", path, "", 200); strings.Contains(body, "PrivateList") || strings.Contains(body, book) {
				t.Errorf("private data at %s: %s", path, body)
			}
		}
		for _, path := range []string{item + "/cbl", item + "/navigation/" + book, "/opds/v2/readlists/43", "/opds/v1.2/readlists/43", "/api/v1/readlists/43/books"} {
			call(who, "GET", path, "", 404)
		}
		if body := call(who, "GET", "/api/books?excludeList=43", "", 200); !strings.Contains(body, book) {
			t.Fatal("private list used to exclude", body)
		}
	}
	call(1, "PATCH", item+"?revision=1", `{"public":true}`, 204)
	call(1, "PATCH", item+"?revision=1", `{"name":"wrong"}`, 409)
	for _, who := range []int{0, 2} {
		if body := call(who, "GET", base+"/summaries?id=43", "", 200); !strings.Contains(body, `"owned":false`) || !strings.Contains(body, "PrivateList") {
			t.Fatal(body)
		}
		call(who, "GET", item+"/cbl", "", 200)
		call(who, "GET", item+"/navigation/"+book, "", 200)
		call(who, "GET", "/opds/v2/readlists/43", "", 200)
		call(who, "GET", "/opds/v1.2/readlists/43", "", 200)
		call(who, "GET", "/api/v1/readlists/43/books", "", 200)
		call(who, "PATCH", item+"?revision=2", `{"name":"wrong"}`, 404)
		call(who, "DELETE", item+"?revision=2", "", 404)
		call(who, "PATCH", item+"/members", fmt.Sprintf(`{"action":"remove","book":%q,"revision":2}`, book), 404)
		call(who, "POST", base, `{"id":43,"revision":2,"name":"overwrite","books":[]}`, 404)
	}
	if err := accounts.SetLibraryPermissions(3, map[string]bool{primaryLibrary(t, lib): false}); err != nil {
		t.Fatal(err)
	}
	if body := call(2, "GET", base+"/summaries?id=43", "", 200); strings.Contains(body, "PrivateList") {
		t.Fatal(body)
	}
	call(2, "POST", base, fmt.Sprintf(`{"name":"hidden","books":[%q]}`, book), 400)
	const preview = "<ReadingList><Books><Book><FileName>test.pdf</FileName></Book></Books></ReadingList>"
	for _, who := range []int{1, 2} {
		match := call(who, "POST", base+"/cbl-preview", preview, 200)
		if strings.Contains(match, book) != (who == 1) {
			t.Fatalf("CBL candidate visibility for %d: %s", who, match)
		}
	}
	call(2, "POST", base, `{"name":"Empty","public":true,"books":[]}`, 200)
	if body := call(2, "GET", base+"/summaries", "", 200); !strings.Contains(body, "Empty") {
		t.Fatal(body)
	}
	for _, path := range []string{base, base + "/summaries", "/api/search/readlists?q=Empty&page=1"} {
		if body := call(0, "GET", path, "", 200); strings.Contains(body, "Empty") {
			t.Errorf("empty list from another account at %s: %s", path, body)
		}
	}
	call(1, "PATCH", item+"?revision=2", `{"public":false}`, 204)
	call(0, "GET", item+"/cbl", "", 404)
	if _, err = db.Exec("UPDATE readlists SET books=json_array('offline',?, 'hidden','second'),public=1 WHERE id=43", book); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{base, item + "/members?page=1", base + "/summaries?id=43"} {
		if body := call(0, "GET", path, "", 200); strings.Contains(body, "offline") || !strings.Contains(body, book) {
			t.Errorf("offline entry in another user's list at %s: %s", path, body)
		}
	}
	call(0, "DELETE", "/api/readers/2", "", 204)
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM readlists WHERE id=43").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
