package reader

import (
	"context"
	"database/sql"
	"errors"
	"time"

	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

type Limits struct {
	Scan       int `json:"scan"`
	Background int `json:"background"`
	Transcodes int `json:"transcodes"`
	Previews   int `json:"previews"`
}

type Concurrency struct {
	Automatic       bool   `json:"automatic"`
	Effective       Limits `json:"effective"`
	BackgroundReads int    `json:"backgroundReads"`
	Threads         int    `json:"threads"`
	Limits          Limits `json:"limits"`
	Defaults        Limits `json:"defaults"`
	Maximum         Limits `json:"maximum"`
}

var ErrLimits = errors.New("并发数超出可用范围")

func (l Limits) bounded(cores int) Limits {
	clamp := func(value int) int { return max(1, min(value, cores)) }
	return Limits{min(scan.MaxWorkers, clamp(l.Scan)), clamp(l.Background), clamp(l.Transcodes), clamp(l.Previews)}
}

func defaults(cores int) Limits {
	half := (cores + 1) / 2
	return Limits{half, (cores + 3) / 4, half, half}.bounded(cores)
}

func (c *Covers) loadLimits() error {
	if _, err := c.db.Exec(`CREATE TABLE IF NOT EXISTS concurrency_limits (
 id INTEGER PRIMARY KEY CHECK(id=1), scan INTEGER NOT NULL, background INTEGER NOT NULL,
 transcodes INTEGER NOT NULL, previews INTEGER NOT NULL, automatic INTEGER NOT NULL DEFAULT 0)`); err != nil {
		return err
	}
	// Rows only exist after an explicit save. Preserve the selected value
	// even if the current process has a smaller CPU quota than before.
	var legacy, hasMode bool
	if err := c.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('concurrency_limits') WHERE name='thumbnails'),
 EXISTS(SELECT 1 FROM pragma_table_info('concurrency_limits') WHERE name='automatic')`).Scan(&legacy, &hasMode); err != nil {
		return err
	}
	if legacy {
		if _, err := c.db.Exec("ALTER TABLE concurrency_limits RENAME COLUMN thumbnails TO background"); err != nil {
			return err
		}
	}
	if !hasMode {
		if _, err := c.db.Exec("ALTER TABLE concurrency_limits ADD COLUMN automatic INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
	}
	cores := int(c.budget.cpu.limit)
	l := defaults(cores)
	automatic := true
	err := c.db.QueryRow("SELECT scan,background,transcodes,previews,automatic FROM concurrency_limits WHERE id=1").Scan(&l.Scan, &l.Background, &l.Transcodes, &l.Previews, &automatic)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	c.budget.applyLimits(l.bounded(cores), automatic)
	return nil
}

func (c *Covers) Concurrency() Concurrency {
	b := c.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	cores := int(b.cpu.limit)
	return Concurrency{
		Threads: cores, Limits: b.configured, Defaults: defaults(cores), Maximum: Limits{cores, cores, cores, cores}.bounded(cores),
		Automatic: b.automatic, Effective: b.limits, BackgroundReads: int(b.backgroundReads.limit),
	}
}

func (c *Covers) BackgroundLimit() int { return c.Concurrency().Effective.Background }

func (c *Covers) ScanLimit() int {
	b := c.budget
	b.mu.Lock()
	limit := b.limits.Scan
	if b.foregroundReads > 0 || b.foregroundActive > 0 {
		limit = 1
	}
	b.mu.Unlock()
	return limit
}

func (c *Covers) SetLimits(ctx context.Context, l Limits, automatic bool) error {
	if l != l.bounded(int(c.budget.cpu.limit)) {
		return ErrLimits
	}
	// Serialize persistence and publication without blocking image completions on SQLite.
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	if _, err := c.db.ExecContext(ctx, "INSERT OR REPLACE INTO concurrency_limits(id,scan,background,transcodes,previews,automatic) VALUES(1,?,?,?,?,?)", l.Scan, l.Background, l.Transcodes, l.Previews, automatic); err != nil {
		return err
	}
	c.budget.applyLimits(l, automatic)
	return nil
}

func (b *renderBudget) applyLimits(l Limits, automatic bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	previous := b.limits
	b.limits = l
	if automatic && b.automatic {
		// Editing a different slider must not clear existing storage pressure.
		if previous.Scan < b.configured.Scan {
			b.limits.Scan = min(previous.Scan, l.Scan)
		}
		if previous.Background < b.configured.Background {
			b.limits.Background = min(previous.Background, l.Background)
		}
	} else {
		b.pressure = ioPressure{}
		b.pacer = scanPacer{}
		b.fgPressure = foregroundPressure{}
	}
	b.configured = l
	b.automatic = automatic
	b.previewLoads.limit = int64(l.Previews)
	b.previewLoads.dispatch()
	b.updateReadLimit()
	b.notify()
}

func (b *renderBudget) notify() {
	if b.changed != nil {
		close(b.changed)
		b.changed = nil
	}
}

// The load limit covers cache hits and file checks as well as misses.
// It never consumes a decoder or blocks a request for the original page.
func (c *Covers) AcquirePreview(ctx context.Context) error {
	start := time.Now()
	b := c.budget
	b.mu.Lock()
	err := b.previewLoads.acquire(ctx, &b.mu, foreground, 1)
	b.mu.Unlock()
	obs.Note(ctx, obs.Elapsed("preview_wait_ms", start))
	return err
}

func (c *Covers) ReleasePreview() {
	b := c.budget
	b.mu.Lock()
	b.previewLoads.release(1)
	b.mu.Unlock()
}
