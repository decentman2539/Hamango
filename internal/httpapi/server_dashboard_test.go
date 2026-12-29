package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/reader"
	"hamango/internal/scan"
)

func TestServerDashboard(t *testing.T) {
	var logs bytes.Buffer
	stop := obs.Start(&logs, "debug")
	defer func() {
		stop()
		if t.Failed() {
			return
		}
		for _, field := range []string{`"query_ms":`, `"json_ms":`, `"process_samples":0`, `"cpu_available":false`, `"rss_available":false`, `"memory_source":"unavailable"`, `"result":"failed"`} {
			if !strings.Contains(logs.String(), field) {
				t.Errorf("missing log field %s", field)
			}
		}
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, `"msg":"cache.admin"`) {
				if !strings.Contains(line, `"action":"limit"`) || !strings.Contains(line, `"limit_mib":512`) || !strings.Contains(line, `"request_id":`) {
					t.Errorf("unexpected preview limit event: %s", line)
				}
			}
		}
		if strings.Count(logs.String(), `"msg":"cache.admin"`) != 1 {
			t.Error("expected only the successful limit change to emit a cache event")
		}
		if strings.Contains(logs.String(), "private-path") {
			t.Error("a task error leaked into the log")
		}
	}()
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := t.TempDir()
	lib, err := catalog.Load(root, db)
	if err != nil {
		t.Fatal(err)
	}
	accounts, err := access.New(db)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{""}
	for i, email := range []string{"admin@example.test", "reader@example.test"} {
		if err := accounts.Create(email, "test password", i == 0); err != nil {
			t.Fatal(err)
		}
		key, err := accounts.CreateKey(int64(i+1), "dashboard")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key.Secret)
	}
	covers, err := reader.NewCovers(db)
	if err != nil {
		t.Fatal(err)
	}
	defer covers.Close()
	jobs, err := scan.NewJobs(db, db, lib.ScanLibraryWithProgress)
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.RecordStartup(time.Now().Add(-time.Second), scan.Report{Errors: []string{"private-path.cbz"}}); err != nil {
		t.Fatal(err)
	}
	stopActivity, err := obs.StartActivity(db, db)
	if err != nil {
		t.Fatal(err)
	}
	defer stopActivity()
	app := obs.HTTP(Handler(lib, nil, accounts, nil, nil, nil, jobs, covers))
	request := func(path, key string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-API-Key", key)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatalf("%s: got %d, want %d (no-store)", path, w.Code, want)
		}
		return w
	}
	const path = "/api/admin/dashboard"
	request(path, keys[0], 401)
	request(path, keys[2], 403)
	request(path+"?window=24h", keys[2], 403)
	request(path+"?window=bad", keys[1], 400)
	request(path+"?from=0&until=bad", keys[1], 400)
	request(path+"?from=1&until=999999999", keys[1], 400)
	if err := accounts.SetLibraryPermissions(2, map[string]bool{primaryLibrary(t, lib): true}); err != nil {
		t.Fatal(err)
	}
	list := request("/api/libraries", keys[2], 200).Body.String()
	if !strings.Contains(list, primaryLibrary(t, lib)) || strings.Contains(list, `"path"`) {
		t.Fatal("reader must see the library but not its server path")
	}
	w := request(path, keys[1], 200)
	var got struct {
		Libraries []struct {
			ID    string
			Path  string
			Bytes *int64
		}
		Indexes     struct{ CatalogBytes, TagBytes, RecommendationBytes *int64 }
		MemoryCache struct{ CardBytes, PageBytes, ArchiveBytes *int64 }
		Tasks       []struct {
			State  string
			Issues int
		}
		Cache struct {
			FileBytes      *int64
			PreviewStorage struct {
				LimitMiB       *int64
				State          string
				AvailableBytes *uint64
			}
		}
		Process struct {
			Goroutines int
			Samples    []obs.ProcessSample
		}
		Traffic struct {
			Ended  int64
			Routes []struct {
				Route string
				Count int
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Libraries) != 1 || got.Libraries[0].ID != primaryLibrary(t, lib) || got.Libraries[0].Bytes == nil || *got.Libraries[0].Bytes != 0 || got.Cache.FileBytes == nil || got.Process.Goroutines <= 0 {
		t.Fatalf("incomplete server snapshot: %s", w.Body)
	}
	if got.Process.Samples == nil {
		t.Fatal("process.samples must be an array before the first sample")
	}
	if got.Libraries[0].Path != root || got.Traffic.Ended <= 0 ||
		got.Indexes.CatalogBytes == nil || got.Indexes.TagBytes == nil || got.Indexes.RecommendationBytes == nil ||
		got.MemoryCache.CardBytes == nil || got.MemoryCache.PageBytes == nil || got.MemoryCache.ArchiveBytes == nil {
		t.Fatalf("missing library path, time range or memory accounting: %s", w.Body)
	}
	if len(got.Tasks) != 1 || got.Tasks[0].State != "warning" || got.Tasks[0].Issues != 1 || strings.Contains(w.Body.String(), "private-path") {
		t.Fatalf("expected only a warning count: %s", w.Body)
	}
	if len(got.Traffic.Routes) != 1 || got.Traffic.Routes[0].Route != "GET /api/libraries" || got.Traffic.Routes[0].Count != 1 {
		t.Fatalf("dashboard polluted traffic: %s", w.Body)
	}
	request("/api/admin/overview", keys[0], 401)
	request("/api/admin/overview", keys[2], 403)
	var overview map[string]int
	if err := json.Unmarshal(request("/api/admin/overview", keys[1], 200).Body.Bytes(), &overview); err != nil || overview["libraries"] != 1 || overview["users"] != 2 || len(overview) != 6 {
		t.Fatal(overview, err)
	}
	const limitsPath = "/api/admin/concurrency"
	request(limitsPath, keys[0], 401)
	request(limitsPath, keys[2], 403)
	put := func(path, key, body string, status int) {
		t.Helper()
		r := httptest.NewRequest("PUT", path, strings.NewReader(body))
		r.Header.Set("X-API-Key", key)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("PUT %s: got %d want %d", path, w.Code, status)
		}
	}
	const one = `{"scan":1,"background":1,"transcodes":1,"previews":1}`
	put(limitsPath, keys[2], one, 403)
	put(limitsPath, keys[1], one, 200)
	put(limitsPath, keys[1], `{"scan":1,"thumbnails":1,"transcodes":1,"previews":1}`, 400)
	put(limitsPath, keys[1], `{"scan":1,"transcodes":1,"background":1}`, 400)
	put(limitsPath, keys[1], `{"scan":17,"previews":1,"transcodes":1,"background":1}`, 400)
	put(limitsPath, keys[1], one+one, 400)
	put("/api/admin/image-cache", keys[1], `{"limitMiB":512}`, 204)
	put("/api/admin/image-cache", keys[1], `{"limitMiB":-1}`, 400)
	if _, err := db.Exec("CREATE TRIGGER fail_limit BEFORE INSERT ON preview_capacity BEGIN SELECT RAISE(ABORT,'private-path'); END"); err != nil {
		t.Fatal(err)
	}
	put("/api/admin/image-cache", keys[1], `{"limitMiB":0}`, 500)
	w = request(path, keys[1], 200)
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if st := got.Cache.PreviewStorage; st.LimitMiB == nil || *st.LimitMiB != 512 || st.State != "ready" || st.AvailableBytes == nil {
		t.Fatalf("missing preview capacity in server dashboard: %+v", st)
	}
	var config reader.Concurrency
	if err := json.Unmarshal(request(limitsPath, keys[1], 200).Body.Bytes(), &config); err != nil || config.Automatic || config.Effective != config.Limits || config.Threads < 1 || config.Maximum.Background != config.Threads || config.Defaults.Background != (config.Threads+3)/4 || config.Limits != (reader.Limits{Scan: 1, Background: 1, Transcodes: 1, Previews: 1}) {
		t.Fatal(config, err)
	}
	put(limitsPath, keys[1], one[:len(one)-1]+`,"automatic":"true"}`, 400)
	put(limitsPath, keys[1], one[:len(one)-1]+`,"automatic":true}`, 200)
	if err := json.Unmarshal(request(limitsPath, keys[1], 200).Body.Bytes(), &config); err != nil || !config.Automatic || config.BackgroundReads != 1 {
		t.Fatal(config, err)
	}
	put("/api/me/avatar", keys[1], "invalid", 401)
	put("/api/me/guide", keys[1], `{"step":"reset"}`, 401)
	if _, err := db.Exec("DROP TABLE scan_jobs"); err != nil {
		t.Fatal(err)
	}
	request(path, keys[1], 500)
}
