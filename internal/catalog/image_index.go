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
	return imageEntry{id: b.ID, version: version, name: hex.EncodeToString(sum[:16]) + ".pages", pages: b.bodyCount()}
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

func (lib *Library) imageQueue(ctx context.Context, task scan.PageTask) (queue []imageEntry, cached int, err error) {
	idx := &lib.imageSearch
	lib.mu.RLock()
	enabled := len(idx.libraries) > 0
	lib.mu.RUnlock()
	if !enabled || ctx.Err() != nil {
		return nil, 0, nil
	}
	books, have, err := lib.imageCandidates(ctx, task)
	lib.mu.Lock()
	entries := idx.entries
	if task.Full() {
		entries = make(map[string]imageEntry, len(lib.books))
		if task.Scope.LibraryID != "" {
			for id, e := range idx.entries {
				if i, ok := lib.byID[id]; ok && lib.books[i].LibraryID != task.Scope.LibraryID {
					entries[id] = e
				}
			}
		}
	}
	for _, e := range books {
		prev := idx.entries[e.id]
		if err != nil {
			e.failed = true
			entries[e.id] = e
			lib.pageReady(e)
			continue
		}
		// Keep a partial result available while an explicit repair reads
		// only its missing pages. A restart does not retry bad pages.
		e.partial = !have[e.name] && have[e.name+".partial"]
		if have[e.filename()] && !(prev.name == e.name && prev.failed) {
			delete(have, e.filename())
			if !e.partial {
				delete(have, e.name+".prints")
			}
			e.retry = e.partial && (prev.name == e.name && prev.retry || task.Retry)
			entries[e.id] = e
			if !e.retry {
				cached++
				lib.pageReady(e)
				continue
			}
		} else {
			delete(entries, e.id)
			e.partial = false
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
	if task.Full() {
		err = retireImageFiles(ctx, idx.dir, have)
	}
	slices.SortStableFunc(queue, func(a, b imageEntry) int { return a.pages - b.pages })
	return queue, cached, err
}

// Only a full scan inventories the cache directory. For an incremental
// scan, probe the changed versions directly (including restored volumes).
func (lib *Library) imageCandidates(ctx context.Context, task scan.PageTask) ([]imageEntry, map[string]bool, error) {
	idx := &lib.imageSearch
	if !task.Full() {
		ids := task.Report.ImageIDs
		seen := make(map[string]bool, len(ids))
		have := make(map[string]bool, len(ids))
		books := make([]imageEntry, 0, len(ids))
		err := os.MkdirAll(idx.dir, 0700)
		for _, id := range ids {
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			b, ok := lib.imageBook(id)
			if !ok || task.Scope.LibraryID != "" && task.Scope.LibraryID != b.LibraryID {
				continue
			}
			e := newImageEntry(&b)
			books = append(books, e)
			if err != nil {
				continue
			}
			for _, name := range []string{e.name, e.name + ".partial"} {
				if info, statErr := os.Lstat(filepath.Join(idx.dir, name)); statErr == nil && info.Mode().IsRegular() {
					have[name] = true
					break
				}
			}
		}
		return books, have, err
	}
	idx.printMu.Lock()
	files, err := os.ReadDir(idx.dir)
	if os.IsNotExist(err) {
		err = os.MkdirAll(idx.dir, 0700)
	}
	idx.printMu.Unlock()
	have := make(map[string]bool, len(files))
	for _, f := range files {
		if f.Type().IsRegular() {
			have[f.Name()] = true
		}
	}
	lib.mu.RLock()
	books := make([]imageEntry, 0, len(lib.books))
	for i := range lib.books {
		b := &lib.books[i]
		if !searchableImageBook(b) {
			continue
		}
		e := newImageEntry(b)
		if idx.libraries[b.LibraryID] == nil || task.Scope.LibraryID != "" && task.Scope.LibraryID != b.LibraryID {
			// Keep the current version for a later opt-in without opening
			// the archive or exposing it in the searchable manifest.
			delete(have, e.name)
			delete(have, e.name+".partial")
			delete(have, e.name+".prints")
			continue
		}
		books = append(books, e)
	}
	lib.mu.RUnlock()
	return books, have, err
}

func retireImageFiles(ctx context.Context, dir string, have map[string]bool) (err error) {
	// Only retire keys owned by this index, including interrupted writes.
	for name := range have {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !strings.HasPrefix(name, ".writing-") {
			key := strings.TrimSuffix(name, ".partial")
			if key == name {
				key = strings.TrimSuffix(name, ".prints")
			}
			if len(key) != 32+len(".pages") || !strings.HasSuffix(key, ".pages") {
				continue
			}
			if _, e := hex.DecodeString(name[:32]); e != nil {
				continue
			}
		}
		if e := os.Remove(filepath.Join(dir, name)); e != nil && !os.IsNotExist(e) && err == nil {
			err = e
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

// Optional cache writes never block publication of search features.
type indexPreviewWriter interface {
	RetainPreviews()
	FlushPreviews(context.Context) (int, int64, error)
}

type imageBuild struct {
	attempted, saved, bytes, cacheErrors atomic.Int64
	covers, coverErrors                  atomic.Int64
}

// The preview cache is optional for search.
func (build *imageBuild) flush(ctx context.Context, cache indexPreviewWriter, id string) {
	start := time.Now()
	n, size, err := cache.FlushPreviews(ctx)
	build.saved.Add(int64(n))
	build.bytes.Add(size)
	if err != nil && ctx.Err() == nil && build.cacheErrors.Add(1) == 1 {
		obs.Event(ctx, "cache.index_previews", start, err, slog.String("book_id", id))
	}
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
	task := idx.pending[0]
	idx.pending[0] = scan.PageTask{}
	idx.pending = idx.pending[1:]
	if len(idx.pending) > 0 {
		idx.signal()
	}
	if idx.entries == nil {
		idx.entries = make(map[string]imageEntry)
	}
	lib.mu.Unlock()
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
		}
	}
	progress := func(name string, err error, id string) {
		obs.Event(ctx, name, start, err, slog.Int64("job_id", jobID), slog.Int("cached", cached), slog.Int("queued", len(queue)),
			slog.Int64("checked", checked.Load()), slog.Int64("pages", completed.Load()), slog.Int64("attempted_pages", build.attempted.Load()),
			slog.Int64("previews_saved", build.saved.Load()), slog.Int64("preview_bytes", build.bytes.Load()), slog.Int64("preview_errors", build.cacheErrors.Load()),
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
	var draft imageFeatureFile
	defer draft.close()
	window := preview(b, stamp)
	defer window.Close()
	if cache, ok := window.(indexPreviewWriter); ok {
		cache.RetainPreviews()
		defer build.flush(ctx, cache, b.ID)
	}
	// Do not open successful pages again during a partial repair.
	if cover, ok := window.(interface {
		WarmCover(context.Context, int) (bool, error)
	}); ok && previous == nil {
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
	missing := 0
	var firstErr error
	pages, _ := b.BodyPages(0, b.Pages)
	// A repair copies valid tiles without touching their source images.
	// Leave its optional whole-page cache for the first full comparison.
	var prints []pagePrint
	if previous == nil && e.pages <= maxComparisonPages {
		prints = make([]pagePrint, e.pages)
	}
	for i, n := range pages {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		var features []byte
		load := true
		if previous != nil {
			features, load, err = readImageFeatures(previous)
			if err != nil {
				return 0, err
			}
		}
		if load {
			build.attempted.Add(1)
			err = window.DecodePage(ctx, n, func(data []byte, img image.Image) error {
				var decodeErr error
				if img != nil {
					features, img = visual.ExtractPixels(img)
				} else {
					features, img, decodeErr = visual.Extract(data)
				}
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
		if err := draft.append(dir, features, err != nil); err != nil {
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
