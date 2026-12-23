package httpapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestRememberMeControlsCookiePersistence(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := catalog.Open(t.TempDir(), db); err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = accounts.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	app := withAccounts(http.NotFoundHandler(), accounts, nil, nil, nil, nil)
	for _, tc := range []struct {
		field string
		age   int
	}{{"", 0}, {`,"remember":false`, 0}, {`,"remember":true`, 30 * 24 * 3600}} {
		req := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"email":"reader@example.test","password":"test password"`+tc.field+"}"))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		cookies := w.Result().Cookies()
		if w.Code != 204 || len(cookies) != 1 || cookies[0].MaxAge != tc.age || !cookies[0].HttpOnly {
			t.Fatalf("field=%q status=%d cookie policy mismatch", tc.field, w.Code)
		}
	}
}

func TestOPDSReaderCredentials(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := catalog.Open(t.TempDir(), db); err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	const email = "reader@example.test"
	if err := accounts.Create(email, "test password", false); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "reader")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path, user string
		allowed            bool
	}{
		{"GET", opdsRoot, email, true}, {"HEAD", "/api/books/example/cover", email, true},
		{"GET", "/api/books/example/file", email, true}, {"GET", opdsRoot, "other@example.test", false},
		{"GET", "/api/tasks", email, false}, {"PUT", "/api/books/example/file", email, false},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.SetBasicAuth(tc.user, key.Secret)
		user, err := requestUser(accounts, req)
		if (err == nil) != tc.allowed || tc.allowed && user.Email != email {
			t.Errorf("%s %s as %s: allowed=%v", tc.method, tc.path, tc.user, err == nil)
		}
	}
}

func TestAccountAvatar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "avatars.db")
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
	lib, err := catalog.Load(t.TempDir(), db)
	if err != nil {
		t.Fatal(err)
	}
	a, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	login := func(email string, admin bool) string {
		if err := a.Create(email, "test password", admin); err != nil {
			t.Fatal(err)
		}
		token, err := a.Login(email, "test password")
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	admin := login("admin@example.test", true)
	user := login("reader@example.test", false)
	progress, err := reader.New(db)
	if err != nil {
		t.Fatal(err)
	}
	lists, err := catalog.NewReadLists(db)
	if err != nil {
		t.Fatal(err)
	}
	app := Handler(lib, tags, a, progress, lists, nil, nil, nil)
	call := func(method, path, token string, body []byte, want int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		r.Header.Set("Content-Type", "image/jpeg")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d", method, path, w.Code, want)
		}
		return w.Body.Bytes()
	}
	const endpoint = "/api/me/avatar"
	picture := func(size int) []byte {
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, size, size)), nil); err != nil {
			t.Fatal(err)
		}
		return append(buf.Bytes(), []byte("private-marker")...)
	}
	img := picture(96)
	call("PUT", endpoint, "", img, 401)
	call("PUT", endpoint, user, []byte("invalid"), 400)
	call("PUT", endpoint, user, picture(512), 400)
	call("PUT", endpoint, user, make([]byte, 65537), 413)
	call("PUT", endpoint, user, img, 200)
	const session = "/api/session?catalog=1"
	get := func(path, token string) []byte { return call("GET", path, token, nil, 200) }
	var state struct{ User struct{ Avatar []byte } }
	if err := json.Unmarshal(get(session, user), &state); err != nil {
		t.Fatal(err)
	}
	avatar := state.User.Avatar
	if _, err := jpeg.Decode(bytes.NewReader(avatar)); err != nil || bytes.Contains(avatar, []byte("private-marker")) {
		t.Fatal("expected a re-encoded avatar")
	}
	hasAvatar := func(path, token string) bool { return bytes.Contains(get(path, token), []byte(`"avatar"`)) }
	if hasAvatar(session, admin) || hasAvatar("/api/session", user) || !hasAvatar("/api/readers", admin) {
		t.Fatal("incorrect visibility")
	}
	call("DELETE", endpoint, user, nil, 204)
	if hasAvatar(session, user) || hasAvatar("/api/readers", admin) {
		t.Fatal("avatar retained")
	}
	call("PUT", endpoint, user, img, 200)
	call("DELETE", "/api/readers/2", admin, nil, 204)
	var remaining int
	if err := db.QueryRow("SELECT COUNT(*) FROM user_avatars").Scan(&remaining); err != nil || remaining != 0 {
		t.Fatal(remaining, err)
	}
}
