package update

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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
	t.Setenv("HAMANGO_UPDATE_MODE", "")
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
	entered := make(chan string, 2)
	release := make(chan struct{})
	s.apply = func(ctx context.Context, v string) error {
		entered <- v
		<-release
		return errors.New("build failed")
	}
	tag.Store("v1.6.11")
	if err := s.Start(ctx, "1.6.10"); !errors.Is(err, ErrConflict) {
		t.Fatal("stale confirmation", err)
	}
	if err := s.Start(ctx, "1.6.11"); err != nil {
		t.Fatal(err)
	}
	if got := <-entered; got != "1.6.11" {
		t.Fatal("wrong tag", got)
	}
	if err := s.Start(ctx, "1.6.11"); !errors.Is(err, ErrConflict) {
		t.Fatal("double start", err)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for {
		got, err := s.Check(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if got.State == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("lost failure", got)
		}
		time.Sleep(time.Millisecond)
	}
	tag.Store("v1.6.8")
	if err := s.Start(ctx, "1.6.8"); !errors.Is(err, ErrConflict) {
		t.Fatal("downgrade", err)
	}
	if len(entered) != 0 {
		t.Fatal("unexpected extra update")
	}
}

func TestWatchtowerTokenNeverRedirected(t *testing.T) {
	redirected := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected = true }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/update" || r.Header.Get("Authorization") != "Bearer example" {
			t.Error("wrong trigger")
		}
		http.Redirect(w, r, target.URL, 302)
	}))
	defer server.Close()
	t.Setenv("HAMANGO_UPDATE_MODE", "watchtower")
	t.Setenv("HAMANGO_WATCHTOWER_URL", server.URL)
	t.Setenv("HAMANGO_WATCHTOWER_TOKEN", "example")
	s := New()
	if s.apply == nil || s.apply(context.Background(), "1.7.0") == nil || redirected {
		t.Fatal("redirect should fail closed")
	}
}

func TestWatchtowerTriggerDoesNotMeanInstalled(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/release":
			if r.Header.Get("Authorization") != "" {
				t.Error("updater credential sent to release feed")
			}
			fmt.Fprint(w, `[{"tag_name":"v1.7.1"}]`)
		case "/v1/update":
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("HAMANGO_UPDATE_MODE", "watchtower")
	t.Setenv("HAMANGO_WATCHTOWER_URL", server.URL)
	t.Setenv("HAMANGO_WATCHTOWER_TOKEN", "")
	if New().apply != nil {
		t.Fatal("incomplete configuration must not trigger an update")
	}
	t.Setenv("HAMANGO_WATCHTOWER_TOKEN", "example")
	s := New()
	s.endpoint = server.URL + "/release"
	s.status.Current = "1.7.0"
	ctx := context.Background()
	if err := s.Start(ctx, "1.7.1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		state, err := s.Check(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if state.State == "restarting" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("trigger failed", state)
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.Start(ctx, "1.7.1"); !errors.Is(err, ErrConflict) {
		t.Fatal("duplicate restart accepted")
	}
	s.restartBy = time.Now().Add(-time.Second)
	state, err := s.Check(ctx, false)
	if err != nil || state.State != "failed" || state.Current != "1.7.0" || hits.Load() != 1 {
		t.Fatal(state, err)
	}
}
