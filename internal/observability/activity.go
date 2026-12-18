package observability

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"
)

const retention = 90 * 24 * time.Hour

const activitySchema = `
CREATE TABLE IF NOT EXISTS api_traffic(
 at INTEGER NOT NULL,route TEXT NOT NULL,requests INTEGER NOT NULL,failed INTEGER NOT NULL,rejected INTEGER NOT NULL,
 canceled INTEGER NOT NULL,slow INTEGER NOT NULL,bytes INTEGER NOT NULL,total_ns INTEGER NOT NULL,max_ns INTEGER NOT NULL,
 PRIMARY KEY(at,route)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS api_traffic_latency(
 hour INTEGER NOT NULL,route TEXT NOT NULL,bucket INTEGER NOT NULL,at INTEGER NOT NULL,requests INTEGER NOT NULL,
 PRIMARY KEY(hour,route,bucket,at)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS api_key_calls(
 id INTEGER PRIMARY KEY AUTOINCREMENT,owner INTEGER NOT NULL,key_id INTEGER NOT NULL,at INTEGER NOT NULL,
 route TEXT NOT NULL,status INTEGER NOT NULL,result TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS calls_by_owner ON api_key_calls(owner,at,id);
CREATE INDEX IF NOT EXISTS calls_by_key ON api_key_calls(owner,key_id,at,id);
CREATE INDEX IF NOT EXISTS calls_by_time ON api_key_calls(at);`

type routeMinute struct {
	at    int64
	route string
}
type callEntry struct {
	owner int64
	KeyCall
}
type batch struct {
	routes map[routeMinute]*summary
	calls  []callEntry
}
type activity struct {
	db, reads *sql.DB
	mu        sync.Mutex
	pending   batch
	writing   sync.Mutex
	retry     batch
	wake      chan struct{}
}

// StartActivity runs between logger startup and HTTP serving. Stop after HTTP
// shutdown and before closing either database pool.
func StartActivity(db, reads *sql.DB) (func(), error) {
	l := current.Load()
	if l == nil {
		return nil, errors.New("activity requires logger")
	}
	if _, err := db.Exec(activitySchema); err != nil {
		return nil, err
	}
	a := &activity{db: db, reads: reads, wake: make(chan struct{}, 1)}
	l.activity = a
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		var nextPrune time.Time
		for {
			select {
			case <-tick.C:
			case <-a.wake:
			case <-stop:
				if err := a.flush(); err != nil {
					Event(context.Background(), "activity.shutdown", time.Now(), err)
				}
				return
			}
			_ = a.flush()
			now := time.Now()
			if !now.Before(nextPrune) {
				err := a.prune(now)
				Measure(context.Background(), "activity.prune", now, err)
				nextPrune = now.Add(time.Hour)
			}
		}
	}()
	return func() { close(stop); <-done }, nil
}

func readActivity() (*activity, error) {
	l := current.Load()
	if l == nil || l.activity == nil {
		return nil, errors.New("activity unavailable")
	}
	a := l.activity
	return a, a.flush()
}

func (a *activity) record(now time.Time, route string, sample requestSample, key keyUse, head bool, status int) {
	traffic := trafficRoute(route)
	if !traffic && key.id == 0 {
		return
	}
	a.mu.Lock()
	// Apply back pressure only if SQLite is severely delayed. A permanent
	// failure is reported without growing an unbounded queue or blocking reads.
	if len(a.pending.calls) >= 4096 || len(a.pending.routes) >= 4096 {
		a.mu.Unlock()
		if err := a.flush(); err != nil {
			Warn(context.Background(), "activity.overflow", "dropped")
			return
		}
		a.mu.Lock()
	}
	defer a.mu.Unlock()
	if traffic {
		if a.pending.routes == nil {
			a.pending.routes = make(map[routeMinute]*summary)
		}
		k := routeMinute{now.Truncate(time.Minute).UnixMilli(), route}
		s := a.pending.routes[k]
		if s == nil {
			s = &summary{}
			a.pending.routes[k] = s
		}
		s.observe(sample)
	}
	if key.id != 0 {
		if head {
			route = "HEAD " + strings.TrimPrefix(route, "GET ")
		}
		a.pending.calls = append(a.pending.calls, callEntry{key.user, KeyCall{KeyID: key.id, At: now.UnixMilli(), Route: route, Status: status, Result: sample.result}})
		if len(a.pending.calls) == 256 {
			select {
			case a.wake <- struct{}{}:
			default:
			}
		}
	}
}

