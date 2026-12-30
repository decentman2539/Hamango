package catalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

func TestImageBackfillStartsLongAndShortBooksTogether(t *testing.T) {
	_, lib, root, left, right := recommendationFixture(t)
	workFixture(t, root, "extra.cbz")
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	lib.books[lib.byID[left]].Pages = 1000
	lib.books[lib.byID[right]].Pages = 50
	// Block the first wave of two workers. One should publish a short
	// volume early, the other must not leave the longest one until last.
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(2))
	lib.BackgroundLimit = func() int { return 2 }
	opened := make(chan int, 2)
	stop := startImageSearch(t, lib, t.TempDir(), testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		opened <- b.Pages
		<-ctx.Done()
		return nil, ctx.Err()
	}))
	setImageLibrary(t, lib, lib.primaryID, true)
	awaitIndex(t, func() bool { return len(opened) == 2 })
	stop()
	if a, b := <-opened, <-opened; min(a, b) != 1 || max(a, b) != 1000 {
		t.Fatal("unbalanced initial wave", a, b)
	}
}

func TestImageWorkersAdjustMidPass(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// Start with one volume, raise the limit before handing out more,
	// then lower it while all three new volumes are still running.
	var limit atomic.Int32
	limit.Store(1)
	started := make(chan int, 6)
	finish := make(chan struct{}, 6)
	done := make(chan int, 1)
	go func() {
		done <- imageWorkers(6, func() int { return int(limit.Load()) }, func() bool { return ctx.Err() != nil }, func(i int) {
			started <- i
			select {
			case <-finish:
			case <-ctx.Done():
			}
		})
	}()
	wait := func() int {
		t.Helper()
		select {
		case n := <-started:
			return n
		case <-ctx.Done():
			t.Fatal("background dispatcher did not respond")
			return -1
		}
	}
	if wait() != 0 {
		t.Fatal("initial worker limit ignored")
	}
	limit.Store(3)
	finish <- struct{}{}
	for range 3 {
		wait()
	}
	limit.Store(1)
	for range 2 {
		finish <- struct{}{}
	}
	select {
	case <-started:
		t.Fatal("new job started before in-flight jobs drained")
	case <-time.After(30 * time.Millisecond):
	}
	for range 3 {
		finish <- struct{}{}
	}
	if n := <-done; n != 6 || ctx.Err() != nil {
		t.Fatal("missed a volume", n, ctx.Err())
	}
}

func startImageSearch(t *testing.T, lib *Library, dir string, previews workPreview) func() {
	t.Helper()
	lib.ConfigureImageSearch(dir, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		lib.RunImageSearch(ctx, previews)
	}()
	stop := func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("image search worker did not stop")
		}
	}
	t.Cleanup(stop)
	return stop
}

func TestImageSearchLifecycle(t *testing.T) {
	_, lib, root, left, right := recommendationFixture(t)
	other := t.TempDir()
	workFixture(t, other, "another.cbz")
	extra, err := lib.AddLibrary("other", other, true)
	if err != nil {
		t.Fatal(err)
	}
	allowed := func(id string) bool { return id == lib.primaryID }
	none := func(string) bool { return false }
	status := func() ImageSearchStatus { return lib.ImageSearchStatus(allowed) }
	ctx := context.Background()
	dir := t.TempDir()
	raw := workImage(139, 20, false)
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	var fail atomic.Bool
	fail.Store(true)
	probe := testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		reads.Add(1)
		if b.ID == right && fail.Load() {
			return nil, errors.New("temporary read failure")
		}
		return raw, nil
	})
	stop := startImageSearch(t, lib, dir, probe)
	if s := status(); s.Total != 0 || s.Enabled || s.Building {
		t.Fatalf("disabled: %+v", s)
	}
	if r, err := lib.SearchImage(ctx, img, allowed); err != nil || len(r.Matches) != 0 || reads.Load() != 0 {
		t.Fatal("should not index before opt-in", r, err)
	}
	setImageLibrary(t, lib, lib.primaryID, true)
	awaitIndex(t, func() bool { return status().Failed == 1 && status().Indexed == 1 })
	if r, err := lib.SearchImage(ctx, img, allowed); err != nil || len(r.Matches) != 1 || r.Matches[0].ID != left || r.Matches[0].Page != 1 {
		t.Fatal("incomplete index should be usable", r, err)
	}
	if r, err := lib.SearchImage(ctx, img, none); err != nil || len(r.Matches) != 0 || r.Total != 0 || r.Failed != 0 || r.Building {
		t.Fatal("unreadable volumes escaped scope", r, err)
	}
	fail.Store(false)
	setImageLibrary(t, lib, extra.ID, true)
	if err := lib.RetryImageSearch(ctx); err != nil {
		t.Fatal(err)
	}
	all := func(string) bool { return true }
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(all).Indexed == 3 })
	stop()
	before := reads.Load()
	startImageSearch(t, lib, dir, probe)
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(all).Indexed == 3 })
	if reads.Load() != before {
		t.Fatal("complete index rebuilt after restart")
	}
	leftBook, _ := lib.Lookup(left)
	touchSampleFile(t, &leftBook)
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return reads.Load() > before && status().Indexed == 2 })
	if reads.Load() != before+1 {
		t.Fatal("unchanged volumes rebuilt")
	}
	if err := os.Remove(leftBook.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	if r, err := lib.SearchImage(ctx, img, allowed); err != nil || r.Total != 1 || len(r.Matches) != 1 || r.Matches[0].ID != right {
		t.Fatal("offline volume escaped scope", r, err)
	}
	workFixture(t, root, "new.cbz")
	if _, err := lib.Refresh(); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return status().Indexed == 2 })
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := lib.SearchImage(canceled, img, allowed); !errors.Is(err, context.Canceled) {
		t.Fatal("cancel", err)
	}
}

