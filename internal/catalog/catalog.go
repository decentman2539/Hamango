// Package catalog maintains the searchable library snapshot.
package catalog

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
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
	version         scan.File
}

type Library struct {
	db     *sql.DB
	root   string
	scanMu sync.Mutex
	mu     sync.RWMutex
	books  []Book
	byID   map[string]Book
}

func Load(root string, db *sql.DB) (*Library, error) {
	_, err := db.Exec(shelfSchema + "CREATE TABLE IF NOT EXISTS discovery(book_id TEXT PRIMARY KEY, added INTEGER NOT NULL) WITHOUT ROWID; CREATE TABLE IF NOT EXISTS library_roots(id INTEGER PRIMARY KEY,name TEXT NOT NULL UNIQUE,path TEXT NOT NULL UNIQUE); CREATE TABLE IF NOT EXISTS metadata_edits(book_id TEXT PRIMARY KEY,fields TEXT NOT NULL) WITHOUT ROWID")
	if err != nil {
		return nil, err
	}
	lib := &Library{root: root, db: db}
	_, err = lib.Refresh()
	return lib, err
}

func (lib *Library) Refresh() (scan.Report, error) {
	lib.scanMu.Lock()
	defer lib.scanMu.Unlock()
	return lib.refresh()
}

func (lib *Library) refresh() (scan.Report, error) {
	report := scan.Report{Errors: []string{}}
	sources, err := lib.Sources()
	if err != nil {
		return report, err
	}
	edits, err := lib.readEdits()
	if err != nil {
		return report, err
	}
	books := []Book{}
	byID := map[string]Book{}
	for _, source := range sources {
		files, err := scan.Files(source.Path)
		if err != nil {
			if source.ID == 1 {
				return report, err
			}
			report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", source.Name, err))
			continue
		}
		for _, file := range files {
			key := file.Relative
			if source.ID != 1 {
				key = fmt.Sprintf("%d\x00%s", source.ID, key)
			}
			id := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
			book, exists := lib.Lookup(id)
			if !exists || book.version != file {
				report.Opened++
				path := filepath.Join(source.Path, file.Relative)
				volume, err := archive.Open(path)
				if err != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", file.Relative, err))
					continue
				}
				name := filepath.Base(path)
				title := strings.TrimSuffix(name, filepath.Ext(name))
				series := filepath.Base(filepath.Dir(file.Relative))
				if series == "." {
					series = title
				}
				info, metadataErr := volume.Metadata()
				if metadataErr != nil {
					report.Errors = append(report.Errors, fmt.Sprintf("%s: %v", file.Relative, metadataErr))
				}
				book = Book{ArchiveMetadata: archiveDefaults(info, title), LibraryID: source.ID, Source: file.Relative, Bytes: file.Size, Modified: file.Modified.UTC().Format("2006-01-02T15:04:05Z"), ID: id, Series: series, Path: path, Pages: len(volume.Pages), version: file}
				book.apply(edits[id])
				volume.Close()
			}
			books = append(books, book)
			byID[id] = book
		}
	}
	if err := lib.recordDiscoveries(books, byID); err != nil {
		return report, err
	}
	lib.mu.Lock()
	lib.books, lib.byID = books, byID
	lib.mu.Unlock()
	report.Books = len(books)
	return report, nil
}

func (b Book) FileVersion() string {
	return fmt.Sprintf("%d-%d", b.Bytes, b.version.Modified.UnixNano())
}

func (lib *Library) List() []Book {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	return append([]Book{}, lib.books...)
}

func (lib *Library) Lookup(id string) (Book, bool) {
	lib.mu.RLock()
	defer lib.mu.RUnlock()
	book, ok := lib.byID[id]
	return book, ok
}

func (lib *Library) recordDiscoveries(books []Book, byID map[string]Book) error {
	tx, err := lib.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	added := time.Now().UnixMilli()
	if lib.byID == nil {
		if _, err := tx.Exec("DELETE FROM shelf"); err != nil {
			return err
		}
	} else {
		for id := range lib.byID {
			if _, exists := byID[id]; !exists {
				if _, err := tx.Exec("DELETE FROM shelf WHERE id=?", id); err != nil {
					return err
				}
			}
		}
	}
	for i, book := range books {
		if old, exists := lib.byID[book.ID]; !exists || old.version != book.version {
			if err := indexBook(tx, book); err != nil {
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
		byID[book.ID] = book
	}
	return tx.Commit()
}
