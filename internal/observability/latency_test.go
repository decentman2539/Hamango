package observability

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func checkLatency(t *testing.T, route TrafficRoute, samples, canceled, slowCanceled int, p95, p99 float64) {
	t.Helper()
	data, err := json.Marshal(route)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["latencySamples"] != float64(samples) || fields["canceledSamples"] != float64(canceled) || fields["slowCanceled"] != float64(slowCanceled) {
		t.Errorf("incorrect latency coverage: %s", data)
	}
	for name, want := range map[string]float64{"p95Ms": p95, "p99Ms": p99} {
		if got, ok := fields[name].(float64); !ok || got < want || got > want*1.125 || got > route.MaxMS {
			t.Errorf("%s outside expected bucket for %v ms: %s", name, want, data)
		}
	}
}

func TestTrafficLatencyAcrossUpgradeAndMinutes(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	at := time.Now().Truncate(time.Hour).Add(-61 * time.Minute)
	const route = "GET /api/books/{id}/pages/{page}"
	if _, err := db.Exec(`CREATE TABLE api_traffic(
 at INTEGER NOT NULL,route TEXT NOT NULL,requests INTEGER NOT NULL,failed INTEGER NOT NULL,rejected INTEGER NOT NULL,
 canceled INTEGER NOT NULL,slow INTEGER NOT NULL,bytes INTEGER NOT NULL,total_ns INTEGER NOT NULL,max_ns INTEGER NOT NULL,
 PRIMARY KEY(at,route)) WITHOUT ROWID;
 INSERT INTO api_traffic VALUES(?,?,2,0,0,1,1,12,3000000000,2900000000)`, at.UnixMilli(), route); err != nil {
		t.Fatal(err)
	}
	stop := Start(io.Discard, "info")
	defer stop()
	stopActivity, err := StartActivity(db, db)
	if err != nil {
		t.Fatal(err)
	}
	defer stopActivity()
	read := func(first, last, step int) TrafficRoute {
		t.Helper()
		got, err := ReadTraffic(context.Background(), at.UnixMilli()+int64(first)*60000, at.UnixMilli()+int64(last)*60000, step)
		if err != nil || len(got.Routes) != 1 {
			t.Fatalf("traffic: %+v %v", got, err)
		}
		return got.Routes[0]
	}
	checkLatency(t, read(0, 1, 1), 0, 0, 0, 0, 0)
	a := current.Load().activity
	add := func(minute int, d time.Duration, result string) {
		a.record(at.Add(time.Duration(minute)*time.Minute), route, requestSample{duration: d, result: result}, keyUse{}, false, 200)
	}
	for i := range 95 {
		if i == 50 {
			checkLatency(t, read(0, 1, 1), 50, 0, 0, 10, 10)
		}
		add(0, 10*time.Millisecond, "ok")
	}
	for range 3 {
		add(1, 100*time.Millisecond, "ok")
	}
	add(1, 100*time.Millisecond, "rejected")
	add(1, 900*time.Millisecond, "failed")
	add(2, 500*time.Millisecond-time.Nanosecond, "canceled")
	add(2, 500*time.Millisecond, "canceled")
	add(2, 5*time.Second, "canceled")
	for _, step := range []int{1, 60} {
		r := read(0, 3, step)
		if r.Count != 105 || r.Canceled != 4 || r.Slow != 4 || r.Failed != 1 || r.MaxMS != 5000 {
			t.Fatalf("full traffic: %+v", r)
		}
		checkLatency(t, r, 100, 3, 2, 10, 100)
	}
	checkLatency(t, read(1, 2, 1), 5, 0, 0, 900, 900)
	checkLatency(t, read(2, 3, 1), 0, 3, 2, 0, 0)
}

