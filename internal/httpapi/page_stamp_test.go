package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Signal when a request starts waiting so that the test can release the
// filesystem call without relying on scheduler timing.
type stampWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (c stampWaitContext) Done() <-chan struct{} {
	select {
	case c.waiting <- struct{}{}:
	default:
	}
	return c.Context.Done()
}

func TestPageStampSharesOnlyPendingChecks(t *testing.T) {
	var reads atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	check := sharePageStamps(func(path string) string {
		if path != "same" {
			return "different"
		}
		if reads.Add(1) == 1 {
			close(started)
			<-release
			return "first"
		}
		return "next"
	})
	begin := func(ctx context.Context, path string) <-chan string {
		result := make(chan string, 1)
		go func() { result <- check(ctx, path) }()
		return result
	}
	await := func(result <-chan string, want string) {
		t.Helper()
		select {
		case got := <-result:
			if got != want {
				t.Fatalf("stamp %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := begin(ctx, "same")
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("file check did not start")
	}
	join := func(ctx context.Context) <-chan string {
		t.Helper()
		waiting := make(chan struct{}, 1)
		result := begin(stampWaitContext{ctx, waiting}, "same")
		select {
		case <-waiting:
		case got := <-result:
			t.Fatalf("duplicate check returned %q while first was still blocked", got)
		case <-time.After(2 * time.Second):
			t.Fatal("page could not join check")
		}
		return result
	}
	other := join(context.Background())
	abandoned := join(ctx)
	cancel()
	await(first, "")
	await(abandoned, "")
	await(begin(context.Background(), "other"), "different")
	unblock()
	await(other, "first")
	if got := check(context.Background(), "same"); got != "next" || reads.Load() != 2 {
		t.Fatalf("stamp after completion %q, read count %d", got, reads.Load())
	}
}

func TestPageStampReplacementAndRecovery(t *testing.T) {
	data, err := os.ReadFile("../reader/testdata/jpeg-orientation.cbz")
	if err != nil {
		t.Fatal(err)
	}
	db, app, prefix, key := pageFixture(t, data)
	var root string
	if err := db.QueryRow("SELECT path FROM library_roots WHERE is_primary").Scan(&root); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "book.cbz")
	if pageStamp(path) == "" {
		t.Skip("file version unavailable")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	get := func(tag string, code int) string {
		t.Helper()
		r := httptest.NewRequest("GET", prefix+"/pages/2?thumbnail=1", nil)
		r.Header.Set("X-API-Key", key)
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("status %d, want %d", w.Code, code)
		}
		return w.Header().Get("ETag")
	}
	tag := get("", 200)
	if tag == "" {
		t.Fatal("missing preview validator")
	}
	get(tag, 304)
	list := httptest.NewRequest("GET", prefix+"/pages", nil)
	list.Header.Set("X-API-Key", key)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, list)
	var pages struct{ FileVersion string }
	if err := json.Unmarshal(w.Body.Bytes(), &pages); err != nil || pages.FileVersion == "" {
		t.Fatalf("missing page list version: %d, %v", w.Code, err)
	}
	selectCover := func(page string, want int) {
		t.Helper()
		r := httptest.NewRequest("PUT", prefix+"/cover?exact=true&fileVersion="+pages.FileVersion, strings.NewReader(page))
		r.Header.Set("X-API-Key", key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("select cover page %s: status %d, want %d", page, w.Code, want)
		}
	}
	selectCover("2", 204)
	// Restore size and mtime so that only the file identity distinguishes it.
	next := path + ".new"
	if err := os.WriteFile(next, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(next, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
	if replacement := get(tag, 200); replacement == tag || replacement == "" {
		t.Fatal("replacement did not invalidate cached preview")
	}
	// The catalog has not been rescanned. A stale selection must not overwrite
	// the last saved page, even though the supplied version still matches it.
	selectCover("3", 409)
	var selected int
	if err := db.QueryRow("SELECT page FROM cover_choices").Scan(&selected); err != nil || selected != 2 {
		t.Fatalf("stale selection changed cover: page %d, %v", selected, err)
	}
	if err := os.Rename(path, next); err != nil {
		t.Fatal(err)
	}
	get(tag, 500)
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
	if get(tag, 200) == "" {
		t.Fatal("failed check persisted after file recovery")
	}
}
