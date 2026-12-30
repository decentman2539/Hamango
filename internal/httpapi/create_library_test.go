package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hamango/internal/access"
	"hamango/internal/catalog"
	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

func TestCreateLibraryQueuesFirstScan(t *testing.T) {
	root, extra := t.TempDir(), t.TempDir()
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	book := filepath.Join(extra, "private-new.cbz")
	if err := os.WriteFile(book, data, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := catalog.OpenDatabase(filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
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
		key, err := accounts.CreateKey(int64(i+1), "test")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, key.Secret)
	}
	var logs bytes.Buffer
	var expectedJob int64
	stop := obs.Start(&logs, "debug")
	defer func() {
		stop()
		if strings.Contains(logs.String(), extra) || strings.Contains(logs.String(), "private-new") {
			t.Error("library path or name in logs")
		}
		if t.Failed() {
			return
		}
		for _, line := range strings.Split(logs.String(), "\n") {
			var event struct {
				Msg string
				Job int64 `json:"job_id"`
			}
			if json.Unmarshal([]byte(line), &event) == nil && event.Msg == "library.image_search" && event.Job == expectedJob {
				return
			}
		}
		t.Error("missing first scan job ID in registration log")
	}()
	// Pause a real scan while it owns the catalog scan lock, not just a job slot.
	primary := primaryLibrary(t, lib)
	inside, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	jobs, err := scan.NewJobs(db, db, func(ctx context.Context, id string, retry bool, update func(scan.Progress), dirs ...string) (scan.Report, error) {
		return lib.ScanLibraryWithProgress(ctx, id, retry, func(p scan.Progress) {
			update(p)
			if id == primary && p.Phase == "directories" {
				close(inside)
				<-resume
			}
		}, dirs...)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer jobs.Wait()
	lib.ConfigureImageSearch(t.TempDir(), jobs)
	app := obs.HTTP(Handler(lib, nil, accounts, nil, nil, nil, jobs, nil))
	request := func(user int, method, route, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, route, strings.NewReader(body))
		r.Header.Set("X-API-Key", keys[user])
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	create := func(user int, name, path string, search bool) *httptest.ResponseRecorder {
		body, _ := json.Marshal(object{"name": name, "path": path, "autoCollections": true, "imageSearch": search})
		return request(user, "POST", "/api/libraries", string(body))
	}
	for user, code := range map[int]int{0: 401, 2: 403} {
		if w := create(user, "private-new", extra, false); w.Code != code {
			t.Fatalf("permission: %d, want %d", w.Code, code)
		}
	}
	for _, path := range []string{"relative", root, book, filepath.Join(extra, "missing")} {
		if w := create(1, "private-new", path, false); w.Code != 400 {
			t.Fatal("accepted invalid path", path, w.Code)
		}
	}
	unreadable := t.TempDir()
	if err := os.Chmod(unreadable, 0100); err != nil {
		t.Fatal(err)
	}
	// Privileged containers may still be able to read this directory.
	if dir, err := os.Open(unreadable); os.IsPermission(err) {
		if w := create(1, "private-new", unreadable, false); w.Code != 400 {
			t.Fatal("accepted unreadable directory", w.Code)
		}
	} else if err == nil {
		dir.Close()
	}
	if err := os.Chmod(unreadable, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER fail_job BEFORE INSERT ON scan_jobs BEGIN SELECT RAISE(ABORT,'private-new'); END"); err != nil {
		t.Fatal(err)
	}
	before := lib.Version()
	if w := create(1, "private-new", extra, true); w.Code != 500 || strings.Contains(w.Body.String(), "private-new") {
		t.Fatalf("failed queue: %d %s", w.Code, w.Body)
	}
	if s, err := lib.Sources(); err != nil || len(s) != 1 || lib.Version() != before {
		t.Fatalf("failed registration published: %+v, %v", s, err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_job"); err != nil {
		t.Fatal(err)
	}
	if _, err := jobs.Start(scan.Scope{LibraryID: primary}, false); err != nil {
		t.Fatal(err)
	}
	var requests sync.WaitGroup
	defer requests.Wait()
	defer release()
	select {
	case <-inside:
	case <-time.After(3 * time.Second):
		t.Fatal("primary scan did not start")
	}
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		requests.Add(1)
		go func() {
			defer requests.Done()
			results <- create(1, " private-new ", extra, false)
		}()
	}
	var created *httptest.ResponseRecorder
	for range 2 {
		select {
		case w := <-results:
			if w.Code == 201 && created == nil {
				created = w
			} else if w.Code != 400 {
				t.Fatalf("duplicate registration: %d %s", w.Code, w.Body)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("registration waited for another scan")
		}
	}
	if created == nil || strings.Contains(created.Body.String(), extra) {
		t.Fatal("missing or unsafe registration response")
	}
	var source catalog.Source
	if err := json.Unmarshal(created.Body.Bytes(), &source); err != nil || !catalog.ValidLibraryID(source.ID) || source.Name != "private-new" || source.Primary || source.ImageSearch || !source.AutoCollections {
		t.Fatalf("source: %s, %v", created.Body, err)
	}
	if lib.Version() == before || len(lib.List()) != 0 {
		t.Fatal("expected published library but no scanned books")
	}
	for user, code := range map[int]int{1: 200, 2: 404} {
		if w := request(user, "GET", "/api/libraries/"+source.ID, ""); w.Code != code {
			t.Fatalf("visibility: %d, want %d", w.Code, code)
		}
	}
	if w := create(1, "private-new", t.TempDir(), false); w.Code != 400 {
		t.Fatal("allowed a duplicate name")
	}
	id := created.Header().Get("X-Scan-Job-Id")
	h, total, err := jobs.History(context.Background(), scan.HistoryWindow{})
	if err != nil || total != 2 || len(h) != 2 || h[0].Kind != scan.Full || h[0].LibraryID != source.ID || h[0].LibraryName != source.Name || strconv.FormatInt(h[0].ID, 10) != id {
		t.Fatalf("job %q: %+v, %v", id, h, err)
	}
	expectedJob = h[0].ID
	check := func(state, phase string) {
		t.Helper()
		w := request(1, "GET", "/api/tasks/status?jobId="+id, "")
		var status scan.Status
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.State != state ||
			phase != "" && (status.Progress == nil || status.Progress.Phase != phase) {
			t.Fatalf("unexpected status: %d %s", w.Code, w.Body)
		}
	}
	check("running", "waitingScan")
	if _, err := db.Exec("CREATE TRIGGER fail_shelf BEFORE INSERT ON shelf BEGIN SELECT RAISE(ABORT,'private-new'); END"); err != nil {
		t.Fatal(err)
	}
	release()
	jobs.Wait()
	check("failed", "")
	if _, err := db.Exec("DROP TRIGGER fail_shelf"); err != nil {
		t.Fatal(err)
	}
	if w := request(1, "POST", "/api/library/scan?kind=full&library="+source.ID, ""); w.Code != 202 {
		t.Fatalf("retry: %d %s", w.Code, w.Body)
	}
	jobs.Wait()
	if books := lib.List(); len(books) != 1 || books[0].LibraryID != source.ID || books[0].Path != book {
		t.Fatalf("failed scan lost registration: %+v", books)
	}
}
