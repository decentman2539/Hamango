// Package catalog maintains the searchable library snapshot.
package catalog

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"hamango/internal/archive"
	obs "hamango/internal/observability"
	"hamango/internal/scan"
)

type Book struct {
	LibraryID string   `json:"libraryId"`
	Added     int64    `json:"added"`
	Tags      []string `json:"tags"`
	Source    string   `json:"source"`
	Bytes     int64    `json:"bytes"`
	Modified  string   `json:"modified"`

	ID string `json:"id"`
	*SourceMetadata
	archive.ComicInfo
	ArchiveMetadata archive.ComicInfo `json:"archiveMetadata"`
	Edits           MetadataEdit      `json:"edits"`
	Series          string            `json:"series"`
	Pages           int               `json:"pages"`
	Path            string            `json:"-"`
	ads             *pageMask
	metadataWarning string
	digest          string
	documentID      string
	analysisVersion int
	version         scan.File
}

type Library struct {
	Scanner               scan.Walker
	BackgroundLimit       func() int // Bound before startup; reads the live image limit.
	AcquireBackgroundRead func(context.Context) (func(), error)
	BeginScan             func() func() (int, time.Duration)
	digestWake            chan struct{}
	sourceMu              sync.RWMutex
	primaryID             string
	imported              map[string]*SourceMetadata    // Loaded once, keyed by stable volume identity.
	invalidZIP            map[string]scan.File          // Previous scan, guarded by scanMu.
	restoredIndex         map[string]restoredShelfEntry // Released once the on-disk shelf index is verified current.
	startupChecked        bool                          // Guarded by scanMu; first full scan may defer large digests.
	db                    *sql.DB
	sourceReader          *sql.DB
	scanMu                sync.Mutex
	mu                    sync.RWMutex
	books                 []Book
	documents             bookRefs
	links                 bookRefs                    // Device/inode to live IDs; the key is a view of the version stamp.
	series                map[SeriesRef]seriesMembers // Immutable for SeriesLookup readers.
	libraryStats          map[string]LibraryStats
	order                 map[string][]int // Physical book slots in WalkDir order, by library.
	bookPayloadBytes      int64
	byID                  map[string]int
	fileChanges           chan map[string]struct{} // Single producer under scanMu.
	imageSearch           imageSearchIndex
	backgroundBooks       map[string]chan struct{} // Active background readers only, guarded by mu.
	comparisons           comparisonCache
	version               string
	excludedFromWorks     map[string]bool // Guarded by mu, published with the book revision.
	bookRevision          uint64          // Changes requiring full snapshot comparison.
	onBooksChanged        func(string)    // Called under mu with an edited ID or "" for a scan.
}

func (lib *Library) acquireBackgroundRead(ctx context.Context) (func(), error) {
	if lib.AcquireBackgroundRead != nil {
		return lib.AcquireBackgroundRead(ctx)
	}
	return func() {}, ctx.Err()
}

// AcquireBackgroundBook serializes cold background reads of one volume.
// Wait before opening the archive or taking a render slot. Foreground
// requests never take this lock. The next owner rechecks versions/caches.
func (lib *Library) AcquireBackgroundBook(ctx context.Context, id string) (func(), error) {
	return lib.acquireBackgroundBook(ctx, id, true)
}

func (lib *Library) acquireBackgroundBook(ctx context.Context, id string, consume bool) (func(), error) {
	for {
		lib.mu.Lock()
		if err := ctx.Err(); err != nil {
			lib.mu.Unlock()
			return nil, err
		}
		wait := lib.backgroundBooks[id]
		if wait == nil && consume {
			wait = lib.pageWait(id)
		}
		if wait == nil {
			if lib.backgroundBooks == nil {
				lib.backgroundBooks = make(map[string]chan struct{})
			}
			done := make(chan struct{})
			lib.backgroundBooks[id] = done
			lib.mu.Unlock()
			return func() {
				lib.mu.Lock()
				delete(lib.backgroundBooks, id)
				close(done)
				lib.mu.Unlock()
			}, nil
		}
		lib.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wait:
		}
	}
}

func Load(root string, db *sql.DB) (*Library, error) {
	lib, _, err := LoadWithReport(root, db)
	return lib, err
}

func LoadWithReport(root string, db *sql.DB) (*Library, scan.Report, error) {
	lib, err := Open(root, db)
	if err != nil {
		return nil, scan.Report{}, err
	}
	report, err := lib.Refresh()
	return lib, report, err
}

