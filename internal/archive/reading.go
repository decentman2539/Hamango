package archive

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	obs "hamango/internal/observability"
)

// Only readers populate this cache. A library scan should not evict a book in use.
var reading = newReadingCache(8, 8<<20)

// IdleIndexBytes is the estimated weight of retained ZIP directories. In-use
// volumes are not charged to the cache until their last reader releases them.
func IdleIndexBytes() int64 { return reading.idleBytes() }

func (c *readingCache) idleBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

type readingCache struct {
	mu            sync.Mutex
	entries       map[string]*readingIndex
	limit         int
	bytes, budget int64
	idle          int
	clock         uint64
}

func newReadingCache(limit int, budget int64) *readingCache {
	return &readingCache{entries: make(map[string]*readingIndex), limit: limit, budget: budget}
}

type readingIndex struct {
	ready  chan struct{}
	volume Volume
	err    error
	weight int64
	last   uint64
	users  int
	file   *os.File
}

// The zip.Reader retains this ReaderAt, not an idle descriptor. The cache
// changes file only with zero users. Each stream keeps its lease until Close.
func (e *readingIndex) ReadAt(p []byte, off int64) (int, error) {
	return e.file.ReadAt(p, off)
}

type releaseFunc func() error

func (f releaseFunc) Close() error { return f() }

type readingVersionKey struct{}
type readingVersion struct{ path, stamp string }

// WithReadingVersion scopes a freshly checked FileVersion to this request
// and path. It can only borrow a still-open file with that exact identity.
func WithReadingVersion(ctx context.Context, path, stamp string) context.Context {
	return context.WithValue(ctx, readingVersionKey{}, readingVersion{path, stamp})
}

// OpenForReading borrows a read-only volume. Close it after all its streams.
// The page slice and its entries must not be modified by callers.
func OpenForReading(ctx context.Context, path string) (*Volume, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".zip", ".cbz":
		v, err := reading.open(ctx, path)
		if err == errRenamedRAR && ctx.Err() == nil {
			obs.Note(ctx, slog.String("archive_format", "rar"))
			return IOObserver(nil).openRAR(path, renamedRAROrder)
		}
		return v, err
	default:
		return Open(path)
	}
}

func (c *readingCache) open(ctx context.Context, path string) (*Volume, error) {
	start := time.Now()
	defer func() { obs.AddElapsed(ctx, "archive_ms", start) }()
	if v, ok := ctx.Value(readingVersionKey{}).(readingVersion); ok && v.path == path && v.stamp != "" {
		c.mu.Lock()
		if e := c.entries[v.stamp]; e != nil && e.users > 0 {
			e.users++
			c.mu.Unlock()
			obs.Note(ctx, slog.Bool("archive_reused", true))
			return c.borrow(ctx, v.stamp, e, true)
		}
		c.mu.Unlock()
	}
	f, err := os.Open(path)
	if err != nil {
		obs.AddElapsed(ctx, "archive_open_ms", start)
		return nil, err
	}
	info, err := f.Stat()
	obs.AddElapsed(ctx, "archive_open_ms", start)
	if err != nil {
		f.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil, err
	}
	key := FileVersion(info)
	if key == "" {
		f.Close()
		return Open(path)
	}
	c.mu.Lock()
	e, hit := c.entries[key]
	if !hit {
		e = &readingIndex{ready: make(chan struct{})}
		c.entries[key] = e
	}
	if e.users == 0 {
		if hit {
			c.bytes -= e.weight
			c.idle--
		}
		e.file, f = f, nil
	}
	e.users++
	c.mu.Unlock()
	if f != nil {
		f.Close()
	}
	if !hit {
		e.err = e.build(info.Size())
		close(e.ready)
	}
	return c.borrow(ctx, key, e, hit)
}

// The caller holds one reference, including while waiting for the first
// reader to finish building the directory.
func (c *readingCache) borrow(ctx context.Context, key string, e *readingIndex, hit bool) (*Volume, error) {
	obs.Note(ctx, slog.Bool("archive_hit", hit))
	release := sync.OnceValue(func() error {
		c.mu.Lock()
		e.users--
		var file *os.File
		if e.users == 0 {
			file, e.file = e.file, nil
			c.putIdle(key, e)
		}
		c.mu.Unlock()
		if file != nil {
			return file.Close()
		}
		return nil
	})
	if hit {
		select {
		case <-e.ready:
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		}
	}
	if e.err != nil || ctx.Err() != nil {
		release()
		if e.err != nil {
			return nil, e.err
		}
		return nil, ctx.Err()
	}
	v := e.volume
	v.closer = releaseFunc(release)
	return &v, nil
}

func (e *readingIndex) build(size int64) error {
	z, err := zipDirectory(e, size)
	if err != nil {
		return err
	}
	e.volume.addZIP(z)
	if len(e.volume.Pages) == 0 {
		return noZIPPages(z, e)
	}
	if _, err = e.volume.ordered(standardOrder); err != nil {
		return err
	}
	e.volume.dimensions = &pageDimensions{busy: make(chan struct{}, 1)}
	// Charge for zip.File, page and size entries, backing arrays, normalized
	// names, and all variable header data (including non-image entries).
	e.weight = 1024 + int64(len(z.Comment))
	for _, f := range z.File {
		e.weight += 512 + int64(2*len(f.Name)+len(f.Comment)+cap(f.Extra))
	}
	return nil
}

// Active readers always share their index, including oversized volumes.
// Only completed idle entries count towards the LRU memory budget.
func (c *readingCache) putIdle(key string, e *readingIndex) {
	if e.err != nil || e.weight > c.budget {
		delete(c.entries, key)
		return
	}
	c.clock++
	e.last = c.clock
	c.bytes += e.weight
	c.idle++
	for c.idle > c.limit || c.bytes > c.budget {
		var oldest *readingIndex
		var victim string
		for k, entry := range c.entries {
			if entry.users == 0 && (oldest == nil || entry.last < oldest.last) {
				oldest, victim = entry, k
			}
		}
		delete(c.entries, victim)
		c.idle--
		c.bytes -= oldest.weight
	}
}
