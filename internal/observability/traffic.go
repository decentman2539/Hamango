package observability

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Minutes contains consecutive buckets of BucketMinutes minutes.
type Traffic struct {
	BucketMinutes int             `json:"bucketMinutes"`
	Ended         int64           `json:"ended"`
	Minutes       []TrafficMinute `json:"minutes"`
	Routes        []TrafficRoute  `json:"routes"`
}

type TrafficMinute struct {
	Started int64 `json:"started"`
	Count   int   `json:"count"`
	Failed  int   `json:"failed"`
}

type TrafficRoute struct {
	Route           string  `json:"route"`
	Count           int     `json:"count"`
	Failed          int     `json:"failed"`
	Rejected        int     `json:"rejected"`
	Canceled        int     `json:"canceled"`
	Slow            int     `json:"slow"`
	Bytes           int64   `json:"bytes"`
	AvgMS           float64 `json:"avgMs"`
	MaxMS           float64 `json:"maxMs"`
	P95MS           float64 `json:"p95Ms"`
	P99MS           float64 `json:"p99Ms"`
	LatencySamples  int     `json:"latencySamples"`
	CanceledSamples int     `json:"canceledSamples"`
	SlowCanceled    int     `json:"slowCanceled"`
}

type routeKey struct{ route, variant string }
type routeTotals map[routeKey]*summary

func (totals routeTotals) get(key routeKey) *summary {
	dst := totals[key]
	if dst == nil {
		dst = &summary{}
		totals[key] = dst
	}
	return dst
}

type requestSample struct {
	duration      time.Duration
	bytes         int64
	result, cache string
}

func (s *summary) observe(sample requestSample) {
	s.add(sample.duration, sample.result)
	s.bytes += sample.bytes
	s.latency.add(latencyBucket(sample.duration, sample.result), 1)
	if sample.result == "rejected" {
		s.rejected++
	}
	switch sample.cache {
	case "hit", "memory", "disk":
		s.hits++
	case "miss":
		s.misses++
	case "shared":
		s.shared++
	case "validated":
		s.validated++
	}
}

func (dst *summary) merge(s *summary) {
	dst.count += s.count
	dst.failed += s.failed
	dst.rejected += s.rejected
	dst.canceled += s.canceled
	dst.slow += s.slow
	dst.bytes += s.bytes
	dst.total += s.total
	dst.longest = max(dst.longest, s.longest)
	dst.hits += s.hits
	dst.misses += s.misses
	dst.shared += s.shared
	dst.validated += s.validated
	for bucket, n := range s.latency {
		dst.latency.add(bucket, n)
	}
}

func (s *summary) traffic(route string) TrafficRoute {
	samples, p95, p99 := s.latency.percentiles(s.longest)
	return TrafficRoute{
		Route: route, Count: s.count, Failed: s.failed, Rejected: s.rejected,
		Canceled: s.canceled, Slow: s.slow, Bytes: s.bytes,
		AvgMS: float64(s.total) / (float64(s.count) * float64(time.Millisecond)),
		MaxMS: float64(s.longest) / float64(time.Millisecond),
		P95MS: p95, P99MS: p99, LatencySamples: samples,
		SlowCanceled: s.latency[slowCanceledBucket], CanceledSamples: s.latency[canceledBucket] + s.latency[slowCanceledBucket],
	}
}

// Advance under l.mu, even when the log writer is blocked. Only the active
// minute is mutable. A skipped minute needs no map and reads back as zero.
func (l *logger) advance(now time.Time) {
	minute := int(now.Sub(l.started) / time.Minute)
	if minute > l.minute {
		l.archive()
		l.minute = minute
	}
}

func (l *logger) archive() {
	if len(l.totals) == 0 {
		l.totals = make(routeTotals)
		return
	}
	// Normally the next flush can log the same frozen map. If the sink
	// fell behind, combine only its backlog to keep storage bounded.
	if l.pending == nil {
		l.pending = l.totals
	} else {
		for key, s := range l.totals {
			l.pending.get(key).merge(s)
		}
	}
	l.totals = make(routeTotals)
}

