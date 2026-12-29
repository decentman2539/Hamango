package catalog

import (
	"context"
	"errors"
	"image"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	obs "hamango/internal/observability"
	"hamango/internal/scan"
	"hamango/internal/visual"
)

var ErrImageSearchUnavailable = errors.New("图片搜索索引不可用")

type ImageSearchStatus struct {
	Enabled  bool `json:"enabled"`
	Building bool `json:"building"`
	Indexed  int  `json:"indexed"`
	Total    int  `json:"total"`
	Failed   int  `json:"failed"`
}

type ImageSearchResult struct {
	ImageSearchStatus
	Matches []ImageSearchMatch `json:"matches"`
}

type ImageSearchMatch struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Series string `json:"series"`
	Page   int    `json:"page"`
}

// The manifest is published under Library.mu. Feature payloads stay on disk;
// neither indexing nor a long search holds a catalog lock during file I/O.
type imageSearchIndex struct {
	dir       string
	jobs      *scan.Jobs
	libraries map[string]imageLibrary
	revision  uint64
	wake      chan struct{}
	pending   []scan.PageTask // Guarded by Library.mu, one writer drains in scan order.
	warm      chan []string
	warming   PreviewWarmStatus
	entries   map[string]imageEntry

	printMu    sync.Mutex // Keep on-demand writes out of the orphan sweep.
	printError sync.Once
}

// A non-nil map is an enabled library. The single index/preview writer
// owns at most one in-flight context per book, guarded by Library.mu.
type imageLibrary map[string]context.CancelFunc

type imageEntry struct {
	id, version, name      string
	pages                  int
	partial, failed, retry bool
}

func (e imageEntry) filename() string {
	if e.partial {
		return e.name + ".partial"
	}
	return e.name
}

func searchableImageBook(b *Book) bool {
	return b.Pages > 0 && shelfFormat(b.Source) != "epub"
}

func (e imageEntry) current(b *Book) bool {
	return e.pages == b.bodyCount() && e.version == b.CoverVersion(b.FileVersion())
}

// ConfigureImageSearch binds the rebuildable cache before serving requests.
// Library membership comes from the catalog, never from cache contents.
func (lib *Library) ConfigureImageSearch(dir string, jobs *scan.Jobs) {
	idx := &lib.imageSearch
	*idx = imageSearchIndex{dir: dir, jobs: jobs, libraries: idx.libraries, wake: make(chan struct{}, 1), warm: make(chan []string, 1)}
	if jobs != nil {
		jobs.QueuePages = func(task scan.PageTask) bool {
			lib.mu.Lock()
			defer lib.mu.Unlock()
			return lib.queueImagePages(task)
		}
	} else {
		lib.queueImagePages(scan.PageTask{Scope: scan.Scope{Kind: scan.Full}})
	}
}

// Called under Library.mu or before publication. Cancel in-flight page reads
// only for the library being disabled, including manual preview backfills.
func (idx *imageSearchIndex) setLibrary(id string, enabled bool) bool {
	current, ok := idx.libraries[id]
	if ok == enabled {
		return false
	}
	idx.revision++
	if !enabled {
		delete(idx.libraries, id)
		for _, cancel := range current {
			cancel()
		}
		return true
	}
	if idx.libraries == nil {
		idx.libraries = make(map[string]imageLibrary)
	}
	idx.libraries[id] = make(imageLibrary)
	return true
}

// The library setting is already durable. If the task store is unavailable,
// still make the published books searchable until the next directory scan.
func (lib *Library) startImageScan(source Source) {
	started := time.Now()
	if jobs := lib.imageSearch.jobs; jobs != nil {
		if err := jobs.QueueFull(source.ID, source.Name); err == nil {
			return
		} else {
			obs.Event(context.Background(), "index.image_task", started, err, slog.String("stage", "queue"), slog.String("library_id", source.ID))
		}
	}
	lib.mu.Lock()
	defer lib.mu.Unlock()
	lib.queueImagePages(scan.PageTask{
		Started: started,
		Scope:   scan.Scope{Kind: scan.Full, LibraryID: source.ID, LibraryName: source.Name},
		Report:  scan.Report{Books: lib.libraryStats[source.ID].Books},
	})
}

