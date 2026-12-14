package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"mangagopher/internal/access"
)

func TestAdminImageCache(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	db, app, book, admin := pageFixture(t, data)
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Create("ordinary@example.test", "test password", false); err != nil {
		t.Fatal(err)
	}
	ordinary, err := accounts.CreateKey(2, "ordinary")
	if err != nil {
		t.Fatal(err)
	}
	var library string
	if err := db.QueryRow("SELECT id FROM library_roots WHERE is_primary").Scan(&library); err != nil {
		t.Fatal(err)
	}
	request := func(key, method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("X-API-Key", key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("%s %s %s: got %d, want %d", method, path, body, w.Code, want)
		}
		return w
	}
	const path = "/api/admin/image-cache"
	const clear = path + "/clear"
	const warm = path + "/warm"
	for key, status := range map[string]int{"": 401, ordinary.Secret: 403} {
		request(key, "GET", path, "", status)
		request(key, "POST", clear, `{"kind":"all"}`, status)
		request(key, "POST", warm, `{}`, status)
	}
	request(admin, "GET", book+"/cover", "", 200)
	count := func() int {
		t.Helper()
		w := request(admin, "GET", path, "", 200)
		var stats struct {
			FileBytes                 *int64
			Covers, Previews, Reading *struct {
				Count               int
				Bytes, Hits, Misses *int64
			}
			Warm *struct {
				Running                       *bool
				Total, Checked, Ready, Failed *int
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil ||
			stats.FileBytes == nil || stats.Covers == nil || stats.Reading == nil || stats.Previews == nil ||
			stats.Covers.Bytes == nil || stats.Covers.Hits == nil || stats.Covers.Misses == nil ||
			stats.Warm == nil || stats.Warm.Running == nil || stats.Warm.Total == nil ||
			stats.Warm.Checked == nil || stats.Warm.Ready == nil || stats.Warm.Failed == nil ||
			!strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("incomplete cache statistics: %s (%v)", w.Body, err)
		}
		return stats.Covers.Count
	}
	initial := count()
	if initial <= 0 {
		t.Fatal("cover missing after generation")
	}
	for _, body := range []string{
		`{}`, `null`, `{"kind":"unknown"}`, `{"kind":"all","library":""}`, `{"kind":"all","library":null}`,
		`{"kind":"all","library":"1"}`, `{"kind":"all","libray":"ABCDEFG1"}`, `{"kind":"all"}{}`,
		`{"kind":"all","library":"ABCDEFG1","library":"` + library + `"}`,
	} {
		request(admin, "POST", clear, body, 400)
	}
	request(admin, "POST", clear+"?library=ABCDEFG1", `{"kind":"all"}`, 400)
	request(admin, "POST", clear, `{"kind":"all","library":"ABCDEFG1"}`, 404)
	request(admin, "POST", warm, `{"library":"ABCDEFG1"}`, 404)
	request(admin, "POST", warm, `{"library":""}`, 400)
	request(admin, "POST", warm, `{"kind":"all"}`, 400)
	request(admin, "POST", warm, `null`, 400)
	request(admin, "POST", clear, `{"kind":"previews"}`, 204)
	request(admin, "POST", clear, `{"kind":"reading"}`, 204)
	if got := count(); got != initial {
		t.Fatalf("unrelated or malformed request cleared covers: %d -> %d", initial, got)
	}
	request(admin, "POST", clear, `{"kind":"covers","library":"`+library+`"}`, 204)
	if got := count(); got != 0 {
		t.Fatalf("library still has %d covers", got)
	}
	request(admin, "POST", warm, `{"library":"`+library+`"}`, 204)
	request(admin, "POST", clear, `{"kind":"all"}`, 204)
	request(admin, "POST", warm, `{}`, 204)
}
