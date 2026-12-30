package catalog

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	obs "hamango/internal/observability"
	"hamango/internal/scan"
	"hamango/internal/visual"
)

// Names contain no paths or metadata. A version change makes an old file
// unreachable before the next background sweep physically retires it.
func newImageEntry(b *Book) imageEntry {
	version := b.CoverVersion(b.FileVersion())
	sum := sha256.Sum256([]byte(visual.Version + "\x00" + b.ID + "\x00" + version + "\x00" + strconv.Itoa(b.Pages)))
	return imageEntry{id: b.ID, version: imageVersionOf(b), name: hex.EncodeToString(sum[:16]) + ".pages", pages: b.bodyCount()}
}

func (idx *imageSearchIndex) entry(b *Book) (imageEntry, bool) {
	if prev, ok := idx.entries[b.ID]; ok && prev.current(b) {
		e := imageEntry{id: b.ID, name: prev.name, version: prev.version, pages: prev.pages}
		return e, !prev.failed && !prev.partial && !prev.retry
	}
	return newImageEntry(b), false
}

// One page writer serves all scans. Completed volumes become immediately
// searchable, even while another directory scan publishes new books.
func (lib *Library) RunImageSearch(ctx context.Context, preview workPreview) {
	defer func() {
		lib.mu.Lock()
		defer lib.mu.Unlock()
		for _, library := range lib.imageSearch.libraries {
			library.releaseAll()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-lib.imageSearch.wake:
			lib.buildImageIndex(ctx, preview)
		case job := <-lib.imageSearch.warm:
			lib.warmPreviews(ctx, job, preview)
		}
	}
}

type imageSweep struct {
	version  string
	revision uint64
}

func (lib *Library) imageQueue(ctx context.Context, task scan.PageTask) (queue []imageEntry, cached int, err error) {
	idx := &lib.imageSearch
	scope := task.Scope.LibraryID
	var books []imageEntry
	var have map[string]imageFiles
	lib.mu.RLock()
	if !idx.enabled(scope) || ctx.Err() != nil {
		lib.mu.RUnlock()
		return nil, 0, nil
	}
	snapshot := imageSweep{lib.version, idx.revision}
	// Bound random stats on a NAS. Only tiny, unchanged libraries may
	// skip a directory walk, and only after a successful orphan sweep.
	count := lib.libraryStats[scope].Books
	small := scope != "" && count > 0 && count <= 128 && count <= len(idx.entries)/16
	sweep := task.Full() && (!small || lib.version == "" || snapshot != idx.swept)
	n := len(lib.books)
	if !sweep {
		books = lib.imageProbes(task)
	}
	lib.mu.RUnlock()
	// A large import is cheaper to check with one sequential directory
	// read. Even then, only a full scan may retire files or unrelated IDs.
	if sweep || len(books) >= 256 && len(books) >= n/3 {
		have, err = idx.inventory(ctx, n)
	} else {
		have, err = idx.probe(ctx, books, task.Full())
	}
	if sweep {
		lib.mu.RLock()
		if !idx.enabled(scope) || ctx.Err() != nil {
			lib.mu.RUnlock()
			return nil, 0, nil
		}
		snapshot = imageSweep{lib.version, idx.revision}
		books, cached = lib.imageMisses(scope, have)
		lib.mu.RUnlock()
	}

	lib.mu.Lock()
	if !idx.enabled(scope) || ctx.Err() != nil {
		lib.mu.Unlock()
		return nil, 0, nil
	}
	entries := idx.entries
	if len(entries) == 0 {
		entries = make(map[string]imageEntry, len(books))
	} else if sweep && snapshot != idx.swept {
		for id := range entries {
			if lib.lookupImage(id, "") == nil {
				delete(entries, id)
			}
		}
	}
	changed := lib.version != snapshot.version || idx.revision != snapshot.revision
	if len(have) == 0 {
		queue = books[:0] // First import: compact the work list in place.
	}
	for _, e := range books {
		if changed {
			if b := lib.lookupImage(e.id, scope); b == nil || !e.current(b) {
				continue
			}
		}
		prev := entries[e.id]
		damaged := prev.name == e.name && prev.failed && !prev.unchecked
		if err != nil {
			e.failed, e.unchecked = true, !damaged
			entries[e.id] = e
			lib.pageReady(e)
			continue
		}
		// Keep a partial result available while an explicit repair reads
		// only its missing pages. A restart does not retry bad pages.
		if !damaged && e.keepFiles(have) {
			e.retry = e.partial && (prev.name == e.name && prev.retry || task.Retry)
			if prev != e {
				entries[e.id] = e
			}
			if !e.retry {
				cached++
				lib.pageReady(e)
				continue
			}
		} else {
			delete(entries, e.id)
		}
		if i, ok := lib.byID[e.id]; ok {
			idx.plan(&lib.books[i])
		}
		queue = append(queue, e)
	}
	idx.entries = entries
	lib.mu.Unlock()
	if err != nil {
		return nil, 0, err
	}
	if task.Full() && !changed {
		err = idx.retireImageFiles(ctx, have)
		if sweep && err == nil {
			idx.swept = snapshot
		}
	}
	slices.SortStableFunc(queue, func(a, b imageEntry) int { return a.pages - b.pages })
	return queue, cached, err
}

