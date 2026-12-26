package catalog

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sync"

	obs "hamango/internal/observability"
)

var (
	ErrCompareChanged = errors.New("卷册已变化，请刷新后重试")
	ErrCompareLimit   = errors.New("两卷正文合计超过 8192 页")
)

type PageCoverage struct {
	ID         string  `json:"id"`
	Pages      int     `json:"pages"`
	Comparable int     `json:"comparable"`
	Coverage   float64 `json:"coverage"`
	Ignored    []int   `json:"ignored"`
	Failed     []int   `json:"failed"`
	reused     bool
}

type PageMatch struct {
	Page          int     `json:"page"`
	OtherPage     int     `json:"otherPage"`
	DifferentBits int     `json:"differentBits"`
	Similarity    float64 `json:"similarity"`
}

type PageComparison struct {
	Left       PageCoverage `json:"left"`
	Right      PageCoverage `json:"right"`
	Matched    int          `json:"matched"`
	Similarity float64      `json:"similarity"`
	Matches    []PageMatch  `json:"matches"`
}

type numberedPrint struct {
	number int
	print  pagePrint
}

// Eight complete volumes take at most 2 MiB of immutable fingerprints.
// Keep them separate from the background matcher's private candidate cache.
type comparisonCache struct {
	mu      sync.Mutex
	next    int
	entries [8]struct {
		id, version string
		raw         []pagePrint
	}
}

func (c *comparisonCache) get(b Book) []pagePrint {
	version := b.CoverVersion(b.FileVersion())
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, item := range c.entries {
		if item.id == b.ID && item.version == version && len(item.raw) == b.bodyCount() {
			return item.raw
		}
	}
	return nil
}

func (c *comparisonCache) put(b Book, raw []pagePrint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item := &c.entries[c.next]
	item.id, item.version, item.raw = b.ID, b.CoverVersion(b.FileVersion()), raw
	c.next = (c.next + 1) % len(c.entries)
}

func (lib *Library) comparisonPrints(ctx context.Context, b Book, preview workPreview, info *PageCoverage) ([]numberedPrint, error) {
	stamp, err := b.CheckedStamp()
	if err != nil {
		return nil, ErrCompareChanged
	}
	pages, _ := b.BodyPages(0, b.Pages)
	raw := lib.comparisons.get(b)
	memoryHit := raw != nil
	if !memoryHit {
		raw = lib.indexedPagePrints(b)
	}
	*info = PageCoverage{ID: b.ID, Pages: len(pages), Ignored: []int{}, Failed: []int{}, reused: raw != nil}
	if raw == nil {
		raw, err = lib.readComparisonPages(ctx, b, stamp, pages, preview)
		if err != nil {
			return nil, err
		}
		if _, err := b.CheckedStamp(); err != nil {
			return nil, ErrCompareChanged
		}
	}
	prints := make([]numberedPrint, 0, len(pages))
	for i, n := range pages {
		switch {
		case n < 0:
			info.Failed = append(info.Failed, -n)
		case raw[i] == (pagePrint{}):
			info.Ignored = append(info.Ignored, n)
		default:
			prints = append(prints, numberedPrint{n, raw[i]})
		}
	}
	if !memoryHit && len(info.Failed) == 0 {
		lib.comparisons.put(b, raw)
		if !info.reused {
			lib.saveIndexedPagePrints(ctx, b, raw)
		}
	}
	info.Comparable = len(prints)
	return prints, nil
}

