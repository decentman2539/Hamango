package reader

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mattn/go-sqlite3"
	obs "hamango/internal/observability"
)

type Covers struct {
	db, catalogReads                          *sql.DB
	cache, reads                              *sql.DB
	cachePath                                 string
	current                                   coverSource
	budget                                    *renderBudget
	checks                                    previewChecks
	reading, cards                            readingCache
	cacheMu                                   sync.RWMutex
	publishMu                                 sync.Mutex
	epoch                                     atomic.Uint64
	coverCounts, previewCounts, readingCounts cacheCounts
	settingsMu                                sync.Mutex
	storage                                   previewStorage
	warmMu                                    sync.Mutex
	warm                                      WarmStats
}

const choiceSchema = `
 CREATE TABLE IF NOT EXISTS cover_choices(book_id TEXT PRIMARY KEY,page INTEGER NOT NULL,candidate_id INTEGER) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS cover_candidates(id INTEGER PRIMARY KEY AUTOINCREMENT,book_id TEXT NOT NULL,thumbnail BLOB NOT NULL,UNIQUE(book_id,thumbnail));`

// A length of zero reuses the regular cover. NULL means not yet rendered.
// Keep payloads out of the manifest and off interior B-tree pages.
const coverCacheSchema = `
 CREATE TABLE IF NOT EXISTS cover_state(
 book_id TEXT PRIMARY KEY,version TEXT NOT NULL,page INTEGER NOT NULL,thumbnail INTEGER NOT NULL,card INTEGER,first_preview INTEGER
 ) WITHOUT ROWID;
 CREATE TABLE IF NOT EXISTS cover_images(
 book_id TEXT NOT NULL,kind INTEGER NOT NULL,data BLOB NOT NULL,PRIMARY KEY(book_id,kind),
 FOREIGN KEY(book_id) REFERENCES cover_state(book_id) ON DELETE CASCADE);`

func NewCovers(db *sql.DB) (*Covers, error) {
	return NewCoversWithReader(db, db)
}

