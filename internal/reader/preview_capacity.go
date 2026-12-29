package reader

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"syscall"
	"time"

	"github.com/mattn/go-sqlite3"
	obs "hamango/internal/observability"
)

const MaxPreviewLimitMiB = 1 << 30
const previewReserve = 1 << 30
const previewRetry = 30 * time.Second

var ErrPreviewLimit = errors.New("缓存上限须为 0 到 1073741824 之间的整数（MiB）")
var ErrIndexPreviewLowSpace = fmt.Errorf("preview storage paused: %w", syscall.ENOSPC)

type PreviewStorageStatus struct {
	LimitMiB       int64   `json:"limitMiB"`
	AvailableBytes *uint64 `json:"availableBytes"`
	State          string  `json:"state"`
}

// All preview writers share a single admission point. SQLite has one writer;
// reads, cover generation and image processing don't take this lock.
type previewStorage struct {
	mu        sync.Mutex
	path      string
	freeBytes func(string) (uint64, error)
	limit     int64
	state     string
	timer     *time.Timer
	closed    bool
}

func (c *Covers) initPreviewLimit() error {
	s := &c.storage
	s.state, s.path, s.freeBytes = "ready", c.cachePath, indexPreviewFreeBytes
	if _, err := c.db.Exec(`CREATE TABLE IF NOT EXISTS preview_capacity (
 id INTEGER PRIMARY KEY CHECK(id=1), limit_mib INTEGER NOT NULL CHECK(limit_mib>=0))`); err != nil {
		return err
	}
	return c.db.QueryRow("SELECT coalesce((SELECT limit_mib FROM preview_capacity WHERE id=1),0)").Scan(&s.limit)
}

func (c *Covers) SetPreviewLimit(ctx context.Context, limitMiB int64) error {
	if limitMiB < 0 || limitMiB > MaxPreviewLimitMiB {
		return ErrPreviewLimit
	}
	// Keep the catalog -> preview lock order used by book removal. A
	// missing counter or a failed commit must leave the old policy intact.
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO preview_capacity VALUES(1,?)", limitMiB); err != nil {
		return err
	}
	s := &c.storage
	s.mu.Lock()
	defer s.mu.Unlock()
	full, err := c.previewLimitReached(ctx, limitMiB)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.limit = limitMiB
	s.setFull(full)
	return nil
}

func (c *Covers) previewLimitReached(ctx context.Context, limitMiB int64) (bool, error) {
	if limitMiB == 0 {
		return false, nil
	}
	_, used, err := c.pageStats(ctx, "page_previews")
	return used >= limitMiB<<20, err
}

func (s *previewStorage) setFull(full bool) {
	if full {
		s.change("limit")
	} else if s.state == "limit" {
		s.change("ready")
	}
}

func (c *Covers) refreshPreviewUsage(ctx context.Context) error {
	s := &c.storage
	s.mu.Lock()
	defer s.mu.Unlock()
	full, err := c.previewLimitReached(ctx, s.limit)
	if err == nil {
		s.setFull(full)
	}
	return err
}

func (s *previewStorage) change(state string) {
	if s.state == state {
		return
	}
	s.state = state
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if state == "ready" {
		obs.Event(context.Background(), "cache.preview_storage", time.Now(), nil, slog.String("state", state))
	} else {
		obs.Warn(context.Background(), "cache.preview_storage", "paused", slog.String("state", state))
		if state != "limit" && !s.closed {
			s.timer = time.AfterFunc(previewRetry, s.retry)
		}
	}
}

func (s *previewStorage) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
}

func (s *previewStorage) retry() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.state == "limit" || s.state == "ready" {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = nil
	s.checkSpace(1)
	if s.state != "ready" && s.timer == nil {
		s.timer = time.AfterFunc(previewRetry, s.retry)
	}
}

// Query the mounted filesystem containing the SQLite database, not
// the source archive, container root or any inferred physical disk.
func (s *previewStorage) checkSpace(size int) *uint64 {
	if s.path == "" {
		return nil
	}
	free, err := s.freeBytes(s.path)
	switch {
	case err != nil:
		s.change("unavailable")
		return nil
	case free < previewReserve+uint64(size):
		s.change("lowSpace")
	default:
		s.change("ready")
	}
	return &free
}

func (s *previewStorage) status() PreviewStorageStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	var available *uint64
	if s.state == "ready" {
		available = s.checkSpace(1)
	} else if s.path != "" {
		if n, err := s.freeBytes(s.path); err == nil {
			available = &n
		}
	}
	return PreviewStorageStatus{LimitMiB: s.limit, AvailableBytes: available, State: s.state}
}

func (w *IndexWindow) PreviewPaused() bool {
	return w.c.storage.status().State != "ready"
}

func (s *previewStorage) paused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state != "ready"
}

func (s *previewStorage) writeError(err error) error {
	var dbErr sqlite3.Error
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) ||
		errors.As(err, &dbErr) && (dbErr.Code == sqlite3.ErrFull || dbErr.SystemErrno == syscall.ENOSPC || dbErr.SystemErrno == syscall.EDQUOT) {
		s.change("writeFull")
		return errors.Join(ErrIndexPreviewLowSpace, err)
	}
	return err
}

// Legacy foreground rows only carry their stamp in the validator.
const retirePreviews = `DELETE FROM page_previews WHERE book_id=?1 AND source<>?2
 AND (source<>'' OR (instr(version,'W/"')>0 AND instr(version,'-'||?2||'-')=0))`

// Caller holds cacheMu for reading. Only a verified background window can
// retire older versions; a late foreground render may belong to an old file.
func (c *Covers) savePreviews(ctx context.Context, id, stamp string, pages []indexPreview, size int, retire bool) (n int, stored int64, err error) {
	s := &c.storage
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == "ready" {
		s.checkSpace(size)
	}
	if s.state != "ready" {
		return 0, 0, ErrIndexPreviewLowSpace
	}
	defer func() {
		if err != nil && !errors.Is(err, ErrIndexPreviewLowSpace) {
			err = s.writeError(err)
		}
	}()
	tx, err := c.cache.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	if retire {
		if _, err = tx.ExecContext(ctx, retirePreviews, id, stamp); err != nil {
			return 0, 0, err
		}
	}
	var used int64
	if s.limit != 0 {
		if err = tx.QueryRowContext(ctx, "SELECT bytes FROM page_cache_stats WHERE name='page_previews'").Scan(&used); err != nil {
			return 0, 0, err
		}
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO page_previews(version,book_id,thumbnail,source)
 VALUES(?,?,?,?) ON CONFLICT(version) DO NOTHING`)
	if err != nil {
		return 0, 0, err
	}
	defer stmt.Close()
	full := false
	for _, p := range pages {
		bytes := int64(len(p.data))
		if s.limit > 0 && used+stored+bytes > s.limit<<20 {
			// A late verification may race an already committed batch.
			// Only a missing key actually requires more space.
			var exists bool
			if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM page_previews WHERE version=?)", p.version).Scan(&exists); err != nil {
				return 0, 0, err
			}
			full = full || !exists
			continue
		}
		result, e := stmt.ExecContext(ctx, p.version, id, p.data, stamp)
		if e != nil {
			return 0, 0, e
		}
		if rows, _ := result.RowsAffected(); rows > 0 {
			n++
			stored += bytes
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, 0, err
	}
	if full || s.limit != 0 && used+stored >= s.limit<<20 {
		s.change("limit")
	}
	if full {
		return n, stored, ErrIndexPreviewLowSpace
	}
	return n, stored, nil
}
