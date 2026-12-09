// Package catalog maintains the searchable library snapshot.
package catalog

import (
	"archive/zip"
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
	invalidZIP     map[string]scan.File // Previous scan, guarded by scanMu.
	restoredSearch map[string]string    // Released after the startup scan reconciles the on-disk index.
	db             *sql.DB
	scanMu         sync.Mutex
	mu             sync.RWMutex
	books          []Book
	documents      map[string][]string
	series         map[SeriesRef]bool
	byID           map[string]int
}

func Load(root string, db *sql.DB) (*Library, error) {
	lib, _, err := LoadWithReport(root, db)
	return lib, err
}

func LoadWithReport(root string, db *sql.DB) (*Library, scan.Report, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, scan.Report{}, err
	}
	_, err = db.Exec(identitySchema + shelfSchema + analysisSchema + "CREATE TABLE IF NOT EXISTS discovery(book_id TEXT PRIMARY KEY, added INTEGER NOT NULL) WITHOUT ROWID; CREATE TABLE IF NOT EXISTS library_roots(id INTEGER PRIMARY KEY,name TEXT NOT NULL UNIQUE,path TEXT NOT NULL UNIQUE); CREATE TABLE IF NOT EXISTS metadata_edits(book_id TEXT PRIMARY KEY,fields TEXT NOT NULL) WITHOUT ROWID")
	if err != nil {
		return nil, scan.Report{}, err
	}
	_, err = db.Exec("INSERT INTO library_roots(id,name,path) VALUES(1,'我的书库',?) ON CONFLICT(id) DO UPDATE SET path=excluded.path WHERE path<>excluded.path", root)
	if err != nil {
		return nil, scan.Report{}, err
	}
	lib := &Library{db: db}
	if err := lib.restoreAnalysis(); err != nil {
		return nil, scan.Report{}, err
	}
	report, err := lib.Refresh()
	return lib, report, err
}

func (lib *Library) Refresh() (scan.Report, error) {
	return lib.Scan(false)
}

func (lib *Library) Scan(retryFailed bool) (scan.Report, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	sources, err := lib.Sources()
	if err != nil {
		return scan.Report{}, err
	}
	return lib.refresh(sources, retryFailed, nil)
}

