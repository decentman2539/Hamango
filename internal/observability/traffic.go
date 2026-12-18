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
	Route    string  `json:"route"`
	Count    int     `json:"count"`
	Failed   int     `json:"failed"`
	Rejected int     `json:"rejected"`
	Canceled int     `json:"canceled"`
	Slow     int     `json:"slow"`
	Bytes    int64   `json:"bytes"`
	AvgMS    float64 `json:"avgMs"`
	MaxMS    float64 `json:"maxMs"`
}

type routeTotals map[string]*summary

func (totals routeTotals) merge(route string, s *summary) {
	dst := totals[route]
	if dst == nil {
		value := *s
		totals[route] = &value
		return
	}
	dst.merge(s)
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
		combined := make(routeTotals, len(l.pending))
		for route, s := range l.pending {
			combined.merge(route, s)
		}
		for route, s := range l.totals {
			combined.merge(route, s)
		}
		l.pending = combined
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
	rows, err := a.reads.QueryContext(ctx, `SELECT (at-?)/? AS slot,route,sum(requests),sum(failed),sum(rejected),sum(canceled),sum(slow),sum(bytes),sum(total_ns),max(max_ns)
 FROM api_traffic WHERE at>=? AND at<? GROUP BY slot,route`, from, step, max(from, time.Now().Add(-retention).UnixMilli()), until)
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
		totals.merge(route, &s)
	}
	if err := rows.Err(); err != nil {
		return Traffic{}, err
	}
	routes := make([]TrafficRoute, 0, len(totals))
	for route, s := range totals {
		routes = append(routes, TrafficRoute{
			Route: route, Count: s.count, Failed: s.failed, Rejected: s.rejected,
			Canceled: s.canceled, Slow: s.slow, Bytes: s.bytes,
			AvgMS: float64(s.total) / (float64(s.count) * float64(time.Millisecond)),
			MaxMS: float64(s.longest) / float64(time.Millisecond),
		})
	}
	slices.SortFunc(routes, func(a, b TrafficRoute) int { return strings.Compare(a.Route, b.Route) })
	return Traffic{BucketMinutes: bucketMinutes, Ended: until, Minutes: minutes, Routes: routes}, nil
}