// Reuse the versioned edition samples, then release the database reader
// before waiting for any image work. Negate failed page numbers for retry.
func (lib *Library) readComparisonPages(ctx context.Context, b Book, stamp string, pages []int, preview workPreview) ([]pagePrint, error) {
	tx, err := lib.sourceReader.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	cached, err := cachedPagePrints(ctx, tx, b)
	tx.Rollback()
	if err != nil {
		return nil, err
	}
	// Each worker owns a contiguous window. The shared reader budget still
	// schedules individual decodes behind foreground page requests.
	raw := make([]pagePrint, len(pages))
	workers := min(4, runtime.GOMAXPROCS(0), (len(pages)+31)/32)
	var wg sync.WaitGroup
	for k := 0; k < workers; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := obs.WorkerContext(ctx)
			window := preview(b, stamp)
			defer window.Close()
			for i := k * len(pages) / workers; i < (k+1)*len(pages)/workers; i++ {
				if ctx.Err() != nil {
					return
				}
				n := pages[i]
				if p, ok := cached[n]; ok {
					raw[i] = p
					continue
				}
				var readErr error
				raw[i], readErr = previewPrint(ctx, window, n)
				if readErr != nil {
					pages[i] = -n
				}
			}
		}()
	}
	wg.Wait()
	return raw, ctx.Err()
}

// Edition alignment normally counts matches in short windows; here we
// need the actual pairs across the entire book. Retain one decision byte
// per cell and a single row of scores. Prefer the smallest total distance
// among equally long alignments, so a weaker near-match can't steal a page.
func alignPages(ctx context.Context, left, right []numberedPrint) ([]PageMatch, error) {
	type score struct{ count, cost int }
	const (
		down byte = iota
		across
		pair
	)
	row := make([]score, len(right)+1)
	path := make([]byte, len(left)*len(right))
	for i := len(left) - 1; i >= 0; i-- {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		diag := score{}
		for j := len(right) - 1; j >= 0; j-- {
			next, best := row[j+1], row[j]
			step := down
			if next.count > best.count || next.count == best.count && next.cost < best.cost {
				best, step = next, across
			}
			d := pageDistance(&left[i].print, &right[j].print)
			if d <= editionDistance {
				diag.count++
				diag.cost += d
				if diag.count > best.count || diag.count == best.count && diag.cost <= best.cost {
					best, step = diag, pair
				}
			}
			diag, row[j] = row[j], best
			path[i*len(right)+j] = step
		}
	}
	pairs := make([]PageMatch, 0, row[0].count)
	for i, j := 0, 0; i < len(left) && j < len(right); {
		switch path[i*len(right)+j] {
		case down:
			i++
		case across:
			j++
		case pair:
			d := pageDistance(&left[i].print, &right[j].print)
			pairs = append(pairs, PageMatch{Page: left[i].number, OtherPage: right[j].number, DifferentBits: d, Similarity: 1 - float64(d)/float64(anchorBits)})
			i++
			j++
		}
	}
	return pairs, nil
}

// ComparePages applies the edition distance to every visible page, without
// the candidate, title or book-length filters used for automatic grouping.
func (lib *Library) ComparePages(ctx context.Context, a, b Book, preview workPreview) (PageComparison, error) {
	var out PageComparison
	if err := ctx.Err(); err != nil {
		return out, err
	}
	// At most 16 MiB of alignment decisions per comparison.
	if a.bodyCount()+b.bodyCount() > maxComparisonPages {
		return out, ErrCompareLimit
	}
	left, err := lib.comparisonPrints(ctx, a, preview, &out.Left)
	if err != nil {
		return out, err
	}
	right, err := lib.comparisonPrints(ctx, b, preview, &out.Right)
	if err != nil {
		return out, err
	}
	obs.Note(ctx, slog.Bool("left_cached", out.Left.reused), slog.Bool("right_cached", out.Right.reused))
	out.Matches, err = alignPages(ctx, left, right)
	if err != nil {
		return out, err
	}
	if _, err := a.CheckedStamp(); err != nil {
		return PageComparison{}, ErrCompareChanged
	}
	if _, err := b.CheckedStamp(); err != nil {
		return PageComparison{}, ErrCompareChanged
	}
	out.Matched = len(out.Matches)
	out.Left.Coverage = float64(out.Matched) / float64(max(1, len(left)))
	out.Right.Coverage = float64(out.Matched) / float64(max(1, len(right)))
	out.Similarity = 2 * float64(out.Matched) / float64(max(1, len(left)+len(right)))
	return out, ctx.Err()
}
