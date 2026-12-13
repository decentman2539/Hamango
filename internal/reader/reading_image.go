package reader

import (
	"bufio"
	"context"
	"encoding/binary"
	"sync"

	"mangagopher/internal/archive"
)

// ReadingImage returns a smaller JPEG or WebP, or nil to stream the original.
// The version includes the page, source file identity and output variant.
func (c *Covers) ReadingImage(ctx context.Context, path string, page int, version string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if data, ok := c.reading.get(version); ok {
		return data, nil
	}
	// Only work that might decode pixels needs to queue behind a renderer.
	volume, err := archive.OpenForReading(ctx, path)
	if err != nil {
		return nil, err
	}
	defer volume.Close()
	if page < 1 || page > len(volume.Pages) {
		return nil, archive.ErrPageMissing
	}
	file := volume.Pages[page-1]
	size := file.ImageBytes()
	kind := archive.ImageType(file.Name)
	if size < 256<<10 || (kind != "image/jpeg" && kind != "image/png") {
		return nil, nil
	}
	// A large volume can evict the entire memory cache in one pass. Only
	// spend a database lookup and write on expensive, versioned pages.
	persist := version != "" && size >= 1<<20
	if persist {
		var hit []byte
		if err := c.db.QueryRowContext(ctx, "SELECT image FROM reading_images WHERE version=?", version).Scan(&hit); err == nil {
			c.reading.put(version, hit)
			return hit, nil
		}
	}
	return c.budget.run(ctx, version, readingPage, func() ([]byte, error) {
		if data, ok := c.reading.get(version); ok {
			return data, nil
		}
		data, err := c.budget.renderImage(ctx, file.Open, archive.MaxPageJPEGPixels, readingPage, size, 0)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if uint64(len(data)) > size-size/5 {
			data = nil
		}
		c.reading.put(version, data)
		if persist && len(data) > 0 && len(data) <= 1<<20 {
			// Cache failures must not turn a successful conversion into an
			// original download. The insert trigger bounds the FIFO atomically.
			_, _ = c.db.ExecContext(ctx, "INSERT OR IGNORE INTO reading_images VALUES(?,?)", version, data)
		}
		return data, nil
	})
}

// Bound both dimensions without turning long comic strips into narrow ribbons.
func readingSize(w, h int) (int, int) {
	scale := min(1.0, 1200/float64(min(w, h)), 1800/float64(max(w, h)))
	width, height := int(float64(w)*scale), int(float64(h)*scale)
	if min(width, height) < min(800, w, h) {
		return 0, 0
	}
	return width, height
}

// A valid animated PNG must declare acTL before IDAT. Be conservative if
// ancillary chunks exceed the header already buffered by ImageHeader.
func supportedStillPNG(r *bufio.Reader) bool {
	header, _ := r.Peek(r.Buffered())
	if len(header) < 33 || (!archive.CanEncodeWebP && (header[25] == 4 || header[25] == 6)) {
		return false
	}
	for chunks := header[33:]; len(chunks) >= 8; {
		switch string(chunks[4:8]) {
		case "IDAT":
			return true
		case "acTL", "tRNS":
			return false
		}
		n := uint64(binary.BigEndian.Uint32(chunks)) + 12
		if n > uint64(len(chunks)) {
			return false
		}
		chunks = chunks[n:]
	}
	return false
}

type readingEntry struct {
	version string
	data    []byte
}

// Keep at most 64 decisions (including pages with no savings) or 8 MiB of
// encoded buffers. Each hit moves to the front of this small list.
type readingCache struct {
	mu      sync.Mutex
	entries []readingEntry
	bytes   int
}

func (c *readingCache) get(version string) ([]byte, bool) {
	if version == "" {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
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
