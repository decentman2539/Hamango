package observability

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func startTrafficTest(t testing.TB, out io.Writer) func() {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	stop := Start(out, "info")
	shutdown, err := StartActivity(db, db)
	if err != nil {
		t.Fatal(err)
	}
	return func() { shutdown(); stop(); db.Close() }
}

func snapshot(t *testing.T) Traffic {
	now := time.Now()
	got, err := ReadTraffic(context.Background(), now.Truncate(time.Minute).Add(-time.Minute).UnixMilli(), now.UnixMilli()+1, 1)
	if err != nil {
		t.Error(err)
		return Traffic{Minutes: []TrafficMinute{{}}}
	}
	// The test may straddle a wall-clock minute.
	got.Minutes[0].Count += got.Minutes[1].Count
	got.Minutes[0].Failed += got.Minutes[1].Failed
	got.Minutes = got.Minutes[:1]
	return got
}

func TestRecentTrafficRoutes(t *testing.T) {
	var out bytes.Buffer
	stop := startTrafficTest(t, &out)
	mux := NewMux()
	mux.HandleFunc("GET /api/books/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "secret2" {
			w.WriteHeader(500)
		}
		w.Write([]byte("abc"))
	})
	mux.HandleFunc("GET /opds/{token}", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) })
	mux.HandleFunc("PUT /koreader/syncs/progress", func(w http.ResponseWriter, r *http.Request) {})
	for _, pattern := range []string{"GET /api/admin/dashboard", "GET /healthz", "GET /api/docs", "GET /"} {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	}
	h := HTTP(mux)
	for _, path := range []string{"/api/books/secret1", "/api/books/secret2?q=secret", "/opds/secret", "/api/admin/dashboard", "/healthz", "/api/docs", "/assets/main.js", "/api/unknown"} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("PUT", "/koreader/syncs/progress", nil).WithContext(ctx))
	got := snapshot(t)
	again := snapshot(t)
	stop()
	if len(got.Minutes) != 1 || got.Minutes[0].Count != 4 || got.Minutes[0].Failed != 1 || len(got.Routes) != 3 || again.Minutes[0] != got.Minutes[0] {
		t.Fatalf("unexpected snapshot %+v, repeated read %+v", got, again)
	}
	for _, s := range got.Routes {
		switch s.Route {
		case "GET /api/books/{id}":
			if s.Count != 2 || s.Failed != 1 || s.Bytes != 6 {
				t.Fatal(s)
			}
		case "GET /opds/{token}":
			if s.Count != 1 || s.Rejected != 1 || s.Failed != 0 {
				t.Fatal(s)
			}
		case "PUT /koreader/syncs/progress":
			if s.Count != 1 || s.Canceled != 1 || s.Failed != 0 {
				t.Fatal(s)
			}
		default:
			t.Fatalf("unexpected route %q", s.Route)
		}
	}
	if data, err := json.Marshal(got); err != nil || strings.Contains(string(data), "secret") || strings.Contains(out.String(), "secret") {
		t.Fatalf("sensitive request data in traffic or logs: %s, %v", data, err)
	}
	if logs := records(t, &out, "http.summary"); len(logs) != 7 {
		t.Fatalf("expected all registered routes, including dashboard, in logs: %s", out.String())
	}
	if _, err := ReadTraffic(context.Background(), 0, 1, 1); err == nil {
		t.Fatal("missing activity database should not appear as zero traffic")
	}
}

func TestTrafficResponseBodyAndDuration(t *testing.T) {
	var out bytes.Buffer
	stop := startTrafficTest(t, &out)
	mux := NewMux()
	mux.HandleFunc("GET /api/books/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		time.Sleep(2 * time.Millisecond)
		io.Copy(w, io.LimitReader(strings.NewReader("abcdef"), 3))
	})
	server := httptest.NewServer(HTTP(mux))
	defer server.Close()
	for _, method := range []string{"GET", "HEAD"} {
		r, err := http.NewRequest(method, server.URL+"/api/books/1", nil)
		if err != nil {
			stop()
			t.Fatal(err)
		}
		resp, err := server.Client().Do(r)
		if err != nil {
			stop()
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || method == "GET" && string(body) != "abc" || method == "HEAD" && len(body) != 0 {
			stop()
			t.Fatalf("%s body %q: %v", method, body, err)
		}
	}
	got := snapshot(t)
	stop()
	if len(got.Routes) != 1 || got.Routes[0].Count != 2 || got.Routes[0].Bytes != 3 || got.Routes[0].AvgMS < 2 || got.Routes[0].MaxMS < got.Routes[0].AvgMS {
		t.Errorf("GET and HEAD should count only transmitted bodies and include work after headers: %+v", got)
	}
	if logs := records(t, &out, "http.summary"); len(logs) != 1 || logs[0]["bytes"] != float64(3) || len(records(t, &out, "http.request")) != 0 {
		t.Fatal(out.String())
	}
}

