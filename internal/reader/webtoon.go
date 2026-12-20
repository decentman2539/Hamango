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

// A banner and two title pages can precede the first run of long panels.
const StripSample = 6

// An isolated foldout in an otherwise ordinary book isn't a strip.
func isStrip(sizes []archive.PageSize) bool {
	long := 0
	for _, s := range sizes {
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
	return long >= 2 && long*2 >= len(sizes)
}

// InspectStrip is advisory. A failed probe must not block ordinary reading.
func InspectStrip(ctx context.Context, path string, total int, pages []int) bool {
	strip, _ := inspectStrip(ctx, path, total, pages, foreground)
	return strip
}

func inspectStrip(ctx context.Context, path string, total int, pages []int, priority renderPriority) (bool, []archive.PageSize) {
	start := time.Now()
	sizes, err := archive.SamplePageSizes(ctx, path, total, pages, priority == backfill)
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

func (c *Covers) stripCover(ctx context.Context, id, path string, total int, priority renderPriority, hooks previewHooks) []byte {
	var pages []int
	if c.current != nil {
		_, _, _, _, pages = c.current(id, 1, StripSample)
	} else {
		for i := 1; i <= min(total, StripSample); i++ {
			pages = append(pages, i)
		}
	}
	if len(pages) < 2 || pages[0] != 1 || pages[1] != 2 {
		return nil
	}
	strip, sizes := inspectStrip(ctx, path, total, pages, priority)
	if !strip || !portrait(sizes[1].Width, sizes[1].Height) {
		return nil
	}
	data, err := c.budget.thumbnail(ctx, path, 2, priority, nil, nil, hooks)
	if err != nil || !portraitCover(data) {
		return nil
	}
	obs.Note(ctx, slog.Int("cover_page", 2))
	return data
}
