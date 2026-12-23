package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestReaderLibraryPermissions(t *testing.T) {
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "permissions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	lib, err := catalog.Load(t.TempDir(), db)
	if err != nil {
		t.Fatal(err)
	}
	primary := primaryLibrary(t, lib)
	other, err := lib.AddLibrary("other", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	untouched, err := lib.AddLibrary("untouched", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	var sessions [2]string
	for i, email := range []string{"admin@example.test", "reader@example.test"} {
		if err := accounts.Create(email, "test-password", i == 0); err != nil {
			t.Fatal(err)
		}
		sessions[i], err = accounts.Login(email, "test-password")
		if err != nil {
			t.Fatal(err)
		}
	}
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	lists, err := catalog.NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	app := Handler(lib, nil, accounts, progress, lists, nil, nil, nil)
	request := func(method, path, body, session string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if session != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
	}
	body := func(changes map[string]bool) string {
		t.Helper()
		data, err := json.Marshal(changes)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	check := func(want map[string]bool) {
		t.Helper()
		readers, err := accounts.Readers()
		if err != nil || len(readers) != 1 {
			t.Fatal(readers, err)
		}
		if !reflect.DeepEqual(readers[0].Permissions, want) {
			t.Fatalf("permissions = %v, want %v", readers[0].Permissions, want)
		}
	}
	const endpoint = "/api/readers/2/libraries"
	check(map[string]bool{primary: true})
	request("PATCH", endpoint, body(map[string]bool{primary: false, other.ID: true}), sessions[0], 204)
	want := map[string]bool{primary: false, other.ID: true}
	check(want)
	request("PATCH", endpoint, "{}", sessions[0], 204)
	check(want)
	for _, data := range []string{
		`null`, `[]`, `true`, `{"bad":true}`, `{"A0000001":null}`, `{"A0000001":"true"}`, `{}` + `{}`,
	} {
		request("PATCH", endpoint, data, sessions[0], 400)
		check(want)
	}
	request("PATCH", endpoint, body(map[string]bool{primary: true, "Z0000000": true}), sessions[0], 404)
	check(want)
	request("PATCH", "/api/readers/1/libraries", body(map[string]bool{primary: false}), sessions[0], 404)
	request("PATCH", "/api/readers/999/libraries", "{}", sessions[0], 404)
	request("PATCH", "/api/readers/bad/libraries", "{}", sessions[0], 400)
	request("PATCH", endpoint, body(map[string]bool{untouched.ID: true}), sessions[1], 403)
	request("PATCH", endpoint, "{}", "", 401)
	request("PUT", endpoint+"/"+primary, "true", sessions[0], 405)
	check(want)
	// Fail the second write regardless of map iteration order, including trigger side effects.
	if _, err := db.Exec(`CREATE TABLE permission_write_count(total INTEGER);
 INSERT INTO permission_write_count VALUES(0);
 CREATE TRIGGER fail_second_permission AFTER UPDATE ON library_permissions BEGIN
 UPDATE permission_write_count SET total=total+1;
 SELECT CASE WHEN (SELECT total FROM permission_write_count)>1 THEN RAISE(ABORT,'permission fixture failure') END;
 END;`); err != nil {
		t.Fatal(err)
	}
	request("PATCH", endpoint, body(map[string]bool{primary: true, other.ID: false}), sessions[0], 500)
	check(want)
	var writes int
	if err := db.QueryRow("SELECT total FROM permission_write_count").Scan(&writes); err != nil || writes != 0 {
		t.Fatalf("failed transaction retained %d writes: %v", writes, err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_second_permission"); err != nil {
		t.Fatal(err)
	}
	request("PATCH", endpoint, body(map[string]bool{primary: true, other.ID: false}), sessions[0], 204)
	check(map[string]bool{primary: true, other.ID: false})
	const target = "/api/readers/2"
	request("DELETE", target, "", sessions[1], 403)
	request("DELETE", "/api/readers/1", "", sessions[0], 404)
	request("PUT", target+"/disabled", "true", sessions[1], 403)
	request("PUT", target+"/disabled", "null", sessions[0], 400)
	request("PUT", target+"/disabled", "true", sessions[0], 204)
	request("GET", "/api/readers", "", sessions[1], 401)
	request("PUT", target+"/disabled", "false", sessions[0], 204)
	check(map[string]bool{primary: true, other.ID: false})
	if err := progress.Save(2, "a", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO book_marks VALUES ('a',2,'favorite',100); CREATE TRIGGER fail_cleanup BEFORE DELETE ON book_marks BEGIN SELECT RAISE(ABORT,'fixture'); END;"); err != nil {
		t.Fatal(err)
	}
	request("DELETE", target, "", sessions[0], 500)
	check(map[string]bool{primary: true, other.ID: false})
	if _, err := db.Exec("DROP TRIGGER fail_cleanup"); err != nil {
		t.Fatal(err)
	}
	request("DELETE", target, "", sessions[0], 204)
	request("DELETE", target, "", sessions[0], 404)
	if err := accounts.Create("reader@example.test", "test-password", false); err != nil {
		t.Fatal(err)
	}
	readers, err := accounts.Readers()
	if err != nil || len(readers) != 1 || readers[0].ID <= 2 {
		t.Fatal(readers, err)
	}
	for _, table := range []string{"sessions", "api_keys", "progress", "library_permissions", "book_marks", "series_favorites", "reader_preferences"} {
		var n int
		if err := db.QueryRow("SELECT count(*) FROM " + table + " WHERE user_id=2").Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s: %d, %v", table, n, err)
		}
	}
}