// Caller holds lib.mu or is still configuring the catalog. Only full
// passes reconcile existing files. Other requests carry actual changed IDs.
func (lib *Library) queueImagePages(task scan.PageTask) bool {
	idx := &lib.imageSearch
	scope := task.Scope
	if len(idx.libraries) == 0 || idx.dir == "" || scope.LibraryID != "" && idx.libraries[scope.LibraryID] == nil {
		return false
	}
	if task.Full() {
		task.Report.ImageIDs = nil
	} else {
		if task.Retry && scope.Kind == scan.Scan {
			for id, e := range idx.entries {
				if !e.failed && !e.partial {
					continue
				}
				b, ok := lib.lookup(id)
				if ok && (scope.LibraryID == "" || scope.LibraryID == b.LibraryID) && (scope.Directory == "" || inScanDirectories(b.Source, []string{scope.Directory})) {
					task.Report.ImageIDs = append(task.Report.ImageIDs, id)
				}
			}
		}
		if len(task.Report.ImageIDs) == 0 {
			return false
		}
	}
	if task.Started.IsZero() {
		task.Started = time.Now()
	}
	idx.pending = append(idx.pending, task)
	idx.signal()
	return true
}

func (idx *imageSearchIndex) signal() {
	select {
	case idx.wake <- struct{}{}:
	default:
	}
}

func (lib *Library) imageBook(id string) (Book, bool) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	b, ok := lib.lookup(id)
	return b, ok && lib.imageSearch.libraries[b.LibraryID] != nil && searchableImageBook(&b)
}

// A sample taken ahead of the page scan can supply the same source JPEG.
// Never refill a cleared cache for a volume with an existing index.
func (lib *Library) needsImagePages(b Book) bool {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	idx := &lib.imageSearch
	e, ok := idx.entries[b.ID]
	return idx.dir != "" && idx.libraries[b.LibraryID] != nil && searchableImageBook(&b) && (!ok || !e.current(&b))
}

// Both server shutdown and disabling a library must cancel a page read
// synchronously, before the worker can advance to the next page.
func (lib *Library) beginImageBook(parent context.Context, id string) (Book, context.Context, func()) {
	lib.mu.Lock()
	b, ok := lib.lookup(id)
	active := lib.imageSearch.libraries[b.LibraryID]
	if !ok || active == nil || !searchableImageBook(&b) {
		lib.mu.Unlock()
		return Book{}, nil, nil
	}
	ctx, cancel := context.WithCancel(parent)
	active[b.ID] = cancel
	lib.mu.Unlock()
	unlock, err := lib.AcquireBackgroundBook(ctx, id)
	release := func() {
		cancel()
		lib.mu.Lock()
		delete(active, id)
		lib.mu.Unlock()
		if unlock != nil {
			unlock()
		}
	}
	// The catalog may have changed while another owner was reading this book.
	current, ok := lib.imageBook(id)
	if err != nil || ctx.Err() != nil || !ok || current.LibraryID != b.LibraryID {
		release()
		return Book{}, nil, nil
	}
	return current, ctx, release
}

func (lib *Library) RetryImageSearch(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	lib.mu.Lock()
	defer lib.mu.Unlock()
	idx := &lib.imageSearch
	if idx.dir == "" || len(idx.libraries) == 0 {
		return ErrImageSearchUnavailable
	}
	var ids []string
	for id, e := range idx.entries {
		if !e.retry && (e.partial || e.failed) {
			if b, ok := lib.lookup(id); !ok || idx.libraries[b.LibraryID] == nil {
				continue
			}
			e.retry = true
			idx.entries[id] = e
			ids = append(ids, id)
		}
	}
	lib.queueImagePages(scan.PageTask{Report: scan.Report{ImageIDs: ids}})
	return nil
}

type imageCandidate struct {
	imageEntry
	score, position int
}