// A complete volume usually owns both a page and a print file. Track them
// under one key, without allocating suffixes for every cache hit.
type imageFiles uint8

const (
	pageFile imageFiles = 1 << iota
	partialFile
	printFile
	writingFile
)

// Prefer a complete file and its optional prints. Leave only redundant
// sidecars in the inventory for the next cleanup step.
func (e *imageEntry) keepFiles(have map[string]imageFiles) bool {
	files := have[e.name]
	switch {
	case files&pageFile != 0:
		files &^= pageFile | printFile
	case files&partialFile != 0:
		e.partial = true
		files &^= partialFile
	default:
		return false
	}
	if files == 0 {
		delete(have, e.name)
	} else {
		have[e.name] = files
	}
	return true
}

// Sorting the entire directory is unnecessary: work order comes from the
// catalog, and only file names and regular-file type matter here.
func (idx *imageSearchIndex) inventory(ctx context.Context, expected int) (map[string]imageFiles, error) {
	dir, err := os.Open(idx.dir)
	if os.IsNotExist(err) {
		return nil, os.MkdirAll(idx.dir, 0700)
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	have := make(map[string]imageFiles, expected)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		files, err := dir.ReadDir(256)
		for _, f := range files {
			if !f.Type().IsRegular() {
				continue
			}
			name := f.Name()
			switch {
			case strings.HasPrefix(name, ".writing-"):
				have[name] = writingFile
			case strings.HasSuffix(name, ".pages"):
				have[name] |= pageFile
			case strings.HasSuffix(name, ".pages.partial"):
				have[strings.TrimSuffix(name, ".partial")] |= partialFile
			case strings.HasSuffix(name, ".pages.prints"):
				have[strings.TrimSuffix(name, ".prints")] |= printFile
			}
		}
		if err == io.EOF {
			return have, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// Under Library.mu, resolve changed IDs (including restored volumes) or
// the complete scope of a small library before issuing any disk reads.
func (lib *Library) imageProbes(task scan.PageTask) []imageEntry {
	idx := &lib.imageSearch
	scope := task.Scope.LibraryID
	if task.Full() {
		books := make([]imageEntry, 0, lib.libraryStats[scope].Books)
		lib.eachImageBook(scope, func(b *Book) {
			if searchableImageBook(b) {
				e, _ := idx.entry(b)
				books = append(books, e)
			}
		})
		return books
	}
	ids := task.Report.ImageIDs
	seen := make(map[string]bool, len(ids))
	books := make([]imageEntry, 0, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if b := lib.lookupImage(id, scope); b != nil {
			e, _ := idx.entry(b)
			books = append(books, e)
		}
	}
	return books
}

func (idx *imageSearchIndex) probe(ctx context.Context, books []imageEntry, full bool) (map[string]imageFiles, error) {
	if err := os.MkdirAll(idx.dir, 0700); err != nil {
		return nil, err
	}
	regular := func(path string) bool {
		info, err := os.Lstat(path)
		return err == nil && info.Mode().IsRegular()
	}
	have := make(map[string]imageFiles, len(books))
	for _, e := range books {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		path := filepath.Join(idx.dir, e.name)
		complete := regular(path)
		if complete {
			have[e.name] = pageFile
		}
		if (full || !complete) && regular(path+".partial") {
			have[e.name] |= partialFile
		}
		if full && !complete && regular(path+".prints") {
			have[e.name] |= printFile
		}
	}
	return have, nil
}

// Healthy, already published entries only need an existence check. Keep
// them off the write path unless a consumer is waiting for their pages.
func (lib *Library) imageMisses(scope string, have map[string]imageFiles) ([]imageEntry, int) {
	idx := &lib.imageSearch
	var books []imageEntry
	if len(idx.entries) == 0 {
		n := len(lib.books)
		if scope != "" {
			n = lib.libraryStats[scope].Books
		}
		books = make([]imageEntry, 0, n)
	}
	cached := 0
	for i := range lib.books {
		b := &lib.books[i]
		library := idx.libraries[b.LibraryID]
		inScope := library != nil && (scope == "" || scope == b.LibraryID)
		if !inScope && len(have) == 0 || !searchableImageBook(b) {
			continue
		}
		e, complete := idx.entry(b)
		if !inScope {
			// Retain the current version for a later opt-in.
			delete(have, e.name)
			continue
		}
		if _, planned := library.planned[b.ID]; !planned && complete && have[e.name]&(pageFile|partialFile) == pageFile {
			delete(have, e.name)
			cached++
			continue
		}
		books = append(books, e)
	}
	return books, cached
}

func (idx *imageSearchIndex) retireImageFiles(ctx context.Context, have map[string]imageFiles) (err error) {
	remove := func(name string) {
		if e := os.Remove(filepath.Join(idx.dir, name)); e != nil && !os.IsNotExist(e) && err == nil {
			err = e
		}
	}
	// Only retire keys owned by this index, including interrupted writes.
	for name, files := range have {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if files == writingFile {
			// A concurrent comparison may have used this temporary name.
			// Wait for its rename only here, not during the directory walk.
			idx.printMu.Lock()
			remove(name)
			idx.printMu.Unlock()
			continue
		}
		if len(name) != 32+len(".pages") || !strings.HasSuffix(name, ".pages") {
			continue
		}
		if _, e := hex.DecodeString(name[:32]); e != nil {
			continue
		}
		if files&pageFile != 0 {
			remove(name)
		}
		if files&partialFile != 0 {
			remove(name + ".partial")
		}
		if files&printFile != 0 {
			remove(name + ".prints")
		}
	}
	return err
}

// With lib.mu held, release only consumers of the version we processed.
// A later scan may already have published a replacement and reserved it.
func (lib *Library) pageReady(e imageEntry) {
	if i, ok := lib.byID[e.id]; ok {
		b := &lib.books[i]
		if library := lib.imageSearch.libraries[b.LibraryID]; library != nil && e.current(b) {
			library.ready(e.id)
		}
	}
}

// Optional cache writes never block publication of fingerprints.
type indexPreviewWriter interface {
	RetainPreviews()
	FlushPreviews(context.Context) (int, int64, error)
}

func sourceOrder(ctx context.Context, window WorkPreviews, pages []int) []int {
	if source, ok := window.(interface {
		SourceOrder(context.Context, []int) []int
	}); ok {
		return source.SourceOrder(ctx, pages)
	}
	return nil
}

type imageBuild struct {
	previewWrites
	attempted, covers, coverErrors atomic.Int64
}

// Count committed pages, even if the last batch hit the storage limit.
// Only the first failed window in each phase needs a diagnostic.
type previewWrites struct {
	saved, bytes, cacheErrors atomic.Int64
}

func (w *previewWrites) flush(ctx context.Context, cache indexPreviewWriter, id string) {
	start := time.Now()
	n, size, err := cache.FlushPreviews(ctx)
	w.saved.Add(int64(n))
	w.bytes.Add(size)
	if err != nil && ctx.Err() == nil && w.cacheErrors.Add(1) == 1 {
		obs.Event(ctx, "cache.index_previews", start, err, slog.String("book_id", id))
	}
}

func (w *previewWrites) report(ctx context.Context, name string, start time.Time, err error, fields ...slog.Attr) {
	if w != nil {
		fields = append(fields, slog.Int64("previews_saved", w.saved.Load()), slog.Int64("preview_bytes", w.bytes.Load()), slog.Int64("preview_errors", w.cacheErrors.Load()))
	}
	obs.Event(ctx, name, start, err, fields...)
}

// Re-read the configured width between books/windows, even during a
// long first pass. Draining in-flight work keeps the writer single-owner.
func imageWorkers(n int, limit func() int, stop func() bool, run func(int)) int {
	if limit == nil {
		limit = func() int { return runtime.GOMAXPROCS(0) }
	}
	done := make(chan struct{})
	next, active := 0, 0
	for next < n && !stop() {
		if active >= max(1, limit()) {
			<-done
			active--
			continue
		}
		i := next
		next++
		active++
		go func() { run(i); done <- struct{}{} }()
	}
	for range active {
		<-done
	}
	return next
}

func (lib *Library) buildImageIndex(ctx context.Context, preview workPreview) {
	start := time.Now()
	lib.mu.Lock()
	idx := &lib.imageSearch
	// A canceled queued task can leave an already delivered wake-up.
	if len(idx.pending) == 0 {
		lib.mu.Unlock()
		return
	}
	task := idx.pending[0]
	idx.current = &scan.PageTask{Scope: task.Scope, Report: scan.Report{ImageIDs: task.Report.ImageIDs}}
	idx.pending[0] = scan.PageTask{}
	idx.pending = idx.pending[1:]
	if len(idx.pending) > 0 {
		idx.signal()
	}
	if idx.entries == nil {
		idx.entries = make(map[string]imageEntry)
	}
	lib.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Directory jobs can be stopped even during cache inventory. A standalone
	// repair only receives its user cancellation context in BeginPages.
	tracked := task.Context != nil
	if tracked {
		detach := context.AfterFunc(task.Context, cancel)
		defer detach()
		if task.Context.Err() != nil {
			cancel()
		}
	}
	queue, cached, firstErr := lib.imageQueue(ctx, task)
	var build imageBuild
	var checked, failed, failedPages, completed atomic.Int64
	var firstID string
	var jobID int64
	jobs := lib.imageSearch.jobs
	if jobs != nil && (task.ID != 0 || len(queue) > 0 || firstErr != nil) {
		err := jobs.BeginPages(&task, func() scan.Progress {
			return scan.Progress{Phase: "imageIndex", Processed: int(checked.Load()), Total: len(queue), Pages: int(build.attempted.Load())}
		})
		if err != nil {
			obs.Event(ctx, "index.image_task", start, err, slog.String("stage", "start"))
		} else {
			jobID = task.ID
			if !tracked && task.Context != nil {
				detach := context.AfterFunc(task.Context, cancel)
				defer detach()
			}
		}
	}
	progress := func(name string, err error, id string) {
		build.report(ctx, name, start, err, slog.Int64("job_id", jobID), slog.Int("cached", cached), slog.Int("queued", len(queue)),
			slog.Int64("checked", checked.Load()), slog.Int64("pages", completed.Load()), slog.Int64("attempted_pages", build.attempted.Load()),
			slog.Int64("covers_generated", build.covers.Load()), slog.Int64("cover_errors", build.coverErrors.Load()),
			slog.Int64("failed", failed.Load()), slog.Int64("failed_pages", failedPages.Load()),
			slog.String("first_failed_book", id))
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		stop := func() bool { return ctx.Err() != nil }
		imageWorkers(len(queue), lib.BackgroundLimit, stop, func(i int) {
			// Alternate ends of the sorted queue: small books become
			// searchable early while long books can overlap the rest.
			pos := i / 2
			if i%2 == 1 {
				pos = len(queue) - 1 - pos
			}
			e := queue[pos]
			defer func() {
				lib.mu.Lock()
				lib.pageReady(e)
				lib.mu.Unlock()
			}()
			b, bookCtx, release := lib.beginImageBook(ctx, e.id)
			if bookCtx == nil {
				return
			}
			defer release()
			if !e.current(&b) || bookCtx.Err() != nil {
				return
			}
			missing, err := lib.writeImageEntry(bookCtx, b, e, preview, &build)
			if bookCtx.Err() != nil {
				return
			}
			e.retry = false
			// The previous partial file is still published if a repair
			// failed before the atomic rename (e.g. a disconnected mount).
			if err == nil || missing > 0 && missing < e.pages {
				e.partial = missing > 0
				completed.Add(int64(e.pages - missing))
			}
			e.failed = err != nil && !e.partial
			lib.mu.Lock()
			if err != nil {
				if firstErr == nil {
					firstErr, firstID = err, e.id
				}
				failed.Add(1)
				failedPages.Add(int64(missing))
			}
			lib.imageSearch.entries[e.id] = e
			lib.mu.Unlock()
			checked.Add(1)
		})
	}()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			progress("index.image_progress", nil, "")
		case <-finished:
			interrupted := ctx.Err() != nil || int(checked.Load()) < len(queue)
			lib.mu.Lock()
			idx.current = nil
			if interrupted {
				lib.releaseCanceledPages(task)
			}
			lib.mu.Unlock()
			if jobID != 0 {
				report := &task.Report
				report.Indexed = int(checked.Load())
				report.Pages = int(completed.Load())
				if report.Books == 0 && report.RunID == "" {
					report.Books = report.Indexed
				}
				var failure error
				if firstErr != nil && failed.Load() == 0 {
					failure = errors.New("无法读取或维护搜图索引目录，请检查权限与可用空间")
				} else if failed.Load() > 0 {
					report.Errors = append(report.Errors, fmt.Sprintf("%d 卷未能完整索引，可在以图搜漫中重试失败页", failed.Load()))
				}
				if err := jobs.FinishPages(task, interrupted, failure); err != nil {
					obs.Event(ctx, "index.image_task", start, err, slog.String("stage", "finish"), slog.Int64("job_id", jobID))
				}
			}
			if interrupted {
				firstErr = errors.Join(context.Canceled, firstErr)
			}
			progress("index.image_search", firstErr, firstID)
			return
		}
	}
}

func (lib *Library) writeImageEntry(ctx context.Context, b Book, e imageEntry, preview workPreview, build *imageBuild) (int, error) {
	stamp, err := b.CheckedStamp()
	if err != nil {
		return 0, err
	}
	dir := lib.imageSearch.dir
	var previous *bufio.Reader
	if e.partial {
		old, err := os.Open(filepath.Join(dir, e.filename()))
		if err != nil {
			return 0, err
		}
		defer old.Close()
		prefix, err := imagePrefixSize(old, e.pages)
		if err != nil {
			return 0, err
		}
		if _, err := old.Seek(prefix, io.SeekCurrent); err != nil {
			return 0, err
		}
		previous = bufio.NewReaderSize(old, 128<<10)
	}
	tmp, err := os.CreateTemp(dir, ".writing-")
	if err != nil {
		return 0, err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	draft := imageFeatureFile{pages: e.pages}
	defer draft.close()
	window := preview(b, stamp)
	defer window.Close()
	if cache, ok := window.(indexPreviewWriter); ok {
		cache.RetainPreviews()
		defer build.flush(ctx, cache, b.ID)
	}
	cover, _ := window.(interface {
		WarmCover(context.Context, int) (bool, error)
	})
	warm := func() {
		start := time.Now()
		hit, err := cover.WarmCover(ctx, b.Pages)
		if err != nil {
			if ctx.Err() == nil && build.coverErrors.Add(1) == 1 {
				obs.Event(ctx, "index.image_cover", start, err, slog.String("book_id", b.ID))
			}
		} else if !hit {
			build.covers.Add(1)
		}
	}
	pages, _ := b.BodyPages(0, b.Pages)
	order := sourceOrder(ctx, window, pages)
	// A ZIP suffix can conceal a solid RAR. After a cover miss the open
	// window knows the actual format; cache hits still require no ZIP I/O.
	needCover := cover != nil && previous == nil
	if order == nil && needCover {
		warm()
		needCover = false
		order = sourceOrder(ctx, window, pages)
	}
	if order != nil {
		draft.records = make([]imageRecord, len(pages))
		// Copy valid tiles sequentially before visiting holes in source order.
		if previous != nil {
			for i := range pages {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
				features, hole, err := readImageFeatures(previous)
				if err != nil {
					return 0, err
				}
				if !hole {
					if err := draft.appendPage(dir, i, features, false); err != nil {
						return 0, err
					}
				}
			}
		}
	}
	missing := 0
	var firstErr error
	// A repair copies valid tiles without touching their source images.
	// Leave its optional whole-page cache for the first full comparison.
	var prints []pagePrint
	if previous == nil && e.pages <= maxComparisonPages {
		prints = make([]pagePrint, e.pages)
	}
	var extractor visual.Extractor
	for i := range pages {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if order != nil {
			i = order[i]
			if draft.records[i].size != 0 {
				continue
			}
		}
		if i == 0 && needCover {
			warm()
		}
		n := pages[i]
		var features []byte
		load := true
		if previous != nil && order == nil {
			features, load, err = readImageFeatures(previous)
			if err != nil {
				return 0, err
			}
		}
		if load {
			build.attempted.Add(1)
			err = window.DecodePage(ctx, n, func(data []byte, img image.Image) error {
				var decodeErr error
				features, img, decodeErr = extractor.Extract(data, img)
				if decodeErr == nil && prints != nil {
					prints[i] = fingerprintImage(img)
				}
				return decodeErr
			})
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			missing++
			features = nil
		}
		if err := draft.appendPage(dir, i, features, err != nil); err != nil {
			return 0, err
		}
	}
	if missing == e.pages {
		return missing, firstErr
	}
	if err := draft.write(tmp); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if _, err := b.CheckedStamp(); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	e.partial = missing > 0
	if err := os.Rename(tmp.Name(), filepath.Join(dir, e.filename())); err != nil {
		return 0, err
	}
	if previous != nil && !e.partial {
		os.Remove(filepath.Join(dir, e.name+".partial"))
	}
	lib.imageSearch.savePrints(e, prints)
	return missing, firstErr
}
