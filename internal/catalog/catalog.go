// Package catalog maintains the searchable library snapshot.
package catalog

import (
	"archive/zip"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mangagopher/internal/archive"
	"mangagopher/internal/scan"
)

type Book struct {
	LibraryID int64    `json:"libraryId"`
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
	metadataWarning string
	digest          string
	documentID      string
	analysisVersion int
	version         scan.File
}

type Library struct {
	imported      map[string]*SourceMetadata    // Loaded once, keyed by stable volume identity.
	invalidZIP    map[string]scan.File          // Previous scan, guarded by scanMu.
	restoredIndex map[string]restoredShelfEntry // Released after the startup scan reconciles the on-disk index.
	db            *sql.DB
	scanMu        sync.Mutex
	mu            sync.RWMutex
	books         []Book
	duplicates    []DuplicateGroup
	documents     map[string][]string
	series        map[SeriesRef]bool
	byID          map[string]int
	fileChanges   chan map[string]struct{} // Single producer under scanMu.
	version       string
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
	_, err = db.Exec(analysisSchema + "CREATE TABLE IF NOT EXISTS discovery(book_id TEXT PRIMARY KEY, added INTEGER NOT NULL) WITHOUT ROWID; CREATE TABLE IF NOT EXISTS library_roots(id INTEGER PRIMARY KEY,name TEXT NOT NULL UNIQUE,path TEXT NOT NULL UNIQUE); CREATE TABLE IF NOT EXISTS metadata_edits(book_id TEXT PRIMARY KEY,fields TEXT NOT NULL) WITHOUT ROWID")
	if err != nil {
		return nil, err
	}
	var hasScanHours bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('library_roots') WHERE name='scan_hours')").Scan(&hasScanHours); err != nil {
		return nil, err
	}
	if !hasScanHours {
		if _, err := db.Exec("ALTER TABLE library_roots ADD COLUMN scan_hours INTEGER NOT NULL DEFAULT 0 CHECK(scan_hours IN (0,1,24,168))"); err != nil {
			return nil, err
		}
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

	_, err = db.Exec("INSERT INTO library_roots(id,name,path) VALUES(1,'我的书库',?) ON CONFLICT(id) DO UPDATE SET path=excluded.path WHERE path<>excluded.path", root)
	if err != nil {
		return nil, err
	}
	if err := initializeLibraryIDs(db); err != nil {
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS library_id_sequence(singleton INTEGER PRIMARY KEY CHECK(singleton=1), last_id INTEGER NOT NULL);
 INSERT INTO library_id_sequence(singleton,last_id) SELECT 1,MAX(id) FROM library_roots WHERE true
 ON CONFLICT(singleton) DO UPDATE SET last_id=MAX(last_id,excluded.last_id)`); err != nil {
		return nil, err
	}
	lib := &Library{db: db}
	if lib.imported, err = readSourceMetadata(db); err != nil {
		return nil, err
	}
	if err := lib.restoreAnalysis(); err != nil {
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
	lib.publishBooks(lib.books, lib.byID, false)
	return lib, nil
}

// StartupSnapshotReady checks restored paths before the server starts.
func (lib *Library) StartupSnapshotReady() (bool, error) {
	sources, err := lib.Sources()
	if err != nil {
		return false, err
	}
	roots := make(map[int64]string, len(sources))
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
	return lib.ScanLibrary(0, retryFailed)
}

func (lib *Library) ScanLibrary(libraryID int64, retryFailed bool) (scan.Report, error) {
	return lib.ScanLibraryWithProgress(libraryID, retryFailed, nil)
}

func (lib *Library) ScanLibraryWithProgress(libraryID int64, retryFailed bool, update func(scan.Progress)) (scan.Report, error) {
	return lib.scanLibrary(libraryID, retryFailed, false, update)
}

func (lib *Library) DeepScanLibrary(libraryID int64) (scan.Report, error) {
	return lib.scanLibrary(libraryID, true, true, nil)
}

func (lib *Library) scanLibrary(libraryID int64, retryFailed, force bool, update func(scan.Progress)) (scan.Report, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	sources, err := lib.Sources()
	if err != nil {
		return scan.Report{}, err
	}
	if libraryID != 0 {
		for _, source := range sources {
			if source.ID == libraryID {
				return lib.refresh([]Source{source}, retryFailed, force, nil, true, nil, update)
			}
		}
		return scan.Report{}, sql.ErrNoRows
	}
	return lib.refresh(sources, retryFailed, force, nil, false, nil, update)
}

// ScanDirectories reconciles a batch of relative directory trees in one library.
func (lib *Library) ScanDirectories(libraryID int64, directories []string) (scan.Report, error) {
	if len(directories) == 0 {
		return scan.Report{}, errors.New("缺少扫描目录")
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
	for _, source := range sources {
		if source.ID == libraryID {
			return lib.refresh([]Source{source}, false, false, nil, true, nil, nil, directories...)
		}
	}
	return scan.Report{}, sql.ErrNoRows
}

func inScanDirectories(path string, directories []string) bool {
	for _, dir := range directories {
		if dir == "." || strings.HasPrefix(path, dir+"/") {
			return true
		}
	}
	return false
}

func (lib *Library) refresh(sources []Source, retryFailed, force bool, newSource *Source, scoped bool, validate func([]Book) error, update func(scan.Progress), directories ...string) (scan.Report, error) {
	report := scan.Report{Errors: []string{}, OpenReasons: make(map[string]int)}
	var edits map[string]MetadataEdit
	if newSource == nil {
		var err error
		edits, err = lib.readEdits()
		if err != nil {
			return report, err
		}
	}
	checkpoint := 0
	if update != nil && !scoped && newSource == nil && len(sources) == 1 && len(lib.books) == 0 {
		var hasHistory bool
		if err := lib.db.QueryRow("SELECT EXISTS(SELECT 1 FROM volume_identity)").Scan(&hasHistory); err != nil {
			return report, err
		}
		if !hasHistory {
			checkpoint = 1
		}
	}
	books := []Book{}
	if len(directories) != 0 {
		books = make([]Book, 0, len(lib.books)+min(24, len(lib.books)))
	}
	invalidZIP := make(map[string]scan.File)
	if newSource != nil {
		// Stage new volumes separately until the database transaction commits.
		maps.Copy(invalidZIP, lib.invalidZIP)
	}
	if scoped {
		for path, version := range lib.invalidZIP {
			if !slices.ContainsFunc(sources, func(source Source) bool {
				if !containsLibraryPath(source.Path, path) {
					return false
				}
				if len(directories) == 0 {
					return true
				}
				rel, err := filepath.Rel(source.Path, path)
				return err == nil && inScanDirectories(filepath.ToSlash(rel), directories)
			}) {
				invalidZIP[path] = version
			}
		}
	}
	var primaryScanErr error
	var readableSource bool
	previousCounts := make(map[int64]int, len(sources))
	if newSource == nil {
		for i := range lib.books {
			previousCounts[lib.books[i].LibraryID]++
		}
	}
	var previousPaths map[volumePath]int
	const maxCachedDigests = 4096
	var digester archiveDigester
	digestsByVersion := make(map[string]archiveIDs)
	for _, source := range sources {
		if update != nil {
			update(scan.Progress{Phase: "directories", LibraryName: source.Name})
		}
		var files []scan.File
		var count int
		var err error
		if len(directories) == 0 {
			files, count, err = scan.Files(source.Path, previousCounts[source.ID])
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
				found, n, walkErr := scan.FilesInDirectory(source.Path, dir, 0)
				if walkErr != nil {
					return report, walkErr
				}
				files = append(files, found...)
				count += n
			}
		}
		report.Directories += count
		if err != nil {
			if newSource != nil {
				return report, err
			}
			// A failed walk cannot establish which files have changed or disappeared.
			for path, version := range lib.invalidZIP {
				if containsLibraryPath(source.Path, path) {
					invalidZIP[path] = version
				}
			}
			var retained []Book
			for _, book := range lib.books {
				if book.LibraryID == source.ID && book.Source != "" && book.Path == filepath.Join(source.Path, book.Source) {
					retained = append(retained, book)
				}
			}
			if source.ID == 1 && len(retained) == 0 {
				primaryScanErr = err
			}
			sort.Slice(retained, func(i, j int) bool { return retained[i].Source < retained[j].Source })
			books = append(books, retained...)
			report.Errors = append(report.Errors, fmt.Sprintf("%s：扫描失败，保留 %d 卷已有书目。%v", source.Name, len(retained), err))
			continue
		}
		readableSource = true
		// A complete scan of one root can reuse the published snapshot.
		// Imports still need validation, even when the file list matches.
		if !force && newSource == nil && validate == nil && len(directories) == 0 && len(sources) == 1 &&
			lib.documents != nil && lib.restoredIndex == nil && len(lib.invalidZIP) == len(invalidZIP) &&
			len(files) == previousCounts[source.ID] && (scoped || len(files) == len(lib.books)) && lib.matchesScan(source, files, edits) {
			report.Books = len(files)
			return report, nil
		}
		if previousPaths == nil && newSource == nil {
			previousPaths = make(map[volumePath]int, len(lib.books))
			for i, b := range lib.books {
				previousPaths[volumePath{b.LibraryID, b.Source}] = i
			}
		}
		books = slices.Grow(books, len(files))

		reportFileError := func(relative string, err error) {
			report.Errors = append(report.Errors, fmt.Sprintf("[%s] %s: %v", source.Name, relative, err))
		}
		for i, file := range files {
			if update != nil {
				update(scan.Progress{Phase: "archives", LibraryName: source.Name, Processed: i, Total: len(files)})
			}
			index, exists := previousPaths[volumePath{source.ID, file.Relative}]
			var book Book
			if exists {
				book = lib.books[index]
			}
			id := book.ID
			path := filepath.Join(source.Path, file.Relative)
			file.Modified = file.Modified.UTC()
			previous, wasInvalid := lib.invalidZIP[path]
			unchangedInvalid := wasInvalid && previous == file
			if unchangedInvalid && !retryFailed {
				invalidZIP[path] = file
				reportFileError(file.Relative, zip.ErrFormat)
				continue
			}
			reason := ""
			switch {
			case unchangedInvalid:
				reason = "retry"
			case !exists:
				reason = "unindexed"
			case book.version != file || book.Path != path:
				reason = "changed"
			case book.analysisVersion != archive.AnalysisVersion(path):
				reason = "analyzer"
			case force:
				reason = "forced"
			case retryFailed && book.metadataWarning != "":
				reason = "retry"
			}
			if reason != "" {
				report.OpenReasons[reason]++
				report.Opened++
				analysis, err := archive.Analyze(path)
				ids := digestsByVersion[file.Stamp]
				if err == nil && ids.digest == "" {
					ids, err = digester.identify(context.Background(), path)
				}
				infoAfter, statErr := os.Stat(path)
				unstable := statErr != nil || infoAfter.Size() != file.Size || !infoAfter.ModTime().Equal(file.Modified) || archive.FileVersion(infoAfter) != file.Stamp
				if unstable {
					err = errors.New("分析期间文件发生变化，请重新扫描")
					if statErr != nil {
						err = statErr
					}
				}
				if err != nil {
					if errors.Is(err, zip.ErrFormat) {
						invalidZIP[path] = file
					}
					reportFileError(file.Relative, err)
					if exists && (unstable || errors.Is(err, fs.ErrPermission) || errors.Is(err, exec.ErrNotFound)) {
						// Retain the last readable version so the next scan retries analysis.
						books = append(books, book)
					}
					continue
				}
				// Publish only after verifying this path still refers to the scanned file.
				if file.Stamp != "" && len(digestsByVersion) < maxCachedDigests {
					digestsByVersion[file.Stamp] = ids
				}
				name := filepath.Base(path)
				title := strings.TrimSuffix(name, filepath.Ext(name))
				series := filepath.Base(filepath.Dir(file.Relative))
				if series == "." {
					series = title
				}
				info, metadataErr := analysis.Metadata, analysis.MetadataError

				book = Book{ArchiveMetadata: archiveDefaults(info, title), LibraryID: source.ID, Source: file.Relative, Bytes: file.Size, Modified: file.Modified.Format(time.RFC3339Nano), ID: id, Series: series, Path: path, Pages: analysis.Pages, digest: ids.digest, documentID: ids.documentID, analysisVersion: archive.AnalysisVersion(path), version: file}
				if metadataErr != nil {
					book.metadataWarning = metadataErr.Error()
				}
			}
			if book.metadataWarning != "" {
				reportFileError(file.Relative, errors.New(book.metadataWarning))
			}
			if reason == "" && book.documentID == "" {
				hash, err := archive.KOReaderDocumentID(path)
				if err != nil {
					reportFileError(file.Relative, err)
				} else {
					book.documentID = hash
				}
			}
			books = append(books, book)
			if len(books) == checkpoint && i+1 < len(files) {
				if err := lib.publishInitialCheckpoint(books, edits); err != nil {
					return report, err
				}
				// Geometric checkpoints keep total index work linear.
				checkpoint = max(64, checkpoint*2)
			}
		}
	}
	if primaryScanErr != nil && !readableSource && len(books) == 0 {
		return report, primaryScanErr
	}
	if update != nil {
		update(scan.Progress{Phase: "commit"})
	}
	if checkpoint != 0 {
		if err := lib.publishInitialCheckpoint(books, edits); err != nil {
			return report, err
		}
		lib.invalidZIP = invalidZIP
		report.Books = len(books)
		return report, nil
	}
	bookCount := len(books)
	if len(directories) != 0 {
		for _, book := range lib.books {
			if book.LibraryID != sources[0].ID || !inScanDirectories(book.Source, directories) {
				books = append(books, book)
			}
		}
		slices.SortStableFunc(books, func(a, b Book) int {
			if order := cmp.Compare(a.LibraryID, b.LibraryID); order != 0 {
				return order
			}
			return cmp.Compare(a.Source, b.Source)
		})
	}
	if err := lib.assignIdentities(books, edits, newSource); err != nil {
		return report, err
	}
	if scoped && len(directories) == 0 {
		for _, book := range lib.books {
			if !slices.ContainsFunc(sources, func(source Source) bool { return book.LibraryID == source.ID }) {
				books = append(books, book)
			}
		}
		slices.SortStableFunc(books, func(a, b Book) int { return cmp.Compare(a.LibraryID, b.LibraryID) })
	}
	byID := make(map[string]int, len(books))
	offset := 0
	if newSource != nil {
		maps.Copy(byID, lib.byID)
		offset = len(lib.books)
	}
	for i, b := range books {
		byID[b.ID] = i + offset
	}
	if validate != nil {
		if err := validate(books); err != nil {
			return report, err
		}
	}
	if err := lib.recordDiscoveries(books, byID, newSource); err != nil {
		return report, err
	}
	if newSource != nil {
		books = append(lib.books, books...)
	}
	lib.invalidZIP = invalidZIP
	lib.publishBooks(books, byID, newSource != nil)
	report.Books = len(books)
	if scoped {
		report.Books = bookCount
	}
	return report, nil
}

func (lib *Library) publishInitialCheckpoint(books []Book, edits map[string]MetadataEdit) error {
	// There was no identity history before this scan. Earlier checkpoints
	// are still present in the prefix, so even identical copies need new IDs.
	added := books[len(lib.books):]
	for i := range added {
		id, err := newVolumeID()
		if err != nil {
			return err
		}
		added[i].ID = id
		added[i].apply(edits[id])
	}
	byID := make(map[string]int, len(books))
	for i := range books {
		byID[books[i].ID] = i
	}
	if err := lib.recordDiscoveries(added, byID, nil); err != nil {
		return err
	}
	// Only the unpublished suffix is ever written by this scan.
	lib.publishBooks(books[:len(books):len(books)], byID, false)
	return nil
}

// publishBooks requires scanMu.
func (lib *Library) publishBooks(books []Book, byID map[string]int, sourcesChanged bool) {
	documents, series := lib.documents, lib.series
	if documents == nil || !sameIndexEntries(lib.books, books) {
		documents = make(map[string][]string)
		series = make(map[SeriesRef]bool)
		for i := range books {
			book := &books[i]
			series[SeriesRef{book.LibraryID, book.Series}] = true
			if book.documentID != "" {
				documents[book.documentID] = append(documents[book.documentID], book.ID)
			}
		}
	}
	changed := lib.version == "" || sourcesChanged || !reflect.DeepEqual(lib.books, books)
	var pending map[string]struct{}
	if changed && lib.fileChanges != nil {
		for i := range books {
			b := &books[i]
			if j, ok := lib.byID[b.ID]; ok && lib.books[j].version == b.version && lib.books[j].analysisVersion == b.analysisVersion && lib.books[j].Path == b.Path {
				continue
			}
			if pending == nil {
				select {
				case pending = <-lib.fileChanges:
				default:
					pending = make(map[string]struct{})
				}
			}
			pending[b.ID] = struct{}{}
		}
	}
	lib.mu.Lock()
	if changed {
		lib.duplicates = nil
		lib.version = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	lib.series = series
	lib.documents = documents
	lib.books, lib.byID = books, byID
	lib.mu.Unlock()
	if pending != nil {
		lib.fileChanges <- pending
	}
}

// FileChanges provides a single consumer with initial IDs and coalesced changes.
// The consumer uses Lookup for the latest version, including removals.
func (lib *Library) FileChanges() <-chan map[string]struct{} {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	if lib.fileChanges == nil {
		lib.fileChanges = make(chan map[string]struct{}, 1)
		if len(lib.books) > 0 {
			ids := make(map[string]struct{}, len(lib.books))
			for id := range lib.byID {
				ids[id] = struct{}{}
			}
			lib.fileChanges <- ids
		}
	}
	return lib.fileChanges
}

func (lib *Library) matchesScan(source Source, files []scan.File, edits map[string]MetadataEdit) bool {
	// The caller checked the number of volumes in this library.
	next := 0
	for i := range lib.books {
		book := &lib.books[i]
		if book.LibraryID != source.ID {
			continue
		}
		file := files[next]
		next++
		file.Modified = file.Modified.UTC()
		if book.version != file || book.Path != filepath.Join(source.Path, file.Relative) ||
			book.metadataWarning != "" || book.documentID == "" ||
			book.analysisVersion != archive.AnalysisVersion(book.Path) {
			return false
		}
		if stored := edits[book.ID]; stored != book.Edits && !reflect.DeepEqual(stored, book.Edits) {
			return false
		}
	}
	return true
}

// Both indexes are immutable once published. Compare the fields they reference
// so a rescan can reuse them even when other book metadata changed.
func sameIndexEntries(previous, next []Book) bool {
	if len(previous) != len(next) {
		return false
	}
	for i := range next {
		a, b := &previous[i], &next[i]
		if a.ID != b.ID || a.LibraryID != b.LibraryID || a.Series != b.Series || a.documentID != b.documentID {
			return false
		}
	}
	return true
}

func (b Book) FileVersion() string {
	if b.version.Stamp != "" {
		return fmt.Sprintf("%d-%s", b.analysisVersion, b.version.Stamp)
	}
	return fmt.Sprintf("%d-%d-%d", b.analysisVersion, b.Bytes, b.version.Modified.UnixNano())
}

// SeriesLookup checks membership against one completed scan.
func (lib *Library) SeriesLookup() func(SeriesRef) bool {
	lib.mu.RLock()
	series := lib.series
	lib.mu.RUnlock()
	return func(ref SeriesRef) bool { return series[ref] }
}

func (lib *Library) List() []Book {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	return append([]Book{}, lib.books...)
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

func (lib *Library) recordDiscoveries(books []Book, byID map[string]int, newSource *Source) error {
	tx, err := lib.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	previousIDs := lib.byID
	if newSource != nil {
		newSource.PublicID, err = newLibraryPublicID()
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO library_roots(id,name,path,public_id) VALUES(?,?,?,?)", newSource.ID, newSource.Name, newSource.Path, newSource.PublicID); err != nil {
			return err
		}
		result, err := tx.Exec("UPDATE library_id_sequence SET last_id=? WHERE singleton=1 AND last_id=?", newSource.ID, newSource.ID-1)
		if err != nil {
			return err
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if updated != 1 {
			return errors.New("library ID allocation changed")
		}
		previousIDs = nil
	}
	analysisWrite := scanWrite{query: analysisWriteSQL}
	discoveryWrite := scanWrite{query: "INSERT OR IGNORE INTO discovery(book_id,added) VALUES(?,?)"}
	indexWriter := newBookIndexWriter()
	added := time.Now().UnixMilli()
	for id := range previousIDs {
		if _, exists := byID[id]; !exists {
			if _, err := tx.Exec("DELETE FROM shelf WHERE id=?", id); err != nil {
				return err
			}
			if _, err := tx.Exec("DELETE FROM archive_analysis WHERE book_id=?", id); err != nil {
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
			if err := indexWriter.indexBook(tx, *book); err != nil {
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
	if err := tx.Commit(); err != nil {
		return err
	}
	lib.restoredIndex = nil
	return nil
}

var ErrAmbiguousDocument = errors.New("多个卷册具有相同文档标识")

func (lib *Library) DocumentBook(hash string, canRead func(int64) bool) (Book, error) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	var match *Book
	for _, id := range lib.documents[hash] {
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
