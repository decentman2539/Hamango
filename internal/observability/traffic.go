package observability

import (
	"slices"
	"strings"
	"time"
)

const trafficMinutes = 30

// Traffic is the current minute and up to 29 preceding minutes since Start.
type Traffic struct {
	Ended   int64           `json:"ended"`
	Minutes []TrafficMinute `json:"minutes"`
	Routes  []TrafficRoute  `json:"routes"`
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

type trafficBucket struct {
	minute int
	totals routeTotals
}

func (totals routeTotals) merge(route string, s *summary) {
	dst := totals[route]
	if dst == nil {
		value := *s
		totals[route] = &value
		return
	}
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
	l.history[l.minute%len(l.history)] = trafficBucket{l.minute, l.totals}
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

// RecentTraffic reads registered API patterns, never request URLs or fields.
func RecentTraffic() Traffic {
	l := current.Load()
	if l == nil {
		return Traffic{Minutes: []TrafficMinute{}, Routes: []TrafficRoute{}}
	}
	return l.recentTraffic(time.Now())
}

func (l *logger) recentTraffic(now time.Time) Traffic {
	l.mu.Lock()
	l.advance(now)
	last, history := l.minute, l.history
	first := max(0, last-trafficMinutes+1)
	minutes := make([]TrafficMinute, last-first+1)
	totals := make(routeTotals, len(l.totals))
	totals.addMinute(&minutes[last-first], l.totals)
	l.mu.Unlock()

	// All completed minutes are immutable, so the expensive part of the
	// aggregation does not hold up concurrent requests.
	for i := range minutes {
		n := first + i
		minutes[i].Started = l.started.Add(time.Duration(n) * time.Minute).UnixMilli()
		if b := history[n%len(history)]; n != last && b.minute == n {
			totals.addMinute(&minutes[i], b.totals)
		}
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
	return Traffic{Ended: now.UnixMilli(), Minutes: minutes, Routes: routes}
}

func (totals routeTotals) addMinute(minute *TrafficMinute, sources routeTotals) {
	for route, s := range sources {
		_, path, ok := strings.Cut(route, " ")
		if !ok || route == "GET /api/admin/dashboard" || route == "GET /api/docs" {
			continue
		}
		if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/opds/") || strings.HasPrefix(path, "/koreader/") {
			minute.Count += s.count
			minute.Failed += s.failed
			totals.merge(route, s)
		}
	}
}
