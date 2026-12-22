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
	if err == nil && !first && c.current != nil {
		_, _, _, physical, _ = c.current(id, page, 0)
	}
	missingFirst := err == nil && !first && needsFirstPreview(page, physical, key.version)
	if card && !missingFirst {
		return true, nil
	}
	ctx = context.WithValue(ctx, warmBookKey{}, id)
	if !card {
		if _, err := c.cover(ctx, id, path, version, total, true, backfill); err != nil {
			return false, err
		}
	}
	if missingFirst {
		// Old thumbnails may be cropped. Recover the full first page once.
		_, err = c.budget.run(ctx, "", backfill, func() ([]byte, error) {
			var first []byte
			if _, err := c.budget.renderThumbnail(ctx, path, 1, backfill, &first); err != nil {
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
func (c *Covers) WarmBatch(ctx context.Context, ids map[string]struct{}) {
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
	for id := range ids {
		if ctx.Err() != nil || c.epoch.Load() != epoch {
			return
		}
		path, version, pages, _, _ := c.current(id, 1, 0)
		state.Checked++
		if pages == 0 {
			continue
		}
		hit, err := c.WarmCover(ctx, id, path, version, pages)
		if err != nil {
			if firstErr == nil {
				firstErr = err
				firstBook = id
			}
			state.Failed++
		} else if hit {
			state.Ready++
		}
		update()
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
		path, stamp, _, physical, _ := c.current(id, want, 0)
		if want == page && version == coverVersion(path, stamp) && (first || !needsFirstPreview(page, physical, version)) {
			delete(ids, id)
		}
	}
	return rows.Err()
}
