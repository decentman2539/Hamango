package reader

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"image/png"
	"log/slog"
	"sync"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
)

// ReadingPage owns at most one open archive for selection, rendering and
// original fallback. An explicit save request may hit memory without opening it.
type ReadingPage struct {
	Path   string
	Number int
	source *archive.PageSource
}

func (p *ReadingPage) Source(ctx context.Context) (*archive.PageSource, error) {
	if p.source == nil {
		file, err := archive.LookupPage(ctx, p.Path, p.Number)
		if err != nil {
			return nil, err
		}
		p.source = &file
	}
	return p.source, nil
}

func (p *ReadingPage) Close() {
	if p.source != nil {
		p.source.Close()
		p.source = nil
	}
}

// LargeReadingImage also catches sparse scans that cost much more to decode
// than their compressed byte count suggests. DecodeConfig reads only the PNG header.
func LargeReadingImage(file *archive.PageSource) bool {
	if file.Kind != "image/png" && file.Kind != "image/jpeg" {
		return false
	}
	size := file.ImageBytes()
	if size >= largeReadingBytes {
		return true
	}
	if size < minReadingBytes || file.Kind != "image/png" {
		return false
	}
	r, err := file.Open()
	if err != nil {
		return false
	}
	defer r.Close()
	cfg, err := png.DecodeConfig(r)
	return err == nil && int64(cfg.Width)*int64(cfg.Height) >= 16_000_000
}

// ReadingImage returns a smaller JPEG or WebP, or nil to stream the original.
// The version includes the page, source file identity and output variant.
func (c *Covers) ReadingImage(ctx context.Context, page *ReadingPage, version string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	epoch := c.epoch.Load()
	if data, ok := c.reading.get(version); ok {
		c.readingCounts.record(true)
		obs.Note(ctx, slog.String("cache", "memory"))
		return data, nil
	}
	obs.Note(ctx, slog.String("cache", "bypass"))
	// Only work that might decode pixels needs to queue behind a renderer.
	file, err := page.Source(ctx)
	if err != nil {
		return nil, err
	}
	size := file.ImageBytes()
	kind := file.Kind
	if size < minReadingBytes || (kind != "image/jpeg" && kind != "image/png") {
		return nil, nil
	}
	// A large volume can evict the entire memory cache in one pass. Only
	// spend a database lookup and write on expensive, versioned pages.
	persist := version != "" && size >= 1<<20
	if persist {
		start := time.Now()
		var hit []byte
		if err := c.reads.QueryRowContext(ctx, "SELECT image FROM reading_images WHERE version=?", version).Scan(&hit); err == nil {
			c.readingCounts.record(true)
			obs.Note(ctx, slog.String("cache", "disk"))
			if !c.cacheMu.TryRLock() {
				return hit, nil
			}
			if c.epoch.Load() == epoch {
				c.reading.put(version, hit)
			}
			c.cacheMu.RUnlock()
			return hit, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			obs.Event(ctx, "cache.reading_read", start, err)
		}
	}
	if version != "" {
		c.readingCounts.record(false)
	}
	noteCache(ctx, false)
	return c.budget.run(ctx, version, readingPage, func() ([]byte, error) {
		if data, ok := c.reading.get(version); ok {
			return data, nil
		}
		data, err := c.budget.renderImage(ctx, file.Open, archive.MaxScaledPagePixels, readingPage, size, 0)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if uint64(len(data)) > readingByteLimit(size) {
			data = nil
		}
		if !c.cacheMu.TryRLock() {
			return data, ctx.Err()
		}
		defer c.cacheMu.RUnlock()
		if c.epoch.Load() != epoch {
			return data, ctx.Err()
		}
		c.reading.put(version, data)
		if persist && len(data) > 0 && len(data) <= 1<<20 {
			// Cache failures must not turn a successful conversion into an
			// original download. The insert trigger bounds the FIFO atomically.
			start := time.Now()
			if _, err := c.cache.ExecContext(ctx, "INSERT OR IGNORE INTO reading_images(version,book_id,image) VALUES(?,?,?)", version, cacheBook(ctx), data); err != nil {
				obs.Event(ctx, "cache.reading_write", start, err)
			}
		}
		return data, ctx.Err()
	})
}

