package httpapi

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
)

func TestProgramUpdateRequiresAdminSession(t *testing.T) {
	t.Setenv("HAMANGO_UPDATE_DIR", "")
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	lib, err := catalog.Load(t.TempDir(), db)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	var sessions [2]string
	for i, email := range []string{"admin@example.test", "reader@example.test"} {
		if err := accounts.Create(email, "test password", i == 0); err != nil {
			t.Fatal(err)
		}
		sessions[i], err = accounts.Login(email, "test password")
		if err != nil {
			t.Fatal(err)
		}
	}
	key, err := accounts.CreateKey(1, "admin")
	if err != nil {
		t.Fatal(err)
	}
	app := Handler(lib, nil, accounts, nil, nil, nil, nil, nil)
	for _, tc := range []struct {
		method, session, apiKey, body string
		want                          int
	}{
		{"GET", "", "", "", 401}, {"GET", sessions[1], "", "", 403}, {"GET", "", key.Secret, "", 403},
		{"GET", sessions[0], "", "?progress=1", 200}, {"GET", sessions[0], "", "?progress=1&refresh=1", 400},
		{"POST", "", key.Secret, `{"version":"2.0.0"}`, 403}, {"POST", sessions[1], "", "", 403},
		{"POST", sessions[0], "", `{"version":"2.0.0","command":"example"}`, 400},
		{"POST", sessions[0], "", `{"version":"../test"}`, 400},
		{"POST", sessions[0], "", `{"version":"2.0.0"}`, 409},
	} {
		path := "/api/admin/update"
		if tc.method == "GET" {
			path += tc.body
		}
		r := httptest.NewRequest(tc.method, path, strings.NewReader(tc.body))
		r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: tc.session})
		r.Header.Set("X-API-Key", tc.apiKey)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%s: got %d, want %d", tc.method, w.Code, tc.want)
		}
	}
}