func trafficRoute(route string) bool {
	_, path, ok := strings.Cut(route, " ")
	if !ok || route == "GET /api/admin/dashboard" || route == "GET /api/docs" {
		return false
	}
	return strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/opds/") || strings.HasPrefix(path, "/koreader/")
}

// ReadTraffic groups persisted minute totals without averaging averages.
// The upper bound is exclusive. The current bucket may still be incomplete.
func ReadTraffic(ctx context.Context, from, until int64, bucketMinutes int) (Traffic, error) {
	step := int64(bucketMinutes) * 60000
	if from < 0 || until <= from || (bucketMinutes != 1 && bucketMinutes != 60) || until-from > step*60 {
		return Traffic{}, errors.New("invalid traffic window")
	}
	a, err := readActivity()
	if err != nil {
		return Traffic{}, err
	}
	minutes := make([]TrafficMinute, (until-from+step-1)/step)
	for i := range minutes {
		minutes[i].Started = from + int64(i)*step
	}
	// Keep counts and histograms on the same snapshot during concurrent flushes.
	tx, err := a.reads.BeginTx(ctx, nil)
	if err != nil {
		return Traffic{}, err
	}
	defer tx.Rollback()
	since := max(from, time.Now().Add(-retention).UnixMilli())
	rows, err := tx.QueryContext(ctx, `SELECT (at-?)/? AS slot,route,sum(requests),sum(failed),sum(rejected),sum(canceled),sum(slow),sum(bytes),sum(total_ns),max(max_ns)
 FROM api_traffic WHERE at>=? AND at<? GROUP BY slot,route`, from, step, since, until)
	if err != nil {
		return Traffic{}, err
	}
	defer rows.Close()
	totals := make(routeTotals)
	for rows.Next() {
		var slot int
		var route string
		var s summary
		if err := rows.Scan(&slot, &route, &s.count, &s.failed, &s.rejected, &s.canceled, &s.slow, &s.bytes, &s.total, &s.longest); err != nil {
			return Traffic{}, err
		}
		minutes[slot].Count += s.count
		minutes[slot].Failed += s.failed
		totals.get(routeKey{route: route}).merge(&s)
	}
	if err := rows.Err(); err != nil {
		return Traffic{}, err
	}
	// Aggregate in primary key order first, so only hourly subtotals need
	// sorting. Keep the minute bounds for partial hours and local days.
	bins, err := tx.QueryContext(ctx, `SELECT route,bucket,sum(n) FROM (
 SELECT route,bucket,sum(requests) AS n FROM api_traffic_latency
 WHERE hour BETWEEN ?1/3600000 AND (?2-1)/3600000 AND at>=?1 AND at<?2
 GROUP BY hour,route,bucket
) GROUP BY route,bucket`, since, until)
	if err != nil {
		return Traffic{}, err
	}
	defer bins.Close()
	for bins.Next() {
		var route string
		var bucket time.Duration
		var n int
		if err := bins.Scan(&route, &bucket, &n); err != nil {
			return Traffic{}, err
		}
		if s := totals[routeKey{route: route}]; s != nil {
			s.latency.add(bucket, n)
		}
	}
	if err := bins.Err(); err != nil {
		return Traffic{}, err
	}
	if err := tx.Commit(); err != nil {
		return Traffic{}, err
	}
	routes := make([]TrafficRoute, 0, len(totals))
	for key, s := range totals {
		routes = append(routes, s.traffic(key.route))
	}
	slices.SortFunc(routes, func(a, b TrafficRoute) int { return strings.Compare(a.Route, b.Route) })
	return Traffic{BucketMinutes: bucketMinutes, Ended: until, Minutes: minutes, Routes: routes}, nil
}
