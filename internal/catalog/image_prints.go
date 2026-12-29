package catalog

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"time"

	obs "hamango/internal/observability"
)

// The optional whole-page cache is independent of the tile layout. An
// existing tile file remains usable without it. Bound a single read by the
// maximum number of pages accepted for comparison.
const maxComparisonPages = 8192

func (lib *Library) printEntry(b Book) (imageEntry, bool) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	idx := &lib.imageSearch
	e, ok := idx.entries[b.ID]
	return e, ok && idx.libraries[b.LibraryID] != nil && !e.partial && !e.failed && !e.retry &&
		e.pages > 0 && e.pages <= maxComparisonPages && e.current(&b)
}

func (lib *Library) indexedPagePrints(b Book) []pagePrint {
	e, ok := lib.printEntry(b)
	if !ok {
		return nil
	}
	idx := &lib.imageSearch
	start := time.Now()
	f, err := os.Open(filepath.Join(idx.dir, e.name+".prints"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		idx.reportPrintError(start, err)
		return nil
	}
	defer f.Close()
	size := e.pages * len(pagePrint{})
	// One extra byte detects a longer file without allocating from an
	// untrusted length or issuing a separate stat for each sample window.
	buf := make([]byte, size+4+1)
	n, err := f.ReadAt(buf, 0)
	if err != nil && err != io.EOF {
		idx.reportPrintError(start, err)
		return nil
	}
	if n != size+4 || binary.LittleEndian.Uint32(buf[size:]) != crc32.ChecksumIEEE(buf[:size]) {
		idx.reportPrintError(start, ErrImageSearchUnavailable)
		return nil
	}
	raw := make([]pagePrint, e.pages)
	for i := range raw {
		raw[i] = pagePrint(buf[i*len(pagePrint{}):])
	}
	return raw
}

// Backfill older volumes only after a complete foreground comparison.
func (lib *Library) saveIndexedPagePrints(ctx context.Context, b Book, raw []pagePrint) {
	if e, ok := lib.printEntry(b); ok && ctx.Err() == nil {
		lib.imageSearch.savePrints(e, raw)
	}
}

// Failure only loses an optimization. Report it once per service lifetime
// so a full disk cannot generate a warning for every page or window.
func (idx *imageSearchIndex) reportPrintError(start time.Time, err error) {
	idx.printError.Do(func() {
		obs.Event(context.Background(), "index.image_prints", start, err)
	})
}

func (idx *imageSearchIndex) savePrints(e imageEntry, raw []pagePrint) {
	if e.pages == 0 || e.pages != len(raw) || e.partial {
		return
	}
	buf := make([]byte, 0, len(raw)*len(pagePrint{})+4)
	for i := range raw {
		buf = append(buf, raw[i][:]...)
	}
	buf = binary.LittleEndian.AppendUint32(buf, crc32.ChecksumIEEE(buf))
	start := time.Now()
	idx.printMu.Lock()
	defer idx.printMu.Unlock()
	tmp, err := os.CreateTemp(idx.dir, ".writing-")
	if err == nil {
		defer os.Remove(tmp.Name())
		_, err = tmp.Write(buf)
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), filepath.Join(idx.dir, e.name+".prints"))
		}
	}
	if err != nil {
		idx.reportPrintError(start, err)
	}
}