func TestImageSearchAdPages(t *testing.T) {
	_, lib, _, left, right := recommendationFixture(t)
	lib.books[lib.byID[left]].Pages = 3
	lib.books[lib.byID[right]].Source = "skip.epub"
	b, _ := lib.Lookup(left)
	ctx := context.Background()
	if err := lib.SetAdPages(ctx, left, b.FileVersion(), nil, []int{1}); err != nil {
		t.Fatal(err)
	}
	raw := workImage(53, 20, false)
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	startImageSearch(t, lib, t.TempDir(), testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		if b.ID != left || b.IsAd(n) {
			t.Error("indexed excluded page", b.ID, n)
		}
		return raw, nil
	}))
	setImageLibrary(t, lib, lib.primaryID, true)
	all := func(string) bool { return true }
	checkPage := func(page int) {
		awaitIndex(t, func() bool { return lib.ImageSearchStatus(all).Indexed == 1 })
		r, err := lib.SearchImage(ctx, img, all)
		if err != nil || r.Total != 1 || len(r.Matches) != 1 || r.Matches[0].Page != page {
			t.Fatal("wrong original page", r, err)
		}
	}
	checkPage(2)
	if err := lib.SetAdPages(ctx, left, b.FileVersion(), []int{1}, []int{1, 2}); err != nil {
		t.Fatal(err)
	}
	checkPage(3)
}

func TestImageSearchPartialRepair(t *testing.T) {
	_, lib, root, left, right := recommendationFixture(t)
	lib.books[lib.byID[left]].Pages = 3
	lib.books[lib.byID[right]].Source = "skip.epub"
	ctx := context.Background()
	dir := t.TempDir()
	raw := workImage(139, 20, false)
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	var reads [4]atomic.Int32
	probe := testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		if reads[n].Add(1) == 1 && n == 1 {
			return nil, errors.New("failed page")
		}
		return raw, nil
	})
	all := func(string) bool { return true }
	stop := startImageSearch(t, lib, dir, probe)
	setImageLibrary(t, lib, lib.primaryID, true)
	check := func(failed, page int) {
		t.Helper()
		awaitIndex(t, func() bool { return !lib.ImageSearchStatus(all).Building })
		r, err := lib.SearchImage(ctx, img, all)
		if err != nil || r.Indexed != 1 || r.Failed != failed || len(r.Matches) != 1 || r.Matches[0].Page != page {
			t.Fatal("wrong partial index", r, err)
		}
	}
	check(1, 2)
	stop()
	startImageSearch(t, lib, dir, probe)
	check(1, 2)
	// A disconnected mount during a repair must not retire healthy pages
	// or force them to be decoded again when the mount returns.
	if err := os.Rename(root, root+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := lib.RetryImageSearch(ctx); err != nil {
		t.Fatal(err)
	}
	awaitIndex(t, func() bool { return !lib.ImageSearchStatus(all).Building })
	if err := os.Rename(root+".offline", root); err != nil {
		t.Fatal(err)
	}
	check(1, 2)
	if err := lib.RetryImageSearch(ctx); err != nil {
		t.Fatal(err)
	}
	check(0, 1)
	if reads[1].Load() != 2 || reads[2].Load() != 1 || reads[3].Load() != 1 {
		t.Fatal("expected only missing page to be read again")
	}
}

