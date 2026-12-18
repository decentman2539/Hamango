package httpapi

import (
	"context"
	"log/slog"
	"sync"
	"time"

	obs "hamango/internal/observability"
)

type checkPageStamp func(context.Context, string) string

// Requests for different pages share only an outstanding stat. Never retain
// its result: even a warm cache hit must notice a file replaced since then.
func sharePageStamps(read func(string) string) checkPageStamp {
	type check struct {
		done  chan struct{}
		stamp string
	}
	var mu sync.Mutex
	pending := make(map[string]*check)

	return func(ctx context.Context, path string) string {
		if ctx.Err() != nil {
			return ""
		}
		start := time.Now()
		mu.Lock()
		c, shared := pending[path]
		if !shared {
			c = &check{done: make(chan struct{})}
			pending[path] = c
		}
		mu.Unlock()
		if !shared {
			// A slow filesystem must not hold the first request open on cancel.
			go func() {
				c.stamp = read(path)
				mu.Lock()
				delete(pending, path)
				close(c.done)
				mu.Unlock()
			}()
		}
		select {
		case <-ctx.Done():
		case <-c.done:
		}
		obs.Note(ctx, obs.Elapsed("file_check_ms", start), slog.Bool("file_check_shared", shared))
		if ctx.Err() != nil {
			return ""
		}
		if c.stamp == "" {
			obs.Note(ctx, slog.Bool("file_version_unavailable", true))
		}
		return c.stamp
	}
}
