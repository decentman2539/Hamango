package update

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOfficialRelease(t *testing.T) {
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
	defer server.Close()
	s := New()
	s.endpoint = server.URL
	s.status.Current = "1.6.9"
	for _, tc := range []struct {
		tag          string
		valid, newer bool
	}{
		{"v1.6.10", true, true}, {"v1.6.9", true, false}, {"v1.5.22", true, false},
		{"v1.10.0", true, true}, {"v2.0.0", true, true}, {"1.10.0", false, false},
		{"v1.7", false, false}, {"v1.7.0-beta", false, false}, {"v1.07.0", false, false},
		{"v1.7.0;false", false, false}, {"v1.7.0/../", false, false},
	} {
		body = fmt.Sprintf(`[{"tag_name":%q,"body":"修复"}]`, tc.tag)
		got, err := s.Check(context.Background(), true)
		if (err == nil) != tc.valid || tc.valid && (got.Latest != tc.tag[1:] || got.Available != tc.newer ||
			tc.newer && (len(got.Releases) != 1 || got.Releases[0].Notes != "修复") || !tc.newer && len(got.Releases) != 0) {
			t.Errorf("%s: %+v, %v", tc.tag, got, err)
		}
	}
	for _, body = range []string{`[{"tag_name":"v2.0.0","prerelease":true}]`, `[{"tag_name":"v2.0.0","draft":true}]`, `[]`, `[{"tag_name":"v2.0.0"}]{}`} {
		if _, err := s.Check(context.Background(), true); err == nil {
			t.Error("accepted", body)
		}
	}
}

func TestInterveningReleases(t *testing.T) {
	var fail atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("per_page") != "100" {
			t.Error("missing page size")
		}
		switch r.URL.Query().Get("page") {
		case "1":
			w.Header().Set("Link", `<https://example.invalid/?page=2>; rel="next", <https://example.invalid/?page=2>; rel="last"`)
			fmt.Fprint(w, `[{"tag_name":"v1.7.0","body":"多库"},{"tag_name":"v1.7.1","body":"预览"},
				{"tag_name":"v2.0.0","draft":true},{"tag_name":"v1.8.0","prerelease":true}]`)
		case "2":
			if fail.Load() {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `[{"tag_name":"v1.6.10","body":"缩图"},{"tag_name":"v1.6.9"},{"tag_name":"v1.6.8"},
				{"tag_name":"v1.7.0"},{"tag_name":"nightly"}]`)
		default:
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	s := New()
	s.endpoint = server.URL
	s.status.Current = "1.6.9"
	status, err := s.Check(context.Background(), true)
	if err != nil || !status.Available || status.Latest != "1.7.1" || len(status.Releases) != 3 ||
		status.Releases[0].Version != "1.7.1" || status.Releases[1].Notes != "多库" ||
		status.Releases[2].Version != "1.6.10" || status.Releases[2].Notes != "缩图" {
		t.Fatal(status, err)
	}
	fail.Store(true)
	if _, err := s.Check(context.Background(), true); err == nil {
		t.Fatal("accepted partial history")
	}
}

func TestCacheAndRecheckBeforeStarting(t *testing.T) {
	var checks atomic.Int32
	var tag atomic.Value
	tag.Store("v1.6.10")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checks.Add(1)
		fmt.Fprintf(w, `[{"tag_name":%q}]`, tag.Load())
	}))
	defer server.Close()
	t.Setenv("HAMANGO_UPDATE_DIR", "")
	s := New()
	s.endpoint = server.URL
	s.status.Current = "1.6.9"
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got, err := s.Check(ctx, false); err != nil || !got.Available {
				t.Error(got, err)
			}
		}()
	}
	wg.Wait()
	if checks.Load() != 1 {
		t.Fatal("duplicate checks", checks.Load())
	}
	if err := s.Start(ctx, "1.6.10"); !errors.Is(err, ErrDisabled) {
		t.Fatal("manual mode", err)
	}
	dir := t.TempDir()
	t.Setenv("HAMANGO_UPDATE_DIR", dir)
	listener, err := net.Listen("unix", filepath.Join(dir, "guard.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	write := func(state string) {
		err := os.WriteFile(filepath.Join(dir, "status.json"), []byte(fmt.Sprintf(`{"state":%q,"mode":"source","target":"1.6.11","job":"test"}`, state)), 0600)
		if err != nil {
			t.Fatal(err)
		}
	}
	write("idle")
	s = New()
	s.endpoint = server.URL
	s.status.Current = "1.6.9"
	tag.Store("v1.6.11")
	if err := s.Start(ctx, "1.6.10"); !errors.Is(err, ErrConflict) {
		t.Fatal("stale target", err)
	}
	got := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		v, _ := bufio.NewReader(conn).ReadString('\n')
		got <- v
		fmt.Fprintln(conn, "ok")
	}()
	if err := s.Start(ctx, "1.6.11"); err != nil {
		t.Fatal(err)
	}
	if v := <-got; v != "1.6.11\n" {
		t.Fatal("unexpected request", v)
	}
	write("running")
	if err := s.Start(ctx, "1.6.11"); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate start", err)
	}
	write("rolled_back")
	restarted := New()
	if p := restarted.Progress(); p.State != "rolled_back" || p.Target != "1.6.11" {
		t.Fatal("lost result across restart", p)
	}
	tag.Store("v1.6.8")
	if err := s.Start(ctx, "1.6.8"); !errors.Is(err, ErrConflict) {
		t.Fatal("downgrade", err)
	}
}

func TestStartupGate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HAMANGO_UPDATE_DIR", dir)
	db := filepath.Join(dir, "test.db")
	os.WriteFile(db+".update-probe", []byte("first"), 0600)
	status := filepath.Join(dir, "status.json")
	write := func(state string) {
		os.WriteFile(status, []byte(`{"state":"`+state+`","job":"first","mode":"compose"}`), 0600)
	}
	write("verifying")
	handler := Guarded(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }), db)
	call := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-Hamango-Probe", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if call("/api/session").Code != 503 || call("/healthz").Header().Get("X-Hamango-Job") != "first" {
		t.Fatal("probe or gate")
	}
	write("rolling_back")
	if call("/api/session").Code != 503 {
		t.Fatal("opened before recovery")
	}
	write("rolled_back")
	if call("/api/session").Code != 200 {
		t.Fatal("gate stayed closed")
	}
}
