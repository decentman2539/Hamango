package httpapi

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mangagopher/internal/access"
	"mangagopher/internal/catalog"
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
