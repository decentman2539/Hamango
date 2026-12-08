package httpapi

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"mangagopher/internal/access"
)

func TestRememberMeControlsCookiePersistence(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = accounts.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	app := withAccounts(http.NotFoundHandler(), accounts, nil, nil)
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