const minReadingBytes = 256 << 10
const largeReadingBytes = 4 << 20

func readingByteLimit(size uint64) uint64 { return size - size/5 }

// Bound both dimensions without turning long comic strips into narrow ribbons.
func readingSize(w, h int) (int, int) {
	scale := min(1.0, 1200/float64(min(w, h)), 1800/float64(max(w, h)))
	width, height := int(float64(w)*scale), int(float64(h)*scale)
	if min(width, height) < min(800, w, h) {
		return 0, 0
	}
	return width, height
}

// A valid APNG must declare acTL before IDAT. Scanners often insert more
// than 4 KiB of text first. Grow only for those headers and replay the
// buffered bytes to the decoder without opening the archive again.
func stillPNG(r *bufio.Reader) *bufio.Reader {
	const limit = 64 << 10
	header, err := r.Peek(33)
	if err != nil || (!archive.CanEncodeWebP && (header[25] == 4 || header[25] == 6)) {
		return nil
	}
	for offset := 33; offset <= limit-8; {
		if offset+8 > r.Size() {
			r = bufio.NewReaderSize(r, limit)
		}
		header, err = r.Peek(offset + 8)
		if err != nil {
			return nil
		}
		switch string(header[offset+4:]) {
		case "IDAT":
			return r
		case "acTL", "tRNS":
			return nil
		}
		n := binary.BigEndian.Uint32(header[offset:])
		if n > limit {
			return nil
		}
		offset += int(n) + 12
	}
	return nil
}

type readingEntry struct {
	version string
	data    []byte
}

// Keep at most 64 encoded images or 8 MiB. Original decisions need only a
// version key, so keep a separate FIFO large enough for a long volume.
type readingCache struct {
	mu        sync.Mutex
	entries   []readingEntry
	bytes     int
	originals map[string]struct{}
	order     []string
	next      int
}

func (c *Covers) clearPageMemory() { c.reading.clear() }

type MemoryCache struct {
	CardBytes    int   `json:"cardBytes"`
	PageBytes    int   `json:"pageBytes"`
	ArchiveBytes int64 `json:"archiveBytes"`
}

// MemoryCache reports retained image buffer capacities and idle archive
// weights. Original-page decisions have no image buffer.
func (c *Covers) MemoryCache() MemoryCache {
	return MemoryCache{CardBytes: c.cards.bufferBytes(), PageBytes: c.reading.bufferBytes(), ArchiveBytes: archive.IdleIndexBytes()}
}

func (c *readingCache) bufferBytes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

func (c *readingCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries, c.originals, c.order = nil, nil, nil
	c.bytes, c.next = 0, 0
}

func (c *readingCache) get(version string) ([]byte, bool) {
	if version == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.originals[version]; ok {
		return nil, true
	}
	for i, e := range c.entries {
		if e.version == version {
			copy(c.entries[1:i+1], c.entries[:i])
			c.entries[0] = e
			return e.data, true
		}
	}
	return nil, false
}

func (c *readingCache) put(version string, data []byte) {
	const maxBytes = 8 << 20
	if version == "" || cap(data) > maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if data == nil {
		const maxOriginals = 8192
		if _, ok := c.originals[version]; ok {
			return
		}
		if c.originals == nil {
			c.originals = make(map[string]struct{})
		}
		if len(c.order) == maxOriginals {
			delete(c.originals, c.order[c.next])
			c.order[c.next] = version
			c.next = (c.next + 1) % maxOriginals
		} else {
			c.order = append(c.order, version)
		}
		c.originals[version] = struct{}{}
		return
	}
	// Concurrent disk hits may have raced to promote the same page.
	for _, e := range c.entries {
		if e.version == version {
			return
		}
	}
	for len(c.entries) >= 64 || c.bytes+cap(data) > maxBytes {
		last := len(c.entries) - 1
		c.bytes -= cap(c.entries[last].data)
		c.entries[last] = readingEntry{}
		c.entries = c.entries[:last]
	}
	c.entries = append(c.entries, readingEntry{})
	copy(c.entries[1:], c.entries)
	c.entries[0] = readingEntry{version, data}
	c.bytes += cap(data)
}