// Open initializes the catalog and restores its index before scanning the files.
func Open(root string, db *sql.DB) (*Library, error) {
	return OpenWithReader(root, db, db)
}

// OpenWithReader allows the server to look up the committed library scope
// through its WAL reader while a scan owns the write connection.
func OpenWithReader(root string, db, reads *sql.DB) (*Library, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	var needsVolumeKey bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('shelf')) AND NOT EXISTS(SELECT 1 FROM pragma_table_info('shelf') WHERE name='volume_key')").Scan(&needsVolumeKey); err != nil {
		return nil, err
	}
	if needsVolumeKey {
		if _, err := db.Exec("ALTER TABLE shelf ADD COLUMN volume_key TEXT"); err != nil {
			return nil, err
		}
	}
	var needsWriterKey bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('shelf')) AND NOT EXISTS(SELECT 1 FROM pragma_table_info('shelf') WHERE name='writer_key')").Scan(&needsWriterKey); err != nil {
		return nil, err
	}
	if needsWriterKey {
		if _, err := db.Exec("ALTER TABLE shelf ADD COLUMN writer_key TEXT NOT NULL DEFAULT ''"); err != nil {
			return nil, err
		}
	}
	if err := initializeShelf(db); err != nil {
		return nil, err
	}
	_, err = db.Exec(analysisSchema +
		"CREATE TABLE IF NOT EXISTS removed_books(book_id TEXT PRIMARY KEY) WITHOUT ROWID; " +
		"CREATE TABLE IF NOT EXISTS discovery(book_id TEXT PRIMARY KEY, added INTEGER NOT NULL) WITHOUT ROWID; " +
		"CREATE INDEX IF NOT EXISTS discovery_recent ON discovery(added DESC); " +
		"CREATE TABLE IF NOT EXISTS metadata_edits(book_id TEXT PRIMARY KEY,fields TEXT NOT NULL) WITHOUT ROWID")
	if err != nil {
		return nil, err
	}
	if err := initCrossPages(db); err != nil {
		return nil, err
	}
	var hasReleaseDate bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('shelf') WHERE name='release_date')").Scan(&hasReleaseDate); err != nil {
		return nil, err
	}
	if !hasReleaseDate {
		if _, err := db.Exec("ALTER TABLE shelf ADD COLUMN release_date TEXT NOT NULL DEFAULT ''"); err != nil {
			return nil, err
		}
	}

	if _, err := db.Exec("CREATE INDEX IF NOT EXISTS shelf_release_years ON shelf(library_id,series,release_date) WHERE release_date<>''"); err != nil {
		return nil, err
	}
	primary, err := openPrimaryLibrary(db, root)
	if err != nil {
		return nil, err
	}
	lib := &Library{db: db, sourceReader: reads, primaryID: primary, excludedFromWorks: make(map[string]bool), digestWake: make(chan struct{}, 1)}
	sources, err := lib.Sources()
	if err != nil {
		return nil, err
	}
	for _, source := range sources {
		lib.setWorkParticipation(source)
		lib.imageSearch.setLibrary(source)
	}
	if lib.imported, err = readSourceMetadata(db); err != nil {
		return nil, err
	}
	restoreStart := time.Now()
	err = lib.restoreAnalysis()
	obs.Event(context.Background(), "catalog.restore", restoreStart, err, slog.Int("books", len(lib.books)))
	if err != nil {
		return nil, err
	}
	if err := lib.restoreAdPages(); err != nil {
		return nil, err
	}
	edits, err := lib.readEdits()
	if err != nil {
		return nil, err
	}
	for i := range lib.books {
		lib.books[i].SourceMetadata = lib.imported[lib.books[i].ID]
		lib.books[i].apply(edits[lib.books[i].ID])
	}
	if err := lib.backfillCreatorIndex(); err != nil {
		return nil, err
	}
	if lib.restoredIndex != nil {
		stale := false
		for i := range lib.books {
			b := &lib.books[i]
			indexed, ok := lib.restoredIndex[b.ID]
			if !ok || b.analysisVersion == 0 ||
				indexed.search != searchText(*b) ||
				indexed.volumeKey != volumeKey(b.Number) ||
				indexed.writerKey != writerKey(b.Writer) ||
				indexed.releaseDate != b.ReleaseDate {
				stale = true
				break
			}
		}
		if !stale {
			lib.restoredIndex = nil
		}
	}
	lib.publishBooks(lib.books, lib.byID, false)
	return lib, nil
}