func NewCoversWithReader(db, catalogReads *sql.DB) (*Covers, error) {
	var path string
	if err := db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		return nil, err
	}
	c := &Covers{db: db, catalogReads: catalogReads, budget: newRenderBudget(renderCores())}
	if path != "" {
		dir := path + ".cache"
		if filepath.Base(path) == "catalog.sqlite" {
			dir = filepath.Join(filepath.Dir(path), "cache")
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		c.cachePath = filepath.Join(dir, "images.sqlite")
		if file, err := os.Lstat(c.cachePath); err == nil {
			catalog, err := os.Stat(path)
			if err != nil {
				return nil, err
			}
			if !file.Mode().IsRegular() || os.SameFile(file, catalog) {
				return nil, errors.New("invalid image cache file")
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	}
	if _, err := db.Exec(choiceSchema); err != nil {
		return nil, err
	}
	if err := c.initPreviewLimit(); err != nil {
		return nil, err
	}
	if err := c.loadLimits(); err != nil {
		return nil, err
	}
	if err := c.openCache(); err != nil {
		var cause sqlite3.Error
		if c.cachePath == "" || !errors.As(err, &cause) || (cause.Code != sqlite3.ErrCorrupt && cause.Code != sqlite3.ErrNotADB) {
			return nil, err
		}
		start := time.Now()
		dest := fmt.Sprintf("%s.corrupt-%d", c.cachePath, start.UnixNano())
		for _, suffix := range []string{"-wal", "-shm", "-journal", ""} {
			if e := os.Rename(c.cachePath+suffix, dest+suffix); e != nil && !(suffix != "" && os.IsNotExist(e)) {
				return nil, e
			}
		}
		obs.Event(context.Background(), "cache.quarantine", start, err)
		if err := c.openCache(); err != nil {
			return nil, err
		}
	}
	if err := migrateImageCache(db, c.cache); err != nil {
		c.Close()
		return nil, err
	}
	if err := c.refreshPreviewUsage(context.Background()); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func init() {
	sql.Register("image-cache-reader", &sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error {
		_, err := conn.Exec("PRAGMA mmap_size=268435456", nil)
		return err
	}})
}

func (c *Covers) openCache() error {
	uri := url.URL{Scheme: "file", Path: c.cachePath, RawQuery: "_foreign_keys=on&_busy_timeout=5000&_synchronous=NORMAL"}
	dsn := uri.String()
	if c.cachePath == "" {
		dsn = fmt.Sprintf("file:images-%p?mode=memory&cache=shared&_foreign_keys=on", c.db)
	}
	writer, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return err
	}
	writer.SetMaxOpenConns(1)
	if _, err := writer.Exec("PRAGMA page_size=16384; PRAGMA auto_vacuum=INCREMENTAL; PRAGMA journal_mode=WAL;" + coverCacheSchema); err != nil {
		writer.Close()
		return err
	}
	if err := initPageCache(writer); err != nil {
		writer.Close()
		return err
	}
	c.cache = writer
	if c.cachePath == "" {
		c.reads = writer
		return nil
	}
	uri.RawQuery = "mode=ro&_busy_timeout=5000"
	reads, err := sql.Open("image-cache-reader", uri.String())
	if err != nil {
		writer.Close()
		return err
	}
	limit := min(8, max(2, renderCores()))
	reads.SetMaxOpenConns(limit)
	reads.SetMaxIdleConns(limit)
	if err := reads.Ping(); err != nil {
		reads.Close()
		writer.Close()
		return err
	}
	c.reads = reads
	return nil
}

func (c *Covers) Close() error {
	c.checks.stop()
	c.storage.stop()
	if c.reads == c.cache {
		return c.cache.Close()
	}
	return errors.Join(c.reads.Close(), c.cache.Close())
}

type cacheCounts struct{ hits, misses atomic.Uint64 }

func (m *cacheCounts) record(hit bool) {
	if hit {
		m.hits.Add(1)
	} else {
		m.misses.Add(1)
	}
}

type ImageStats struct {
	Count  int64  `json:"count"`
	Bytes  int64  `json:"bytes"`
	Hits   uint64 `json:"hits"`
	Misses uint64 `json:"misses"`
}
type WarmStats struct {
	Running bool `json:"running"`
	Total   int  `json:"total"`
	Checked int  `json:"checked"`
	Ready   int  `json:"ready"`
	Failed  int  `json:"failed"`
}
type CacheStatus struct {
	PreviewStorage PreviewStorageStatus `json:"previewStorage"`
	FileBytes      int64                `json:"fileBytes"`
	Warm           WarmStats            `json:"warm"`
}
type CacheStats struct {
	CacheStatus
	Covers   ImageStats `json:"covers"`
	Previews ImageStats `json:"previews"`
	Reading  ImageStats `json:"reading"`
}

// CacheStatus can be polled without querying the image tables.
func (c *Covers) CacheStatus() (s CacheStatus, err error) {
	if c.cachePath != "" {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			info, e := os.Stat(c.cachePath + suffix)
			if e != nil {
				if suffix != "" && os.IsNotExist(e) {
					continue
				}
				return s, e
			}
			s.FileBytes += info.Size()
		}
	}
	c.warmMu.Lock()
	s.Warm = c.warm
	c.warmMu.Unlock()
	s.PreviewStorage = c.storage.status()
	return s, nil
}

func (c *Covers) CacheStats(ctx context.Context) (s CacheStats, err error) {
	s.CacheStatus, err = c.CacheStatus()
	if err != nil {
		return s, err
	}
	s.Covers.Hits, s.Covers.Misses = c.coverCounts.hits.Load(), c.coverCounts.misses.Load()
	s.Previews.Hits, s.Previews.Misses = c.previewCounts.hits.Load(), c.previewCounts.misses.Load()
	s.Reading.Hits, s.Reading.Misses = c.readingCounts.hits.Load(), c.readingCounts.misses.Load()
	err = c.reads.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(thumbnail+coalesce(card,0)+coalesce(first_preview,0)),0) FROM cover_state").Scan(&s.Covers.Count, &s.Covers.Bytes)
	if err == nil {
		s.Previews.Count, s.Previews.Bytes, err = c.pageStats(ctx, "page_previews")
	}
	if err == nil {
		s.Reading.Count, s.Reading.Bytes, err = c.pageStats(ctx, "reading_images")
	}
	return s, err
}

