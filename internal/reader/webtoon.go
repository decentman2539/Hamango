package reader

import (
	"bytes"
	"context"
	"image/jpeg"
	"log/slog"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

// Only the opening can supply a cover. A separate sample past a run of
// title pages can establish the reading mode without decoding those pages.
const (
	StripSample  = 18
	stripOpening = 6
	stripBody    = 4
)

// An isolated foldout in an otherwise ordinary book isn't a strip.
func isStrip(sizes []archive.PageSize) bool {
	long := 0
	opening := sizes[:min(len(sizes), stripOpening)]
	for _, s := range opening {
		if s.Width <= 0 {
			continue
		}
		if len(sizes) <= 2 && s.Height >= 3*s.Width {
			return true
		}
		if s.Height >= 2.5*s.Width {
			long++
		}
	}
	if long >= 2 && long*2 >= len(opening) {
		return true
	}
	if len(sizes) <= stripOpening {
		return false
	}
	long = 0
	for _, s := range sizes[len(sizes)-stripBody:] {
		if s.Width > 0 && s.Height >= 3*s.Width {
			long++
		}
	}
	return long >= 3
}

// InspectStrip is advisory. A failed probe must not block ordinary reading.
func InspectStrip(ctx context.Context, path string, total int, pages []int) bool {
	strip, _ := inspectStrip(ctx, path, total, pages, nil, nil)
	return strip
}

func inspectStrip(ctx context.Context, path string, total int, pages []int, background *renderBudget, window *IndexWindow) (bool, []archive.PageSize) {
	start := time.Now()
	pages = pages[:min(len(pages), StripSample)]
	if len(pages) > stripOpening+stripBody {
		pages = append(pages[:stripOpening:stripOpening], pages[len(pages)-stripBody:]...)
	}
	var sizes []archive.PageSize
	var err error
	if background != nil {
		err = background.acquireRead(ctx, backfill)
	}
	if err == nil {
		if window != nil && window.volume != nil {
			sizes, err = window.volume.SamplePageSizes(ctx, path, total, pages)
		} else {
			sizes, err = archive.SamplePageSizes(ctx, path, total, pages, background != nil)
		}
		if background != nil {
			background.releaseRead()
		}
	}
	strip := isStrip(sizes)
	obs.Measure(ctx, "reader.strip", start, err, slog.Int("items", len(pages)), slog.Bool("strip", strip))
	return strip, sizes
}

func portrait(w, h float64) bool {
	return w > 0 && h >= 1.05*w && h <= 2.2*w
}

func portraitCover(data []byte) bool {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	return err == nil && portrait(float64(cfg.Width), float64(cfg.Height))
}

func (c *Covers) stripCover(ctx context.Context, k coverKey, path string, total int, priority renderPriority, window *IndexWindow, hooks previewHooks) []byte {
	_, pages, stamp := c.coverPages(k, path, total, StripSample)
	if len(pages) < 2 {
		return nil
	}
	var background *renderBudget
	if priority == backfill {
		background = c.budget
	}
	strip, sizes := inspectStrip(ctx, path, total, pages, background, window)
	if !strip {
		return nil
	}
	for i := 1; i < min(stripOpening, len(sizes)) && ctx.Err() == nil; i++ {
		if !portrait(sizes[i].Width, sizes[i].Height) {
			continue
		}
		data := c.cachedCoverPage(ctx, k, path, pages[i], stamp)
		if len(data) == 0 || !portraitCover(data) {
			var err error
			data, err = c.budget.coverThumbnail(ctx, path, pages[i], priority, nil, window, hooks)
			if err != nil || !portraitCover(data) {
				continue
			}
		}
		obs.Note(ctx, slog.Int("cover_page", pages[i]))
		return data
	}
	return nil
}