// Counts and candidates come from the same permission-filtered snapshot.
// In particular, a reader cannot see whether other libraries are pending.
func (lib *Library) imageScope(canRead func(string) bool, search bool) (ImageSearchStatus, []imageCandidate, uint64) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	idx := &lib.imageSearch
	var status ImageSearchStatus
	for id := range idx.libraries {
		if canRead(id) {
			status.Enabled = true
			break
		}
	}
	if !status.Enabled {
		return status, nil, idx.revision
	}
	var candidates []imageCandidate
	if search {
		candidates = make([]imageCandidate, 0, len(idx.entries))
	}
	for i := range lib.books {
		b := &lib.books[i]
		if idx.libraries[b.LibraryID] == nil || !canRead(b.LibraryID) || !searchableImageBook(b) {
			continue
		}
		status.Total++
		e, ok := idx.entries[b.ID]
		if !ok || !e.current(b) {
			status.Building = true
			continue
		}
		if e.retry {
			status.Building = true
		}
		if e.partial || e.failed {
			status.Failed++
		}
		if e.failed {
			continue
		}
		status.Indexed++
		if search {
			candidates = append(candidates, imageCandidate{imageEntry: e})
		}
	}
	return status, candidates, idx.revision
}

func (lib *Library) ImageSearchStatus(canRead func(string) bool) ImageSearchStatus {
	status, _, _ := lib.imageScope(canRead, false)
	return status
}

func (lib *Library) SearchImage(ctx context.Context, img image.Image, canRead func(string) bool) (ImageSearchResult, error) {
	status, files, revision := lib.imageScope(canRead, true)
	res := ImageSearchResult{ImageSearchStatus: status, Matches: []ImageSearchMatch{}}
	if len(files) == 0 || ctx.Err() != nil {
		return res, ctx.Err()
	}
	q := visual.NewQuery(img)
	if q.Empty() || ctx.Err() != nil {
		return res, ctx.Err()
	}
	var next, scanned, candidates atomic.Int64
	var wg sync.WaitGroup
	for range min(len(files), max(1, runtime.GOMAXPROCS(0)/2), 12) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reader := newImageSearchReader()
			defer func() {
				scanned.Add(int64(reader.scanned))
				candidates.Add(int64(reader.candidates))
			}()
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= len(files) {
					return
				}
				c := &files[i]
				err := reader.match(ctx, lib.imageSearch.dir, c, q.Candidate, q.Score)
				if err != nil && ctx.Err() == nil {
					c.failed = true
					c.score = 0
				}
			}
		}()
	}
	wg.Wait()
	obs.Note(ctx, slog.Int64("image_scanned", scanned.Load()), slog.Int64("image_candidates", candidates.Load()))
	if err := ctx.Err(); err != nil {
		return res, err
	}
	// Matching is sparse. Compact in place before ranking; most queries
	// need neither a sort over the entire library nor a second result set.
	hits := files[:0]
	for _, c := range files {
		if c.failed {
			lib.invalidateImage(c.imageEntry)
			res.Indexed--
			res.Building = true
		} else if c.score > 0 {
			hits = append(hits, c)
		}
	}
	slices.SortFunc(hits, func(a, b imageCandidate) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.id, b.id)
	})
	for _, c := range hits {
		if len(res.Matches) >= 12 || ctx.Err() != nil {
			break
		}
		b, ok := lib.imageBook(c.id)
		if !ok || !canRead(b.LibraryID) || !c.current(&b) {
			continue
		}
		if _, err := b.CheckedStamp(); err != nil {
			continue
		}
		res.Matches = append(res.Matches, ImageSearchMatch{ID: b.ID, Title: b.Title, Series: b.Series, Page: b.ads.physical(c.position)})
	}
	if status.Indexed != res.Indexed {
		obs.Note(ctx, slog.Int("index_read_failures", status.Indexed-res.Indexed))
	}
	// A scope change during a long disk search invalidates both counts and hits.
	lib.mu.RLock()
	changed := lib.imageSearch.revision != revision
	lib.mu.RUnlock()
	if changed {
		res.ImageSearchStatus = lib.ImageSearchStatus(canRead)
		res.Matches = slices.DeleteFunc(res.Matches, func(m ImageSearchMatch) bool {
			_, ok := lib.imageBook(m.ID)
			return !ok
		})
	}
	return res, ctx.Err()
}

func (lib *Library) invalidateImage(e imageEntry) {
	lib.mu.Lock()
	defer lib.mu.Unlock()
	idx := &lib.imageSearch
	if item, ok := idx.entries[e.id]; ok && !item.retry && item.filename() == e.filename() {
		item.failed = true
		item.retry = true
		idx.entries[e.id] = item
		lib.queueImagePages(scan.PageTask{Report: scan.Report{ImageIDs: []string{e.id}}})
	}
}
