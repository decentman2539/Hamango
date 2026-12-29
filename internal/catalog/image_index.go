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

// RunImageSearch owns the single background writer. New publications are
// coalesced; completed volumes are immediately searchable, even mid-pass.
func (lib *Library) RunImageSearch(ctx context.Context, preview workPreview, jobs *scan.Jobs) {
	lib.imageSearch.jobs = jobs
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

func (lib *Library) imageQueue(ctx context.Context) (queue []imageEntry, cached int, err error) {
	idx := &lib.imageSearch
	lib.mu.RLock()
	enabled := len(idx.libraries) > 0
	lib.mu.RUnlock()
	if !enabled {
		return nil, 0, nil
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
		if idx.libraries[b.LibraryID] == nil {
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
	entries := make(map[string]imageEntry, len(books))
	lib.mu.Lock()
	for _, e := range books {
		prev := idx.entries[e.id]
		if err != nil {
			e.failed = true
			entries[e.id] = e
			continue
		}
		// A partial file stays searchable while an explicit repair reads
		// just the missing pages. A restart alone must not revisit bad pages.
		e.partial = !have[e.name] && have[e.name+".partial"]
		if have[e.filename()] && !(prev.name == e.name && prev.failed) {
			delete(have, e.filename())
			if !e.partial {
				delete(have, e.name+".prints")
			}
			e.retry = e.partial && prev.retry
			entries[e.id] = e
			if !e.retry {
				cached++
				continue
			}
		} else {
			e.partial = false
		}
		queue = append(queue, e)
	}
	idx.entries = entries
	lib.mu.Unlock()
	if err != nil {
		return nil, 0, err
	}

	// Only retire keys owned by this index, including interrupted writes.
	for name := range have {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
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
		if e := os.Remove(filepath.Join(idx.dir, name)); e != nil && !os.IsNotExist(e) && err == nil {
			err = e
		}
	}
	slices.SortStableFunc(queue, func(a, b imageEntry) int { return a.pages - b.pages })
	return queue, cached, err
}

// Optional cache writes never block publication of search features.
type indexPreviewWriter interface {
	RetainPreviews()
	FlushPreviews(context.Context) (int, int64, error)
}

type imageBuild struct {
	attempted, saved, bytes, cacheErrors atomic.Int64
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
	queue, cached, firstErr := lib.imageQueue(ctx)
	var build imageBuild
	var checked, failed, failedPages, completed atomic.Int64
	var firstID string
	var jobID int64
	jobs := lib.imageSearch.jobs
	if jobs != nil && (len(queue) > 0 || firstErr != nil) {
		var err error
		jobID, err = jobs.BeginImageIndex(func() scan.Progress {
			return scan.Progress{Phase: "imageIndex", Processed: int(checked.Load()), Total: len(queue), Pages: int(build.attempted.Load())}
		})
		if err != nil {
			obs.Event(ctx, "index.image_task", start, err, slog.String("stage", "start"))
		}
	}
	progress := func(name string, err error, id string) {
		obs.Event(ctx, name, start, err, slog.Int64("job_id", jobID), slog.Int("cached", cached), slog.Int("queued", len(queue)),
			slog.Int64("checked", checked.Load()), slog.Int64("pages", completed.Load()), slog.Int64("attempted_pages", build.attempted.Load()),
			slog.Int64("previews_saved", build.saved.Load()), slog.Int64("preview_bytes", build.bytes.Load()), slog.Int64("preview_errors", build.cacheErrors.Load()),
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
				report := scan.Report{Books: int(checked.Load()), Pages: int(completed.Load())}
				var failure error
				if firstErr != nil && failed.Load() == 0 {
					failure = errors.New("无法读取或维护搜图索引目录，请检查权限与可用空间")
				} else if failed.Load() > 0 {
					report.Errors = []string{fmt.Sprintf("%d 卷未能完整索引，可在以图搜漫中重试失败页", failed.Load())}
				}
				if err := jobs.FinishImageIndex(jobID, report, interrupted, failure); err != nil {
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
		start := time.Now()
		defer func() {
			n, size, err := cache.FlushPreviews(ctx)
			build.saved.Add(int64(n))
			build.bytes.Add(size)
			if err != nil && ctx.Err() == nil && build.cacheErrors.Add(1) == 1 {
				obs.Event(ctx, "cache.index_previews", start, err, slog.String("book_id", b.ID))
			}
		}()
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
			err = window.DecodePage(ctx, n, func(data []byte) error {
				var img image.Image
				var decodeErr error
				features, img, decodeErr = visual.Extract(data)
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
