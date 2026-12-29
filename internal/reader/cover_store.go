package reader

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

// Automatic covers have always used cache key 1. Reserve zero for a
// pinned first page so old cropped covers cannot satisfy a manual choice.
const pinnedFirstPage = 0

func manualCoverKey(page int) int {
	if page == 1 {
		return pinnedFirstPage
	}
	return page
}

type coverKey struct {
	id, version string
	page        int // Saved choice (1 = automatic), before resolving hidden pages.
	epoch       uint64
}

func (c *Covers) choice(ctx context.Context, id string) (page int, candidate int64, err error) {
	err = c.catalogReads.QueryRowContext(ctx, "SELECT page,coalesce(candidate_id,0) FROM cover_choices WHERE book_id=?", id).Scan(&page, &candidate)
	if errors.Is(err, sql.ErrNoRows) {
		page, err = 1, nil
	} else if err == nil && candidate == 0 {
		page = manualCoverKey(page)
	}
	return
}

func (c *Covers) Image(ctx context.Context, id, path, version string, total int) ([]byte, error) {
	return c.cover(ctx, id, path, version, total, false, foreground, nil)
}

func (c *Covers) BookCard(ctx context.Context, id, path, version string, total int) ([]byte, error) {
	return c.cover(ctx, id, path, version, total, true, foreground, nil)
}

const (
	coverFull = iota
	coverCard
	coverFirst
)

func (c *Covers) variant(ctx context.Context, k coverKey, kind int) ([]byte, error) {
	// Select a single payload through the (book_id,kind) index.
	var data []byte
	err := c.reads.QueryRowContext(ctx, `SELECT i.data FROM cover_state s JOIN cover_images i ON
 i.book_id=s.book_id AND i.kind=CASE ?4 WHEN 0 THEN 0
 WHEN 1 THEN CASE WHEN s.card=0 THEN 0 WHEN s.card>0 THEN 1 END
 WHEN 2 THEN CASE WHEN s.first_preview=0 THEN 0 WHEN s.first_preview>0 THEN 2 END END
 WHERE s.book_id=?1 AND s.version=?2 AND s.page=?3`, k.id, k.version, k.page, kind).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return data, err
}

func (c *Covers) FirstPreview(ctx context.Context, id, path, version string) ([]byte, error) {
	start := time.Now()
	data, err := c.variant(ctx, coverKey{id: id, page: 1, version: coverVersion(path, version)}, coverFirst)
	obs.AddElapsed(ctx, "preview_read_ms", start)
	if err != nil && ctx.Err() == nil {
		obs.Event(ctx, "cache.cover_read", start, err, slog.String("book_id", id))
		return nil, nil
	}
	if len(data) > 0 {
		noteCache(ctx, true)
		c.previewCounts.record(true)
	}
	return data, err
}

// Resolve the selection, optional opening sample and preview stamp from
// the same catalog snapshot. EPUB artwork is not a page preview.
func (c *Covers) coverPages(k coverKey, path string, total, sample int) (int, []int, string) {
	page := max(1, k.page)
	if c.current == nil {
		if page > total {
			page = 1
		}
		var pages []int
		for i := 1; i <= min(total, sample); i++ {
			pages = append(pages, i)
		}
		return page, pages, ""
	}
	src, version, _, physical, pages, stamp := c.current(k.id, page, sample)
	if src != path || coverVersion(src, version) != k.version || strings.EqualFold(filepath.Ext(path), ".epub") {
		stamp = ""
	}
	return physical, pages, stamp
}

func (c *Covers) cachedCoverPage(ctx context.Context, k coverKey, path string, page int, stamp string) []byte {
	// Automatic PDF openings use a higher resolution than regular pages.
	if stamp == "" || k.page == 1 && page == 1 && archive.IsPDF(path) {
		return nil
	}
	data, err := c.cachedPreview(ctx, PageValidator(k.id, path, page, stamp, ThumbnailVariant))
	if err != nil || len(data) == 0 || ctx.Err() != nil {
		return nil
	}
	// The archive may have changed before its next scan. Check only hits.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || archive.FileVersion(info) != stamp {
		return nil
	}
	return data
}