// StartupSnapshotReady checks restored paths before the server starts.
func (lib *Library) StartupSnapshotReady() (bool, error) {
	sources, err := lib.Sources()
	if err != nil {
		return false, err
	}
	roots := make(map[string]string, len(sources))
	for _, source := range sources {
		roots[source.ID] = source.Path
	}
	for _, book := range lib.books {
		root := roots[book.LibraryID]
		if root == "" || !filepath.IsLocal(book.Source) || book.Source == "." ||
			book.Path != filepath.Join(root, book.Source) || book.analysisVersion == 0 {
			return false, nil
		}
	}
	return true, nil
}

// Version identifies the published scan snapshot, including across restarts.
func (lib *Library) Version() string {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	return lib.version
}

func (lib *Library) Refresh() (scan.Report, error) {
	return lib.Scan(false)
}

func (lib *Library) Scan(retryFailed bool) (scan.Report, error) {
	return lib.ScanLibrary("", retryFailed)
}

func (lib *Library) ScanLibrary(libraryID string, retryFailed bool) (scan.Report, error) {
	return lib.ScanLibraryWithProgress(context.Background(), libraryID, retryFailed, nil)
}

func (lib *Library) ScanLibraryWithProgress(ctx context.Context, libraryID string, retryFailed bool, update func(scan.Progress), directories ...string) (scan.Report, error) {
	return lib.scanLibrary(ctx, libraryID, retryFailed, false, update, nil, directories...)
}

func (lib *Library) DeepScanLibrary(ctx context.Context, libraryID string) (scan.Report, error) {
	return lib.scanLibrary(ctx, libraryID, true, true, nil, nil)
}

// ScanChanges reconciles event paths through the same identity and publication
// pipeline as a manual scan, without opening unaffected directories.
func (lib *Library) ScanChanges(ctx context.Context, libraryID string, update func(scan.Progress), paths []string) (scan.Report, error) {
	changes, err := scan.ChangedPaths(paths)
	if err != nil {
		return scan.Report{}, err
	}
	return lib.scanLibrary(ctx, libraryID, false, false, update, &scanTarget{changes: changes})
}

func (lib *Library) scanLibrary(ctx context.Context, libraryID string, retryFailed, force bool, update func(scan.Progress), target *scanTarget, directories ...string) (scan.Report, error) {
	if (len(directories) > 0 || target != nil) && libraryID == "" {
		return scan.Report{}, errors.New("目录扫描须指定书库")
	}
	for _, dir := range directories {
		if !fs.ValidPath(dir) {
			return scan.Report{}, fmt.Errorf("无效的扫描目录: %q", dir)
		}
	}
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	sources, err := lib.Sources()
	if err != nil {
		return scan.Report{}, err
	}
	if libraryID != "" {
		for _, source := range sources {
			if source.ID == libraryID {
				return lib.refresh(ctx, []Source{source}, retryFailed, force, true, target, update, directories...)
			}
		}
		return scan.Report{}, sql.ErrNoRows
	}
	return lib.refresh(ctx, sources, retryFailed, force, false, nil, update)
}

