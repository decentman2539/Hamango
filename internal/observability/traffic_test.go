package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecentTrafficRoutes(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "info")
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
	got := RecentTraffic()
	again := RecentTraffic()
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
	if data, err := json.Marshal(RecentTraffic()); err != nil || string(data) != `{"ended":0,"minutes":[],"routes":[]}` {
		t.Fatalf("without logger: %s, %v", data, err)
	}
}

func TestTrafficResponseBodyAndDuration(t *testing.T) {
	var out bytes.Buffer
	stop := Start(&out, "info")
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
	got := RecentTraffic()
	stop()
	if len(got.Routes) != 1 || got.Routes[0].Count != 2 || got.Routes[0].Bytes != 3 || got.Routes[0].AvgMS < 2 || got.Routes[0].MaxMS < got.Routes[0].AvgMS {
		t.Errorf("GET and HEAD should count only transmitted bodies and include work after headers: %+v", got)
	}
	if logs := records(t, &out, "http.summary"); len(logs) != 1 || logs[0]["bytes"] != float64(3) || len(records(t, &out, "http.request")) != 0 {
		t.Fatal(out.String())
	}
}

func TestTrafficSnapshotTimeAndPrecision(t *testing.T) {
	start := time.Unix(1700000000, 0)
	l := &logger{started: start, totals: make(routeTotals)}
	l.totals["GET /api/books"] = &summary{timing: timing{count: 2, total: 1501, longest: 999}}
	got := l.recentTraffic(start.Add(12345 * time.Millisecond))
	if len(got.Routes) != 1 || got.Routes[0].AvgMS != 0.0007505 || got.Routes[0].MaxMS != 0.000999 {
		t.Errorf("sub-microsecond precision lost: %+v", got)
	}
	data, err := json.Marshal(got)
	if err != nil || !bytes.Contains(data, []byte(`"ended":1700000012345`)) {
		t.Errorf("snapshot end: %s, %v", data, err)
	}
}

func TestRecentTrafficWindow(t *testing.T) {
	start := time.Unix(1700000000, 0)
	l := &logger{started: start, totals: make(routeTotals)}
	const route = "GET /api/books/{id}"
	var out bytes.Buffer
	log := jsonLogger(&out)
	l.totals[route] = &summary{timing: timing{count: 2, failed: 1, slow: 1, total: 750 * time.Millisecond, longest: 600 * time.Millisecond}, bytes: 10}
	l.flush(log, start.Add(time.Minute), false)
	l.flush(log, start.Add(2*time.Minute), false)
	l.totals[route] = &summary{timing: timing{count: 1, total: 150 * time.Millisecond, longest: 150 * time.Millisecond}, bytes: 2}
	got := l.recentTraffic(start.Add(2 * time.Minute))
	if len(got.Minutes) != 3 || got.Minutes[0].Count != 2 || got.Minutes[1].Count != 0 || got.Minutes[2].Count != 1 || len(got.Routes) != 1 {
		t.Fatal(got)
	}
	if s := got.Routes[0]; s.Count != 3 || s.Failed != 1 || s.Slow != 1 || s.Bytes != 12 || s.AvgMS != 300 || s.MaxMS != 600 {
		t.Fatal(s)
	}
	l.flush(log, start.Add(3*time.Minute), false)
	if logs := records(t, &out, "http.summary"); len(logs) != 2 || logs[0]["count"] != float64(2) || logs[1]["count"] != float64(1) {
		t.Fatal(out.String())
	}
	got = l.recentTraffic(start.Add(30 * time.Minute))
	if len(got.Minutes) != 30 || got.Minutes[0].Started != start.Add(time.Minute).UnixMilli() || got.Minutes[29].Started != start.Add(30*time.Minute).UnixMilli() || len(got.Routes) != 1 || got.Routes[0].Count != 1 || got.Routes[0].MaxMS != 150 {
		t.Fatal(got)
	}
	if got = l.recentTraffic(start.Add(62 * time.Minute)); len(got.Minutes) != 30 || len(got.Routes) != 0 {
		t.Fatal(got)
	}
}

func TestTrafficWithDelayedLogFlush(t *testing.T) {
	start := time.Unix(1700000000, 0)
	l := &logger{started: start, totals: make(routeTotals)}
	const route = "GET /api/pages/{page}"
	l.totals[route] = &summary{timing: timing{count: 2}, hits: 2}
	l.recentTraffic(start.Add(time.Minute))
	l.totals[route] = &summary{timing: timing{count: 1, failed: 1}, misses: 1}
	got := l.recentTraffic(start.Add(2 * time.Minute))
	if len(got.Minutes) != 3 || got.Minutes[0].Count != 2 || got.Minutes[1].Count != 1 || got.Minutes[1].Failed != 1 || got.Minutes[2].Count != 0 {
		t.Fatal(got)
	}
	var out bytes.Buffer
	l.flush(jsonLogger(&out), start.Add(2*time.Minute), false)
	l.flush(jsonLogger(&out), start.Add(3*time.Minute), false)
	logs := records(t, &out, "http.summary")
	if len(logs) != 1 || logs[0]["count"] != float64(3) || logs[0]["failed"] != float64(1) || logs[0]["cache_hits"] != float64(2) || logs[0]["cache_misses"] != float64(1) {
		t.Fatal(out.String())
	}
}

func TestConcurrentTraffic(t *testing.T) {
	stop := Start(io.Discard, "info")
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
				got := RecentTraffic()
				if len(got.Routes) != 1 || got.Routes[0].Count != got.Minutes[0].Count || got.Routes[0].Bytes != int64(got.Minutes[0].Count*3) {
					t.Errorf("inconsistent traffic: %+v", got)
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := RecentTraffic(); got.Minutes[0].Count != 512 {
		t.Fatal(got)
	}
}