func (lib *Library) refresh(sources []Source, retryFailed bool, newSource *Source) (scan.Report, error) {
	report := scan.Report{Errors: []string{}, OpenReasons: make(map[string]int)}
	var edits map[string]MetadataEdit
	if newSource == nil {
		var err error
		edits, err = lib.readEdits()
		if err != nil {
			return report, err
		}
	}
	books := []Book{}
	invalidZIP := make(map[string]scan.File)
	if newSource != nil {
		// Stage new volumes separately until the database transaction commits.
		maps.Copy(invalidZIP, lib.invalidZIP)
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
	digestsByVersion := make(map[string]string)
	for _, source := range sources {
		files, directories, err := scan.Files(source.Path, previousCounts[source.ID])
		report.Directories += directories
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
		// A completed single-library snapshot can be kept intact when every
		// discovered file still has its published analysis and no edits to apply.
		if newSource == nil && len(sources) == 1 && lib.documents != nil && lib.restoredSearch == nil &&
			len(lib.invalidZIP) == 0 && lib.matchesScan(source, files, edits) {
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
		for _, file := range files {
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
			case retryFailed && book.metadataWarning != "":
				reason = "retry"
			}
			if reason != "" {
				report.OpenReasons[reason]++
				report.Opened++
				analysis, err := archive.Analyze(path)
				var documentID, digest string
				if err == nil {
					var hashErr error
					documentID, hashErr = archive.KOReaderDocumentID(path)
					if hashErr != nil {
						reportFileError(file.Relative, hashErr)
					}
				}
				if err == nil {
					digest = digestsByVersion[file.Stamp]
					if digest == "" {
						digest, err = fileDigest(path)
					}
				}
				infoAfter, statErr := os.Stat(path)
				unstable := statErr != nil || infoAfter.Size() != file.Size || !infoAfter.ModTime().Equal(file.Modified) || scan.FileVersion(infoAfter) != file.Stamp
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
					digestsByVersion[file.Stamp] = digest
				}
				name := filepath.Base(path)
				title := strings.TrimSuffix(name, filepath.Ext(name))
				series := filepath.Base(filepath.Dir(file.Relative))
				if series == "." {
					series = title
				}
				info, metadataErr := analysis.Metadata, analysis.MetadataError

				book = Book{ArchiveMetadata: archiveDefaults(info, title), LibraryID: source.ID, Source: file.Relative, Bytes: file.Size, Modified: file.Modified.Format(time.RFC3339Nano), ID: id, Series: series, Path: path, Pages: analysis.Pages, digest: digest, documentID: documentID, analysisVersion: archive.AnalysisVersion(path), version: file}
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
		}
	}
	if primaryScanErr != nil && !readableSource && len(books) == 0 {
		return report, primaryScanErr
	}
	if err := lib.assignIdentities(books, edits, newSource); err != nil {
		return report, err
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
	if err := lib.recordDiscoveries(books, byID, newSource); err != nil {
		return report, err
	}
	if newSource != nil {
		books = append(lib.books, books...)
	}
	lib.invalidZIP = invalidZIP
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
	lib.mu.Lock()
	lib.series = series
	lib.documents = documents
	lib.books, lib.byID = books, byID
	lib.mu.Unlock()
	report.Books = len(books)
	return report, nil
}

func (lib *Library) matchesScan(source Source, files []scan.File, edits map[string]MetadataEdit) bool {
	if len(files) != len(lib.books) {
		return false
	}
	for i, file := range files {
		book := &lib.books[i]
		file.Modified = file.Modified.UTC()
		if book.version != file || book.LibraryID != source.ID || book.Path != filepath.Join(source.Path, file.Relative) ||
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

func (lib *Library) recordDiscoveries(books []Book, byID map[string]int, newSource *Source) error {
	tx, err := lib.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	previousIDs := lib.byID
	if newSource != nil {
		if _, err := tx.Exec("INSERT INTO library_roots(id,name,path) VALUES(?,?,?)", newSource.ID, newSource.Name, newSource.Path); err != nil {
			return err
		}
		previousIDs = nil
	}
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
	for i, book := range books {
		if old, ok := lib.lookup(book.ID); !ok || old.digest != book.digest || old.Source != book.Source {
			if _, err := tx.Exec("INSERT OR REPLACE INTO volume_identity VALUES(?,?,?,?)", book.ID, book.LibraryID, book.Source, book.digest); err != nil {
				return err
			}
		}
		if old, exists := lib.lookup(book.ID); !exists || old.analysisVersion != book.analysisVersion || old.version != book.version || old.Path != book.Path || old.documentID != book.documentID || old.metadataWarning != book.metadataWarning || old.ArchiveMetadata != book.ArchiveMetadata {
			if err := cacheAnalysis(tx, book); err != nil {
				return err
			}
			if err := indexBook(tx, book); err != nil {
				return err
			}
		}
		if indexed, restored := lib.restoredSearch[book.ID]; restored && indexed != searchText(book) {
			if _, err := tx.Exec("UPDATE shelf SET search=? WHERE id=? AND search<>?", searchText(book), book.ID, searchText(book)); err != nil {
				return err
			}
		}
		if book.Added != 0 {
			continue
		}
		_, err := tx.Exec("INSERT OR IGNORE INTO discovery(book_id,added) VALUES(?,?)", book.ID, added)
		if err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT added FROM discovery WHERE book_id=?", book.ID).Scan(&book.Added); err != nil {
			return err
		}
		books[i] = book
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	lib.restoredSearch = nil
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
