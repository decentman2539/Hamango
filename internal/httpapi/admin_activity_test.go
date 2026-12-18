package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

func TestTaskPagesAndKeyActivity(t *testing.T) {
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
	jobs, err := scan.NewJobs(db, db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`WITH RECURSIVE ids(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM ids WHERE i<52)
 INSERT INTO scan_jobs(id,state,started) SELECT i,'done',i FROM ids`); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	stop := obs.Start(&logs, "info")
	defer stop()
	app := obs.HTTP(Handler(lib, nil, accounts, nil, nil, nil, jobs, nil))
	var sessions, keys [2]string
	for i, email := range []string{"admin@example.test", "reader@example.test"} {
		if err := accounts.Create(email, "test-password", i == 0); err != nil {
			t.Fatal(err)
		}
		sessions[i], err = accounts.Login(email, "test-password")
		if err != nil {
			t.Fatal(err)
		}
		k, err := accounts.CreateKey(int64(i+1), "test")
		if err != nil {
			t.Fatal(err)
		}
		keys[i] = k.Secret
	}
	request := func(t *testing.T, method, path, header, key string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		switch header {
		case "session":
			r.AddCookie(&http.Cookie{Name: sessionCookieName, Value: key})
		case "basic":
			r.SetBasicAuth("reader@example.test", key)
		default:
			r.Header.Set(header, key)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d want %d", path, w.Code, status)
		}
		return w
	}
	t.Run("history", func(t *testing.T) {
		for _, tc := range []struct {
			query         string
			length, first int
		}{{"", 50, 52}, {"?page=2", 2, 2}, {"?page=3", 0, 0}} {
			w := request(t, "GET", "/api/tasks"+tc.query, "session", sessions[0], 200)
			var tasks []scan.Job
			if err := json.Unmarshal(w.Body.Bytes(), &tasks); err != nil || w.Header().Get("X-Total-Count") != "52" || len(tasks) != tc.length || len(tasks) > 0 && int(tasks[0].ID) != tc.first {
				t.Errorf("%s: total=%q len=%d err=%v", tc.query, w.Header().Get("X-Total-Count"), len(tasks), err)
			}
		}
		request(t, "GET", "/api/tasks?page=0", "session", sessions[0], 400)
		request(t, "GET", "/api/tasks?page=2", "session", sessions[1], 403)
	})
	t.Run("activity", func(t *testing.T) {
		const endpoint = "/api/me/api-keys"
		start := time.Now().UnixMilli()
		request(t, "GET", "/api/tasks", "X-API-Key", keys[0], 200)
		request(t, "GET", "/api/libraries", "X-API-Key", "invalid", 401)
		request(t, "GET", "/opds/v2/catalog", "basic", keys[0], 401) // valid key, wrong email
		request(t, "GET", "/api/books/private-volume/cover?x=private-query", "basic", keys[1], 404)
		request(t, "GET", "/koreader/users/auth", "X-Auth-User", keys[1], 200)
		request(t, "PATCH", "/api/books/private-volume/metadata", "X-API-Key", keys[1], 403)
		request(t, "GET", endpoint, "X-API-Key", keys[1], 401)
		type call struct {
			Route  string
			At     int64
			Status int
		}
		read := func(index int) []call {
			w := request(t, "GET", endpoint, "session", sessions[index], 200)
			var list []struct{ Recent []call }
			if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || strings.Contains(w.Body.String(), "private-") || strings.Contains(w.Body.String(), keys[index]) {
				t.Fatal("invalid or sensitive key list")
			}
			return list[0].Recent
		}
		if got := read(1); len(got) != 3 || got[0].Route != "PATCH /api/books/{id}/metadata" || got[0].Status != 403 || got[0].At < start || got[1].Route != "GET /koreader/users/auth" || got[2].Route != "GET /api/books/{id}/cover" {
			t.Fatalf("reader history: %+v", got)
		}
		if got := read(0); len(got) != 1 || got[0].Route != "GET /api/tasks" || got[0].Status != 200 {
			t.Fatalf("admin history: %+v", got)
		}
		request(t, "GET", "/opds/v2/catalog", "basic", keys[1], 200)
		request(t, "HEAD", "/api/v1/libraries", "X-API-Key", keys[1], 200)
		if got := read(1); len(got) != 5 || got[0].Route != "HEAD /api/v1/libraries" || got[1].Route != "GET /opds/v2/catalog" {
			t.Fatalf("external clients: %+v", got)
		}
		for i := 0; i < 22; i++ {
			request(t, "GET", "/api/libraries", "X-API-Key", keys[1], 200)
		}
		if got := read(1); len(got) != 20 || got[19].Route != "GET /api/libraries" {
			t.Fatalf("unexpected retained calls: %+v", got)
		}
		request(t, "DELETE", endpoint+"/2", "session", sessions[0], 404)
		if len(read(1)) != 20 {
			t.Fatal("another user cleared key history")
		}
		request(t, "DELETE", endpoint+"/2", "session", sessions[1], 204)
		if len(obs.RecentKeyCalls(2)) != 0 {
			t.Fatal("revoked key retained calls")
		}
		request(t, "GET", "/api/libraries", "X-API-Key", keys[1], 401)
	})
}