const libraryCacheIDs = "SELECT json_group_array(id) FROM volume_identity WHERE library_id=?"

func (c *Covers) ClearCache(ctx context.Context, kind, library string) error {
	var ids string
	if library != "" {
		if err := c.catalogReads.QueryRowContext(ctx, libraryCacheIDs, library).Scan(&ids); err != nil {
			return err
		}
	}
	if err := c.clearIDs(ctx, kind, ids); err != nil {
		return err
	}
	// Free pages from routine evictions are reused. Only explicit cleanup
	// pays for returning storage to the filesystem.
	c.reclaim(ctx)
	return nil
}

func (c *Covers) clearIDs(ctx context.Context, kind, ids string) error {
	if kind != "all" && kind != "covers" && kind != "reading" && kind != "previews" {
		return errors.New("invalid cache kind")
	}
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	tx, err := c.cache.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, entry := range []struct{ kind, table string }{
		{"covers", "cover_state"},
		{"previews", "page_previews"},
		{"reading", "reading_images"},
	} {
		if kind != "all" && kind != entry.kind {
			continue
		}
		if ids == "" && entry.kind == "covers" {
			// Empty the payload table with SQLite's truncate optimization before
			// deleting parent rows. Scoped removals rely on the foreign key instead.
			if _, err := tx.ExecContext(ctx, "DELETE FROM cover_images"); err != nil {
				return err
			}
		}
		query := "DELETE FROM " + entry.table
		var args []any
		if ids != "" {
			query += " WHERE book_id IN (SELECT value FROM json_each(?))"
			args = []any{ids}
		}
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	c.epoch.Add(1)
	if kind == "all" || kind == "previews" {
		if err := c.refreshPreviewUsage(context.WithoutCancel(ctx)); err != nil {
			return err
		}
	}
	if kind == "all" || kind == "reading" {
		c.clearPageMemory()
	}
	if kind == "all" || kind == "covers" {
		c.cards.clear()
	}
	return nil
}

func (c *Covers) RemoveLibraryCovers(tx *sql.Tx, id string) error {
	var ids string
	if err := tx.QueryRow(libraryCacheIDs, id).Scan(&ids); err != nil {
		return err
	}
	return c.RemoveOfflineCovers(tx, ids)
}
func (c *Covers) RemoveOfflineCovers(tx *sql.Tx, ids string) error {
	if ids == "" {
		return errors.New("missing volume IDs")
	}
	for _, table := range []string{"cover_choices", "cover_candidates"} {
		if _, err := tx.Exec("DELETE FROM "+table+" WHERE book_id IN (SELECT value FROM json_each(?))", ids); err != nil {
			return err
		}
	}
	if err := c.clearIDs(context.Background(), "all", ids); err != nil {
		return err
	}
	return nil
}

// Consume every result row: SQLite moves one page per incremental_vacuum
// step. Short transactions keep the writer available between chunks.
func (c *Covers) reclaim(ctx context.Context) {
	start := time.Now()
	var freed int64
	var err error
	var busy int
	defer func() {
		obs.Event(ctx, "cache.reclaim", start, err, slog.Int64("pages", freed), slog.Bool("busy", busy != 0))
	}()
	var free int64
	if err = c.cache.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil {
		return
	}
	for freed < free {
		var rows *sql.Rows
		rows, err = c.cache.QueryContext(ctx, "PRAGMA incremental_vacuum(1024)")
		if err != nil {
			return
		}
		before := freed
		for rows.Next() {
			freed++
		}
		if err = rows.Err(); err != nil {
			return
		}
		if freed == before {
			break
		}
	}
	var logFrames, checkpointed int
	err = c.cache.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed)
}
