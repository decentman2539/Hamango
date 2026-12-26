package catalog

import (
	"context"
	"errors"
	"image"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	obs "hamango/internal/observability"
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
	dir     string
	enabled bool
	wake    chan struct{}
	warm    chan []string
	warming PreviewWarmStatus
	entries map[string]imageEntry

	printMu    sync.Mutex // Keep on-demand writes out of the orphan sweep.
	printError sync.Once
}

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

// ConfigureImageSearch is called before serving requests. A new installation
// must not read the entire library unless explicitly enabled by an admin.
func (lib *Library) ConfigureImageSearch(dir string) {
	idx := &lib.imageSearch
	*idx = imageSearchIndex{dir: dir, wake: make(chan struct{}, 1), warm: make(chan []string, 1)}
	if dir != "" {
		start := time.Now()
		marker, err := os.Lstat(filepath.Join(dir, "enabled"))
		if err == nil && marker.Mode().IsRegular() {
			idx.enabled = true
			idx.notify()
		} else if err != nil && !os.IsNotExist(err) {
			obs.Event(context.Background(), "index.image_open", start, err)
		}
	}
}

func (idx *imageSearchIndex) notify() {
	if idx.enabled {
		select {
		case idx.wake <- struct{}{}:
		default:
		}
	}
}

// Enabling again retries failed books. Only the opt-in is tied to this
// short request; the backfill follows the server's lifetime.
func (lib *Library) EnableImageSearch(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	idx := &lib.imageSearch
	if idx.dir == "" {
		return ErrImageSearchUnavailable
	}
	if err := os.MkdirAll(idx.dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(idx.dir, "enabled")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		if err := file.Close(); err != nil {
			return err
		}
	} else if !os.IsExist(err) {
		return err
	} else if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return ErrImageSearchUnavailable
	}
	lib.mu.Lock()
	idx.enabled = true
	for id, e := range idx.entries {
		if e.partial || e.failed {
			e.retry = true
			idx.entries[id] = e
		}
	}
	idx.notify()
	lib.mu.Unlock()
	return nil
}

type imageCandidate struct {
	imageEntry
	score, position int
}

// Counts and candidates come from the same permission-filtered snapshot.
// In particular, a reader cannot see whether other libraries are pending.
func (lib *Library) imageScope(canRead func(string) bool, search bool) (ImageSearchStatus, []imageCandidate) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	idx := &lib.imageSearch
	status := ImageSearchStatus{Enabled: idx.enabled}
	var candidates []imageCandidate
	if search {
		candidates = make([]imageCandidate, 0, len(idx.entries))
	}
	for i := range lib.books {
		b := &lib.books[i]
		if !canRead(b.LibraryID) || !searchableImageBook(b) {
			continue
		}
		status.Total++
		e, ok := idx.entries[b.ID]
		if !ok || !e.current(b) {
			status.Building = idx.enabled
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
	return status, candidates
}

func (lib *Library) ImageSearchStatus(canRead func(string) bool) ImageSearchStatus {
	status, _ := lib.imageScope(canRead, false)
	return status
}

func (lib *Library) SearchImage(ctx context.Context, img image.Image, canRead func(string) bool) (ImageSearchResult, error) {
	status, files := lib.imageScope(canRead, true)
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
		b, ok := lib.Lookup(c.id)
		if !ok || !canRead(b.LibraryID) || !c.current(&b) || !searchableImageBook(&b) {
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
	return res, ctx.Err()
}

func (lib *Library) invalidateImage(e imageEntry) {
	lib.mu.Lock()
	defer lib.mu.Unlock()
	idx := &lib.imageSearch
	if item, ok := idx.entries[e.id]; ok && item.filename() == e.filename() {
		item.failed = true
		item.retry = true
		idx.entries[e.id] = item
		idx.notify()
	}
}
