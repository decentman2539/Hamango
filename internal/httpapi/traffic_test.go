package httpapi

import (
	"bytes"
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
)

func TestTrafficBeforeDispatch(t *testing.T) {
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "test.db"))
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
	if err := accounts.Create("reader@example.test", "reader-password", false); err != nil {
		t.Fatal(err)
	}
	key, err := accounts.CreateKey(1, "reader")
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	stop := obs.Start(&logs, "info")
	stopActivity, err := obs.StartActivity(db, db)
	if err != nil {
		t.Fatal(err)
	}
	defer stopActivity()
	app := obs.HTTP(Handler(lib, nil, accounts, nil, nil, nil, nil, nil))
	want := map[string]int64{}
	for _, tc := range []struct {
		method, path, auth string
		status             int
		route              string
	}{
		{"GET", "/api/books/private-volume/pages/1?q=private-query", "", 401, "GET /api/books/{id}/pages/{page}"},
		{"GET", "/opds/v2/libraries/private-library/series/private-series", "", 401, "GET /opds/v2/libraries/{id}/series/{series}"},
		{"POST", "/api/v1/series/list", "", 401, "POST /api/v1/series/list"},
		{"GET", "/koreader/syncs/progress/private-hash", "", 401, "GET /koreader/syncs/progress/{hash}"},
		{"PATCH", "/api/books/private-volume/metadata", "reader", 403, "PATCH /api/books/{id}/metadata"},
		{"POST", "/api/books/private-volume/cover", "cross-site", 403, "POST /api/books/{id}/cover"},
		{"DELETE", "/api/me/api-keys/private-key", "cross-site", 403, "DELETE /api/me/api-keys/{id}"},
		{"GET", "/api/admin/dashboard", "", 401, ""},
		{"GET", "/api/private-route", "", 401, ""},
		{"PUT", "/api/books/private-volume/pages/1", "", 401, ""},
		{"POST", "/api/books//private-volume/cover", "cross-site", 403, ""},
		{"POST", "/api/private-route", "cross-site", 403, ""},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		switch tc.auth {
		case "reader":
			r.Header.Set("X-API-Key", key.Secret)
		case "cross-site":
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, w.Code, tc.status)
		}
		if tc.route != "" {
			want[tc.route] = int64(w.Body.Len())
		}
	}
	now := time.Now()
	got, err := obs.ReadTraffic(context.Background(), now.Truncate(time.Minute).Add(-time.Minute).UnixMilli(), now.UnixMilli()+1, 1)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if strings.Contains(logs.String(), "private-") || strings.Contains(logs.String(), key.Secret) {
		t.Error("request data in logs")
	}
	for _, route := range got.Routes {
		size, ok := want[route.Route]
		if !ok || route.Count != 1 || route.Rejected != 1 || route.Failed != 0 || route.Bytes != size {
			t.Errorf("unexpected route %+v, expected %d bytes", route, size)
		}
		delete(want, route.Route)
	}
	if len(want) > 0 {
		t.Errorf("missing rejected routes: %v", want)
	}
}