func TestImageSearchCancelAndResume(t *testing.T) {
	_, lib, _, left, right := recommendationFixture(t)
	lib.books[lib.byID[left]].Pages = 3
	lib.books[lib.byID[right]].Source = "skip.epub"
	dir := t.TempDir()
	raw := workImage(53, 20, false)
	wait := make(chan struct{})
	stop := startImageSearch(t, lib, dir, testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		if n == 2 {
			close(wait)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return raw, nil
	}))
	setImageLibrary(t, lib, lib.primaryID, true)
	select {
	case <-wait:
	case <-time.After(2 * time.Second):
		t.Fatal("background read did not start")
	}
	stop()
	all := func(string) bool { return true }
	if status := lib.ImageSearchStatus(all); status.Indexed != 0 || status.Failed != 0 {
		t.Fatal("canceled volume published", status)
	}
	var reads atomic.Int32
	startImageSearch(t, lib, dir, testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		reads.Add(1)
		return raw, nil
	}))
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(all).Indexed == 1 })
	if reads.Load() != 3 {
		t.Fatal("interrupted file incorrectly reused")
	}
}

func TestImageSearchBrokenCache(t *testing.T) {
	_, lib, _, left, right := recommendationFixture(t)
	lib.books[lib.byID[right]].Source = "skip.epub"
	ctx := context.Background()
	dir := t.TempDir()
	raw := workImage(139, 20, false)
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	all := func(string) bool { return true }
	var reads atomic.Int32
	startImageSearch(t, lib, dir, testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		reads.Add(1)
		return raw, nil
	}))
	setImageLibrary(t, lib, lib.primaryID, true)
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(all).Indexed == 1 })
	if err := os.Truncate(filepath.Join(dir, newImageEntry(&lib.books[lib.byID[left]]).filename()), 2); err != nil {
		t.Fatal(err)
	}
	blank := image.NewGray(image.Rect(0, 0, 64, 64))
	if r, err := lib.SearchImage(ctx, blank, all); err != nil || r.Indexed != 1 || r.Matches == nil || len(r.Matches) != 0 {
		t.Fatal("blank query touched the index", r, err)
	}
	if r, err := lib.SearchImage(ctx, img, all); err != nil || r.Indexed != 0 || !r.Building || len(r.Matches) != 0 {
		t.Fatal("invalid cache advertised as complete", r, err)
	}
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(all).Indexed == 1 })
	if r, err := lib.SearchImage(ctx, img, all); err != nil || len(r.Matches) != 1 || reads.Load() != 2 {
		t.Fatal("broken cache not rebuilt", r, err)
	}
}

type fullPreviewStore struct{ samplePages }

func (fullPreviewStore) WarmCover(context.Context, int) (bool, error) {
	return false, errors.New("private-cover-path")
}
func (fullPreviewStore) RetainPreviews() {}
func (fullPreviewStore) FlushPreviews(context.Context) (int, int64, error) {
	return 0, 0, errors.New("private-cache-path")
}

func TestImageSearchPreviewWriteFailure(t *testing.T) {
	_, lib, _, _, _ := recommendationFixture(t)
	lib.ConfigureImageSearch(t.TempDir(), nil)
	ctx := context.Background()
	setImageLibrary(t, lib, lib.primaryID, true)
	raw := workImage(53, 20, false)
	<-lib.imageSearch.wake
	var logs bytes.Buffer
	stop := obs.Start(&logs, "info")
	lib.buildImageIndex(ctx, func(Book, string) WorkPreviews {
		return fullPreviewStore{func(context.Context, int) ([]byte, error) { return raw, nil }}
	})
	stop()
	// A full disk for the optional cache must not turn indexed volumes
	// into failed books. Emit one diagnostic, then count all affected books.
	decoder := json.NewDecoder(&logs)
	var cover, first, summary map[string]any
	if strings.Contains(logs.String(), "private-") || decoder.Decode(&cover) != nil ||
		cover["msg"] != "index.image_cover" || cover["book_id"] == nil || decoder.Decode(&first) != nil ||
		first["msg"] != "cache.index_previews" || first["book_id"] == nil || decoder.Decode(&summary) != nil ||
		summary["msg"] != "index.image_search" || summary["result"] != "ok" || summary["preview_errors"] != float64(2) ||
		summary["cover_errors"] != float64(2) || summary["covers_generated"] != float64(0) ||
		summary["previews_saved"] != float64(0) || summary["preview_bytes"] != float64(0) || summary["pages"] != float64(2) {
		t.Fatal("incorrect cache fallback diagnostics", cover, first, summary)
	}
	if status := lib.ImageSearchStatus(func(string) bool { return true }); status.Indexed != 2 || status.Failed != 0 {
		t.Fatal("cache failure blocked search", status)
	}
}

