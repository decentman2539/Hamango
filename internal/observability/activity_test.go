package observability

import (
	"context"
	"database/sql"
	"io"
	"path/filepath"
	"testing"
	"time"
)

func TestPersistentActivity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "audit.db")
	start := func() (*activity, func()) {
		db, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		stop := Start(io.Discard, "info")
		closeActivity, err := StartActivity(db, db)
		if err != nil {
			t.Fatal(err)
		}
		return current.Load().activity, func() { closeActivity(); stop(); db.Close() }
	}
	a, shutdown := start()
	now := time.Now().Truncate(time.Minute).Add(-5 * time.Minute)
	route := "GET /api/books/{id}"
	add := func(at time.Time, duration time.Duration) {
		a.record(at, route, requestSample{duration: duration, bytes: 123, result: "ok"}, keyUse{user: 7, id: 9}, false, 200)
	}
	for range 51 {
		add(now, time.Millisecond)
	}
	add(now.Add(time.Minute), 4*time.Millisecond)
	add(now.Add(-91*24*time.Hour), time.Millisecond)
	shutdown()
	a, shutdown = start()
	defer shutdown()
	ctx := context.Background()
	add(now, 2*time.Millisecond)
	if _, err := a.db.Exec("CREATE TRIGGER fail BEFORE INSERT ON api_key_calls BEGIN SELECT RAISE(FAIL,'no'); END"); err != nil {
		t.Fatal(err)
	}
	if err := a.flush(); err == nil {
		t.Fatal("failed batch lost")
	}
	if _, err := a.db.Exec("DROP TRIGGER fail"); err != nil {
		t.Fatal(err)
	}
	from := now.UnixMilli()
	got, err := ReadTraffic(ctx, from, from+120000, 1)
	if err != nil || len(got.Minutes) != 2 || got.Minutes[0].Count != 52 || got.Minutes[1].Count != 1 || len(got.Routes) != 1 {
		t.Fatalf("restart or retry: %+v %v", got, err)
	}
	if r := got.Routes[0]; r.Count != 53 || r.Bytes != 53*123 || r.MaxMS != 4 || r.AvgMS != 57.0/53 {
		t.Fatalf("wrong aggregate: %+v", r)
	}
	checkLatency(t, got.Routes[0], 53, 0, 0, 1, 4)
	page, err := ReadKeyCalls(ctx, 7, 9, 0, 0, 0, 50)
	if err != nil || len(page.Items) != 50 || page.Next == 0 || page.Items[0].At != from+60000 {
		t.Fatalf("first page: %v %+v", err, page)
	}
	more, err := ReadKeyCalls(ctx, 7, 0, page.Next, 0, 0, 50)
	if err != nil || len(more.Items) != 3 || more.Next != 0 {
		t.Fatalf("tie or retention: %v %+v", err, more)
	}
	// Multiple active keys must not cause a history scan or cross owner boundaries.
	a.record(now, route, requestSample{result: "ok"}, keyUse{user: 7, id: 10}, false, 201)
	a.record(now, route, requestSample{result: "rejected"}, keyUse{user: 8, id: 11}, false, 403)
	recent, err := RecentKeyCalls(ctx, 7, []int64{9, 10, 11})
	if err != nil || len(recent[9]) != 20 || len(recent[10]) != 1 || len(recent[11]) != 0 {
		t.Fatalf("mixed key owners: %v %+v", err, recent)
	}
	if err := a.prune(time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"api_key_calls", "api_traffic", "api_traffic_latency"} {
		var n int
		if err := a.db.QueryRow("SELECT count(*) FROM "+table+" WHERE at<?", from).Scan(&n); err != nil || n != 0 {
			t.Fatalf("expired %s %d %v", table, n, err)
		}
	}
}
