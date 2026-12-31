package httpapi

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"

	_ "github.com/mattn/go-sqlite3"
)

func TestShelfPreferencesEndpoint(t *testing.T) {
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
	if err := accounts.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	token, err := accounts.Login("reader@example.test", "test password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := accounts.Resolve(token); err != nil {
		t.Fatalf("resolve login token: %v", err)
	}
	app := withAccounts(http.NotFoundHandler(), accounts, nil, nil, nil, nil)
	call := func(method, body, cookie string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/me/shelf-preferences", strings.NewReader(body))
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	if got := call(http.MethodGet, "", "").Code; got != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET = %d", got)
	}
	w := call(http.MethodGet, "", token)
	if w.Code != http.StatusOK {
		t.Fatalf("default GET = %d: %s", w.Code, w.Body.String())
	}
	var defaults access.ShelfPreferences
	if err := json.Unmarshal(w.Body.Bytes(), &defaults); err != nil {
		t.Fatal(err)
	}
	if defaults != (access.ShelfPreferences{VolumeSort: "series"}) {
		t.Fatalf("defaults = %#v", defaults)
	}
	w = call(http.MethodPut, `{"seriesSort":"name-desc","volumeSort":"updated-asc"}`, token)
	if w.Code != http.StatusNoContent {
		t.Fatalf("PUT = %d: %s", w.Code, w.Body.String())
	}
	w = call(http.MethodGet, "", token)
	var saved access.ShelfPreferences
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &saved) != nil || saved != (access.ShelfPreferences{SeriesSort: "name-desc", VolumeSort: "updated-asc"}) {
		t.Fatalf("saved GET = %d %#v %s", w.Code, saved, w.Body.String())
	}
	if got := call(http.MethodPut, `{"seriesSort":"random","volumeSort":"series"}`, token).Code; got != http.StatusBadRequest {
		t.Fatalf("invalid PUT = %d", got)
	}
}