func TestImageSearchLog(t *testing.T) {
	_, lib, _, left, right := recommendationFixture(t)
	lib.books[lib.byID[left]].Pages = 3
	lib.books[lib.byID[right]].Source = "skip.epub"
	jobs, err := scan.NewJobs(lib.db, lib.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	lib.ConfigureImageSearch(t.TempDir(), nil)
	ctx := context.Background()
	setImageLibrary(t, lib, lib.primaryID, true)
	lib.imageSearch.jobs = jobs
	raw := workImage(53, 20, false)
	var logs bytes.Buffer
	stop := obs.Start(&logs, "info")
	<-lib.imageSearch.wake
	lib.buildImageIndex(ctx, testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
		if n == 2 {
			return nil, errors.New("private-archive-name")
		}
		return raw, nil
	}))
	stop()
	var event map[string]any
	checkLog := func() {
		t.Helper()
		decoder := json.NewDecoder(bytes.NewReader(logs.Bytes()))
		var finished map[string]any
		if decoder.Decode(&finished) != nil || finished["msg"] != "scan.finish" || decoder.Decode(&event) != nil || finished["job_id"] != event["job_id"] || decoder.More() {
			t.Fatal("expected one scan and page summary for same ID", logs.String())
		}
	}
	checkLog()
	if strings.Contains(logs.String(), "private-archive-name") ||
		event["msg"] != "index.image_search" || event["result"] != "failed" || event["failed_pages"] != float64(1) ||
		event["checked"] != float64(1) || event["attempted_pages"] != float64(3) || event["first_failed_book"] != left || event["duration_ms"] == nil {
		t.Fatal("missing, duplicated or unsafe index logs", err)
	}
	history, _, err := jobs.History(ctx, scan.HistoryWindow{})
	if err != nil || len(history) != 1 || history[0].State != "warning" || event["job_id"] != float64(history[0].ID) || history[0].Report.Pages != 2 || len(history[0].Report.Errors) != 1 || strings.Contains(history[0].Report.Errors[0], "private-archive-name") {
		t.Fatal(history, err)
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	logs.Reset()
	stop = obs.Start(&logs, "debug")
	mux := obs.NewMux()
	mux.HandleFunc("POST /api/image-search", func(w http.ResponseWriter, r *http.Request) {
		if _, err := lib.SearchImage(r.Context(), img, func(string) bool { return true }); err != nil {
			t.Error(err)
		}
	})
	obs.HTTP(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/image-search", nil))
	stop()
	if err := json.NewDecoder(&logs).Decode(&event); err != nil || event["msg"] != "http.request" ||
		event["image_scanned"] != float64(2) || event["image_candidates"] != float64(2) {
		t.Fatal("wrong aggregate search metrics", err)
	}
	if err := lib.RetryImageSearch(ctx); err != nil {
		t.Fatal(err)
	}
	<-lib.imageSearch.wake
	logs.Reset()
	stop = obs.Start(&logs, "info")
	lib.buildImageIndex(ctx, testWorkPages(func(context.Context, Book, int) ([]byte, error) {
		return raw, nil
	}))
	stop()
	event = nil
	checkLog()
	if event["pages"] != float64(3) || event["attempted_pages"] != float64(1) {
		t.Fatal("repair cost must exclude previously indexed pages", logs.String())
	}
	history, _, err = jobs.History(ctx, scan.HistoryWindow{})
	if err != nil || len(history) != 2 || history[0].State != "done" || history[0].Report.Pages != 3 || history[1].State != "warning" {
		t.Fatal(history, err)
	}
}

func TestImageFormatEligibility(t *testing.T) {
	for source, want := range map[string]string{"a.CBZ": "zip", "a.ZIP": "zip", "series.01/a.cbr": "rar", "a.rar": "rar", "a.Pdf": "pdf", "a.cbz.EPUB": "epub", "x.epub/text": ""} {
		book := Book{Source: source, Pages: 1}
		if got := shelfFormat(source); got != want || searchableImageBook(&book) != (want != "epub") {
			t.Fatal(source, got, want)
		}
		book.Pages = 0
		if searchableImageBook(&book) {
			t.Fatal("zero page entry", source)
		}
	}
}

func TestImageQueueScopeAndRetirement(t *testing.T) {
	lib := imageCacheFixture(t, 40, 2)
	idx := &lib.imageSearch
	ctx := context.Background()
	file := func(name string) string { return filepath.Join(idx.dir, name) }
	seed := func(name string) {
		t.Helper()
		if err := os.WriteFile(file(name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(present bool, names ...string) {
		t.Helper()
		for _, name := range names {
			_, err := os.Lstat(file(name))
			if (present && err != nil) || (!present && !os.IsNotExist(err)) {
				t.Fatalf("expected %q present=%t: %v", name, present, err)
			}
		}
	}
	queue := func(task scan.PageTask, hits int, want ...string) {
		t.Helper()
		got, cached, err := lib.imageQueue(ctx, task)
		if err != nil || cached != hits || len(got) != len(want) {
			t.Fatalf("hits=%d, queue=%v, err=%v", cached, got, err)
		}
		for i, e := range got {
			if e.id != want[i] {
				t.Fatal(e.id, want)
			}
		}
	}
	main, extra := &lib.books[0], &lib.books[38]
	complete, partial := idx.entries[main.ID].name, idx.entries[extra.ID].name
	if err := os.Rename(file(partial), file(partial+".partial")); err != nil {
		t.Fatal(err)
	}
	seed(complete + ".partial")
	seed(".writing-interrupted")
	seed("not-a-hash.pages")
	old := strings.Repeat("a", 32) + ".pages"
	seed(old)
	seed(old + ".prints")
	link := strings.Repeat("b", 32) + ".pages"
	if err := os.Symlink(file(complete), file(link)); err != nil {
		t.Fatal(err)
	}
	scope := scan.PageTask{Scope: scan.Scope{Kind: scan.Full, LibraryID: "extra"}}
	// An already queued library can be disabled while another one remains enabled.
	idx.setLibrary(Source{ID: "extra"})
	queue(scope, 0)
	check(true, old, ".writing-interrupted", partial+".partial")
	queue(scan.PageTask{Scope: scan.Scope{Kind: scan.Full}}, 38)
	check(true, complete, complete+".prints", partial+".partial", "not-a-hash.pages", link)
	check(false, old, old+".prints", ".writing-interrupted", complete+".partial")
	idx.setLibrary(Source{ID: "extra", ImageSearch: true})
	queue(scope, 2)
	check(false, partial+".prints")
	if got := lib.ImageSearchStatus(func(id string) bool { return id == "extra" }); got.Indexed != 2 || got.Failed != 1 {
		t.Fatal(got)
	}
	scope.Retry = true
	queue(scope, 1, extra.ID)
	// Changing library versions twice must not promote the old entries or
	// leave stale versions indefinitely after scoped full passes.
	scope.Retry = false
	for _, version := range []string{"two", "three"} {
		lib.version = version
		extra.version.Stamp = version
		queue(scope, 1, extra.ID)
		check(false, partial+".partial", partial)
		partial = newImageEntry(extra).name
		seed(partial)
		queue(scope, 2)
		if err := os.Remove(file(partial)); err != nil {
			t.Fatal(err)
		}
		queue(scope, 1, extra.ID)
		seed(partial)
		queue(scope, 2)
	}
}

func TestImageBulkChanges(t *testing.T) {
	lib := imageCacheFixture(t, 260, 2)
	idx := &lib.imageSearch
	other := lib.books[259].ID
	ids := []string{lib.books[0].ID, "gone", other}
	for i := range 258 {
		ids = append(ids, lib.books[i].ID)
	}
	// Neither duplicate IDs nor a removed or out-of-scope ID can reserve
	// a book indefinitely. Even a large delta does not retire cache files.
	task := scan.PageTask{Scope: scan.Scope{LibraryID: "main"}, Report: scan.Report{ImageIDs: ids}}
	if !lib.queueImagePages(task) || lib.pageWait(other) != nil {
		t.Fatal("incorrect reservations")
	}
	orphan := filepath.Join(idx.dir, ".writing-interrupted")
	if err := os.WriteFile(orphan, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if q, n, err := lib.imageQueue(context.Background(), task); err != nil || n != 258 || len(q) != 0 {
		t.Fatal(n, len(q), err)
	}
	if _, err := os.Stat(orphan); err != nil || len(idx.libraries["main"].planned) != 0 {
		t.Fatal("unexpected sweep or stuck reservations", err)
	}
}

func TestImageCacheRecheck(t *testing.T) {
	lib := imageCacheFixture(t, 40, 2)
	idx := &lib.imageSearch
	ctx := context.Background()
	full := scan.PageTask{Scope: scan.Scope{Kind: scan.Full}}
	b := &lib.books[39]
	dir := idx.dir
	name := filepath.Join(dir, idx.entries[b.ID].name)
	// A directory outage is not proof that any file needs rebuilding.
	idx.dir = name
	if _, _, err := lib.imageQueue(ctx, full); err == nil {
		t.Fatal("missing directory error")
	}
	idx.dir = dir
	if q, n, err := lib.imageQueue(ctx, full); err != nil || n != len(lib.books) || len(q) != 0 {
		t.Fatal("healthy cache lost after directory recovery", n, len(q), err)
	}
	for _, scope := range []string{"", "extra"} {
		full.Scope.LibraryID = scope
		idx.plan(b)
		wait := lib.pageWait(b.ID)
		if q, _, err := lib.imageQueue(ctx, full); err != nil || len(q) > 0 {
			t.Fatal(q, err)
		}
		select {
		case <-wait:
		default:
			t.Fatal("cache hit left a consumer blocked", scope)
		}
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if q, n, err := lib.imageQueue(ctx, full); err != nil || n != 1 || len(q) != 1 || q[0].id != b.ID {
		t.Fatal("missing file was not repaired", n, q, err)
	}
}

func TestImageChangedWhileDisabled(t *testing.T) {
	lib := imageCacheFixture(t, 3, 2)
	idx := &lib.imageSearch
	idx.setLibrary(Source{ID: "extra"})
	lib.books[2].version.Stamp = "replacement"
	idx.setLibrary(Source{ID: "extra", ImageSearch: true})
	task := scan.PageTask{Scope: scan.Scope{Kind: scan.Full, LibraryID: "extra"}}
	if !lib.queueImagePages(task) || lib.pageWait(lib.books[2].ID) == nil || lib.pageWait(lib.books[1].ID) != nil {
		t.Fatal("only the replacement should own the next page pass")
	}
}

func TestImageCheckWhileSavingPrints(t *testing.T) {
	lib := imageCacheFixture(t, 1, 0)
	idx := &lib.imageSearch
	b := &lib.books[0]
	idx.plan(b)
	wait := lib.pageWait(b.ID)
	tmp := filepath.Join(idx.dir, ".writing-comparison")
	target := filepath.Join(idx.dir, idx.entries[b.ID].name+".prints")
	if err := os.WriteFile(tmp, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// A foreground comparison may be saving a print file. Release page
	// consumers immediately, but do not reclaim its temporary file.
	idx.printMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, _, err := lib.imageQueue(context.Background(), scan.PageTask{Scope: scan.Scope{Kind: scan.Full}})
		done <- err
	}()
	var err error
	select {
	case <-wait:
		err = os.Rename(tmp, target)
	case <-time.After(time.Second):
		err = errors.New("blocked on an optional cache write")
	}
	idx.printMu.Unlock()
	if scanErr := <-done; err != nil || scanErr != nil {
		t.Fatal(err, scanErr)
	}
}

func TestImageEntryVersion(t *testing.T) {
	for _, stamp := range []string{"", "same-stamp"} {
		b := Book{ID: "a", Pages: 8, analysisVersion: 3}
		b.version.Stamp = stamp
		b.ads, _ = newMask([]int{2}, b.Pages)
		e := newImageEntry(&b)
		if !e.current(&b) {
			t.Fatal("new entry not current")
		}
		b.ads, _ = newMask([]int{2}, b.Pages)
		if !e.current(&b) {
			t.Fatal("equivalent mask not recognized")
		}
		for _, change := range []func(*Book){
			func(b *Book) { b.Pages++ },
			func(b *Book) { b.ads, _ = newMask([]int{3}, b.Pages) },
			func(b *Book) { b.analysisVersion++ },
			func(b *Book) {
				if b.version.Stamp == "" {
					b.Bytes++
				} else {
					b.version.Stamp = "different"
				}
			},
		} {
			changed := b
			change(&changed)
			if e.current(&changed) || newImageEntry(&changed).name == e.name {
				t.Fatal("stale entry reused")
			}
		}
	}
}

func TestImageScopeUsesOnlyReadableLibraries(t *testing.T) {
	lib := imageCacheFixture(t, 40, 2)
	// A reader only sees the two volumes in the smaller library. The other
	// library's failed entries must not affect its counts or reservations.
	first := lib.books[0].ID
	e := lib.imageSearch.entries[first]
	e.failed = true
	lib.imageSearch.entries[first] = e
	lib.imageSearch.libraries["extra"].name = "Main"
	for _, ordered := range []bool{true, false} {
		if !ordered {
			lib.order = nil
		}
		calls := 0
		status, candidates, _ := lib.imageScope(func(id string) bool {
			calls++
			return id == "extra"
		}, true)
		if status.Total != 2 || status.Indexed != 2 || status.Failed != 0 || status.Building ||
			len(status.Libraries) != 1 || len(candidates) != 2 || calls != 2 || cap(candidates) > 2 {
			t.Fatal(ordered, status, len(candidates), cap(candidates), calls)
		}
		for _, c := range candidates {
			if lib.books[lib.byID[c.id]].LibraryID != "extra" {
				t.Fatal("candidate outside the readable scope")
			}
		}
	}
}

func TestImageLibraryScope(t *testing.T) {
	_, lib, _, _, _ := recommendationFixture(t)
	other, err := lib.AddLibrary("other", t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	lib.ConfigureImageSearch(dir, nil)
	set := func(on bool) {
		if _, err := lib.UpdateLibrary(lib.primaryID, LibraryPatch{ImageSearch: &on}); err != nil {
			t.Fatal(err)
		}
	}
	set(true)
	lib.ConfigureImageSearch(dir, nil)
	q, _, err := lib.imageQueue(context.Background(), scan.PageTask{Scope: scan.Scope{Kind: scan.Full}})
	if err != nil || len(q) != 2 || lib.ImageSearchStatus(func(id string) bool { return id == other.ID }).Enabled {
		t.Fatal(q, err)
	}
	set(false)
	lib.ConfigureImageSearch(dir, nil)
	if s := lib.ImageSearchStatus(func(string) bool { return true }); s.Enabled || s.Building || s.Total != 0 {
		t.Fatal(s)
	}
}

func TestImageLibraryMigration(t *testing.T) {
	for _, preview := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy", true: "preview"}[preview], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "before.db")
			db, err := OpenDatabase(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			root := t.TempDir()
			if _, err := db.Exec(`CREATE TABLE library_roots(id TEXT PRIMARY KEY,name TEXT UNIQUE,path TEXT UNIQUE,auto_collections INTEGER,is_primary INTEGER DEFAULT 0) WITHOUT ROWID;
        INSERT INTO library_roots VALUES('A1234567','Old',?,0,1)`, root); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path+".search", 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(path+".search", "enabled"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if preview {
				if _, err := db.Exec("ALTER TABLE library_roots ADD COLUMN image_search INTEGER NOT NULL DEFAULT 0 CHECK(image_search IN (0,1)); UPDATE library_roots SET image_search=1"); err != nil {
					t.Fatal(err)
				}
			}
			lib, err := Open(root, db)
			if err != nil {
				t.Fatal(err)
			}
			sources, err := lib.Sources()
			lib.ConfigureImageSearch(path+".search", nil)
			if err != nil || len(sources) != 1 || sources[0].ImageSearch || sources[0].AutoCollections || len(lib.imageSearch.wake) != 0 {
				t.Fatal(sources, err)
			}
			setImageLibrary(t, lib, lib.primaryID, true)
			if _, err := lib.AddLibrary("new", t.TempDir(), true); err != nil {
				t.Fatal(err)
			}
			lib, err = Open(root, db)
			if err != nil {
				t.Fatal(err)
			}
			lib.ConfigureImageSearch(path+".search", nil)
			sources, err = lib.Sources()
			if err != nil || len(sources) != 2 || !sources[0].ImageSearch || sources[1].ImageSearch || len(lib.imageSearch.wake) != 1 {
				t.Fatal(sources, err)
			}
		})
	}
}

func setImageLibrary(t testing.TB, lib *Library, id string, on bool) {
	t.Helper()
	if _, err := lib.UpdateLibrary(id, LibraryPatch{ImageSearch: &on}); err != nil {
		t.Fatal(err)
	}
}

func TestImageIndexTaskAndOptOut(t *testing.T) {
	_, lib, _, left, right := recommendationFixture(t)
	lib.books[lib.byID[left]].Pages = 3
	lib.books[lib.byID[right]].Source = "skip.epub"
	other := t.TempDir()
	workFixture(t, other, "other.cbz")
	off, err := lib.AddLibrary("other", other, false)
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := scan.NewJobs(lib.db, lib.db, func(_ context.Context, _ string, _ bool, _ func(scan.Progress), _ ...string) (scan.Report, error) {
		return scan.Report{Books: 2}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	lib.ConfigureImageSearch(filepath.Join(t.TempDir(), "new.search"), jobs)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	done := make(chan struct{})
	opened := make(chan struct{})
	var reads atomic.Int32
	go func() {
		defer close(done)
		lib.RunImageSearch(ctx, testWorkPages(func(ctx context.Context, b Book, n int) ([]byte, error) {
			if b.ID != left {
				t.Error("read from disabled library", b.ID)
			}
			if reads.Add(1) == 1 {
				close(opened)
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return workImage(82, 20, false), nil
		}))
	}()
	defer func() { cancel(); <-done }()
	setImageLibrary(t, lib, lib.primaryID, true)
	select {
	case <-opened:
	case <-ctx.Done():
		t.Fatal("no index worker")
	}
	if err := lib.QueuePreviewWarm(off.ID); !errors.Is(err, ErrPreviewWarmUnavailable) {
		t.Fatal(err)
	}
	before, err := jobs.RecentSummaries(ctx)
	if err != nil || len(before) != 1 || before[0].Kind != scan.Full || before[0].State != "running" || before[0].Progress == nil || before[0].Progress.Total != 1 {
		t.Fatal(before, err)
	}
	if _, err := jobs.Start(scan.Scope{}, false); err != nil {
		t.Fatal(err)
	}
	jobs.Wait()
	latest, err := jobs.Status(ctx, 0)
	if err != nil || latest.State != "done" || latest.ScanRunning || latest.Running[before[0].ID] == nil || latest.Running[before[0].ID].Pages != 1 {
		t.Fatal(latest, err)
	}
	job, err := jobs.Status(ctx, before[0].ID)
	if err != nil || job.Progress == nil || job.Progress.Total != 1 {
		t.Fatal(job, err)
	}
	for range scan.HistoryPageSize {
		if _, err := jobs.Start(scan.Scope{}, false); err != nil {
			t.Fatal(err)
		}
		jobs.Wait()
	}
	visible, err := jobs.RecentSummaries(ctx)
	if err != nil || len(visible) != scan.HistoryPageSize || visible[0].ID != job.ID || visible[0].Progress == nil {
		t.Fatal("running index buried by newer jobs", err)
	}
	setImageLibrary(t, lib, lib.primaryID, false)
	awaitIndex(t, func() bool { s, err := jobs.Status(ctx, job.ID); return err == nil && s.State == "interrupted" })
	if reads.Load() != 1 || lib.PreviewWarmStatus().Enabled {
		t.Fatal("work continued after opt-out")
	}
	setImageLibrary(t, lib, lib.primaryID, true)
	awaitIndex(t, func() bool {
		h, _, err := jobs.History(ctx, scan.HistoryWindow{})
		return err == nil && len(h) == scan.HistoryPageSize && h[0].State == "done" && h[0].Report.Books == 2 && h[0].Report.Indexed == 1 && h[0].Report.Pages == 3
	})
	setImageLibrary(t, lib, lib.primaryID, false)
	if s := lib.ImageSearchStatus(func(string) bool { return true }); s.Enabled || len(s.Libraries) > 0 || s.Total != 0 || s.Building {
		t.Fatal(s)
	}
	if err := lib.RetryImageSearch(ctx); !errors.Is(err, ErrImageSearchUnavailable) {
		t.Fatal(err)
	}
	setImageLibrary(t, lib, lib.primaryID, true)
	awaitIndex(t, func() bool { return lib.ImageSearchStatus(func(string) bool { return true }).Indexed == 1 })
	if reads.Load() != 4 {
		t.Fatal("rebuilt completed volume", reads.Load())
	}
}