func (c *Covers) cover(ctx context.Context, id, path, version string, total int, card bool, priority renderPriority, window *IndexWindow) ([]byte, error) {
	epoch := c.epoch.Load()
	page, candidate, err := c.choice(ctx, id)
	if err != nil {
		return nil, err
	}
	if candidate != 0 {
		data, err := c.CandidateImage(ctx, id, candidate)
		if err == nil && card {
			data = c.ArtworkCard(ctx, data)
		}
		return data, err
	}
	k := coverKey{id, coverVersion(path, version), page, epoch}
	kind := coverFull
	if card {
		kind = coverCard
	}
	start := time.Now()
	data, err := c.variant(ctx, k, kind)
	if err != nil {
		if ctx.Err() != nil || priority == backfill {
			return nil, err
		}
		obs.Event(ctx, "cache.cover_read", start, err, slog.String("book_id", id))
	}
	if priority == foreground {
		noteCache(ctx, len(data) > 0)
		c.coverCounts.record(len(data) > 0)
	}
	if len(data) > 0 {
		if card {
			obs.Note(ctx, slog.String("card_cache", "stored"))
		}
		return data, nil
	}
	key := "cover:" + id + ":" + k.version + ":" + strconv.Itoa(k.page) + ":" + strconv.FormatUint(epoch, 10)
	if priority == backfill {
		if err := c.budget.waitForRead(ctx); err != nil {
			return nil, err
		}
	}
	data, _, err = c.budget.runImage(ctx, key, priority, func(hooks previewHooks) ([]byte, bool, error) {
		if hit, err := c.variant(ctx, k, coverFull); len(hit) > 0 || err != nil && (priority == backfill || ctx.Err() != nil) {
			return hit, false, err
		}
		// An automatic cover starting on visible page 2 must stay distinct
		// from a user explicitly choosing that same page.
		page, _, stamp := c.coverPages(k, path, total, 0)
		var first []byte
		var preview *[]byte
		if k.page == 1 && page == 1 {
			preview = &first
		}
		// A spread or jacket needs more pixels than the full-page preview
		// contains. Only an ordinary portrait can skip opening detection.
		image := c.cachedCoverPage(ctx, k, path, page, stamp)
		if len(image) == 0 || preview != nil && !portraitCover(image) {
			var err error
			image, err = c.budget.coverThumbnail(ctx, path, page, priority, preview, window, hooks)
			if err != nil {
				return nil, false, err
			}
		} else if preview != nil {
			first = []byte{} // The full cover is also the complete first page.
		}
		// A banner cropped like a spread looks portrait. Keep its full preview.
		if k.page == 1 && total > 1 && (page != 1 || first != nil) && (len(first) > 0 || !portraitCover(image)) {
			if replacement := c.stripCover(ctx, k, path, total, priority, window, hooks); replacement != nil {
				if page == 1 && len(first) == 0 {
					first = image
				}
				image = replacement
			}
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		if priority == backfill && c.current == nil {
			var present bool
			if err := c.catalogReads.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM shelf WHERE id=?)", id).Scan(&present); err != nil || !present {
				return image, false, err
			}
		}
		return image, false, c.publish(ctx, k, priority, coverFull, image, first)
	})
	if err != nil || !card {
		return data, err
	}
	small, err := c.cardImage(ctx, data, priority)
	if err == nil {
		err = c.publish(ctx, k, priority, coverCard, small, nil)
	}
	if err != nil && (ctx.Err() != nil || priority == backfill) {
		return nil, err
	}
	if len(small) == 0 {
		return data, nil
	}
	return small, nil
}

type coverSource func(id string, selected, sample int) (path, version string, total, page int, body []int, stamp string)

// BindCoverSource installs the immutable catalog lookup before serving requests.
// Recheck it after decoding so a scan or removal cannot publish stale pixels.
func (c *Covers) BindCoverSource(current coverSource) {
	c.current = current
}

func (c *Covers) publish(ctx context.Context, k coverKey, priority renderPriority, kind int, data, first []byte) (err error) {
	start := time.Now()
	defer func() {
		if err != nil && ctx.Err() == nil && priority == foreground {
			obs.Event(ctx, "cache.cover_write", start, err, slog.String("book_id", k.id), slog.Int("kind", kind))
			err = nil // The requested image is still usable.
		}
	}()
	if kind == coverFull {
		// Serialize the final choice check with competing full-cover publications.
		// Do not hold cacheMu while querying a catalog that may be removing a book.
		c.publishMu.Lock()
		defer c.publishMu.Unlock()
		page, candidate, e := c.choice(ctx, k.id)
		if e != nil || candidate != 0 || page != k.page {
			return e
		}
	}
	if !c.cacheMu.TryRLock() {
		return nil
	}
	defer c.cacheMu.RUnlock()
	if k.epoch != c.epoch.Load() {
		return nil
	}
	tx, err := c.cache.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var retired bool
	if c.current != nil {
		path, version, _, _, _, stamp := c.current(k.id, k.page, 0)
		if path == "" || coverVersion(path, version) != k.version {
			return nil
		}
		// A replacement in a library without search may never have
		// another body pass. Release stale previews with the new cover.
		if kind == coverFull && stamp != "" {
			result, err := tx.ExecContext(ctx, retirePreviews, k.id, stamp)
			if err != nil {
				return err
			}
			n, _ := result.RowsAffected()
			retired = n > 0
		}
	}
	if kind == coverFull {
		var size any
		if first != nil {
			size = len(first)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM cover_state WHERE book_id=?", k.id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cover_state(book_id,version,page,thumbnail,first_preview) VALUES(?,?,?,?,?)`, k.id, k.version, k.page, len(data), size); err != nil {
			return err
		}
		if len(first) > 0 {
			if _, err := tx.ExecContext(ctx, "INSERT INTO cover_images VALUES(?,2,?)", k.id, first); err != nil {
				return err
			}
		}
	} else {
		col := "card"
		if kind == coverFirst {
			col = "first_preview"
		}
		result, err := tx.ExecContext(ctx, "UPDATE cover_state SET "+col+"=? WHERE book_id=? AND version=? AND page=? AND "+col+" IS NULL", len(data), k.id, k.version, k.page)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
	}
	if len(data) > 0 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO cover_images VALUES(?,?,?)", k.id, kind, data); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if retired {
		return c.refreshPreviewUsage(context.WithoutCancel(ctx))
	}
	return nil
}
