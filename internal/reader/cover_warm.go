package reader

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	obs "hamango/internal/observability"
)

// When an ad hides the original first page, its preview must come from the
// page reader, never from the automatic cover's visible starting page.
func needsFirstPreview(selected, physical int, version string) bool {
	return selected == 1 && physical == 1 && !strings.HasPrefix(version, "epub-")
}

// WarmCover checks just one manifest row. Startup uses WarmBatch instead.
func (c *Covers) WarmCover(ctx context.Context, id, path, version string, total int) (bool, error) {
	return c.warmCover(ctx, id, path, version, total, nil)
}

// WarmCover shares the lazy archive and uncropped opening with the body pass.
func (w *IndexWindow) WarmCover(ctx context.Context, total int) (bool, error) {
	return w.c.warmCover(ctx, w.id, w.path, w.version, total, w)
}

func (c *Covers) warmCover(ctx context.Context, id, path, version string, total int, window *IndexWindow) (bool, error) {
	epoch := c.epoch.Load()
	page, candidate, err := c.choice(ctx, id)
	if err != nil || candidate != 0 {
		return candidate != 0, err
	}
	key := coverKey{id, coverVersion(path, version), page, epoch}
	var card, first bool
	err = c.reads.QueryRowContext(ctx, `SELECT card IS NOT NULL,first_preview IS NOT NULL
 FROM cover_state WHERE book_id=? AND version=? AND page=?`, id, key.version, page).Scan(&card, &first)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	physical := page
	var stamp string
	if err == nil && !first && page == 1 {
		physical, _, stamp = c.coverPages(key, path, total, 0)
	}
	missingFirst := err == nil && !first && needsFirstPreview(page, physical, key.version)
	if card && !missingFirst {
		return true, nil
	}
	ctx = WithCacheBook(ctx, id)
	if !card {
		if _, err := c.cover(ctx, id, path, version, total, true, backfill, window); err != nil {
			return false, err
		}
	}
	if missingFirst {
		// Old thumbnails may be cropped. Recover the full first page once.
		if data := c.cachedCoverPage(ctx, key, path, 1, stamp); len(data) > 0 {
			return false, c.publish(ctx, key, backfill, coverFirst, data, nil)
		}
		if err := c.budget.waitForRead(ctx); err != nil {
			return false, err
		}
		_, err = c.budget.run(ctx, "", backfill, func() ([]byte, error) {
			var first []byte
			if _, err := c.budget.coverThumbnail(ctx, path, 1, backfill, &first, window, previewHooks{}); err != nil {
				return nil, err
			}
			return nil, c.publish(ctx, key, backfill, coverFirst, first, nil)
		})
		return false, err
	}
	return false, nil
}

// WarmBatch takes ownership of the consumer's pending set. Drop hits directly
// from it while scanning the small manifest. Release both cursors before I/O.
func (c *Covers) WarmBatch(ctx context.Context, ids map[string]struct{}, acquire func(context.Context, string) (func(), error)) {
	start := time.Now()
	epoch := c.epoch.Load()
	state := WarmStats{Running: true, Total: len(ids)}
	update := func() { c.warmMu.Lock(); c.warm = state; c.warmMu.Unlock() }
	update()
	var firstErr error
	var firstBook string
	var manifest time.Duration
	defer func() {
		state.Running = false
		update()
		if ctx.Err() != nil {
			firstErr = ctx.Err()
		}
		obs.Event(ctx, "covers.warm", start, firstErr, slog.String("first_failed_book", firstBook), slog.Int("queued", state.Total), slog.Int("checked", state.Checked), slog.Int("ready", state.Ready), slog.Int("failed", state.Failed), slog.Int64("manifest_us", manifest.Microseconds()), slog.Bool("invalidated", c.epoch.Load() != epoch))
	}()
	if len(ids) > 1 {
		firstErr = c.skipReady(ctx, ids)
		manifest = time.Since(start)
		state.Checked = state.Total - len(ids)
		state.Ready = state.Checked
		update()
		if firstErr != nil {
			return
		}
	}
	// Only this dispatcher mutates progress or selects the first error.
	// Drain jobs already running on cancellation or cache invalidation.
	type result struct {
		id  string
		hit bool
		err error
	}
	done := make(chan result)
	active := 0
	finish := func() {
		r := <-done
		active--
		state.Checked++
		if r.err != nil {
			if firstErr == nil {
				firstErr, firstBook = r.err, r.id
			}
			state.Failed++
		} else if r.hit {
			state.Ready++
		}
		update()
	}
	const scanWarmHead = 16
	bulk := len(ids) > 32
	warmLimit := func() int {
		b := c.budget
		b.mu.Lock()
		limit := max(1, b.limits.Background)
		scanning := b.activeScans > 0
		auto := b.automatic
		b.mu.Unlock()
		if scanning {
			return 1
		}
		if bulk && auto {
			return max(1, limit/2)
		}
		return limit
	}
	dispatched := 0
	for id := range ids {
		for active >= warmLimit() {
			finish()
		}
		if err := c.budget.waitForWarm(ctx, dispatched < scanWarmHead); err != nil {
			break
		}
		if ctx.Err() != nil || c.epoch.Load() != epoch {
			break
		}
		dispatched++
		active++
		go func() {
			r := result{id: id}
			if acquire != nil {
				release, err := acquire(ctx, id)
				if err != nil {
					r.err = err
					done <- r
					return
				}
				defer release()
			}
			path, version, pages, _, _, _ := c.current(id, 1, 0)
			if pages > 0 && c.epoch.Load() == epoch {
				r.hit, r.err = c.WarmCover(ctx, id, path, version, pages)
			}
			done <- r
		}()
	}
	for active > 0 {
		finish()
	}
}

func (c *Covers) skipReady(ctx context.Context, ids map[string]struct{}) error {
	var filter string
	var args []any
	if len(ids) <= 512 {
		keys := make([]string, 0, len(ids))
		for id := range ids {
			keys = append(keys, id)
		}
		encoded, err := json.Marshal(keys)
		if err != nil {
			return err
		}
		filter = " AND book_id IN (SELECT value FROM json_each(?))"
		args = []any{string(encoded)}
	}
	choices, err := c.catalogReads.QueryContext(ctx, "SELECT book_id,page,candidate_id IS NOT NULL FROM cover_choices WHERE 1"+filter, args...)
	if err != nil {
		return err
	}
	selected := make(map[string]int)
	for choices.Next() {
		var id string
		var page int
		var upload bool
		if err := choices.Scan(&id, &page, &upload); err != nil {
			choices.Close()
			return err
		}
		if upload {
			delete(ids, id)
		} else {
			selected[id] = page
		}
	}
	if err := choices.Err(); err != nil {
		return err
	}
	rows, err := c.reads.QueryContext(ctx, `SELECT book_id,version,page,first_preview IS NOT NULL
 FROM cover_state WHERE card IS NOT NULL`+filter, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, version string
		var page int
		var first bool
		if err := rows.Scan(&id, &version, &page, &first); err != nil {
			return err
		}
		if _, ok := ids[id]; !ok {
			continue
		}
		want := 1
		if manual, ok := selected[id]; ok {
			want = manualCoverKey(manual)
		}
		path, revision, _, physical, _, _ := c.current(id, want, 0)
		if want == page && version == coverVersion(path, revision) && (first || !needsFirstPreview(page, physical, version)) {
			delete(ids, id)
		}
	}
	return rows.Err()
}