func inScanDirectories(path string, directories []string) bool {
	for _, dir := range directories {
		if dir == "." || strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

type scanTarget struct {
	changes   scan.Changes
	restoreID string
	validate  func([]Book) error
}

func (lib *Library) refresh(ctx context.Context, sources []Source, retryFailed, force, scoped bool, target *scanTarget, update func(scan.Progress), directories ...string) (report scan.Report, resultErr error) {
	var endScan func() (int, time.Duration)
	if lib.BeginScan != nil {
		endScan = lib.BeginScan()
	}
	started := time.Now()
	var analysis scanAnalysis
	report = scan.Report{RunID: strconv.FormatInt(started.UnixNano(), 36), Errors: []string{}, OpenReasons: make(map[string]int)}
	defer func() {
		var pauses int
		var wait time.Duration
		if endScan != nil {
			pauses, wait = endScan()
		}
		obs.Event(context.Background(), "scan.catalog", started, resultErr, slog.String("run_id", report.RunID), slog.Int64("archive_read_bytes", analysis.readBytes), slog.Int("external_pdfs", analysis.externalPDFs),
			slog.Int("io_pauses", pauses), slog.Int64("io_pause_ms", wait.Milliseconds()),
			slog.Int("libraries", len(sources)), slog.Int("books", report.Books), slog.Int("opened", report.Opened), slog.Int("warnings", len(report.Errors)))
	}()
	var edits map[string]MetadataEdit
	var excluded map[volumePath]string
	var restoreID string
	var changes scan.Changes
	if target != nil {
		restoreID = target.restoreID
		changes = target.changes
	}
	partial := len(directories) > 0 || changes != nil
	selected := func(name string) bool {
		if changes != nil {
			return changes.Includes(name)
		}
		return inScanDirectories(name, directories)
	}
	// A fresh library has no missing identities to reconcile. Its first
	// batches are safe to commit before later directories have been read.
	fresh := false
	if !partial && target == nil && !force && len(sources) == 1 && (scoped || update != nil) &&
		lib.libraryStats[sources[0].ID].Books == 0 && (lib.restoredIndex == nil || len(lib.books) == 0) {
		if err := lib.db.QueryRow("SELECT NOT EXISTS(SELECT 1 FROM volume_identity WHERE library_id=?)", sources[0].ID).Scan(&fresh); err != nil {
			return report, err
		}
	}
	if !fresh {
		removed, err := lib.RemovedBooks(ctx, "")
		if err != nil {
			return report, err
		}
		if len(removed) > 0 {
			excluded = make(map[volumePath]string, len(removed))
			for _, item := range removed {
				excluded[volumePath{item.LibraryID, item.Source}] = item.ID
			}
		}
		edits, err = lib.readEdits()
		if err != nil {
			return report, err
		}
	}
	books := []Book{}
	invalidZIP := make(map[string]scan.File)
	if scoped {
		for path, version := range lib.invalidZIP {
			if !slices.ContainsFunc(sources, func(source Source) bool {
				if !containsLibraryPath(source.Path, path) {
					return false
				}
				if !partial {
					return true
				}
				rel, err := filepath.Rel(source.Path, path)
				return err == nil && selected(filepath.ToSlash(rel))
			}) {
				invalidZIP[path] = version
			}
		}
	}
	var primaryScanErr error
	var readableSource bool
	// Reconcile a warm scan against the published path order. Startup,
	// imports, explicit restores and forced analysis still need a full pass.
	delta := !force && (target == nil || changes != nil) && lib.order != nil && lib.restoredIndex == nil
	commit := scanCommit{previous: lib.byID, runID: report.RunID, restoreID: restoreID}
	var previousPaths map[volumePath]int
	if delta {
		commit.previous = make(map[string]int)
		previousPaths = make(map[volumePath]int)
	}
	startup := update != nil && !scoped && !force && !lib.startupChecked
	walker := lib.Scanner.WithContext(ctx)
	analysis = scanAnalysis{
		ctx: ctx,
		lib: lib, report: &report, retryFailed: retryFailed, force: force, scoped: scoped,
		excluded: excluded, restoreID: restoreID, invalidZIP: invalidZIP, digests: make(map[string]archiveIDs),
	}
	analysis.observe = func(elapsed time.Duration, n int) {
		analysis.readBytes += int64(n)
		if walker.ObserveIO != nil {
			walker.ObserveIO(elapsed, n)
		}
	}
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		previousCount := lib.libraryStats[source.ID].Books
		if update != nil {
			update(scan.Progress{Phase: "directories", LibraryName: source.Name})
		}
		walkStart := time.Now()
		if fresh && update != nil {
			err := analysis.importFresh(source, update)
			if err == nil {
				lib.invalidZIP = invalidZIP
				lib.restoredIndex = nil
			}
			return report, err
		}
		var files []scan.File
		var count int
		var err error
		if changes != nil {
			files, count, err = lib.filesChanged(walker, source, changes)
		} else if !partial {
			files, count, err = walker.FilesInDirectory(source.Path, ".", previousCount)
		} else {
			visited := make(map[string]bool)
			for _, dir := range directories {
				if visited[dir] {
					continue
				}
				visited[dir] = true
				if inScanDirectories(dir, directories) && dir != "." {
					continue
				}
				found, n, walkErr := walker.FilesInDirectory(source.Path, dir, 0)
				count += n
				if walkErr != nil {
					err = walkErr
					break
				}
				files = append(files, found...)
			}
		}
		obs.Event(context.Background(), "scan.walk", walkStart, err, slog.String("run_id", report.RunID), slog.String("library_id", source.ID), slog.Int("directories", count), slog.Int("files", len(files)), slog.Int("changed_paths", len(changes)))
		report.Directories += count
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if err != nil {
			report.WalkFailed = true
			if partial {
				return report, err
			}
			// A failed walk cannot establish which files have changed or disappeared.
			for path, version := range lib.invalidZIP {
				if containsLibraryPath(source.Path, path) {
					invalidZIP[path] = version
				}
			}
			retained := 0
			prefix := scanRootPrefix(source.Path)
			for _, slot := range lib.order[source.ID] {
				b := &lib.books[slot]
				if !b.underRoot(prefix) {
					if delta {
						commit.previous[b.ID] = slot
					}
					continue
				}
				retained++
				if !delta {
					books = append(books, *b)
				}
			}
			if source.Primary && retained == 0 {
				primaryScanErr = err
			}
			if delta {
				report.Books += retained
			}
			report.Errors = append(report.Errors, fmt.Sprintf("%s：扫描失败，保留 %d 卷已有书目。%v", source.Name, retained, err))
			continue
		}
		readableSource = true
		if len(excluded) > 0 {
			files = slices.DeleteFunc(files, func(f scan.File) bool {
				id := excluded[volumePath{source.ID, f.Relative}]
				return id != "" && id != restoreID
			})
		}
		if delta {
			previous := lib.selectedSlots(lib.order[source.ID], changes, directories)
			if partial {
				slices.SortFunc(files, func(a, b scan.File) int { return compareScanPaths(a.Relative, b.Relative) })
			}
			total := len(files)
			files = lib.scanDifferences(source, previous, files, edits, commit.previous, previousPaths)
			report.Books += total - len(files)
			if len(files) == 0 {
				continue
			}
		} else if previousPaths == nil {
			previousPaths = make(map[volumePath]int, len(lib.books))
			for i, b := range lib.books {
				previousPaths[volumePath{b.LibraryID, b.Source}] = i
			}
		}
		books = slices.Grow(books, len(files))
		deferNew := false
		if startup {
			if delta && len(commit.previous) == 0 && len(files) >= 16 {
				deferNew, err = lib.canDeferDigests(source, files, previousPaths, 0)
			} else if !delta && len(files)-previousCount >= 16 {
				deferNew, err = lib.canDeferDigests(source, files, previousPaths, previousCount)
			}
			if err != nil {
				return report, err
			}
		}
		analysis.previous = previousPaths
		before := analysis.deferred
		for i, file := range files {
			if err := ctx.Err(); err != nil {
				return report, err
			}
			if update != nil {
				update(scan.Progress{Phase: "archives", LibraryName: source.Name, Processed: i, Total: len(files)})
			}
			if book, ok := analysis.read(source, file, deferNew); ok {
				books = append(books, book)
			}
		}
		deferred := analysis.deferred - before
		if deferred > 0 {
			obs.Event(context.Background(), "scan.deferred", walkStart, nil, slog.String("run_id", report.RunID),
				slog.String("library_id", source.ID), slog.Int("pending", deferred))
		}
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if primaryScanErr != nil && !readableSource && len(books)+report.Books == 0 {
		return report, primaryScanErr
	}
	if delta && len(commit.previous) == 0 && len(books) == 0 {
		lib.invalidZIP = invalidZIP
		if startup {
			lib.startupChecked = true
		}
		return report, nil
	}
	if update != nil {
		update(scan.Progress{Phase: "commit"})
	}
	bookCount := len(books)
	if partial && !delta {
		books = slices.Grow(books, len(lib.books))
		for _, book := range lib.books {
			if book.LibraryID != sources[0].ID || !selected(book.Source) {
				books = append(books, book)
			}
		}
		slices.SortFunc(books, compareScanBooks)
	}
	upgrade, err := lib.legacyMoves(ctx, books, commit.previous, analysis.observe)
	if err != nil {
		return report, err
	}
	if err := lib.assignIdentities(books, edits, commit); err != nil {
		return report, err
	}
	analysis.reuseDeferredMetadata(books)
	for i, key := range upgrade {
		books[i].digest = key
	}
	if scoped && !partial && !delta {
		for _, book := range lib.books {
			if !slices.ContainsFunc(sources, func(source Source) bool { return book.LibraryID == source.ID }) {
				books = append(books, book)
			}
		}
		slices.SortStableFunc(books, func(a, b Book) int { return cmp.Compare(a.LibraryID, b.LibraryID) })
	}
	byID := make(map[string]int, len(books))
	for i, b := range books {
		byID[b.ID] = i
	}
	if target != nil && target.validate != nil {
		if err := target.validate(books); err != nil {
			return report, err
		}
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if err := lib.recordDiscoveries(books, byID, commit); err != nil {
		return report, err
	}
	if startup {
		lib.startupChecked = true
	}
	lib.invalidZIP = invalidZIP
	// No surviving slot needs to be patched if the entire shelf vanished.
	// Let a full publication release the old maps and their capacity.
	if delta && (len(books) > 0 || len(commit.previous) < len(lib.books)) {
		report.ImageIDs = lib.publishDelta(books, byID, commit.previous)
	} else {
		report.ImageIDs = lib.publishBooks(books, byID, false)
	}
	report.Books += len(books)
	if scoped && !delta {
		report.Books = bookCount
	}
	// Direct imports and restores have no directory job to carry the page stage.
	if update == nil && !force && lib.imageSearch.jobs != nil {
		var scope scan.Scope
		if len(sources) == 1 {
			scope.LibraryID, scope.LibraryName = sources[0].ID, sources[0].Name
		}
		lib.mu.Lock()
		lib.queueImagePages(scan.PageTask{Started: started, Scope: scope, Report: report})
		lib.mu.Unlock()
	}
	return report, nil
}

// publishBooks requires scanMu.
func (lib *Library) publishBooks(books []Book, byID map[string]int, sourcesChanged bool) []string {
	if len(books) == 0 {
		books = nil // Do not retain the previous scan's allocation on an empty shelf.
	}
	documents, series, totals := lib.documents, lib.series, lib.libraryStats
	links := lib.links
	order := lib.order
	if lib.order == nil || !sameIndexEntries(lib.books, books) {
		documents, links = newBookRefs(), newBookRefs()
		series = make(map[SeriesRef]seriesMembers)
		totals = make(map[string]LibraryStats)
		for i := range books {
			book := &books[i]
			stats := totals[book.LibraryID]
			stats.adjust(book, series, 1)
			totals[book.LibraryID] = stats
			links.add(archive.LinkKey(book.version.Stamp), book.ID)
			if book.documentID != "" {
				documents.add(book.documentID, book.ID)
			}
		}
		order = scanOrder(books, totals)
	}
	changed := lib.Version() == "" || sourcesChanged || !reflect.DeepEqual(lib.books, books)
	var notify scanNotifications
	var bookPayloadBytes int64
	if changed {
		for i := range books {
			bookPayloadBytes += books[i].payloadBytes()
			notify.observe(lib, &books[i])
		}
	}
	lib.mu.Lock()
	if changed {
		if lib.imageSearch.dir != "" {
			// Removed volumes will never reach the writer's completion path.
			for libraryID, library := range lib.imageSearch.libraries {
				for id := range library.planned {
					if i, ok := byID[id]; !ok || books[i].LibraryID != libraryID || !searchableImageBook(&books[i]) {
						library.ready(id)
					}
				}
			}
		}
		lib.bookPayloadBytes = bookPayloadBytes
	}
	lib.series = series
	lib.libraryStats = totals
	lib.order = order
	lib.documents = documents
	lib.links = links
	lib.books, lib.byID = books, byID
	if changed {
		notify.publish(lib, nil, sourcesChanged)
	}
	lib.mu.Unlock()
	return notify.send(lib)
}

// FileChanges provides a single consumer with initial IDs and coalesced changes.
// The consumer uses Lookup for the latest version, including removals.
func (lib *Library) FileChanges() <-chan map[string]struct{} {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	if lib.fileChanges == nil {
		lib.queueWarm("")
	}
	return lib.fileChanges
}

// QueueCoverWarm coalesces manual requests with the scan worker's pending IDs.
func (lib *Library) QueueCoverWarm(library string) error {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	if err := lib.checkWarmScope(library); err != nil {
		return err
	}
	lib.queueWarm(library)
	return nil
}

func (lib *Library) checkWarmScope(library string) error {
	if library == "" {
		return nil
	}
	var id string
	return lib.sourceReader.QueryRow("SELECT id FROM library_roots WHERE id=?", library).Scan(&id)
}

// All producers hold scanMu. A manual request can race the initial subscription.
func (lib *Library) queueWarm(library string) {
	if lib.fileChanges == nil {
		lib.fileChanges = make(chan map[string]struct{}, 1)
		library = ""
	}
	pending := lib.pendingChanges()
	for i := range lib.books {
		b := &lib.books[i]
		if library == "" || b.LibraryID == library {
			pending[b.ID] = struct{}{}
		}
	}
	if len(pending) > 0 {
		lib.fileChanges <- pending
	}
}

func (lib *Library) pendingChanges() map[string]struct{} {
	select {
	case pending := <-lib.fileChanges:
		return pending
	default:
		return make(map[string]struct{})
	}
}

// Both root and relative names were cleaned by source registration and
// traversal. Compare their components without rebuilding every absolute path.
func scanRootPrefix(root string) string {
	root = filepath.Clean(root)
	if root == "." {
		return ""
	}
	if !os.IsPathSeparator(root[len(root)-1]) {
		root += string(filepath.Separator)
	}
	return root
}

func (b *Book) underRoot(prefix string) bool {
	name, ok := strings.CutPrefix(b.Path, prefix)
	return ok && b.Source != "" && name == filepath.FromSlash(b.Source)
}

// Merge the ordered old paths and the walk in place. Keep only files
// requiring work; missing and replaced IDs remain eligible for moves.
func (lib *Library) scanDifferences(source Source, slots []int, files []scan.File, edits map[string]MetadataEdit, previous map[string]int, paths map[volumePath]int) []scan.File {
	prefix := scanRootPrefix(source.Path)
	changed := files[:0]
	for len(slots) > 0 && len(files) > 0 {
		slot := slots[0]
		b, f := &lib.books[slot], files[0]
		order := 0
		if b.Source != f.Relative {
			order = compareScanPaths(b.Source, f.Relative)
		}
		if order >= 0 {
			files = files[1:]
		}
		if order <= 0 {
			slots = slots[1:]
		}
		if order == 0 {
			f.Modified = f.Modified.UTC()
			edit := edits[b.ID]
			if b.version == f && b.underRoot(prefix) && b.metadataWarning == "" &&
				(b.documentID != "" || b.digest == "") && b.analysisVersion == archive.AnalysisVersion(b.Path) &&
				(edit == b.Edits || reflect.DeepEqual(edit, b.Edits)) {
				continue
			}
			paths[volumePath{source.ID, b.Source}] = slot
		}
		if order <= 0 {
			previous[b.ID] = slot
		}
		if order >= 0 {
			changed = append(changed, f)
		}
	}
	for _, slot := range slots {
		previous[lib.books[slot].ID] = slot
	}
	return append(changed, files...)
}

// The indexes are immutable once published. Compare the fields they reference
// so a rescan can reuse them even when other book metadata changed.
func sameIndexEntries(previous, next []Book) bool {
	if len(previous) != len(next) {
		return false
	}
	for i := range next {
		a, b := &previous[i], &next[i]
		if a.ID != b.ID || a.LibraryID != b.LibraryID || a.Series != b.Series || a.documentID != b.documentID ||
			a.Bytes != b.Bytes || a.Pages != b.Pages || a.Source != b.Source || archive.LinkKey(a.version.Stamp) != archive.LinkKey(b.version.Stamp) {
			return false
		}
	}
	return true
}

func StampedVersion(analysis int, stamp string) string {
	return fmt.Sprintf("%d-%s", analysis, stamp)
}

func (b Book) FileVersion() string {
	if b.version.Stamp != "" {
		return StampedVersion(b.analysisVersion, b.version.Stamp)
	}
	return fmt.Sprintf("%d-%d-%d", b.analysisVersion, b.Bytes, b.version.Modified.UnixNano())
}

// SeriesLookup checks membership against one completed scan.
func (lib *Library) SeriesLookup() func(SeriesRef) bool {
	lib.mu.RLock()
	series := lib.series
	lib.mu.RUnlock()
	return func(ref SeriesRef) bool {
		_, known := series[ref]
		return known
	}
}

func (lib *Library) List() []Book {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	if lib.order == nil {
		return append([]Book{}, lib.books...)
	}
	// Slots are compacted on deletion. Expose a stable library and path
	// order to CBL imports even when a different library filled the gap.
	ids := make([]string, 0, len(lib.order))
	for id := range lib.order {
		if id != lib.primaryID {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	out := make([]Book, 0, len(lib.books))
	add := func(id string) {
		for _, slot := range lib.order[id] {
			out = append(out, lib.books[slot])
		}
	}
	add(lib.primaryID)
	for _, id := range ids {
		add(id)
	}
	return out
}

func (lib *Library) Lookup(id string) (Book, bool) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	return lib.lookup(id)
}

// lookup requires a stable snapshot or the read lock.
func (lib *Library) lookup(id string) (Book, bool) {
	i, ok := lib.byID[id]
	if !ok {
		return Book{}, false
	}
	return lib.books[i], true
}

// scanWrite prepares a statement when the scan first has a row to write.
// The transaction closes the statement on commit or rollback.
type scanWrite struct {
	query string
	stmt  *sql.Stmt
}

func (w *scanWrite) exec(tx *sql.Tx, args ...any) (sql.Result, error) {
	if w.stmt == nil {
		stmt, err := tx.Prepare(w.query)
		if err != nil {
			return nil, err
		}
		w.stmt = stmt
	}
	return w.stmt.Exec(args...)
}

// previous is the exhaustive set of online IDs in the scan scope. Only
// those IDs can be moved or removed by this commit. A fresh import or a
// first-scan checkpoint starts with an empty set.
type scanCommit struct {
	previous         map[string]int
	runID, restoreID string
}

func (lib *Library) recordDiscoveries(books []Book, byID map[string]int, scope scanCommit) (resultErr error) {
	started := time.Now()
	indexed, removed := 0, 0
	defer func() {
		obs.Event(context.Background(), "index.shelf", started, resultErr, slog.String("run_id", scope.runID), slog.Int("books", len(books)), slog.Int("indexed", indexed), slog.Int("removed", removed))
	}()
	tx, err := lib.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// First-scan checkpoints contain only the new suffix, with fresh IDs.
	if scope.previous != nil {
		if err := restoreAds(tx, books, byID); err != nil {
			return err
		}
	}
	if restoreID := scope.restoreID; restoreID != "" {
		if _, err := tx.Exec("DELETE FROM removed_books WHERE book_id=?", restoreID); err != nil {
			return err
		}
	}
	analysisWrite := scanWrite{query: analysisWriteSQL}
	discoveryWrite := scanWrite{query: "INSERT OR IGNORE INTO discovery(book_id,added) VALUES(?,?)"}
	indexWriter := newBookIndexWriter()
	added := time.Now().UnixMilli()
	for id, slot := range scope.previous {
		if _, exists := byID[id]; !exists {
			removed++
			if b := &lib.books[slot]; len(b.digest) == 64 && fastIdentity(b.Source, b.Bytes) {
				if _, err := tx.Exec("UPDATE volume_identity SET offline_bytes=?,offline_doc=? WHERE id=?", b.Bytes, b.documentID, id); err != nil {
					return err
				}
			}
			if err := removeOnlineBook(tx, id); err != nil {
				return err
			}
		}
	}
	if err := lib.writeScanIdentities(tx, books); err != nil {
		return err
	}
	for i := range books {
		book := &books[i]
		index, exists := lib.byID[book.ID]
		var old *Book
		if exists {
			old = &lib.books[index]
		}
		if old == nil || old.analysisVersion != book.analysisVersion || old.version != book.version || old.Path != book.Path || old.documentID != book.documentID || old.metadataWarning != book.metadataWarning || old.ArchiveMetadata != book.ArchiveMetadata {
			if err := cacheAnalysis(tx, &analysisWrite, *book); err != nil {
				return err
			}
			indexed++
			if err := indexWriter.queueBook(tx, *book); err != nil {
				return err
			}
		}
		if indexed, restored := lib.restoredIndex[book.ID]; restored {
			search, key, writer := searchText(*book), volumeKey(book.Number), writerKey(book.Writer)
			if indexed.search != search || indexed.volumeKey != key || indexed.writerKey != writer || indexed.releaseDate != book.ReleaseDate {
				if _, err := tx.Exec("UPDATE shelf SET search=?,volume_key=?,writer_key=?,release_date=? WHERE id=? AND (search<>? OR volume_key IS NOT ? OR writer_key<>? OR release_date<>?)", search, key, writer, book.ReleaseDate, book.ID, search, key, writer, book.ReleaseDate); err != nil {
					return err
				}
			}
		}
		if book.Added != 0 {
			continue
		}
		result, err := discoveryWrite.exec(tx, book.ID, added)
		if err != nil {
			return err
		}
		inserted, err := result.RowsAffected()
		if err != nil {
			return err
		}
		discoveredAt := added
		if inserted == 0 {
			if err := tx.QueryRow("SELECT added FROM discovery WHERE book_id=?", book.ID).Scan(&discoveredAt); err != nil {
				return err
			}
		}
		books[i].Added = discoveredAt
	}
	if err := indexWriter.flush(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	lib.restoredIndex = nil
	return nil
}

var ErrAmbiguousDocument = errors.New("多个卷册具有相同文档标识")

func (lib *Library) DocumentBook(hash string, canRead func(string) bool) (Book, error) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	var match *Book
	for _, id := range lib.documents.ids(hash) {
		book := &lib.books[lib.byID[id]]
		if !canRead(book.LibraryID) {
			continue
		}
		if match != nil {
			return Book{}, ErrAmbiguousDocument
		}
		match = book
	}
	if match == nil {
		return Book{}, sql.ErrNoRows
	}
	return *match, nil
}