// Serialize drains, not requests. A rolled-back batch is retried before newer
// records; a successful read sees all requests completed before it started.
func (a *activity) flush() error {
	a.writing.Lock()
	defer a.writing.Unlock()
	if err := a.commit(); err != nil {
		return err
	}
	a.mu.Lock()
	a.retry, a.pending = a.pending, batch{}
	a.mu.Unlock()
	return a.commit()
}

func (a *activity) commit() error {
	b := a.retry
	if len(b.routes)+len(b.calls) == 0 {
		return nil
	}
	start := time.Now()
	err := a.save(b)
	Measure(context.Background(), "activity.flush", start, err, slog.Int("routes", len(b.routes)), slog.Int("calls", len(b.calls)))
	if err == nil {
		a.retry = batch{}
	}
	return err
}

func (a *activity) save(b batch) error {
	tx, err := a.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(b.routes) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO api_traffic(at,route,requests,failed,rejected,canceled,slow,bytes,total_ns,max_ns) VALUES(?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(at,route) DO UPDATE SET requests=requests+excluded.requests,failed=failed+excluded.failed,
 rejected=rejected+excluded.rejected,canceled=canceled+excluded.canceled,slow=slow+excluded.slow,
 bytes=bytes+excluded.bytes,total_ns=total_ns+excluded.total_ns,max_ns=max(max_ns,excluded.max_ns)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		bins, err := tx.Prepare(`INSERT INTO api_traffic_latency(hour,route,bucket,at,requests)
 VALUES(?1/3600000,?2,?3,?1,?4)
 ON CONFLICT(hour,route,bucket,at) DO UPDATE SET requests=requests+excluded.requests`)
		if err != nil {
			return err
		}
		defer bins.Close()
		for k, s := range b.routes {
			if _, err := stmt.Exec(k.at, k.route, s.count, s.failed, s.rejected, s.canceled, s.slow, s.bytes, s.total, s.longest); err != nil {
				return err
			}
			for bucket, n := range s.latency {
				if _, err := bins.Exec(k.at, k.route, bucket, n); err != nil {
					return err
				}
			}
		}
	}
	if len(b.calls) > 0 {
		stmt, err := tx.Prepare("INSERT INTO api_key_calls(owner,key_id,at,route,status,result) VALUES(?,?,?,?,?,?)")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, c := range b.calls {
			if _, err := stmt.Exec(c.owner, c.KeyID, c.At, c.Route, c.Status, c.Result); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (a *activity) prune(now time.Time) error {
	cutoff := now.Add(-retention).UnixMilli()
	for _, query := range []string{
		"DELETE FROM api_traffic WHERE (at,route) IN (SELECT at,route FROM api_traffic WHERE at<? LIMIT 2000)",
		`DELETE FROM api_traffic_latency WHERE (hour,route,bucket,at) IN (
 SELECT hour,route,bucket,at FROM api_traffic_latency WHERE hour<=?1/3600000 AND at<?1 LIMIT 2000)`,
		"DELETE FROM api_key_calls WHERE id IN (SELECT id FROM api_key_calls WHERE at<? LIMIT 2000)",
	} {
		for {
			res, err := a.db.Exec(query, cutoff)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n < 2000 {
				break
			}
		}
	}
	return nil
}