func TestTrafficSnapshotTimeAndPrecision(t *testing.T) {
	stop := startTrafficTest(t, io.Discard)
	defer stop()
	start := time.Now().Truncate(time.Minute).Add(-time.Hour)
	a := current.Load().activity
	a.record(start, "GET /api/books", requestSample{duration: 999, result: "ok"}, keyUse{}, false, 200)
	a.record(start, "GET /api/books", requestSample{duration: 502, result: "ok"}, keyUse{}, false, 200)
	end := start.Add(12345 * time.Millisecond).UnixMilli()
	got, err := ReadTraffic(context.Background(), start.UnixMilli(), end, 1)
	if err != nil || got.Ended != end || len(got.Routes) != 1 || got.Routes[0].AvgMS != 0.0007505 || got.Routes[0].MaxMS != 0.000999 {
		t.Fatalf("precision: %+v %v", got, err)
	}
}

func TestRecentTrafficWindow(t *testing.T) {
	stop := startTrafficTest(t, io.Discard)
	defer stop()
	a := current.Load().activity
	start := time.Now().Truncate(time.Hour).Add(-2 * time.Hour)
	const route = "GET /api/books/{id}"
	a.record(start, route, requestSample{duration: 600 * time.Millisecond, result: "failed", bytes: 8}, keyUse{}, false, 500)
	a.record(start, route, requestSample{duration: 150 * time.Millisecond, result: "ok", bytes: 2}, keyUse{}, false, 200)
	a.record(start.Add(2*time.Minute), route, requestSample{duration: 150 * time.Millisecond, result: "ok", bytes: 2}, keyUse{}, false, 200)
	check := func(offset, step int) Traffic {
		t.Helper()
		from := start.Add(time.Duration(offset) * time.Minute)
		got, err := ReadTraffic(context.Background(), from.UnixMilli(), from.Add(30*time.Minute).UnixMilli(), step)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := check(0, 1)
	if len(got.Minutes) != 30 || got.Minutes[0].Count != 2 || got.Minutes[1].Count != 0 || got.Minutes[2].Count != 1 || len(got.Routes) != 1 {
		t.Fatal(got)
	}
	if s := got.Routes[0]; s.Count != 3 || s.Failed != 1 || s.Slow != 1 || s.Bytes != 12 || s.AvgMS != 300 || s.MaxMS != 600 {
		t.Fatal(got)
	}
	if got = check(1, 1); len(got.Routes) != 1 || got.Routes[0].Count != 1 || got.Routes[0].MaxMS != 150 {
		t.Fatal(got)
	}
	if got = check(3, 1); len(got.Routes) != 0 {
		t.Fatal(got)
	}
	if got = check(0, 60); len(got.Minutes) != 1 || got.Minutes[0].Count != 3 {
		t.Fatal(got)
	}
}

func TestTrafficWithDelayedLogFlush(t *testing.T) {
	start := time.Unix(1700000000, 0)
	l := &logger{started: start, totals: make(routeTotals)}
	route := routeKey{route: "GET /api/pages/{page}"}
	l.totals.get(route).observe(requestSample{duration: 40 * time.Millisecond, result: "ok", cache: "hit"})
	l.totals.get(route).observe(requestSample{duration: time.Second, result: "canceled", cache: "hit"})
	l.advance(start.Add(time.Minute))
	l.totals.get(route).observe(requestSample{duration: 8 * time.Millisecond, result: "failed", cache: "miss"})
	l.advance(start.Add(2 * time.Minute))
	var out bytes.Buffer
	l.flush(jsonLogger(&out), start.Add(2*time.Minute), false)
	l.flush(jsonLogger(&out), start.Add(3*time.Minute), false)
	logs := records(t, &out, "http.summary")
	if len(logs) != 1 || logs[0]["count"] != float64(3) || logs[0]["failed"] != float64(1) || logs[0]["cache_hits"] != float64(2) || logs[0]["cache_misses"] != float64(1) {
		t.Fatal(out.String())
	}
	if logs[0]["slow_canceled"] != float64(1) || logs[0]["latency_samples"] != float64(2) ||
		logs[0]["p99_ms"].(float64) < 40 || logs[0]["p99_ms"].(float64) > 45 {
		t.Fatal(out.String())
	}
}

func TestConcurrentTraffic(t *testing.T) {
	stop := startTrafficTest(t, io.Discard)
	defer stop()
	mux := NewMux()
	mux.HandleFunc("GET /api/pages/{id}", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("abc")) })
	h := HTTP(mux)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 64 {
				h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/pages/1", nil))
				got := snapshot(t)
				if len(got.Routes) != 1 || got.Routes[0].Count != got.Minutes[0].Count || got.Routes[0].Bytes != int64(got.Minutes[0].Count*3) || got.Routes[0].LatencySamples != got.Minutes[0].Count {
					t.Errorf("inconsistent traffic: %+v", got)
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := snapshot(t); got.Minutes[0].Count != 512 {
		t.Fatal(got)
	}
}