func TestQuickPageCancellationStaysQuiet(t *testing.T) {
	var out bytes.Buffer
	stop := startTrafficTest(t, &out)
	mux := NewMux()
	mux.HandleFunc("GET /api/books/{id}/pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		Note(r.Context(), slog.String("variant", "thumbnail"))
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	HTTP(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/books/secret/pages/1", nil).WithContext(ctx))
	stop()
	if len(records(t, &out, "http.request")) != 0 {
		t.Fatal(out.String())
	}
}

func TestSlowSizeCancellation(t *testing.T) {
	var out bytes.Buffer
	stop := startTrafficTest(t, &out)
	mux := NewMux()
	mux.HandleFunc("GET /api/books/{id}/page-sizes", func(w http.ResponseWriter, r *http.Request) {
		Note(r.Context(), slog.Int("items", 48))
		w.(*response).start = time.Now().Add(-time.Second)
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	HTTP(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/books/secret/page-sizes?pages=2,3", nil).WithContext(ctx))
	stop()
	got := records(t, &out, "http.request")
	if len(got) != 1 || got[0]["result"] != "canceled" || got[0]["items"] != float64(48) || strings.Contains(out.String(), "secret") || len(records(t, &out, "page.summary")) != 0 {
		t.Fatal(out.String())
	}
}

func TestPageSummarySeparatesVariantsAndCanceled(t *testing.T) {
	var out bytes.Buffer
	stop := startTrafficTest(t, &out)
	const route = "GET /api/books/{id}/pages/{page}"
	mux := NewMux()
	var variant string
	mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
		Note(r.Context(), slog.String("variant", "original"))
		Note(r.Context(), slog.String("variant", variant), slog.String("cache", "hit"))
		if r.Context().Err() != nil {
			Note(r.Context(), slog.Float64("queue_ms", 800))
			w.(*response).start = time.Now().Add(-time.Second)
		}
	})
	h := HTTP(mux)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, variant = range []string{"thumbnail", "warm", "original", "save", "png"} {
		r := httptest.NewRequest("GET", "/api/books/secret/pages/1?q=secret", nil)
		h.ServeHTTP(httptest.NewRecorder(), r)
		for range 20 {
			h.ServeHTTP(httptest.NewRecorder(), r.WithContext(ctx))
		}
	}
	got := snapshot(t)
	stop()
	if len(got.Routes) != 1 || got.Routes[0].Count != 105 || got.Routes[0].Canceled != 100 || got.Routes[0].Slow != 100 {
		t.Fatalf("variant counts leaked into traffic: %+v", got)
	}
	samples := records(t, &out, "http.request")
	if strings.Contains(out.String(), "secret") || len(samples) != burst {
		t.Fatalf("slow canceled page details: %d, want %d safe samples", len(samples), burst)
	}
	for _, m := range samples {
		if m["result"] != "canceled" || m["route"] != route || m["duration_ms"].(float64) < 500 ||
			m["variant"] == nil || m["cache"] != "hit" || m["stack"] != nil || m["queue_ms"] != float64(800) {
			t.Errorf("incorrect slow cancellation: %v", m)
		}
	}
	if skipped := records(t, &out, "log.suppressed"); len(skipped) != 1 || skipped[0]["count"] != float64(100-burst) {
		t.Fatal(out.String())
	}
	logs := records(t, &out, "http.summary")
	if len(logs) != 1 || logs[0]["count"] != float64(105) || logs[0]["slow_canceled"] != float64(100) || logs[0]["latency_samples"] != float64(5) {
		t.Error(out.String())
	}
	pages := records(t, &out, "page.summary")
	seen := map[any]bool{}
	for _, m := range pages {
		if seen[m["variant"]] || m["route"] != route || m["count"] != float64(21) || m["cache_hits"] != float64(21) ||
			m["slow_canceled"] != float64(20) || m["canceled"] != float64(20) || m["latency_samples"] != float64(1) ||
			m["p95_ms"] == nil || m["p95_ms"] != m["p99_ms"] || m["p95_ms"].(float64) >= 500 {
			t.Errorf("incorrect variant summary: %v", m)
		}
		seen[m["variant"]] = true
	}
	if len(pages) != 5 || !seen["thumbnail"] || !seen["warm"] || !seen["original"] || !seen["save"] || !seen["png"] {
		t.Fatal(out.String())
	}
}

func TestHTTPLatencySummaryPreservesSubMicrosecondMaximum(t *testing.T) {
	var out bytes.Buffer
	l := &logger{started: time.Now(), totals: make(routeTotals)}
	l.totals.get(routeKey{route: "GET /api/tasks"}).observe(requestSample{duration: 750 * time.Nanosecond, result: "ok"})
	l.flush(jsonLogger(&out), l.started, true)
	m := records(t, &out, "http.summary")[0]
	if m["avg_ms"] != 0.00075 || m["max_ms"] != 0.00075 || m["p99_ms"] != 0.00075 {
		t.Fatal(out.String())
	}
}

func BenchmarkReadTraffic(b *testing.B) {
	stop := startTrafficTest(b, io.Discard)
	defer stop()
	a := current.Load().activity
	end := time.Now().Truncate(time.Minute)
	// A full day at 60 requests per minute, with a mix of polling and reading.
	for i := 1; i <= 1440; i++ {
		at := end.Add(-time.Duration(i) * time.Minute)
		for _, route := range []string{"GET /api/library/version", "GET /api/tasks", "GET /api/books/{id}/pages/{page}"} {
			for j := 1; j <= 20; j++ {
				d := time.Duration(j*j) * time.Millisecond
				a.record(at, route, requestSample{duration: d, result: "ok"}, keyUse{}, false, 200)
			}
		}
	}
	if err := a.flush(); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		minutes, step int
	}{{"30m", 30, 1}, {"24h", 1440, 60}} {
		b.Run(tc.name, func(b *testing.B) {
			from := end.Add(-time.Duration(tc.minutes) * time.Minute).UnixMilli()
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				traffic, err := ReadTraffic(context.Background(), from, end.UnixMilli(), tc.step)
				if err != nil || len(traffic.Routes) != 3 || traffic.Routes[0].LatencySamples != tc.minutes*20 {
					b.Fatalf("traffic: %+v %v", traffic.Routes, err)
				}
			}
		})
	}
}
