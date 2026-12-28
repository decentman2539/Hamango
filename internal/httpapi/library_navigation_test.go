package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hamango"
	"hamango/internal/access"
	"hamango/internal/catalog"
)

func primaryLibrary(t *testing.T, lib *catalog.Library) string {
	t.Helper()
	sources, err := lib.Sources()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sources {
		if s.Primary {
			return s.ID
		}
	}
	t.Fatal("missing primary library")
	return ""
}

func TestPublicLibraryScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.db")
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
	lib, err := catalog.Load(t.TempDir(), db)
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := lib.AddLibrary("hidden", t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err = accounts.Create("reader@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	app := Handler(lib, store, accounts, nil, nil, nil, nil, nil)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"email":"reader@example.test","password":"test password"}`)))
	cookie := w.Result().Cookies()[0]
	request := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.AddCookie(cookie)
		result := httptest.NewRecorder()
		app.ServeHTTP(result, r)
		return result
	}
	initial := request("/api/session?catalog=1")
	var state struct {
		Libraries   []catalog.Source
		AppVersion  string
		Version     string
		WorkVersion *uint64
	}
	if err = json.Unmarshal(initial.Body.Bytes(), &state); err != nil || len(state.Libraries) != 1 || state.Libraries[0].ID == "" || state.Version != lib.Version() || strings.Contains(initial.Body.String(), hidden.ID) {
		t.Fatalf("scope: %+v, %v", state, err)
	}
	if state.AppVersion != hamango.Version() {
		t.Errorf("application version: %q", state.AppVersion)
	}
	if err = store.WarmRecommendations(context.Background(), lib); err != nil {
		t.Fatal(err)
	}
	var updated struct {
		Version     string
		WorkVersion *uint64
	}
	if err = json.Unmarshal(request("/api/library/version").Body.Bytes(), &updated); err != nil ||
		updated.Version != state.Version || updated.WorkVersion == nil || state.WorkVersion == nil || *state.WorkVersion == *updated.WorkVersion {
		t.Fatalf("expected an independent work update: %+v -> %+v, %v", state, updated, err)
	}
	key := state.Libraries[0].ID
	if _, err = db.Exec("INSERT INTO shelf(id,library_id,series,title,search,pages,modified,loose) VALUES('a',?,'X','A','',1,'',1),('b',?,'Y','B','',1,'',1)", key, hidden.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE TABLE shelf_revisions(owner INTEGER PRIMARY KEY,revision INTEGER NOT NULL); CREATE TABLE IF NOT EXISTS progress(user_id INTEGER,book_id TEXT,page INTEGER)"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		key   string
		count int
	}{{key, 1}, {hidden.ID, 0}, {"UNKNOWN", 0}, {"1", 0}} {
		result := request("/api/series?mixed=true&library=" + tc.key)
		var page catalog.SeriesPage
		if err = json.Unmarshal(result.Body.Bytes(), &page); err != nil || page.Total != tc.count || len(page.Items) != tc.count {
			t.Errorf("%q status=%d response %s", tc.key, result.Code, result.Body.String())
		}
	}
	if result := request("/api/series/metadata?library=" + hidden.ID + "&series=X"); result.Code != 404 {
		t.Fatal(result.Code)
	}
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/api/series/metadata?library=1&series=X", http.StatusBadRequest},
		{"/api/series/cover?library=1&series=X", http.StatusBadRequest},
		{"/opds/v2/libraries/1", http.StatusNotFound},
		{"/opds/v2/libraries/" + key, http.StatusOK},
	} {
		if result := request(tc.path); result.Code != tc.code {
			t.Errorf("%s: got %d, want %d", tc.path, result.Code, tc.code)
		}
	}
}
