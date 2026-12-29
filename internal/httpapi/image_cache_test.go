package httpapi

import (
	"compress/gzip"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"hamango/internal/access"
	"hamango/internal/catalog"
	"hamango/internal/reader"
)

func TestConcurrencyPutNegotiatesBeforeSaving(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	db, app, _, admin := pageFixture(t, data)
	put := func(body, accept string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("PUT", "/api/admin/concurrency", strings.NewReader(body))
		r.Header.Set("X-API-Key", admin)
		r.Header.Set("Accept-Encoding", accept)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("Accept-Encoding %s: got %d, want %d", accept, w.Code, want)
		}
		return w
	}
	const one = `{"scan":1,"background":1,"transcodes":1,"previews":1}`
	put(one, "identity;q=0,gzip;q=0", 406)
	var saved int
	if err := db.QueryRow("SELECT count(*) FROM concurrency_limits").Scan(&saved); err != nil || saved != 0 {
		t.Fatalf("rejected PUT saved %d rows: %v", saved, err)
	}
	const onlyGzip = "*;q=0,gzip;q=1"
	if w := put("{}", onlyGzip, 400); w.Header().Get("Content-Encoding") != "" {
		t.Fatal("plain error response marked as compressed")
	}
	w := put(one, onlyGzip, 200)
	if w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatal("missing gzip response headers")
	}
	z, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	var cfg reader.Concurrency
	if err := json.NewDecoder(z).Decode(&cfg); err != nil || cfg.Limits != (reader.Limits{Scan: 1, Background: 1, Transcodes: 1, Previews: 1}) {
		t.Fatalf("unexpected gzip response: %+v, %v", cfg, err)
	}
}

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
	var library, root string
	if err := db.QueryRow("SELECT id, path FROM library_roots WHERE is_primary").Scan(&library, &root); err != nil {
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
		request(key, "POST", warm, `{"kind":"previews"}`, status)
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
			PreviewWarm *struct {
				Enabled, Running       *bool
				Total, Checked, Failed *int
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil ||
			stats.FileBytes == nil || stats.Covers == nil || stats.Reading == nil || stats.Previews == nil ||
			stats.Covers.Bytes == nil || stats.Covers.Hits == nil || stats.Covers.Misses == nil ||
			stats.Warm == nil || stats.Warm.Running == nil || stats.Warm.Total == nil ||
			stats.Warm.Checked == nil || stats.Warm.Ready == nil || stats.Warm.Failed == nil ||
			stats.PreviewWarm == nil || stats.PreviewWarm.Enabled == nil || *stats.PreviewWarm.Enabled ||
			stats.PreviewWarm.Running == nil || *stats.PreviewWarm.Running || stats.PreviewWarm.Total == nil ||
			stats.PreviewWarm.Checked == nil || stats.PreviewWarm.Failed == nil ||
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
	request(admin, "POST", warm, `{"kind":"reading"}`, 400)
	request(admin, "POST", warm, `{"kind":"covers"}`, 400)
	request(admin, "POST", warm, `{"kind":"previews","kind":"previews"}`, 400)
	request(admin, "POST", warm, `{"kind":"previews","library":""}`, 400)
	request(admin, "POST", warm+"?library="+library, `{"kind":"previews"}`, 400)
	request(admin, "POST", warm, `{"kind":"previews"}`, 409)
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

	// No worker is running, so the second request always sees the pending job.
	lib, err := catalog.Open(root, db)
	if err != nil {
		t.Fatal(err)
	}
	lib.ConfigureImageSearch(t.TempDir(), nil)
	enabled := true
	if _, err := lib.UpdateLibrary(primaryLibrary(t, lib), catalog.LibraryPatch{ImageSearch: &enabled}); err != nil {
		t.Fatal(err)
	}
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	app = Handler(lib, nil, accounts, nil, nil, nil, nil, covers)
	request(admin, "POST", warm, `{"kind":"previews","library":"ABCDEFG1"}`, 404)
	request(admin, "POST", warm, `{"kind":"previews","library":"`+library+`"}`, 204)
	request(admin, "POST", warm, `{"kind":"previews"}`, 409)
	w := request(admin, "GET", path, "", 200)
	var stats struct{ PreviewWarm catalog.PreviewWarmStatus }
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil || !stats.PreviewWarm.Enabled || !stats.PreviewWarm.Running {
		t.Fatalf("missing queued preview job: %s (%v)", w.Body, err)
	}
}
