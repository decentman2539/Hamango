package reader

import (
	"context"
	"log/slog"
	"time"

	obs "hamango/internal/observability"
)

// Compare time spent stalled, not the fraction of calls: a single cold
// archive read may be interleaved with hundreds of page-cache hits.
type ioPressure struct {
	since, last, firstSlow, lastSlow time.Time
	wait, stalled                    time.Duration
	samples, slow, quiet             int
}

// Track slow foreground responses occurring while background work is active.
// Require either two spaced slow responses or one severely slow response before
// halving background concurrency, and rate-limit consecutive drops.
type foregroundPressure struct {
	firstSlow, lastSlow, lastDrop time.Time
	slow                          int
}

func (p *foregroundPressure) sample(now time.Time, elapsed, threshold time.Duration, current Limits) Limits {
	if !p.lastDrop.IsZero() && now.Sub(p.lastDrop) < time.Second {
		return current
	}
	if p.lastSlow.IsZero() || now.Sub(p.lastSlow) > 3*time.Second {
		p.firstSlow = now
		p.slow = 0
	}
	p.lastSlow = now
	p.slow++
	severe := elapsed >= max(500*time.Millisecond, threshold*3)
	sustained := p.slow >= 2 && now.Sub(p.firstSlow) >= 250*time.Millisecond
	if !severe && !sustained {
		return current
	}
	p.slow = 0
	p.lastDrop = now
	current.Scan = max(1, current.Scan/2)
	current.Background = max(1, current.Background/2)
	return current
}

func (p *ioPressure) sample(now time.Time, elapsed time.Duration, bytes int, current, ceiling Limits) Limits {
	if p.last.IsZero() || now.Sub(p.last)-elapsed > 5*time.Second {
		*p = ioPressure{since: now}
	}
	p.last = now
	p.samples++
	// Allow transfer time for large digest blocks. Bound the weight of
	// a wake from standby and require slow completions separated in time.
	cost := min(elapsed, 250*time.Millisecond)
	p.wait += cost
	if elapsed >= 30*time.Millisecond+time.Duration(bytes)*time.Second/(24<<20) {
		if p.slow == 0 {
			p.firstSlow = now
		}
		p.lastSlow = now
		p.stalled += cost
		p.slow++
	}
	if now.Sub(p.since) < time.Second || p.samples < 4 {
		return current
	}
	quiet := 0
	switch {
	case p.slow >= 3 && p.lastSlow.Sub(p.firstSlow) >= 400*time.Millisecond && p.stalled*3 >= p.wait:
		current.Scan = max(1, current.Scan/2)
		current.Background = max(1, current.Background/2)
	case p.stalled*10 <= p.wait:
		quiet = p.quiet + 1
		if quiet >= 4 {
			current.Scan = min(ceiling.Scan, current.Scan+1)
			current.Background = min(ceiling.Background, current.Background+1)
			quiet = 0
		}
	}
	*p = ioPressure{since: now, last: now, quiet: quiet}
	return current
}

func (c *Covers) ObserveIO(elapsed time.Duration, bytes int) {
	c.budget.observeIO(elapsed, bytes)
}

func (b *renderBudget) observeIO(elapsed time.Duration, bytes int) {
	b.recordIO(time.Now(), elapsed, bytes)
}

func (b *renderBudget) recordIO(now time.Time, elapsed time.Duration, bytes int) {
	b.mu.Lock()
	if !b.automatic {
		b.mu.Unlock()
		return
	}
	before := b.limits
	next := b.pressure.sample(now, elapsed, bytes, before, b.configured)
	if next == before {
		b.mu.Unlock()
		return
	}
	b.limits = next
	b.updateReadLimit()
	b.notify()
	b.mu.Unlock()
	obs.Event(context.Background(), "library.io_concurrency", now, nil,
		slog.Int("scan", next.Scan), slog.Int("background", next.Background),
		slog.Int("previous_scan", before.Scan), slog.Int("previous_background", before.Background))
}

func (b *renderBudget) recordForegroundSlow(now time.Time, elapsed, threshold time.Duration) {
	b.mu.Lock()
	if !b.automatic {
		b.mu.Unlock()
		return
	}
	before := b.limits
	next := b.fgPressure.sample(now, elapsed, threshold, before)
	if next == before {
		b.mu.Unlock()
		return
	}
	b.limits = next
	b.pressure = ioPressure{since: now, last: now}
	b.updateReadLimit()
	b.notify()
	b.mu.Unlock()
	obs.Event(context.Background(), "library.io_concurrency", now, nil,
		slog.Int("scan", next.Scan), slog.Int("background", next.Background),
		slog.Int("previous_scan", before.Scan), slog.Int("previous_background", before.Background),
		slog.String("reason", "foreground"))
}
